package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/runtimes"
)

func TestMain(m *testing.M) {
	if d := os.Getenv("HX_BOX_HELPER"); d != "" { // a process that makes a box and is then killed hard by the test
		p, err := newSpec(context.Background(), opts{tool: "claude", dir: d, cmd: []string{"sh", "-c", "sleep 600"}})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		cmd, _, err := box.Command(context.Background(), p.spec)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		cmd.Run()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// testToken stands for a token from `claude setup-token`.
const testToken = "sk-ant-oat01-PLACEHOLDER-not-a-real-token"

// env gives a fake person: HOME with logins, a Hexaship Home, and a fake podman that records what it is asked.
type env struct {
	home, hx, rec, dir, job string
	codexToken              string
}

func claudeLogin(left time.Duration) string {
	return fmt.Sprintf(`{"mcpOAuth":{"x":{"accessToken":"MCP-SECRET"}},"claudeAiOauth":{"accessToken":"acc-1","refreshToken":"REFRESH-SECRET","expiresAt":%d,"refreshTokenExpiresAt":1,"scopes":["user:inference"],"subscriptionType":"max"}}`,
		time.Now().Add(left).UnixMilli())
}

func newEnv(t *testing.T, startOut, startErr string, code int) *env {
	t.Helper()
	// The folder by its real name, as the box is given it: a Mac's temp folder is reached through a link (/var is /private/var).
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{home: t.TempDir(), rec: t.TempDir(), dir: dir}
	e.hx = filepath.Join(e.home, ".hexaship")
	t.Setenv("HOME", e.home)
	t.Setenv("HEXASHIP_HOME", e.hx)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	write(t, e.home+"/.claude/.credentials.json", claudeLogin(3*time.Hour))
	write(t, e.hx+"/claude.token", testToken+"\n")
	jwt := fmt.Sprintf("x.%s.y", b64(fmt.Sprintf(`{"exp":%d}`, time.Now().Add(3*time.Hour).Unix())))
	e.codexToken = jwt
	write(t, e.home+"/.codex/auth.json", fmt.Sprintf(`{"auth_mode":"chatgpt","tokens":{"id_token":"id","access_token":%q,"refresh_token":"CODEX-REFRESH","account_id":"a"}}`, jwt))
	write(t, e.rec+"/out", startOut)
	write(t, e.rec+"/err", startErr)
	write(t, e.rec+"/code", fmt.Sprint(code))
	bin := t.TempDir()
	// The fake podman keeps the create arguments and the environment file, and answers start with canned output.
	write(t, bin+"/podman", fmt.Sprintf(`#!/bin/sh
R=%s
case "$1" in
network) for a in "$@"; do n=$a; done; [ "$2" != create ] || echo $n > $R/net; [ "$2" != inspect ] || echo 10.89.0.0/24;;
inspect) echo "{\"$(cat $R/net)\":{\"IPAddress\":\"10.89.0.2\"}}";;
create) printf '%%s\n' "$@" > $R/create.args; rm -f $R/outsrc
  for a in "$@"; do case "$a" in *destination=/hx-out*) s=${a#*source=}; echo ${s%%%%,*} > $R/outsrc;; esac; done
  e=; for a in "$@"; do [ "$e" = 1 ] && cp "$a" $R/env; e=; [ "$a" = --env-file ] && e=1; done;;
start) [ -f $R/outsrc ] && echo -n "from box" > $(cat $R/outsrc)/out.txt; cat > $R/stdin; cat $R/out; cat $R/err >&2; exit $(cat $R/code);;
esac
exit 0
`, e.rec))
	os.Chmod(bin+"/podman", 0o755)
	old := box.Podman
	box.Podman = bin + "/podman"
	t.Cleanup(func() { box.Podman = old })
	return e
}

func b64(s string) string {
	const enc = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	var out []byte
	b := []byte(s)
	for i := 0; i < len(b); i += 3 {
		var v uint
		n := 0
		for j := 0; j < 3; j++ {
			v <<= 8
			if i+j < len(b) {
				v |= uint(b[i+j])
				n++
			}
		}
		for j := 0; j < n+1; j++ {
			out = append(out, enc[(v>>(18-6*uint(j)))&63])
		}
	}
	return string(out)
}

func (e *env) createArgs(t *testing.T) string {
	b, err := os.ReadFile(e.rec + "/create.args")
	if err != nil {
		t.Fatal("podman create was never called")
	}
	return string(b)
}

// standIn fails unless the box was given, as name, a stand-in login for the relay.
func (e *env) standIn(t *testing.T, name string) {
	t.Helper()
	if b, _ := os.ReadFile(e.rec + "/env"); !strings.Contains(string(b), "\n"+name+"=hexaship-relay-") {
		t.Errorf("the box has no stand-in login in %s", name)
	}
}

// noLogin fails when any login reached the box: its environment, its command line or a mounted login file.
func (e *env) noLogin(t *testing.T, want ...string) {
	t.Helper()
	b, err := os.ReadFile(e.rec + "/env")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range want {
		if !strings.Contains(string(b), w+"\n") {
			t.Errorf("the box environment lacks %q", w)
		}
	}
	all := string(b) + e.createArgs(t)
	for _, secret := range []string{"acc-1", "REFRESH-SECRET", "MCP-SECRET", "CODEX-REFRESH", e.codexToken, ".credentials.json", "auth.json"} {
		if strings.Contains(all, secret) {
			t.Errorf("the box was given %q", secret)
		}
	}
}

// A role's model goes to claude as asked, and the receipt gets the model that matches it, even when a chore model wrote more.
func TestClaudeRunsTheRoleModelAndNamesWhatItUsed(t *testing.T) {
	e := newEnv(t, `{"type":"result","is_error":false,"result":"ok","session_id":"sid-2","modelUsage":{"claude-haiku-5-5":{"outputTokens":900},"claude-opus-5-6":{"outputTokens":40}}}`, "", 0)
	res, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Model: "opus", Dir: e.dir, Prompt: "p", ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "claude-opus-5-6" {
		t.Errorf("model %q", res.Model)
	}
	if args := e.createArgs(t); !strings.Contains(args, "--model\nopus\n") {
		t.Errorf("create args lack the role's model:\n%s", args)
	}
}

func TestClaudeRunAndLogin(t *testing.T) {
	e := newEnv(t, `{"type":"result","is_error":false,"result":"{\"n\":3}","session_id":"sid-1","structured_output":{"n":3}}`, "", 0)
	res, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "hello there", ReadOnly: true,
		Schema: json.RawMessage(`{"type":"object"}`), Resume: "old-1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.JSON) != `{"n":3}` || res.SessionID != "sid-1" || res.Model != "claude-sonnet-5-5" { // the pinned default, named as it was asked for
		t.Errorf("bad result %+v", res)
	}
	args := e.createArgs(t)
	for _, want := range []string{"claude\n-p\n--output-format\njson\n--model\nclaude-sonnet-5-5\n", "--resume\nold-1", "--setting-sources", "--dangerously-skip-permissions",
		"destination=" + e.dir + ",readonly", "destination=/home/hexaship/.claude"} {
		if !strings.Contains(args, want) {
			t.Errorf("create args lack %q", want)
		}
	}
	if strings.Contains(args, "hello there") || strings.Contains(args, "acc-1") {
		t.Error("prompt or token on the podman command line")
	}
	if b, _ := os.ReadFile(e.rec + "/stdin"); !strings.HasPrefix(string(b), "hello there") {
		t.Errorf("stdin %q", b)
	}
	e.noLogin(t, "ANTHROPIC_BASE_URL=http://127.0.0.1:3128/anthropic")
	e.standIn(t, "CLAUDE_CODE_OAUTH_TOKEN")
	if env, _ := os.ReadFile(e.rec + "/env"); strings.Contains(string(env)+e.createArgs(t), testToken) {
		t.Error("the box was given the claude token")
	}
	// The person's own file is untouched.
	if b, _ := os.ReadFile(e.home + "/.claude/.credentials.json"); !strings.Contains(string(b), "REFRESH-SECRET") {
		t.Error("real login was changed")
	}
	// A builder gets a writable folder and the repo cache; planning does not.
	New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "p"})
	args = e.createArgs(t)
	if !strings.Contains(args, "--settings\n"+noAttribution+"\n") {
		t.Error("claude does not get the no-attribution settings")
	}
	if b, _ := os.ReadFile(e.rec + "/stdin"); !strings.Contains(string(b), "Co-Authored-By") {
		t.Errorf("builder prompt lacks the no-attribution note: %q", b)
	}
	if strings.Contains(args, "destination="+e.dir+",readonly") || !strings.Contains(args, "destination=/cache") || !strings.Contains(args, "--setting-sources\nuser\n") {
		t.Errorf("builder args wrong:\n%s", args)
	}
	// pnpm keeps its package cache under XDG_CACHE_HOME: left alone it fills the 512 MB home folder of the box (ENOSPC).
	if env, _ := os.ReadFile(e.rec + "/env"); !strings.Contains(string(env), "XDG_CACHE_HOME=/cache/xdg") || !strings.Contains(string(env), "XDG_DATA_HOME=/cache/xdg-data") ||
		!strings.Contains(string(env), "TURBO_ENV_MODE=loose") {
		t.Errorf("builder box does not keep XDG caches on the cache volume, or lets turbo drop them:\n%s", env)
	}
}

