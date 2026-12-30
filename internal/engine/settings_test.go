package engine_test

// Where a job's checks come from when main has no .hexaship.json: this computer's file, never the change (rule 4). This runs
// the real git work copies and the real gate; the agents, GitHub and the run of the checks are stand-ins.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/gate"
	"github.com/hexaship/hexaship/internal/prtext"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/work"
)

type realWork struct{}

func (realWork) Create(ctx context.Context, repoDir, remote, base, branch, dir string) (string, error) {
	return work.Create(ctx, repoDir, remote, base, branch, dir)
}
func (realWork) Changes(ctx context.Context, dir, base, head string, want func(string) bool) ([]receipt.Change, error) {
	return work.Changes(ctx, dir, base, head, want)
}
func (realWork) Changed(ctx context.Context, dir, sha string) ([]string, error) {
	return work.Changed(ctx, dir, sha)
}
func (realWork) ChangedIn(ctx context.Context, dir, base, head string) ([]string, error) {
	return work.ChangedIn(ctx, dir, base, head)
}

func (realWork) CommitAll(ctx context.Context, dir, msg string) (string, error) {
	return work.CommitAll(ctx, dir, msg)
}
func (realWork) Head(ctx context.Context, dir string) (string, error) { return work.Head(ctx, dir) }
func (realWork) ReadBase(ctx context.Context, repoDir, base, path string) ([]byte, error) {
	return work.ReadBase(ctx, repoDir, base, path)
}
func (realWork) Remove(ctx context.Context, repoDir, dir string) error {
	return work.Remove(ctx, repoDir, dir)
}
func (realWork) Checkout(ctx context.Context, dir string) (string, error) {
	return work.Checkout(ctx, dir)
}
func (realWork) Import(ctx context.Context, dir, repo, sha string) error {
	return work.Import(ctx, dir, repo, sha)
}
func (realWork) Export(ctx context.Context, repoDir, base, dir string) (string, error) {
	return work.Export(ctx, repoDir, base, dir)
}
func (realWork) PutFile(ctx context.Context, dir, name string, data []byte, msg string) (string, error) {
	return work.PutFile(ctx, dir, name, data, msg)
}
func (realWork) ReadCommit(ctx context.Context, dir, commit, name string) ([]byte, error) {
	return work.ReadCommit(ctx, dir, commit, name)
}

type realChecker struct{}

func (realChecker) Prepare(dir string, p core.Profile, checks json.RawMessage, self string, needs core.Needs) (string, error) {
	return check.Prepare(dir, p, checks, self, needs)
}

// runCheck stands in for `hexaship run-check`: it runs the test command of the profile it was prepared with, on the export.
const runCheck = `#!/bin/sh
dir=$2
cmd=$(sed 's/.*"test":"\([^"]*\)".*/\1/' "$dir/profile.json")
echo "$cmd" >> "$dir/ran.log"
if sh -c "$cmd"; then
  echo '{"passed":1,"failed":0,"not_tested":0,"tests":"passed","head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"
else
  echo "FAIL  the tests: the page is bad"
  echo '{"passed":0,"failed":1,"not_tested":0,"tests":"failed","head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"; exit 1
fi
`

const (
	strict = "{\"build\":\"\",\"start\":\"\",\"test\":\"grep -q GOOD page.txt\",\"env\":{}}\n"
	loose  = `{"build":"","start":"","test":"true","env":{}}`
)

type real struct {
	*enginetest.H
	t                    *testing.T
	origin, seed, repo   string
	opened               string // the description the pull request was opened with
	page                 string // what the builder writes into page.txt
	builderAlsoWrites    string // .hexaship.json as the builder leaves it, every time
	builderRuns, reviews int
	alsoDoes             func(dir string) // more of what the builder does
	prompt               string
	onGateLogin          func() // runs when the gate starts a round, before it fetches main
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (r *real) commit(name, content string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.seed, name), []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
	git(r.t, r.seed, "add", "-A")
	git(r.t, r.seed, "commit", "-qm", "main: "+name)
	git(r.t, r.seed, "push", "-q", "origin", "main")
}

// onBranch is a file as the job's branch on GitHub holds it.
func (r *real) onBranch(branch, name string) string {
	return git(r.t, r.origin, "show", "refs/heads/"+branch+":"+name)
}

func (r *real) OpenPR(_ context.Context, _, branch, _, _, body, _ string) (int, string, error) {
	r.opened = body
	r.GH.Head = strings.TrimSpace(git(r.t, r.origin, "rev-parse", "refs/heads/"+branch))
	return 7, "https://github.com/acme/app/pull/7", nil
}
func (r *real) Login(ctx context.Context, remote string) (string, error) {
	if r.onGateLogin != nil {
		r.onGateLogin()
	}
	return r.GH.Login(ctx, remote)
}
func (r *real) PR(ctx context.Context, remote string, n int) (core.PR, error) {
	out, err := exec.Command("git", "--git-dir="+r.origin, "for-each-ref", "--format=%(objectname)", "refs/heads/hexaship").Output()
	if head := strings.TrimSpace(string(out)); err == nil && head != "" {
		r.GH.Head = head
	}
	return r.GH.PR(ctx, remote, n)
}

