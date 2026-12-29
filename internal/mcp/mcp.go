// Package mcp lets an agent drive Hexaship over the Model Context Protocol (stdio). Every tool runs one hexaship command with
// --json and hands back what it printed, so MCP can do nothing the command line cannot: approving still needs the person's own
// words and the exact version, and is still refused inside a Hexaship agent.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
)

// maxLine is the longest message read; a longer one ends the session.
const maxLine = 1 << 20

// maxCalls is how many tool calls run at once; more wait their turn. Other requests never wait.
const maxCalls = 4

// ProtocolVersion is the MCP version this server speaks when the client asks for one it does not know.
const ProtocolVersion = "2025-06-18"

var known = map[string]bool{"2024-11-05": true, "2025-03-26": true, "2025-06-18": true}

// ErrUnknown is what a Runner returns when a command was cut off, so what it did is not known.
var ErrUnknown = errors.New("the command was cut off before it finished, so whether it did anything is not known")

// Runner runs `hexaship <args...>` (args always end in --json) and returns what it printed and its exit code.
type Runner func(ctx context.Context, args []string) (stdout string, code int, err error)

// Server answers MCP requests read from one stream.
type Server struct {
	Run     Runner
	Version string
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve reads one JSON-RPC message per line from in and writes answers to out until in ends or ctx is done. Requests are
// answered as they finish, so a slow tool call does not hold up a ping, and a client can cancel one it no longer wants.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	var (
		mu      sync.Mutex // guards enc, werr and running
		enc     = json.NewEncoder(out)
		werr    error
		running = map[string]context.CancelFunc{}
		wg      sync.WaitGroup
		slots   = make(chan struct{}, maxCalls)
	)
	write := func(r *response) {
		mu.Lock()
		defer mu.Unlock()
		if werr == nil {
			werr = enc.Encode(r)
		}
	}
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var req request
		if json.Unmarshal(line, &req) == nil && req.Method == "notifications/cancelled" {
			var p struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			if cancel, ok := running[string(p.RequestID)]; ok {
				cancel()
			}
			mu.Unlock()
			continue
		}
		key := string(req.ID)
		if len(req.ID) > 0 {
			mu.Lock()
			_, busy := running[key]
			mu.Unlock()
			if busy {
				write(&response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{-32600, "a request with this id is still running"}})
				continue
			}
		}
		cctx, cancel := context.WithCancel(ctx)
		if len(req.ID) > 0 {
			mu.Lock()
			running[key] = cancel
			mu.Unlock()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cancel()
			if req.Method == "tools/call" {
				select {
				case slots <- struct{}{}:
					defer func() { <-slots }()
				case <-cctx.Done():
				}
			}
			resp := s.handle(cctx, line)
			mu.Lock()
			if len(req.ID) > 0 {
				delete(running, key)
			}
			mu.Unlock()
			if resp != nil {
				write(resp)
			}
		}()
		mu.Lock()
		failed := werr
		mu.Unlock()
		if failed != nil || ctx.Err() != nil {
			break
		}
	}
	wg.Wait()
	if werr != nil {
		return werr
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *Server) handle(ctx context.Context, line []byte) *response {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return &response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "not JSON"}}
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		id := req.ID
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		return &response{JSONRPC: "2.0", ID: id, Error: &rpcError{-32600, "not a JSON-RPC 2.0 request"}}
	}
	if len(req.ID) == 0 { // a notification: nothing is answered
		return nil
	}
	ok := func(v any) *response { return &response{JSONRPC: "2.0", ID: req.ID, Result: v} }
	fail := func(code int, msg string) *response {
		return &response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{code, msg}}
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := ProtocolVersion
		if known[p.ProtocolVersion] {
			v = p.ProtocolVersion
		}
		return ok(map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "hexaship", "version": s.Version},
			"instructions":    Instructions,
		})
	case "ping":
		return ok(map[string]any{})
	case "tools/list":
		list := make([]map[string]any, 0, len(Tools))
		for _, t := range Tools {
			list = append(list, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.schema()})
		}
		return ok(map[string]any{"tools": list})
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return fail(-32602, "tools/call needs a name and arguments")
		}
		t, found := find(p.Name)
		if !found {
			return fail(-32602, "no tool "+p.Name)
		}
		return ok(s.call(ctx, t, p.Arguments))
	}
	return fail(-32601, "unknown method "+req.Method)
}