func TestBoxSizesAreSettings(t *testing.T) {
	e := newEnv(t, `{"type":"result","is_error":false,"result":"ok","session_id":"sid-1"}`, "", 0)
	write(t, e.hx+"/config.json", `{"box":{"cpus":8,"memory_mb":8192,"timeout_minutes":60}}`)
	p, err := newSpec(context.Background(), opts{tool: "claude", dir: e.dir, cmd: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.done()
	if p.spec.CPUs != 8 || p.spec.MemoryMB != 8192 || p.spec.Timeout != time.Hour {
		t.Fatalf("cpus %d, memory %d, timeout %s", p.spec.CPUs, p.spec.MemoryMB, p.spec.Timeout)
	}
}

// An agent's box is never of the kind that gets a repo's allowed hosts (package box gives them to NetPackages alone), and
// is told no repo.
func TestAnAgentsBoxAsksForNoAllowedHost(t *testing.T) {
	e := newEnv(t, "", "", 0)
	for _, readOnly := range []bool{false, true} {
		p, err := newSpec(context.Background(), opts{tool: "claude", dir: e.dir, cmd: []string{"true"}, readOnly: readOnly})
		if err != nil {
			t.Fatal(err)
		}
		if p.spec.Net != box.NetAgent || p.spec.Repo != "" {
			t.Errorf("read only %v: net %d, repo %q", readOnly, p.spec.Net, p.spec.Repo)
		}
		if err := p.done(); err != nil {
			t.Fatal(err)
		}
	}
}

// A run whose box ran out of time says so, whatever the tool had printed by then.
func TestARunOutOfTime(t *testing.T) {
	e := newEnv(t, "", "", 0)
	write(t, e.hx+"/config.json", `{"box":{"timeout_minutes":1}}`)
	b, err := os.ReadFile(box.Podman)
	if err != nil {
		t.Fatal(err)
	}
	write(t, box.Podman, strings.Replace(string(b), "start) ", "start) echo half; exec sleep 20; ", 1))
	old := minute
	minute = 300 * time.Millisecond
	t.Cleanup(func() { minute = old })
	_, err = New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "p"})
	var late *core.TimeoutError
	if !errors.As(err, &late) || late.After != minute {
		t.Fatalf("got %v", err)
	}
}

