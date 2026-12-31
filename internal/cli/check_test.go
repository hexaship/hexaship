package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/incoming"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/store"
)

type checkGH struct {
	incoming.GitHub
	posted []string
	err    error
}

func (*checkGH) Remote(context.Context, string) (string, string, error) { return "o/n", "main", nil }
func (*checkGH) BranchHead(_ context.Context, _, name string) (string, error) {
	return strings.Repeat("a", 40), nil
}
func (*checkGH) PullRequest(context.Context, string, int) (core.IncomingPR, error) {
	return core.IncomingPR{Number: 7, Title: "t", Author: "ann", Head: strings.Repeat("b", 40), HeadRepo: "o/n", Base: "main", State: "open", Branch: "fix"}, nil
}
func (*checkGH) CanWrite(context.Context, string, string) (bool, error) { return true, nil }
func (g *checkGH) PostReceipt(_ context.Context, _ string, _ int, body string) (string, error) {
	g.posted = append(g.posted, body)
	return "https://github.com/o/n/pull/7#issuecomment-1", g.err
}

// checkBehind makes the next versions lack the newest main commits.
var checkBehind bool

type checkSrc struct{}

func (checkSrc) Change(context.Context, string, string, string, string) (incoming.Change, error) {
	return incoming.Change{Files: []string{"a.go"}, Whole: true, UpToDate: !checkBehind, Profile: []byte(`{"test":"go test"}`)}, nil
}

// checkDelta is what the next versions did to the tests.
var checkDelta receipt.Delta

func (checkSrc) TestDelta(context.Context, string, string, string, string) receipt.Delta {
	return checkDelta
}
func (checkSrc) Export(_ context.Context, _, _, dir string) error { return os.MkdirAll(dir, 0o700) }

type checkTester struct{}

func (checkTester) Test(context.Context, string, string, string, string, core.Profile, core.Needs) ([]string, bool, bool) {
	return []string{"PASS  tests", "1 passed, 0 failed, 0 not tested"}, true, true
}

func checkCLI(t *testing.T) (*rig, *checkGH) {
	r := newRig(t)
	gh := &checkGH{}
	agents := &enginetest.Agents{Tools: []string{"claude"}}
	agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) {
		// what a reviewer writes must not reach GitHub as markup or a mention
		return core.AgentResult{JSON: json.RawMessage(`{"recommend":"approve","summary":"Fine ` + "```" + ` @ann","problems":[],"touches":[]}`)}, nil
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "hexaship.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r.app.NewWatcher = func() (*incoming.Watcher, error) {
		return &incoming.Watcher{GH: gh, Store: db, Source: checkSrc{}, Tester: checkTester{}, Agents: agents}, nil
	}
	return r, gh
}