// call turns the arguments into one command line, runs it and hands back what it printed. A refusal is a tool error the
// agent reads, not a protocol error.
func (s *Server) call(ctx context.Context, t Tool, in map[string]any) map[string]any {
	text := func(msg string, isErr bool) map[string]any {
		return map[string]any{"content": []map[string]any{{"type": "text", "text": msg}}, "isError": isErr}
	}
	args, err := t.args(in)
	if err != nil {
		b, _ := json.Marshal(map[string]any{"error": err.Error()})
		return text(string(b), true)
	}
	out, code, err := s.Run(ctx, args)
	if err != nil {
		msg := "hexaship could not run: " + err.Error()
		if errors.Is(err, ErrUnknown) {
			msg = "Not known what happened: " + err.Error() + ". Run show (or status) to see where the job is before doing anything again."
		}
		b, _ := json.Marshal(map[string]any{"error": msg})
		return text(string(b), true)
	}
	out = strings.TrimSpace(out)
	if out == "" {
		out = fmt.Sprintf(`{"error":"hexaship %s printed nothing (exit %d)"}`, t.Name, code)
	}
	res := text(out, code != 0)
	res["_meta"] = map[string]any{"exitCode": code}
	return res
}

// Param is one argument of a tool.
type Param struct {
	Name, Type, Description string
	Required                bool
	Enum                    []string
	// Flag, when set, passes the value as --Flag=value, which the command reads whatever the text holds. Otherwise the value is
	// a word after the command and may not start with "-", so it can never be read as an option.
	Flag string
}

// Tool is one MCP tool: a hexaship command and how its arguments map onto it.
type Tool struct {
	Name, Description string
	Command           string // the hexaship command; Name when empty
	Params            []Param
	// Check, when set, refuses arguments the command would reject anyway, before anything runs.
	Check func(in map[string]any) error
}