// Startup of another job must not take the folder of a run that is still going, however long it has been at it.
func TestStartupKeepsTheRunOfALiveProcess(t *testing.T) {
	e := newEnv(t, "", "", 0)
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	p, err := newSpec(context.Background(), opts{tool: "claude", dir: e.dir, cmd: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.done()
	live, err := filepath.Glob(filepath.Join(e.hx, "agent", "run-*"))
	if err != nil || len(live) != 1 {
		t.Fatalf("%v %v", live, err)
	}
	left := []string{
		filepath.Join(e.hx, "agent", fmt.Sprintf("run-%d-aaaa", gone.Process.Pid)),
		filepath.Join(e.hx, "agent", fmt.Sprintf("run-%d.1-aaaa", os.Getpid())), // this pid, another start time
		filepath.Join(e.hx, "agent", "run-0123456789ab"),                        // as an older version named them
	}
	for _, d := range left {
		write(t, d+"/claude/x", "x")
	}
	old := time.Now().Add(-6 * time.Hour)
	for _, d := range append(left, live[0]) {
		if err := os.Chtimes(d, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := Startup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(live[0]); err != nil {
		t.Errorf("the folder of a live run was removed: %v", err)
	}
	for _, d := range left {
		if _, err := os.Stat(d); err == nil {
			t.Errorf("a leftover stayed: %s", d)
		}
	}
}

func TestClaudeErrors(t *testing.T) {
	cases := []struct {
		out, err string
		want     error
	}{
		{`{"is_error":true,"result":"Not logged in · Please run /login"}`, "", core.ErrNotSignedIn},
		{`{"is_error":true,"result":"You have hit your limit · resets 5pm"}`, "", core.ErrLimit},
		{"", "Claude AI usage limit reached", core.ErrLimit},
		{"", "Invalid API key", core.ErrNotSignedIn},
	}
	for i, c := range cases {
		e := newEnv(t, c.out, c.err, 1)
		_, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "p"})
		if !errors.Is(err, c.want) {
			t.Errorf("case %d: got %v, want %v", i, err, c.want)
		}
	}
	e := newEnv(t, "", "boom", 3)
	if _, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "p"}); err == nil || errors.Is(err, core.ErrLimit) {
		t.Errorf("plain failure: %v", err)
	}
}

