// Package agent runs the person's own claude and codex inside a box (package box): a rootless container that sees only the
// job's folder. No login or login file goes into a box: each tool gets a placeholder, and the relay on the host adds the real
// login to model calls (claude: the token the person made with `claude setup-token`; codex: its access token).
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
)

// Runner implements core.Agents.
type Runner struct{}

func New() *Runner { return &Runner{} }

var _ core.Agents = (*Runner)(nil)

// toolLimit is how long a tool may take to answer --version. The installers set no limit, and a first start can be slow.
var toolLimit = 30 * time.Second

// Find finds name on PATH, then in ~/.local/bin, skipping this very program. Claude Code's installer puts it there, and
// install.sh looks there too, also for a shell whose PATH lacks it.
func Find(name string) (string, error) {
	self, _ := os.Executable()
	selfInfo, _ := os.Stat(self)
	dirs := filepath.SplitList(os.Getenv("PATH"))
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		p := filepath.Join(d, name)
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			continue
		}
		if selfInfo != nil && os.SameFile(fi, selfInfo) {
			continue
		}
		return p, nil
	}
	return "", fmt.Errorf("%s is not installed (not found on PATH)", name)
}

// Available lists the tools that are installed on the host (that is where the person signed in) and answer --version.
func (r *Runner) Available(ctx context.Context) []string {
	ready, _ := r.Probe(ctx)
	return ready
}

// Probe is Available, and also which tools are there but did not answer in time. They are asked at the same time, so a
// hung one does not use up the time of the other.
func (r *Runner) Probe(ctx context.Context) (ready, slow []string) {
	tools := []string{"claude", "codex"}
	ok, late := make([]bool, len(tools)), make([]bool, len(tools))
	var wg sync.WaitGroup
	for i, t := range tools {
		p, err := Find(t)
		if err != nil {
			continue
		}
		wg.Go(func() {
			c, cancel := context.WithTimeout(ctx, toolLimit)
			defer cancel()
			cmd := exec.CommandContext(c, p, "--version")
			cmd.WaitDelay = time.Second
			err := cmd.Run()
			ok[i], late[i] = err == nil, err != nil && errors.Is(c.Err(), context.DeadlineExceeded)
		})
	}
	wg.Wait()
	for i, t := range tools {
		if ok[i] {
			ready = append(ready, t)
		}
		if late[i] {
			slow = append(slow, t)
		}
	}
	return ready, slow
}

var (
	reLimit    = regexp.MustCompile(`(?i)usage limit|rate.?limit|limit reached|hit your limit|out of (extra )?usage|quota|too many requests|\b429\b`)
	reSignedIn = regexp.MustCompile(`(?i)not logged in|not signed in|please run /login|run .?codex login|invalid api key|invalid authentication|authentication (failed|error)|failed to authenticate|unauthori[sz]ed|\b401\b|sign in|token (has )?expired`)
)

