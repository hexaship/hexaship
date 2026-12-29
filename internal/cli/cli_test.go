package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/store"
)

var update = flag.Bool("update", false, "rewrite golden files")

var ctx = context.Background()

type rig struct {
	t      *testing.T
	h      *enginetest.H
	app    *cli.App
	out    *bytes.Buffer
	errb   *bytes.Buffer
	spawn  []string
	tty    bool
	envVar []string
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, h: enginetest.New(t), out: &bytes.Buffer{}, errb: &bytes.Buffer{}}
	r.app = &cli.App{Eng: r.h.Eng, Out: r.out, Err: r.errb, In: strings.NewReader("yes\n"), Cwd: "/repo", Version: "1.2.3",
		Spawn: func(id string) error { r.spawn = append(r.spawn, id); return nil },
		Doctor: func() []cli.Tool {
			return []cli.Tool{{Name: "git", OK: true, Detail: "2.50"}, {Name: "gh", Fix: "Install it from https://cli.github.com"}}
		},
		GitHubStatus: func(context.Context) cli.RepoState {
			return cli.RepoState{Message: "Hexaship App found, not yet installed on this repo."}
		}}
	return r
}

// run runs a command and returns its exit code; output is in r.out and r.errb.
func (r *rig) run(args ...string) int {
	r.out.Reset()
	r.errb.Reset()
	r.app.TTY = r.tty
	r.app.Env = r.envVar
	return r.app.Run(ctx, args)
}