func TestCodexRunAndErrors(t *testing.T) {
	e := newEnv(t, `{"type":"thread.started","thread_id":"t-9"}
{"type":"item.completed","item":{"type":"agent_message","text":"{\"n\":4}"}}`, "", 0)
	res, err := New().Run(context.Background(), core.AgentRequest{Tool: "codex", Dir: e.dir, Prompt: "hi codex", Resume: "t-1", Schema: json.RawMessage(`{"type":"object"}`)})
	if err != nil || strings.TrimSpace(string(res.JSON)) != `{"n":4}` || res.SessionID != "t-9" {
		t.Fatalf("%+v %v", res, err)
	}
	args := e.createArgs(t)
	for _, want := range []string{"codex\nexec\nresume\nt-1\n--disable\napps\n--disable\nplugins\n--disable\nremote_plugin\n-c\nweb_search=\"disabled\"\n--json", "--dangerously-bypass-approvals-and-sandbox", "--output-schema\n/hx-out/schema.json", "destination=/home/hexaship/.codex"} {
		if !strings.Contains(args, want) {
			t.Errorf("create args lack %q:\n%s", want, args)
		}
	}
	if !strings.Contains(args, `base_url="http://127.0.0.1:3128/codex"`) {
		t.Errorf("codex is not pointed at the relay:\n%s", args)
	}
	e.noLogin(t)
	e.standIn(t, "HEXASHIP_RELAY_KEY")
	for i, c := range []struct {
		out  string
		want error
	}{
		{`{"type":"error","message":"You have reached your usage limit"}`, core.ErrLimit},
		{`{"type":"error","message":"401 Unauthorized: please sign in"}`, core.ErrNotSignedIn},
	} {
		e := newEnv(t, c.out, "", 1)
		if _, err := New().Run(context.Background(), core.AgentRequest{Tool: "codex", Dir: e.dir, Prompt: "x"}); !errors.Is(err, c.want) {
			t.Errorf("case %d: %v", i, err)
		}
	}
}