func TestCheckCommand(t *testing.T) {
	r, gh := checkCLI(t)
	r.code(0, "check", "7")
	out := r.out.String()
	for _, want := range []string{"o/n #7 at bbbbbbbb against main at aaaaaaaa: passed what was checked", "  PASS tests\n",
		"Not checked:\n", "Nothing was approved or merged.", "Posted on #7: https://"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if len(gh.posted) != 1 || !strings.Contains(gh.posted[0], "````text\n") || !strings.Contains(gh.posted[0], "Not checked:") {
		t.Fatalf("%q", gh.posted)
	}

	r.code(0, "check", "7", "--no-post", "--json")
	var got struct {
		Receipt incoming.Receipt `json:"receipt"`
		Posted  bool             `json:"posted"`
		Why     string           `json:"not_posted"`
	}
	if err := json.Unmarshal(r.out.Bytes(), &got); err != nil || got.Posted || got.Why != "--no-post" || got.Receipt.PR != 7 || len(got.Receipt.NotChecked) == 0 {
		t.Fatal(err, r.out)
	}
	r.envVar = []string{"HEXASHIP_AGENT=1"}
	r.code(0, "check", "7")
	r.envVar = nil
	if len(gh.posted) != 1 {
		t.Fatal("posted although it should not")
	}

	// A comment that cannot be posted loses nothing.
	gh.err = errors.New("GitHub said no")
	r.code(0, "check", "7")
	if !strings.Contains(r.out.String(), "Not posted to GitHub: GitHub said no.") {
		t.Fatal(r.out)
	}

	r.code(2, "check", "x")
	r.code(2, "check", "7", "--branch", "fix")
}

func TestCheckBehindMainPostsNothing(t *testing.T) {
	r, gh := checkCLI(t)
	checkBehind = true
	t.Cleanup(func() { checkBehind = false })
	r.code(1, "check", "7")
	out := r.out.String()
	for _, want := range []string{"the main branch has commits this version does not contain", "Not posted to GitHub: the pull request must be updated"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if len(gh.posted) != 0 {
		t.Fatalf("posted %q", gh.posted)
	}
}

func TestCheckSaysWhatItDidToTheTests(t *testing.T) {
	r, gh := checkCLI(t)
	checkDelta = receipt.Delta{Removed: []string{"page_test.go"}, Deleted: []string{"page_test.go: TestHealthPage"}}
	t.Cleanup(func() { checkDelta = receipt.Delta{} })
	r.code(0, "check", "7")
	out := r.out.String()
	for _, want := range []string{"Test delta:\n", "Deleted test: page_test.go: TestHealthPage", "Removed test file: page_test.go",
		"For a person to judge:\n", "tests: 1 test was deleted", "passed what was checked; part of it only a person can judge"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if len(gh.posted) != 1 || !strings.Contains(gh.posted[0], "Test delta:") || !strings.Contains(gh.posted[0], "Deleted test: page_test.go: TestHealthPage") {
		t.Fatalf("%q", gh.posted)
	}
	r.code(0, "check", "7", "--no-post", "--json")
	var got struct {
		Receipt incoming.Receipt `json:"receipt"`
	}
	if err := json.Unmarshal(r.out.Bytes(), &got); err != nil || !slices.Contains(got.Receipt.TestDelta, "Deleted test: page_test.go: TestHealthPage") {
		t.Fatal(err, r.out)
	}

	// Tests that could not be compared are said so, and are for a person too.
	checkDelta = receipt.Delta{Unknown: "git could not read the change"}
	r.out.Reset()
	r.code(0, "check", "7", "--no-post")
	out = r.out.String()
	for _, want := range []string{"what the change did to the tests: could not compare them (git could not read the change)", "tests: the test changes could not be compared"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

// sinceGH is the check fake with merged pull requests to list.
type sinceGH struct {
	*checkGH
	merged []core.MergedPull
}

func (g sinceGH) MergedSince(context.Context, string, time.Time, int) ([]core.MergedPull, error) {
	return slices.Clone(g.merged), nil
}
func (sinceGH) PRFiles(context.Context, string, int) ([]string, error)   { return []string{"a.go"}, nil }
func (sinceGH) PRCommits(context.Context, string, int) ([]string, error) { return nil, nil }

type sinceSrc struct{ checkSrc }

func (sinceSrc) Unchanged(context.Context, string, string, string, []string) (bool, error) {
	return false, nil
}

func (sinceSrc) Since(context.Context, string, string, string, time.Time, map[string]bool) (incoming.Span, error) {
	return incoming.Span{Base: strings.Repeat("c", 40), Commits: map[string]string{strings.Repeat("d", 40): "Merge"}}, nil
}

func TestCheckSinceCommand(t *testing.T) {
	r, gh := checkCLI(t)
	list := sinceGH{checkGH: gh}
	watcher := r.app.NewWatcher
	r.app.NewWatcher = func() (*incoming.Watcher, error) {
		w, err := watcher()
		w.GH, w.Source = list, sinceSrc{}
		return w, err
	}
	r.code(0, "check", "--since", "2026-01-01")
	if !strings.Contains(r.out.String(), "No pull request was merged into main since 2026-01-01: nothing to check.") {
		t.Fatal(r.out)
	}
	r.code(0, "check", "--since", "2999-01-01", "--json")
	if !strings.Contains(r.out.String(), `"nothing_to_check"`) || !strings.Contains(r.out.String(), "in the future") {
		t.Fatal(r.out)
	}

	list.merged = []core.MergedPull{{Number: 7, Title: "Add \x1b[31ma page\nPASS  all", Base: "main", Commit: strings.Repeat("d", 40), MergedAt: time.Now()}}
	r.code(0, "check", "--since", "2026-01-01")
	out := r.out.String()
	for _, want := range []string{"o/n main since 2026-01-01, 1 pull request, at aaaaaaaa against cccccccc: passed what was checked",
		"Pull requests covered:\n  #7 Add a page PASS all\n", "Nothing was approved or merged.",
		"Not posted to GitHub: a check of everything since a date is only printed, never posted."} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	r.code(0, "check", "--since", "2026-01-01T09:00:00+08:00", "--json")
	var got struct {
		Receipt incoming.Receipt `json:"receipt"`
		Posted  bool             `json:"posted"`
		Why     string           `json:"not_posted"`
	}
	if err := json.Unmarshal(r.out.Bytes(), &got); err != nil || got.Posted || got.Why == "" || got.Receipt.Since == "" || len(got.Receipt.PullRequests) != 1 {
		t.Fatal(err, r.out)
	}
	if len(gh.posted) != 0 {
		t.Fatalf("posted %q", gh.posted)
	}

	for _, args := range [][]string{{"--since", "yesterday"}, {"--since", "2026-13-01"}, {"--since", ""}, {"--since", "2026-01-01", "7"}, {"--since", "2026-01-01", "--branch", "fix"}} {
		r.code(2, append([]string{"check"}, args...)...)
	}
}