type hubAndGitHub struct {
	*enginetest.GitHub
	r *real
}

func (h hubAndGitHub) PR(ctx context.Context, remote string, n int) (core.PR, error) {
	return h.r.PR(ctx, remote, n)
}

func newReal(t *testing.T) *real {
	t.Helper()
	old := box.Podman
	box.Podman = "no-containers-here"
	t.Cleanup(func() { box.Podman = old })
	r := &real{H: enginetest.New(t), t: t, page: "GOOD\n"}
	root := t.TempDir()
	r.origin, r.seed, r.repo = filepath.Join(root, "origin.git"), filepath.Join(root, "seed"), filepath.Join(root, "repo")
	git(t, root, "init", "-q", "--bare", "-b", "main", r.origin)
	git(t, root, "init", "-q", "-b", "main", r.seed)
	git(t, r.seed, "remote", "add", "origin", r.origin)
	r.commit("page.txt", "GOOD old\n")
	git(t, root, "clone", "-q", r.origin, r.repo)
	self := filepath.Join(root, "self")
	if err := os.WriteFile(self, []byte(runCheck), 0o755); err != nil {
		t.Fatal(err)
	}
	r.Agents.On = func(_ context.Context, req core.AgentRequest) (core.AgentResult, error) {
		if req.ReadOnly {
			r.reviews++
			r.prompt = req.Prompt
			return core.AgentResult{JSON: json.RawMessage(`{"reviewed":true,"problems":[],"questions":[]}`), Model: "run-reviewer-model"}, nil
		}
		r.builderRuns++
		os.WriteFile(filepath.Join(req.Dir, "page.txt"), []byte(r.page), 0o644)
		if r.builderAlsoWrites != "" {
			os.WriteFile(filepath.Join(req.Dir, ".hexaship.json"), []byte(r.builderAlsoWrites), 0o644)
		}
		if r.alsoDoes != nil {
			r.alsoDoes(req.Dir)
		}
		return core.AgentResult{SessionID: "s1", Model: "run-builder-model"}, nil
	}
	r.Eng.Work, r.Eng.Check, r.Eng.Self = realWork{}, realChecker{}, self
	r.Eng.GitHub = hubAndGitHub{r.GH, r}
	r.Eng.Gate = gate.New(r.Agents, r)
	return r
}

func (r *real) start() *core.Job {
	r.t.Helper()
	j, err := r.Eng.Start(context.Background(), r.repo, "make the page better", 0, "claude")
	if err != nil {
		r.t.Fatal(err)
	}
	return r.advance(j.ID)
}