// claude runs on the token the person made for it. Their own login file is never opened: here nobody may read it.
func TestClaudeUsesOnlyTheTokenMadeForIt(t *testing.T) {
	e := newEnv(t, `{"is_error":false,"result":"ok"}`, "", 0)
	os.Chmod(e.home+"/.claude/.credentials.json", 0)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api-HOSTKEY")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "HOSTAUTH")
	if _, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(e.rec + "/env")
	for _, bad := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "HOSTKEY", "HOSTAUTH"} {
		if strings.Contains(string(b)+e.createArgs(t), bad) {
			t.Errorf("the box was given %s", bad)
		}
	}
}

// A token that is missing, too open or not a setup token stops the run before any box, in words that never show the file.
func TestAnUnusableTokenStopsTheRun(t *testing.T) {
	for name, spoil := range map[string]func(p string){
		"missing": func(p string) { os.Remove(p) },
		"open":    func(p string) { os.Chmod(p, 0o640) },
		"link":    func(p string) { os.Rename(p, p+".x"); os.Symlink(p+".x", p) },
		"api key": func(p string) { os.WriteFile(p, []byte("sk-ant-api03-SECRETVALUE"), 0o600) },
		"two":     func(p string) { os.WriteFile(p, []byte(testToken+"\nSECRETVALUE\n"), 0o600) },
	} {
		e := newEnv(t, `{"is_error":false,"result":"ok"}`, "", 0)
		spoil(e.hx + "/claude.token")
		_, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "p"})
		if !errors.Is(err, core.ErrNotSignedIn) || strings.Contains(err.Error(), "SECRETVALUE") || strings.Contains(err.Error(), "PLACEHOLDER") {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(e.rec + "/create.args"); err == nil {
			t.Errorf("%s: a box was made", name)
		}
	}
}

// Whatever the tool prints, the token does not come back out in a result or an error.
func TestTheTokenIsCutFromWhatTheBoxSays(t *testing.T) {
	e := newEnv(t, `{"is_error":false,"result":"the token is `+testToken+`","session_id":"s"}`, "", 0)
	res, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "p"})
	if err != nil || res.Text != "the token is [removed]" {
		t.Errorf("%q %v", res.Text, err)
	}
	for _, c := range [][2]string{{`{"is_error":true,"result":"bad ` + testToken + `"}`, ""}, {"", "boom " + testToken}} {
		e := newEnv(t, c[0], c[1], 1)
		_, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: e.dir, Prompt: "p"})
		if err == nil || strings.Contains(err.Error(), "PLACEHOLDER") {
			t.Errorf("%v", err)
		}
	}
}

func TestSaveClaudeToken(t *testing.T) {
	hx := filepath.Join(t.TempDir(), "home")
	t.Setenv("HEXASHIP_HOME", hx)
	if err := SaveClaudeToken(strings.NewReader("  " + testToken + "\n\n")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(ClaudeTokenPath())
	if got, rerr := ClaudeToken(); err != nil || rerr != nil || got != testToken || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v %q", err, rerr, got)
	}
	for _, bad := range []string{"", "sk-ant-api03-SECRETVALUE", "export CLAUDE_CODE_OAUTH_TOKEN=" + testToken} {
		if err := SaveClaudeToken(strings.NewReader(bad)); err == nil || strings.Contains(err.Error(), "SECRETVALUE") || strings.Contains(err.Error(), "PLACEHOLDER") {
			t.Errorf("saved or showed %q: %v", bad, err)
		}
	}
	if got, _ := ClaudeToken(); got != testToken {
		t.Error("a refused token replaced the saved one")
	}
}