func (r *rig) golden(name string) {
	r.t.Helper()
	got := r.out.String() + "--- stderr ---\n" + r.errb.String()
	got = strings.ReplaceAll(got, core.Home(), "$HOME")
	path := filepath.Join("testdata", name+".golden")
	if *update {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			r.t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	if string(want) != got {
		r.t.Fatalf("%s differs.\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

func (r *rig) code(want int, args ...string) {
	r.t.Helper()
	if got := r.run(args...); got != want {
		r.t.Fatalf("%v: exit %d, want %d\nout: %s\nerr: %s", args, got, want, r.out, r.errb)
	}
}

func (r *rig) ready() string {
	r.t.Helper()
	r.code(0, "build", "add the thing")
	id := r.spawn[len(r.spawn)-1]
	if _, err := r.h.Eng.Advance(ctx, id); err != nil {
		r.t.Fatal(err)
	}
	r.h.GH.Store, r.h.GH.JobID = r.h.Store, id
	return id
}

func TestBuildDetached(t *testing.T) {
	r := newRig(t)
	r.code(0, "build", "add the thing")
	if len(r.spawn) != 1 || r.spawn[0] != "j1" {
		t.Fatalf("spawn %v", r.spawn)
	}
	r.golden("build_text")
	rt := newRig(t)
	rt.app.OutTTY = true // a terminal gets the next steps set apart by a blank line, indented alike
	rt.code(0, "build", "add the thing")
	if got := rt.out.String(); !strings.Contains(got, "needs you.\n\nNext:\n  hexaship inbox    to see") || !strings.Contains(got, "\n  hexaship status   to follow it\n") {
		t.Fatalf("%q", got)
	}
	r2 := newRig(t)
	r2.code(0, "build", "add the thing", "--json", "--with", "codex")
	r2.golden("build_json")
	j, _ := r2.h.Store.Job(ctx, "j1")
	if j.Builder != "codex" {
		t.Fatalf("builder %s", j.Builder)
	}
}

func TestBuildTicket(t *testing.T) {
	for _, args := range [][]string{{"build", "#12"}, {"build", "--ticket", "12"}} {
		r := newRig(t)
		r.h.GH.IssueTitle = "Fix login"
		r.code(0, args...)
		j, _ := r.h.Store.Job(ctx, "j1")
		if j.Ticket != 12 || !strings.HasPrefix(j.Request, "Fix login") {
			t.Fatalf("%v: %+v", args, j)
		}
	}
}

func TestBuildWait(t *testing.T) {
	r := newRig(t)
	r.code(3, "build", "add the thing", "--wait")
	if len(r.spawn) != 0 {
		t.Fatal("spawned in wait mode")
	}
	r.golden("build_wait_text")
	r = newRig(t)
	r.code(3, "build", "add the thing", "--wait", "--json")
	r.golden("build_wait_json")
	r = newRig(t)
	r.h.Agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) {
		return core.AgentResult{}, os.ErrInvalid
	}
	r.code(1, "build", "add the thing", "--wait")
}

func TestStatusInboxShow(t *testing.T) {
	r := newRig(t)
	r.code(0, "status")
	r.golden("status_empty")
	r.code(0, "inbox")
	r.golden("inbox_empty")
	id := r.ready()
	r.code(0, "build", "second thing")
	r.code(0, "status")
	r.golden("status_text")
	r.code(0, "status", "--json")
	r.golden("status_json")
	r.code(0, "inbox")
	r.golden("inbox_text")
	r.code(0, "inbox", "--json")
	r.golden("inbox_json")
	r.code(0, "show", id)
	r.golden("show_text")
	r.code(0, "show", id, "--json")
	r.golden("show_json")
	r.code(1, "show", "nope")
	r.golden("show_missing")
	r.code(1, "show", "nope", "--json")
	r.golden("show_missing_json")
}

func TestInterrupted(t *testing.T) {
	r := newRig(t)
	r.code(0, "build", "x")
	r.code(0, "status")
	if !strings.Contains(r.out.String(), "interrupted, run hexaship resume j1") {
		t.Fatal(r.out.String())
	}
	hold := r.h.Store.Hold("j1")
	r.code(0, "status")
	if strings.Contains(r.out.String(), "interrupted") {
		t.Fatal("running job shown as interrupted")
	}
	hold()
}

func TestApprove(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.code(2, "approve")
	r.golden("approve_no_id")
	r.envVar = []string{"PATH=/bin", "HEXASHIP_AGENT=1"}
	r.code(1, "approve", id, "head1ab", "--said", "yes merge it")
	r.golden("approve_in_agent")
	if len(r.h.GH.Merged) != 0 {
		t.Fatal("agent merged")
	}
	r.envVar = []string{"HEXASHIP_AGENT=0"}
	// no version: say which one and print the exact command
	r.code(1, "approve", id)
	r.golden("approve_needs_version")
	// wrong or too short a version
	r.code(1, "approve", id, "abcdef0", "--said", "yes")
	if !strings.Contains(r.errb.String(), "not the version that was checked") {
		t.Fatal(r.errb.String())
	}
	r.code(1, "approve", id, "head1a", "--said", "yes")
	// no terminal and no words of the person: refused, and the message says what to do
	r.code(1, "approve", id, "head1ab", "--why", "good", "--yes")
	r.golden("approve_needs_said")
	if len(r.h.GH.Merged) != 0 {
		t.Fatal("merged without the person's words")
	}
	r.code(0, "approve", id, "HEAD1AB", "--said", "  Yes, ship it, I read the PR ")
	r.golden("approve_text")
	j, _ := r.h.Store.Job(ctx, id)
	if j.State != core.Merged {
		t.Fatal(j.State)
	}
	ds, _ := r.h.Store.Decisions(ctx, id)
	if len(ds) != 1 || ds[0].By != "person" || ds[0].Why != "Yes, ship it, I read the PR" {
		t.Fatalf("decisions %+v", ds)
	}
}

func TestApproveTerminalAsks(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.tty = true
	r.code(1, "approve", id)
	r.golden("approve_needs_version_tty")
	r.app.In = strings.NewReader("no\n")
	r.code(1, "approve", id, "head1ab")
	r.golden("approve_declined")
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "approve", id, "head1ab")
}

func TestNextNeverHandsOverAMergeCommand(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	for _, args := range [][]string{{"inbox", "--json"}, {"inbox"}, {"show", id, "--json"}, {"show", id}, {"status", "--json"}} {
		r.code(0, args...)
		out := r.out.String()
		if strings.Contains(out, "hexaship approve "+id+"\n") || strings.Contains(out, "hexaship approve "+id+"\"") || strings.Contains(out, "Run: hexaship approve") {
			t.Fatalf("%v hands out a ready command:\n%s", args, out)
		}
		if args[0] != "status" && (!strings.Contains(out, "Show the person https://github.com/acme/app/pull/7 and ask") || !strings.Contains(out, "--said")) {
			t.Fatalf("%v:\n%s", args, out)
		}
	}
}

func TestApproveWhenMainMoved(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.h.GH.SetBehind(2)
	r.spawn = nil
	r.code(1, "approve", id, "head1ab", "--said", "yes")
	if !strings.Contains(r.errb.String(), "The main branch moved since this was checked. Checking again; you will be asked once more.") {
		t.Fatal(r.errb.String())
	}
	if len(r.spawn) != 1 || r.spawn[0] != id || len(r.h.GH.Merged) != 0 {
		t.Fatalf("worker %v merged %v", r.spawn, r.h.GH.Merged)
	}
	j, _ := r.h.Store.Job(ctx, id)
	if j.State != core.Checking || j.Passed != "" {
		t.Fatalf("%s %q", j.State, j.Passed)
	}
}

func TestRejectSaysWhatHappened(t *testing.T) {
	r := newRig(t)
	r.code(0, "build", "x")
	r.code(0, "reject", "j1", "--why", "no")
	if strings.Contains(r.out.String(), "is closed") || !strings.Contains(r.out.String(), "No pull request had been opened") {
		t.Fatal(r.out.String())
	}
	r2 := newRig(t)
	id := r2.ready()
	r2.code(0, "reject", id, "--why", "no")
	if !strings.Contains(r2.out.String(), "The pull request is closed") || len(r2.h.GH.Closed) != 1 {
		t.Fatal(r2.out.String())
	}
}

func TestRejectSaysWhatHappenedToTheBranch(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	j, _ := r.h.Store.Job(ctx, id)
	r.h.GH.HeadRef, r.h.GH.HeadRepo, r.h.GH.Tips = j.Branch, "acme/app", map[string]string{j.Branch: j.Head}
	r.code(0, "reject", id, "--why", "no")
	if want := "The pull request is closed and the job is stopped. Deleted the branch " + j.Branch + " on GitHub."; !strings.Contains(r.out.String(), want) {
		t.Fatal(r.out.String())
	}
	r2 := newRig(t)
	id = r2.ready()
	j, _ = r2.h.Store.Job(ctx, id)
	r2.h.GH.HeadRef, r2.h.GH.HeadRepo, r2.h.GH.Tips = j.Branch, "acme/app", map[string]string{j.Branch: "pushed-by-the-person"}
	r2.code(0, "reject", id, "--why", "no")
	if want := "The branch " + j.Branch + " was kept on GitHub: it holds commits that Hexaship did not make."; !strings.Contains(r2.out.String(), want) {
		t.Fatal(r2.out.String())
	}
}

func TestShowListsDroppedChecks(t *testing.T) {
	r := newRig(t)
	r.h.Plan.Notes = []string{"No check for the email, the app cannot send mail in a test."}
	id := r.ready()
	r.code(0, "show", id)
	if !strings.Contains(r.out.String(), "Not checked:\n  - No check for the email") {
		t.Fatal(r.out.String())
	}
	r.code(0, "show", id, "--json")
	if !strings.Contains(r.out.String(), `"not_checked"`) || !strings.Contains(r.out.String(), "No check for the email") {
		t.Fatal(r.out.String())
	}
}

func TestControls(t *testing.T) {
	r := newRig(t)
	r.h.Plan.PlanFn = func(_ context.Context, j *core.Job) (core.Plan, error) {
		p := core.Plan{Title: "T", Slug: "t"}
		if len(j.Answers) == 0 {
			p.Questions = []string{"Which colour?"}
		}
		return p, nil
	}
	r.code(0, "build", "x")
	_, _ = r.h.Eng.Advance(ctx, "j1")
	r.code(0, "inbox")
	r.golden("inbox_question")
	r.spawn = nil
	r.code(0, "answer", "j1", "blue", "please")
	r.golden("answer_text")
	if len(r.spawn) != 1 {
		t.Fatal("not restarted")
	}
	j, _ := r.h.Store.Job(ctx, "j1")
	if j.Answers[0] != "blue please" {
		t.Fatalf("answers %v", j.Answers)
	}
	r.code(0, "stop", "j1")
	r.golden("stop_text")
	r.code(0, "stop", "--all")
	r.golden("stop_all_json_off")
	r.code(1, "resume") // lifting the stop is the person's
	r.code(0, "resume", "--said", "go on")
	r.code(0, "resume", "j1", "--json")
	r.golden("resume_json")
	r.code(1, "retry", "j1")
	r.code(2, "retry")
	r.code(2, "nothing")
	r.code(2)
	r.code(2, "status", "--bogus")
	r.golden("bad_flag")
	r.code(2, "build")
	r.code(2, "build", "#x")
	r.code(2, "build", "x", "--with", "gemini")
}

func TestInitDoctorVersion(t *testing.T) {
	r := newRig(t)
	r.app.Cwd = t.TempDir()
	r.code(0, "version")
	r.golden("version")
	r.app.ClaudeToken = func() (string, error) { return "/h/claude.token", nil }
	r.code(1, "doctor", "--verbose")
	if !strings.Contains(r.out.String(), "Saved in /h/claude.token") || !strings.Contains(r.out.String(), "To revoke it") {
		t.Fatal(r.out.String())
	}
	r.app.ClaudeToken = func() (string, error) {
		return "/h/claude.token", fmt.Errorf("%w: there is no claude token; run `claude setup-token`, then `hexaship init --claude-token-file -` and paste it", core.ErrNotSignedIn)
	}
	r.code(1, "doctor")
	r.golden("doctor_text")
	r.code(1, "doctor", "--json")
	r.golden("doctor_json")
	r.code(0, "init")
	got := r.out.String()
	if !strings.Contains(got, "Commit .hexaship.json") {
		t.Fatal(got)
	}
	b, err := os.ReadFile(filepath.Join(r.app.Cwd, ".hexaship.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p core.Profile
	if json.Unmarshal(b, &p) != nil || p.Build != "make" {
		t.Fatalf("profile %s", b)
	}
	r.code(0, "init", "--json")
	var m map[string]any
	if err := json.Unmarshal(r.out.Bytes(), &m); err != nil || m["profile_written"] != false {
		t.Fatalf("%v %s", err, r.out)
	}
	saved := ""
	r.app.SaveToken = func(in io.Reader) (string, error) {
		b, err := io.ReadAll(in)
		saved = string(b)
		return "/h/claude.token", err
	}
	r.app.In = strings.NewReader("tok-from-stdin")
	r.code(0, "init", "--claude-token-file", "-")
	if saved != "tok-from-stdin" || strings.Contains(r.out.String(), saved) {
		t.Fatalf("%q %s", saved, r.out)
	}
	file := filepath.Join(t.TempDir(), "t")
	if err := os.WriteFile(file, []byte("tok-from-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.code(0, "init", "--claude-token-file", file, "--json")
	if saved != "tok-from-file" || strings.Contains(r.out.String(), saved) {
		t.Fatalf("%q %s", saved, r.out)
	}
	r.app.ImportApp = func(context.Context, string) error { return nil }
	r.code(0, "init", "--app-env", "app.env", "--said", "use the app")
	if !strings.Contains(r.out.String(), "✓ GitHub App      imported") {
		t.Fatal(r.out.String())
	}
}

func TestInitGitHubChoice(t *testing.T) {
	r := newRig(t)
	r.app.Cwd = t.TempDir()
	var calls []string
	r.app.UseGitHub = func(_ context.Context, login string) (string, error) {
		calls = append(calls, "use "+login)
		if login == "app" {
			return "https://github.test/apps/h/installations/new", nil
		}
		return "", nil
	}
	r.app.SetupApp = func(_ context.Context, open func(string)) error {
		calls = append(calls, "setup")
		open("http://127.0.0.1:1/start")
		return nil
	}
	r.app.ImportApp = func(context.Context, string) error { calls = append(calls, "import"); return nil }
	did := func(want string) {
		t.Helper()
		if got := strings.Join(calls, ", "); got != want {
			t.Fatalf("did %q, want %q", got, want)
		}
		calls = nil
	}

	// No terminal and no words from the person: nothing is imported, created or saved.
	for _, args := range [][]string{{"--github", "own"}, {"--github", "app"}, {"--app-env", "app.env"}} {
		r.code(1, append([]string{"init"}, args...)...)
		if !strings.Contains(r.errb.String(), "--said \"their words\"") {
			t.Fatal(r.errb.String())
		}
	}
	// Inside one of Hexaship's agents no words and no terminal help.
	r.envVar, r.tty = []string{"HEXASHIP_AGENT=1"}, true
	for _, args := range [][]string{{"--github", "own"}, {"--github", "app", "--said", "yes"}, {"--app-env", "app.env", "--said", "yes"}} {
		r.code(1, append([]string{"init"}, args...)...)
		if !strings.Contains(r.errb.String(), "refused") {
			t.Fatal(r.errb.String())
		}
	}
	did("")
	r.envVar, r.tty = nil, false
	r.code(0, "init", "--github", "own", "--said", "use my login")
	did("use own")
	r.tty = true
	r.code(0, "init", "--github", "own")
	did("use own")
	if strings.Contains(r.out.String(), "Install the App") {
		t.Fatal(r.out.String())
	}
	r.code(0, "init", "--github", "app") // no opener: the person is told to open the link
	did("setup, use app")
	if !strings.Contains(r.errb.String(), "Open this link in a browser") || !strings.Contains(r.errb.String(), "http://127.0.0.1:1/start") ||
		!strings.Contains(r.out.String(), "Install the App on this repo: https://github.test/apps/h/installations/new") {
		t.Fatalf("out: %s\nerr: %s", r.out, r.errb)
	}
	var opened string
	r.app.OpenBrowser = func(url string) error { opened = url; return nil }
	r.code(0, "init", "--github", "app", "--json")
	did("setup, use app")
	var m map[string]any
	if err := json.Unmarshal(r.out.Bytes(), &m); err != nil || m["github_login"] != "app" || m["install_url"] == "" || opened != "http://127.0.0.1:1/start" {
		t.Fatalf("%v %q %s", err, opened, r.out)
	}
	r.code(0, "init", "--app-env", "app.env") // implies app, and creates nothing
	did("import, use app")
	r.code(2, "init", "--app-env", "app.env", "--github", "own")
	r.code(2, "init", "--github", "mine")
	r.code(2, "init", "--login-only")
	did("")
	// --login-only saves the choice and does nothing else: no machine checks, no profile.
	r.code(0, "init", "--github", "own", "--login-only")
	did("use own")
	if got := r.out.String(); got != "✓ GitHub login    saved\n" {
		t.Fatalf("login only: %q", got)
	}

	r.app.UseGitHub = func(context.Context, string) (string, error) {
		return "", &core.GitHubAccessError{Why: "you are not signed in; run `gh auth login`"}
	}
	r.code(1, "init", "--github", "own")
	if !strings.Contains(r.errb.String(), "not saved") || !strings.Contains(r.errb.String(), "gh auth login") {
		t.Fatal(r.errb.String())
	}
}

func TestDoctorSaysTheGitHubLogin(t *testing.T) {
	r := newRig(t)
	r.app.GitHubStatus = func(context.Context) cli.RepoState {
		return cli.RepoState{Message: "Your own login sam is in use: it can push to acme/app.", Ready: true}
	}
	r.code(1, "doctor")
	if !strings.Contains(r.out.String(), "✓ Repository      Your own login sam is in use: it can push to acme/app.\n") {
		t.Fatal(r.out.String())
	}
	r.code(1, "doctor", "--json")
	var m map[string]any
	if err := json.Unmarshal(r.out.Bytes(), &m); err != nil || m["github"] != "Your own login sam is in use: it can push to acme/app." {
		t.Fatalf("%v %s", err, r.out)
	}
}

func TestHiddenCommands(t *testing.T) {
	r := newRig(t)
	r.app.RunCheck = func(_ context.Context, dir string, out io.Writer) int { return 4 }
	r.code(4, "run-check", "/x")
}

func TestStatusWatchedApprovals(t *testing.T) {
	r := newRig(t)
	s, err := store.Open(filepath.Join(t.TempDir(), "status.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r.app.Eng.Store = s
	record := func(remote string, pr int, action string) {
		t.Helper()
		if err := s.AddRecord(ctx, core.Record{Remote: remote, PR: pr, Action: action}); err != nil {
			t.Fatal(err)
		}
	}
	record("acme/app", 7, "approve")
	record("acme/app", 8, "approved")
	record("acme/lib", 7, "approved")
	check := func(state string) {
		t.Helper()
		r.code(0, "status")
		want := "acme/app#7  approval: " + state + "\nacme/app#8  approval: approved\nacme/lib#7  approval: approved\n"
		if got := r.out.String(); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		r.code(0, "status", "--json")
		type approval struct {
			Remote string
			PR     int
			Status string
		}
		var result struct {
			Approvals []approval
		}
		if err := json.Unmarshal(r.out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		expected := []approval{{"acme/app", 7, state}, {"acme/app", 8, "approved"}, {"acme/lib", 7, "approved"}}
		if !slices.Equal(result.Approvals, expected) {
			t.Fatalf("unexpected approvals: %+v", result.Approvals)
		}
	}
	check("not confirmed")
	record("acme/app", 7, "approve-failed")
	check("not confirmed")
	record("acme/app", 7, "approve")
	record("acme/app", 7, "approve-stopped")
	check("not approved")
	record("acme/app", 7, "approve")
	check("not confirmed")
	record("acme/app", 7, "approved")
	check("approved")
	record("acme/app", 7, "approval-cancelled")
	check("cancelled")
	record("acme/app", 7, "approved")
	check("approved")
}

func TestStatusQueued(t *testing.T) {
	r := newRig(t)
	r.code(0, "build", "add the thing")
	release, err := r.h.Store.Claim(ctx, "j1") // the worker holds the job while it waits
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	unqueue, err := r.h.Store.Queue("j1")
	if err != nil {
		t.Fatal(err)
	}
	why := "Waiting for a free slot: at most 2 jobs run at once on this computer (jobs.max_running"
	for _, args := range [][]string{{"status"}, {"status", "--json"}, {"show", "j1"}, {"show", "j1", "--json"}} {
		r.code(0, args...)
		if !strings.Contains(r.out.String(), why) {
			t.Fatalf("%v: %s", args, r.out)
		}
		if slices.Contains(args, "--json") && !strings.Contains(r.out.String(), `"queued": true`) && !strings.Contains(r.out.String(), `"queued":true`) {
			t.Fatalf("%v: %s", args, r.out)
		}
	}
	unqueue()
	r.code(0, "status", "--json")
	if strings.Contains(r.out.String(), why) || strings.Contains(r.out.String(), `true`) {
		t.Fatalf("still queued: %s", r.out)
	}
}

func TestBuildNeedsALogin(t *testing.T) {
	r := newRig(t)
	login := ""
	r.app.GitHubLogin = func() (string, error) { return login, nil }
	for _, args := range [][]string{{"build", "add the thing"}, {"build", "--ticket=3"}, {"build", "add the thing", "--wait"}} {
		r.code(1, args...)
		if got := r.errb.String(); !strings.Contains(got, cli.NoLoginChosen) || !strings.Contains(got, "hexaship init --github own") {
			t.Fatalf("%v: %q", args, got)
		}
	}
	if jobs, _ := r.h.Store.Jobs(ctx); len(jobs) != 0 || len(r.spawn) != 0 || r.h.Plan.PlanCalls != 0 {
		t.Fatalf("a job was started: %d jobs, spawned %v, planned %d", len(jobs), r.spawn, r.h.Plan.PlanCalls)
	}
	login = "own"
	r.code(0, "build", "add the thing")
	if jobs, _ := r.h.Store.Jobs(ctx); len(jobs) != 1 {
		t.Fatalf("%d jobs", len(jobs))
	}
	r.app.GitHubLogin = func() (string, error) { return "", errors.New("settings.json is not valid") }
	r.code(1, "build", "add another")
	if !strings.Contains(r.errb.String(), "settings.json is not valid") {
		t.Fatal(r.errb.String())
	}
}

func TestResumeQueued(t *testing.T) {
	r := newRig(t)
	r.code(0, "build", "add the thing")
	release, err := r.h.Store.Claim(ctx, "j1") // the worker holds the job while it waits
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	r.code(0, "resume", "j1")
	if !strings.Contains(r.out.String(), "goes on in the background") {
		t.Fatalf("running: %s", r.out)
	}
	unqueue, err := r.h.Store.Queue("j1")
	if err != nil {
		t.Fatal(err)
	}
	defer unqueue()
	r.code(0, "resume", "j1")
	if want := "Job j1 waits for a free slot and starts when one is free."; !strings.Contains(r.out.String(), want) || strings.Contains(r.out.String(), "goes on") {
		t.Fatalf("queued: %s", r.out)
	}
	r.code(0, "resume", "j1", "--json")
	if !strings.Contains(r.out.String(), "waits for a free slot") {
		t.Fatalf("json: %s", r.out)
	}
}

// `init --login-only` is what the dashboard runs, so it must never start creating the App.
func TestInitLoginOnlyNeverCreatesTheApp(t *testing.T) {
	r := newRig(t)
	saved := false
	var used []string
	r.app.GitHubApp = func() (string, bool) { return "my-app", saved }
	r.app.SetupApp = func(context.Context, func(string)) error { t.Fatal("started creating the App"); return nil }
	r.app.UseGitHub = func(_ context.Context, login string) (string, error) { used = append(used, login); return "", nil }
	args := []string{"init", "--github", "app", "--login-only", "--said", "use the app"}
	r.code(1, args...)
	if !strings.Contains(r.errb.String(), "No Hexaship App is saved yet. Run `hexaship init --github app` at a terminal.") || len(used) != 0 {
		t.Fatalf("%s %v", r.errb, used)
	}
	saved = true
	r.code(0, args...)
	if !slices.Equal(used, []string{"app"}) {
		t.Fatalf("used %v", used)
	}
}