func find(name string) (Tool, bool) {
	for _, t := range Tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

func (t Tool) schema() map[string]any {
	props := map[string]any{}
	req := []string{}
	for _, p := range t.Params {
		m := map[string]any{"type": p.Type, "description": p.Description}
		if len(p.Enum) > 0 {
			m["enum"] = p.Enum
		}
		props[p.Name] = m
		if p.Required {
			req = append(req, p.Name)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": req, "additionalProperties": false}
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._#-]*$`)

// args builds the command line. Only the listed arguments are taken; anything else is refused.
func (t Tool) args(in map[string]any) ([]string, error) {
	byName := map[string]Param{}
	for _, p := range t.Params {
		byName[p.Name] = p
	}
	for k := range in {
		if _, ok := byName[k]; !ok {
			return nil, fmt.Errorf("%s does not take %q", t.Name, k)
		}
	}
	if t.Check != nil {
		if err := t.Check(in); err != nil {
			return nil, err
		}
	}
	cmd := t.Command
	if cmd == "" {
		cmd = t.Name
	}
	args := []string{cmd}
	var flags []string
	for _, p := range t.Params {
		v, present := in[p.Name]
		if !present || v == nil {
			if p.Required {
				return nil, fmt.Errorf("%s needs %s", t.Name, p.Name)
			}
			continue
		}
		switch p.Type {
		case "boolean":
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%s must be true or false", p.Name)
			}
			if b {
				flags = append(flags, "--"+p.Flag)
			}
			continue
		case "integer":
			f, ok := v.(float64)
			if !ok || f != float64(int64(f)) || f < 1 {
				return nil, fmt.Errorf("%s must be a whole number above 0", p.Name)
			}
			s := fmt.Sprintf("%d", int64(f))
			if p.Flag != "" {
				flags = append(flags, "--"+p.Flag+"="+s)
			} else {
				args = append(args, s)
			}
			continue
		}
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be text", p.Name)
		}
		s = strings.TrimSpace(s)
		if s == "" {
			if p.Required {
				return nil, fmt.Errorf("%s needs %s", t.Name, p.Name)
			}
			continue
		}
		if strings.ContainsRune(s, 0) {
			return nil, fmt.Errorf("%s holds a NUL character", p.Name)
		}
		if len(p.Enum) > 0 && !contains(p.Enum, s) {
			return nil, fmt.Errorf("%s takes one of %s", p.Name, strings.Join(p.Enum, ", "))
		}
		if p.Flag != "" {
			flags = append(flags, "--"+p.Flag+"="+s)
			continue
		}
		if strings.HasPrefix(s, "-") {
			return nil, fmt.Errorf("%s may not start with \"-\"", p.Name)
		}
		args = append(args, s)
	}
	return append(append(args, flags...), "--json"), nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func idParam(what string) Param {
	return Param{Name: "id", Type: "string", Required: true, Description: "The job id, as status or inbox shows it. " + what}
}

// checkID refuses an id or commit that is not one plain word.
func checkWords(names ...string) func(map[string]any) error {
	return func(in map[string]any) error {
		for _, n := range names {
			if s, ok := in[n].(string); ok && strings.TrimSpace(s) != "" && !plainWord.MatchString(strings.TrimSpace(s)) {
				return fmt.Errorf("%s must be one word of letters, digits, dots or dashes", n)
			}
		}
		return nil
	}
}

// Tools are the commands an agent may run over MCP, and nothing else.
var Tools = []Tool{
	{Name: "build", Description: "Start a job: Hexaship plans, builds and checks a change in the repo the server was started in, in the background. " +
		"Give a request in plain words, or a GitHub issue number. Then follow it with status or inbox.",
		Params: []Param{
			{Name: "request", Type: "string", Description: "What to build, in plain words. Leave out when ticket is given."},
			{Name: "ticket", Type: "integer", Flag: "ticket", Description: "A GitHub issue number to build instead of a request."},
			{Name: "with", Type: "string", Flag: "with", Enum: []string{"claude", "codex"}, Description: "Which AI builds it. Leave out for the repo's default."},
		},
		Check: func(in map[string]any) error {
			r, _ := in["request"].(string)
			_, hasTicket := in["ticket"]
			if strings.TrimSpace(r) == "" && !hasTicket {
				return errors.New("build needs a request or a ticket")
			}
			if strings.TrimSpace(r) != "" && hasTicket {
				return errors.New("build takes a request or a ticket, not both")
			}
			return nil
		}},
	{Name: "status", Description: "One entry per job: its id, state and what it waits for."},
	{Name: "inbox", Description: "The jobs that wait for the person, each with what is asked and the command that answers it."},
	{Name: "show", Description: "Everything about one job: plan, questions, checks, findings, pull request and the version to approve.",
		Params: []Param{idParam("")}, Check: checkWords("id")},
	{Name: "answer", Description: "Answer a question the plan asked. Pass on the person's answer when it is theirs to give.",
		Params: []Param{idParam(""), {Name: "answer", Type: "string", Required: true, Description: "The answer, in plain words."}},
		Check:  checkWords("id")},
	{Name: "approve", Description: "Merge the version of a job that was checked. Only the person can approve: show them the pull request, ask, and " +
		"pass on their own words in said. It is refused without said, for any version but the one that was checked, and inside a Hexaship agent. " +
		"A change to payments, sign-in, customer data or the pipeline, and a push that waits for a yes, are always refused here: ask the person " +
		"to approve at their terminal or dashboard.",
		Params: []Param{
			idParam(""),
			{Name: "commit", Type: "string", Required: true, Description: "The version that was checked, as show gives it (at least 7 characters)."},
			{Name: "said", Type: "string", Required: true, Flag: "said", Description: "The person's own words saying yes, quoted exactly; never your own."},
		},
		Check: checkWords("id", "commit")},
	{Name: "reject", Description: "Close the job's pull request and stop the job.",
		Params: []Param{idParam(""), {Name: "why", Type: "string", Flag: "why", Description: "Why, in plain words."}},
		Check:  checkWords("id")},
	{Name: "retry", Description: "Try a job again after it failed or asked for help. A note goes to the builder. It also rewrites the job's " +
		"browser checks only when it is the person's own words, passed on in said; without said the checks stay as they are.",
		Params: []Param{idParam(""), {Name: "note", Type: "string", Flag: "note", Description: "What to do differently, in plain words."},
			{Name: "said", Type: "string", Flag: "said", Description: "Only when the note is the person's own words, quoted exactly; never your own. It lets the note change the browser checks."}},
		Check: checkWords("id")},
	{Name: "stop", Description: "Stop one job, or everything (all). Stopping everything can only be lifted by the person.",
		Params: []Param{
			{Name: "id", Type: "string", Description: "The job to stop. Leave out with all."},
			{Name: "all", Type: "boolean", Flag: "all", Description: "Stop every job."},
		},
		Check: func(in map[string]any) error {
			id, _ := in["id"].(string)
			all, _ := in["all"].(bool)
			if (strings.TrimSpace(id) == "") == !all {
				return errors.New("stop takes an id or all, one of them")
			}
			return checkWords("id")(in)
		}},
	{Name: "resume", Description: "Go on with a job after a stop, a limit or a sign-in. Without an id it lifts a stop on everything, which only " +
		"the person can do: pass on their own words in said.",
		Params: []Param{
			{Name: "id", Type: "string", Description: "The job to resume. Leave out to lift a stop on everything."},
			{Name: "said", Type: "string", Flag: "said", Description: "The person's own words, needed only without an id."},
		},
		Check: checkWords("id")},
	{Name: "doctor", Description: "Check the tools Hexaship needs on this computer, and say how to fix what is missing. With repo: what keeps " +
		"changes to this repo from being proven (tests, CI, review rule, browser check, lockfile); it runs the tests and takes minutes. " +
		"suggest writes the top findings as a plan of issues and creates nothing: show the person the plan, and only if they say yes run " +
		"`hexaship plan approve <id> --said` with their own words.",
		Params: []Param{
			{Name: "repo", Type: "boolean", Flag: "repo", Description: "Check the repo instead of this computer."},
			{Name: "quick", Type: "boolean", Flag: "quick", Description: "With repo: do not run the tests."},
			{Name: "no_scorecard", Type: "boolean", Flag: "no-scorecard",
				Description: "With repo: do not run OpenSSF Scorecard, which gets the person's full gh sign-in and runs outside a box."},
			{Name: "suggest", Type: "integer", Flag: "suggest", Description: "With repo: plan issues for this many of the top findings (usually 3)."},
			{Name: "suggest_extras", Type: "boolean", Flag: "suggest-extras",
				Description: "With suggest: also plan what only the agent noticed, which was not measured."},
		},
		Check: func(in map[string]any) error {
			repo, _ := in["repo"].(bool)
			quick, _ := in["quick"].(bool)
			noScorecard, _ := in["no_scorecard"].(bool)
			_, suggest := in["suggest"]
			if extras, _ := in["suggest_extras"].(bool); extras && !suggest {
				return errors.New("suggest_extras goes with suggest")
			}
			if !repo && (quick || noScorecard || suggest) {
				return errors.New("quick, no_scorecard and suggest go with repo")
			}
			return nil
		}},
}

// Instructions is what the client is told at the start. It is the short form of docs/agents.md.
const Instructions = `Hexaship builds a change in a container, checks it in a real browser, opens a pull request and asks the person for a yes.
Every tool runs the hexaship command of the same name with --json and returns what it printed: these tools can do nothing the command line cannot.
A usual job: build, then status or show until it waits; inbox says what it waits for. Answer plan questions with answer.
When it waits for approval, show the person the pull request link from show, and approve only with their own words in said and the version show gives.
A job with "person_only" set, or waiting on "push", only the person can approve, at a terminal or in the dashboard: ask them to, with what next says.
A job with "checks" set still waits on GitHub's own checks: say what reason says, and do not ask for a yes yet.
Never approve, or resume everything, on your own judgement. A result with "error" says what to do instead.`