func (r *real) advance(id string) *core.Job {
	r.t.Helper()
	j, err := r.Eng.Advance(context.Background(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

func (r *real) ran(id string) string {
	b, _ := os.ReadFile(filepath.Join(core.Home(), "checks", id, "ran.log"))
	return string(b)
}

func save(t *testing.T, raw string) {
	t.Helper()
	if _, err := core.SaveLocalProfile("acme/app", []byte(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestAJobWithNoSettingsAnywhereStops(t *testing.T) {
	r := newReal(t)
	if j := r.start(); j.State != core.NeedsYou || j.Reason != "Run `hexaship init` in this repo first." || r.builderRuns != 0 {
		t.Fatalf("%+v", j)
	}
}

func TestTheFirstPullRequestAddsTheSettingsFromThisComputer(t *testing.T) {
	r := newReal(t)
	save(t, strict)
	r.builderAlsoWrites = loose // the builder tries to check itself with "true"
	j := r.start()
	if j.State != core.NeedsYou || j.Need != core.NeedApproval || len(j.Findings) != 0 {
		t.Fatalf("%s %s %s %+v", j.State, j.Need, j.Reason, j.Findings)
	}
	if got := r.ran(j.ID); got != "grep -q GOOD page.txt\n" {
		t.Fatalf("checked with %q", got)
	}
	if got := r.onBranch(j.Branch, ".hexaship.json"); got != strict {
		t.Fatalf("the pull request holds %q", got)
	}
	if !strings.Contains(r.opened, prtext.SettingsAdded) || !strings.Contains(r.GH.Body, prtext.SettingsAdded) ||
		strings.Contains(r.GH.Body, prtext.SettingsDiffer) {
		t.Fatalf("opened %q\nthen %q", r.opened, r.GH.Body)
	}
	if !strings.Contains(r.prompt, "Hexaship itself added .hexaship.json") {
		t.Fatal(r.prompt)
	}
	// Nothing outside the pull request changed: main still has none, the person's folder has none, their file is as it was.
	if c, _ := core.ResolveProfile("acme/app", nil, false); string(c.Raw) != strict {
		t.Fatalf("%s", c.Raw)
	}
	if _, err := os.Stat(filepath.Join(r.repo, ".hexaship.json")); err == nil {
		t.Fatal("written into the checkout")
	}
}

// Rule 4: a change that fails the real checks cannot get through by bringing its own, in any round of fixes.
func TestAChangeCannotLoosenItsOwnChecks(t *testing.T) {
	r := newReal(t)
	save(t, strict)
	r.page, r.builderAlsoWrites = "BAD\n", loose
	j := r.start()
	if j.State != core.NeedsYou || j.Need != core.NeedHelp || j.Passed != "" || r.opened != "" {
		t.Fatalf("%s %s %s", j.State, j.Need, j.Reason)
	}
	if r.builderRuns < 2 {
		t.Fatal("no fix round was tried", r.builderRuns)
	}
	if ran := r.ran(j.ID); ran == "" || strings.Trim(ran, "\n") == "true" || strings.Contains(ran, "\ntrue\n") {
		t.Fatalf("checked with %q", ran)
	}
	if out := git(t, r.origin, "for-each-ref", "refs/heads/hexaship"); out != "" {
		t.Fatal("something was pushed: " + out)
	}
	// What a retry finds in the job's copy is Hexaship's file again, not the builder's.
	got, err := work.ReadCommit(context.Background(), j.WorkDir, "HEAD", ".hexaship.json")
	if err != nil || string(got) != strict {
		t.Fatalf("%q %v", got, err)
	}
}

// Once main has the file, main's is used and the job's pull request no longer adds one, whatever this computer's says.
func TestMainGainingTheSettingsEndsTheAddition(t *testing.T) {
	r := newReal(t)
	save(t, strict)
	j := r.start()
	mains := `{"build":"","start":"","test":"test -f page.txt","env":{}}`
	r.commit(".hexaship.json", mains)
	if _, err := r.Eng.Retry(context.Background(), j.ID, ""); err != nil {
		t.Fatal(err)
	}
	j = r.advance(j.ID)
	if j.State != core.NeedsYou || j.Need != core.NeedApproval || len(j.Findings) != 0 {
		t.Fatalf("%s %s %s %+v", j.State, j.Need, j.Reason, j.Findings)
	}
	if !strings.HasSuffix(r.ran(j.ID), "test -f page.txt\n") {
		t.Fatal(r.ran(j.ID))
	}
	if diff := git(t, r.origin, "diff", "--name-only", "main", "refs/heads/"+j.Branch); diff != "page.txt\n" {
		t.Fatalf("the pull request changes %q", diff)
	}
	if strings.Contains(r.GH.Body, prtext.SettingsAdded) {
		t.Fatal(r.GH.Body)
	}
}

// The person changing their file means the next check of the same work uses it, and the pull request follows.
func TestARecheckFollowsTheFileOnThisComputer(t *testing.T) {
	r := newReal(t)
	save(t, strict)
	j := r.start()
	path, _ := core.LocalProfilePath("acme/app")
	newer := strings.Replace(strict, "GOOD page.txt", "G page.txt", 1)
	os.WriteFile(path, []byte(newer), 0o600)
	if _, err := r.Eng.Retry(context.Background(), j.ID, ""); err != nil {
		t.Fatal(err)
	}
	j = r.advance(j.ID)
	if j.Need != core.NeedApproval || !strings.HasSuffix(r.ran(j.ID), "grep -q G page.txt\n") {
		t.Fatal(j.Reason, r.ran(j.ID))
	}
	if got := r.onBranch(j.Branch, ".hexaship.json"); got != newer {
		t.Fatalf("%q", got)
	}
}

// Main gaining its own settings while the gate runs ends that run: the change is checked again with main's, and nothing of
// this computer's is left in the pull request. Main's differ here, so the builder would get a clash if it were merged first.
func TestMainGainingTheSettingsDuringARun(t *testing.T) {
	r := newReal(t)
	save(t, strict)
	mains := `{"build":"","start":"","test":"test -f page.txt","env":{}}`
	once := false
	r.onGateLogin = func() {
		if !once {
			once = true
			r.commit(".hexaship.json", mains)
		}
	}
	j := r.start()
	if j.State != core.NeedsYou || j.Need != core.NeedApproval || len(j.Findings) != 0 {
		t.Fatalf("%s %s %s %+v", j.State, j.Need, j.Reason, j.Findings)
	}
	if got := r.ran(j.ID); got != "test -f page.txt\n" { // never with this computer's, once main had its own
		t.Fatalf("checked with %q", got)
	}
	if diff := git(t, r.origin, "diff", "--name-only", "main", "refs/heads/"+j.Branch); diff != "page.txt\n" {
		t.Fatalf("the pull request changes %q", diff)
	}
	if r.builderRuns != 1 || r.reviews != 1 || strings.Contains(r.prompt, "Hexaship itself added") || strings.Contains(r.opened, prtext.SettingsAdded) {
		t.Fatal(r.builderRuns, r.reviews, r.prompt, r.opened)
	}
}