// No code of ours names claude's login file or reads anything out of one.
func TestNoCodeReadsTheClaudeLogin(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, bad := range []string{"claudeAiOauth", "accessToken", "refreshToken", `Join(dir, ".credentials.json")`, `".claude"), ".credentials.json"`} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s names %s", p, bad)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func coreReq(tool, dir string) core.AgentRequest {
	return core.AgentRequest{Tool: tool, Dir: dir, Prompt: "p"}
}

// A planner works in a plain export: no .git at all. A read-only run must start, mount no git folder, and leave nothing behind.
func TestReadOnlyRunInAFolderWithoutGit(t *testing.T) {
	e := newEnv(t, `{"type":"result","is_error":false,"result":"{}","session_id":"s","structured_output":{}}`, "", 0)
	dir := filepath.Join(e.hx, "work", "plan-1", "files")
	write(t, dir+"/a.txt", "x\n")
	if _, err := New().Run(context.Background(), core.AgentRequest{Tool: "claude", Dir: dir, Prompt: "p", ReadOnly: true, Schema: json.RawMessage(`{"type":"object"}`)}); err != nil {
		t.Fatal(err)
	}
	if args := e.createArgs(t); strings.Contains(args, "/.git") || strings.Contains(args, "hx-git") || strings.Contains(args, "hx-objects") {
		t.Errorf("a git folder was mounted:\n%s", args)
	}
	if _, err := os.Lstat(dir + "/.git"); err == nil {
		t.Error("a .git was left in the folder")
	}
}

func TestCodexAPIKeyLoginIsRefused(t *testing.T) {
	e := newEnv(t, "x", "", 0)
	write(t, e.home+"/.codex/auth.json", `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-never-expires"}`)
	_, err := New().Run(t.Context(), coreReq("codex", e.dir))
	if err == nil || !strings.Contains(err.Error(), "API key") {
		t.Errorf("%v", err)
	}
	if b, _ := os.ReadFile(e.rec + "/create.args"); strings.Contains(string(b), "sk-never") {
		t.Error("key lent to the box")
	}
}

func TestReviewersLoadNothingFromTheChange(t *testing.T) {
	claude := strings.Join(claudeArgs(core.AgentRequest{ReadOnly: true}, ""), "|")
	if !strings.Contains(claude, "--setting-sources||--strict-mcp-config") {
		t.Errorf("claude: %q", claude)
	}
	codex, err := codexArgs(core.AgentRequest{ReadOnly: true}, "", "/o")
	if j := strings.Join(codex, " "); err != nil || !strings.Contains(j, "exec --ignore-rules --ignore-user-config -c project_doc_max_bytes=0 "+strings.Join(codexNoReach, " ")+" --json") {
		t.Errorf("codex: %q %v", j, err)
	}
}

// The builder's box has the Node the job's repository asks for, found before the box's own.
func TestTheBuildersBoxGetsTheRepositorysNode(t *testing.T) {
	e := newEnv(t, "", "", 0)
	want := core.NodeWant{Version: "24", From: ".nvmrc"}
	rel, _, err := runtimes.Choose(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rel.Dir(), 0o700); err != nil { // as if it were downloaded
		t.Fatal(err)
	}
	if err := runtimes.Note(e.dir, want); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtimes.Note(e.dir, core.NodeWant{}) })
	for _, readOnly := range []bool{false, true} {
		p, err := newSpec(context.Background(), opts{tool: "claude", dir: e.dir, readOnly: readOnly, cmd: []string{"claude", "-p"}})
		if err != nil {
			t.Fatal(err)
		}
		mounted := slices.Contains(p.spec.Mounts, box.Mount{Host: rel.Dir(), Path: runtimes.Path})
		wrapped := p.spec.Cmd[0] == "sh" && slices.Equal(p.spec.Cmd[len(p.spec.Cmd)-2:], []string{"claude", "-p"})
		if mounted == readOnly || wrapped == readOnly {
			t.Errorf("read only %v: mounts %+v, command %q", readOnly, p.spec.Mounts, p.spec.Cmd)
		}
		p.done()
	}
}