// classify turns tool output into core.ErrLimit or core.ErrNotSignedIn when it matches.
func classify(text string) error {
	switch {
	case reLimit.MatchString(text):
		return fmt.Errorf("%w: %s", core.ErrLimit, firstLine(text))
	case reSignedIn.MatchString(text):
		return fmt.Errorf("%w: %s", core.ErrNotSignedIn, firstLine(text))
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// jobKey names the per-job folder under Home that holds one folder's session files.
func jobKey(dir string) string {
	s := sha256.Sum256([]byte(filepath.Clean(dir)))
	return hex.EncodeToString(s[:6])
}

// Run runs one request in a box.
func (r *Runner) Run(ctx context.Context, req core.AgentRequest) (res core.AgentResult, err error) {
	if req.Tool != "claude" && req.Tool != "codex" {
		return core.AgentResult{}, fmt.Errorf("unknown tool %q", req.Tool)
	}
	cfg := core.ReadSettings()
	var args []string
	var tmp string
	model := req.Model
	if model == "" {
		model = cfg.Models.Codex
		if req.Tool == "claude" {
			model = cfg.Models.Claude
		}
	}
	if req.Tool == "claude" {
		model = claudeModel(model)
		args = claudeArgs(req, model)
	} else {
		// The last-message file and schema go in a private folder that is also mounted into the box.
		var err error
		if tmp, err = os.MkdirTemp("", "hexaship-codex-"); err != nil {
			return core.AgentResult{}, err
		}
		defer os.RemoveAll(tmp)
		if args, err = codexArgs(req, model, "/hx-out"); err != nil {
			return core.AgentResult{}, err
		}
		if len(req.Schema) > 0 {
			if err := os.WriteFile(filepath.Join(tmp, "schema.json"), req.Schema, 0o600); err != nil {
				return core.AgentResult{}, err
			}
		}
	}
	p, err := newSpec(ctx, opts{tool: req.Tool, dir: req.Dir, readOnly: req.ReadOnly, cmd: args, resume: req.Resume})
	if err != nil {
		return core.AgentResult{}, err
	}
	defer func() { // a private folder that cannot be removed is an error, whatever else happened
		if cerr := p.done(); cerr != nil && err == nil {
			res, err = core.AgentResult{}, fmt.Errorf("could not clean up after the run: %w", cerr)
		}
	}()
	spec := p.spec
	if tmp != "" {
		spec.Mounts = append(spec.Mounts, box.Mount{Host: tmp, Path: "/hx-out", Write: true})
	}
	blocks := &box.Blocks{}
	spec.Blocks = blocks // noted for the job's log; an agent's box never gets the hosts allowed for a repo
	ranOut := false
	spec.OnTimeout = func() { ranOut = true }
	cmd, cleanup, err := box.Command(ctx, spec)
	if err != nil {
		return core.AgentResult{}, err
	}
	defer cleanup()
	var stdout, stderr bytes.Buffer
	cmd.Stdin = strings.NewReader(req.Prompt + noAttributionNote)
	cmd.Stdout, cmd.Stderr = &limited{b: &stdout, max: 16 << 20}, &limited{b: &stderr, max: 1 << 20}
	runErr := cmd.Run()
	if p.secret != "" { // a second line: the box never has the token, but should it come back in anything the tool printed, it is cut out of results, errors, events and pull request text
		for _, b := range []*bytes.Buffer{&stdout, &stderr} {
			clean := bytes.ReplaceAll(b.Bytes(), []byte(p.secret), []byte("[removed]"))
			*b = *bytes.NewBuffer(clean)
		}
	}
	// Before anything is read from the folder: nothing but our files may be in it.
	if err := p.verify(); err != nil {
		return core.AgentResult{}, err
	}
	if ctx.Err() != nil {
		return core.AgentResult{}, ctx.Err()
	}
	if ranOut { // whatever it had printed so far is not an answer
		return core.AgentResult{}, &core.TimeoutError{After: spec.Timeout}
	}
	var perr error
	if req.Tool == "claude" {
		res, perr = parseClaude(stdout.Bytes(), model)
	} else {
		res, perr = parseCodex(stdout.Bytes(), filepath.Join(tmp, "last.txt"))
	}
	if perr != nil {
		if c := classify(perr.Error() + "\n" + stderr.String()); c != nil {
			return res, c
		}
		if runErr != nil {
			return res, fmt.Errorf("%s failed: %v: %s", req.Tool, runErr, firstLine(stderr.String()+perr.Error()))
		}
		return res, perr
	}
	if runErr != nil && res.Text == "" && len(res.JSON) == 0 {
		return res, fmt.Errorf("%s failed: %v: %s", req.Tool, runErr, firstLine(stderr.String()))
	}
	if err := p.finish(res.SessionID); err != nil {
		return res, err
	}
	res.Model = usedModel(model, res.Model, req.Tool == "claude")
	for _, b := range blocks.List() {
		res.Blocked = append(res.Blocked, b.Host)
	}
	return res, nil
}

// usedModel names the model of a run for the receipt: the one the tool said it used, else the one it was told to use. Told
// "sonnet" or "opus" and not told back which, it says so rather than give the bare word.
func usedModel(told, reported string, isClaude bool) string {
	switch {
	case reported != "":
		return reported
	case told == core.LatestSonnet || told == core.LatestOpus:
		return core.ModelLabel("claude", told) + ", which Claude Code did not name"
	case core.IsAlias(told) && isClaude:
		return "\"" + told + "\", which Claude Code did not name"
	}
	return told
}

// noAttribution is what the owner never wants: no "Generated with" in pull request text, no Co-Authored-By in commits. Claude reads
// it from --settings. Codex has no client setting for it (its attribution is an account option), so builders are told in the prompt.
const noAttribution = `{"attribution":{"commit":"","pr":""},"includeCoAuthoredBy":false}`

// The tools that act or read somewhere else through the same provider are switched off: ChatGPT apps and plugins, claude.ai
// connectors, cloud agents, messages to the person's other sessions, and web search and fetch. Claude gets a list of what it may
// use, so a tool a new version adds stays off; codex has no such list. This only keeps the tool from offering them; what stops
// code in the box is the relay, which lets nothing but a model call through (see ARCHITECTURE.md, rule 3).
var (
	claudeNoReach = []string{"--strict-mcp-config", "--tools=Bash,Edit,Read,Write,Glob,Grep,NotebookEdit"}
	codexNoReach  = []string{"--disable", "apps", "--disable", "plugins", "--disable", "remote_plugin", "-c", `web_search="disabled"`}
)

const noAttributionNote = "\n\nNever add a Co-Authored-By line or a \"Generated with\" footer to a commit message, a pull request or any text you write."

// claudeModel is the model claude is told to use: the one asked for, else the pinned Sonnet.
func claudeModel(model string) string {
	if model == "" {
		return core.DefaultSonnet
	}
	return model
}

func claudeArgs(req core.AgentRequest, model string) []string {
	model = claudeModel(model)
	args := []string{"claude", "-p", "--output-format", "json", "--model", model}
	// The builder may read the repo's CLAUDE.md, but project and local settings (hooks, commands) are never loaded.
	if req.Resume != "" {
		args = append(args, "--resume", req.Resume)
	}
	if len(req.Schema) > 0 {
		args = append(args, "--json-schema", string(req.Schema))
	}
	if req.ReadOnly { // nothing is loaded from what is being read: no project settings, no MCP servers
		args = append(args, "--setting-sources", "", "--strict-mcp-config")
	} else {
		args = append(args, "--setting-sources", "user")
	}
	if req.NoRun {
		args = append(args, "--tools=Read,Grep,Glob", "--strict-mcp-config") // only these exist, whatever tools come later
	} else {
		args = append(args, claudeNoReach...)
	}
	// Safe only because the box is the boundary.
	return append(args, "--settings", noAttribution, "--dangerously-skip-permissions")
}

func codexArgs(req core.AgentRequest, model, out string) ([]string, error) {
	args := []string{"codex", "exec"}
	if req.Resume != "" {
		args = append(args, "resume", req.Resume)
	}
	if req.ReadOnly { // no rules or project notes from what is being read
		args = append(args, "--ignore-rules", "--ignore-user-config", "-c", "project_doc_max_bytes=0")
	}
	args = append(args, codexNoReach...)
	args = append(args, "--json", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox", "-o", out+"/last.txt")
	if model != "" {
		args = append(args, "-m", model)
	}
	if len(req.Schema) > 0 {
		args = append(args, "--output-schema", out+"/schema.json")
	}
	args = append(args, codexRelay()...)
	return append(args, "-"), nil // prompt on stdin
}

// codexKeyEnv holds the stand-in login codex sends to the relay.
const codexKeyEnv = "HEXASHIP_RELAY_KEY"

// codexRelay makes codex send its model calls to the relay. On the command line, so no file in the box can take it away unnoticed:
// there is no other way out anyway.
func codexRelay() []string {
	base := "http://" + box.RelayAddr + "/codex"
	return []string{"-c", "model_provider=hexaship", "-c",
		`model_providers.hexaship={name="Hexaship",base_url="` + base + `",env_key="` + codexKeyEnv + `",wire_api="responses",supports_websockets=false}`}
}

// limited keeps only the first max bytes: a box cannot fill memory through its error output.
type limited struct {
	b   *bytes.Buffer
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		l.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// parseClaude reads claude's JSON answer. told is the model it was asked for: of the models it reports, the one that matches
// it is the one that did the work, else the one that wrote the most (Claude Code may use a small model for its own chores).
func parseClaude(out []byte, told string) (core.AgentResult, error) {
	var v struct {
		IsError    bool            `json:"is_error"`
		Result     string          `json:"result"`
		SessionID  string          `json:"session_id"`
		Structured json.RawMessage `json:"structured_output"`
		// Usage is per model, by the model's full name. Claude Code may also use a small model for its own chores.
		Usage map[string]struct {
			Output int `json:"outputTokens"`
		} `json:"modelUsage"`
	}
	out = bytes.TrimSpace(out)
	if len(out) == 0 {
		return core.AgentResult{}, errors.New("claude gave no answer")
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return core.AgentResult{}, fmt.Errorf("claude answered something unreadable: %s", firstLine(string(out)))
	}
	res := core.AgentResult{Text: v.Result, SessionID: v.SessionID}
	family, _, _ := strings.Cut(told, "[") // sonnet[1m] is a Sonnet
	most, matched := -1, false
	for name, u := range v.Usage {
		m := told != "" && (name == told || core.IsAlias(told) && strings.Contains(name, "-"+family+"-"))
		if m && !matched || m == matched && (u.Output > most || u.Output == most && name < res.Model) {
			res.Model, most, matched = name, u.Output, m
		}
	}
	if v.IsError {
		return res, fmt.Errorf("claude reported an error: %s", firstLine(v.Result))
	}
	if len(v.Structured) > 0 && string(v.Structured) != "null" {
		res.JSON = v.Structured
	}
	return res, nil
}

func parseCodex(out []byte, lastFile string) (core.AgentResult, error) {
	var res core.AgentResult
	var failure string
	for _, line := range bytes.Split(out, []byte("\n")) {
		var e struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
			Message  string `json:"message"`
			Error    struct {
				Message string `json:"message"`
			} `json:"error"`
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if json.Unmarshal(bytes.TrimSpace(line), &e) != nil {
			continue
		}
		switch e.Type {
		case "thread.started":
			res.SessionID = e.ThreadID
		case "item.completed":
			if e.Item.Type == "agent_message" {
				res.Text = e.Item.Text
			}
		case "error":
			failure = e.Message
		case "turn.failed":
			failure = e.Error.Message
		}
	}
	if b, err := box.ReadFile(lastFile, 4<<20); err == nil && len(bytes.TrimSpace(b)) > 0 {
		res.Text = string(b)
	}
	if res.Text == "" {
		if failure == "" {
			failure = "codex gave no answer"
		}
		return res, fmt.Errorf("codex reported an error: %s", firstLine(failure))
	}
	if t := strings.TrimSpace(res.Text); json.Valid([]byte(t)) && strings.HasPrefix(t, "{") {
		res.JSON = json.RawMessage(t)
	}
	return res, nil
}
