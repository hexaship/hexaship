package repocheck

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/learn"
)

func TestTestsSeen(t *testing.T) {
	for log, want := range map[string]seen{
		"ok  \tgithub.com/a/b\t0.01s\n?   \tgithub.com/a/c\t[no test files]\n": seenSome,
		"?   \tgithub.com/a/c\t[no test files]\n":                              seenZero,
		"ok  \tgithub.com/a/b\t0.01s [no tests to run]\n":                      seenZero,
		"testing: warning: no tests to run\nPASS\n":                            seenZero,
		"===== 3 passed in 0.10s =====":                                        seenSome,
		"collected 0 items\n\n=== no tests ran in 0.01s ===":                   seenZero,
		"Tests:       2 failed, 3 passed, 5 total":                             seenSome,
		"No tests found, exiting with code 1":                                  seenZero,
		" Test Files  1 passed (1)\n      Tests  4 passed (4)":                 seenSome,
		"  0 passing (2ms)":                                                    seenZero,
		"# tests 7\n# pass 7":                                                  seenSome,
		"Ran 0 tests in 0.000s\n\nOK":                                          seenZero,
		"running 0 tests\ntest result: ok. 0 passed;":                          seenZero,
		"running 2 tests\ntest result: ok. 2 passed;":                          seenSome,
		"12 examples, 0 failures":                                              seenSome,
		"done":                                                                 seenNothing,
		"":                                                                     seenNothing,
	} {
		if got := testsSeen(log); got != want {
			t.Errorf("%q: %d, want %d", log, got, want)
		}
	}
}

// The branch's file, as exported, wins; else the one saved on this computer: the rule jobs use.
func TestSettingsInUse(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	none := files(nil)
	main := func(s string) fstest.MapFS { return files(map[string]string{core.ProfileFile: s}) }
	read := func(f fstest.MapFS) inUse { return settings(f, "a/b", "main") }
	if s := read(none); s.source != "none" {
		t.Fatalf("%+v", s)
	}
	path, err := core.SaveLocalProfile("a/b", []byte(`{"test":"mine"}`))
	if err != nil {
		t.Fatal(err)
	}
	if s := read(none); s.source != "local" || s.Test != "mine" || s.file != path {
		t.Fatalf("%+v", s)
	}
	if s := read(main(`{"test":"main"}`)); s.source != "main" || s.Test != "main" || s.ignored != path {
		t.Fatalf("%+v", s)
	}
	for _, bad := range []string{"{", ""} { // there, so never passed over for this computer's
		if s := read(main(bad)); s.source != "unreadable" || s.Test != "" {
			t.Fatalf("%q: %+v", bad, s)
		}
	}
	link := fstest.MapFS{core.ProfileFile: &fstest.MapFile{Data: []byte("elsewhere.json"), Mode: fs.ModeSymlink}}
	if s := read(link); s.source != "unreadable" {
		t.Fatalf("a link: %+v", s)
	}
	os.WriteFile(path, []byte("{"), 0o600)
	if s := read(none); s.source != "unreadable" || s.file != path {
		t.Fatalf("%+v", s)
	}
}

func TestTestCommand(t *testing.T) {
	for _, c := range []struct {
		test   string
		source string
		want   Status
	}{
		{"make test", "main", OK},
		{"make test", "local", OK},
		{"", "main", Fail},
		{"", "none", Fail},
		{"", "unreadable", Unknown},
	} {
		if f := testCommand(inUse{Profile: core.Profile{Test: c.test}, source: c.source}, "main"); f.Status != c.want {
			t.Errorf("%s %q: %s, want %s", c.source, c.test, f.Status, c.want)
		}
	}
}

func TestTestsFindings(t *testing.T) {
	p := inUse{Profile: core.Profile{Build: "make", Test: "make test"}, source: "main"}
	pass := TestRun{Build: "passed", Tests: "passed", Log: "3 passed", Took: time.Minute}
	for _, c := range []struct {
		name  string
		runs  []TestRun
		twice bool
		want  string // id=status
	}{
		{"passes", []TestRun{pass}, false, "tests=ok slow_tests=ok"},
		{"slow", []TestRun{{Build: "passed", Tests: "passed", Log: "3 passed", Took: 8 * time.Minute}}, false, "tests=ok slow_tests=warn"},
		{"steady", []TestRun{pass, pass}, true, "tests=ok slow_tests=ok flaky_tests=ok"},
		{"flaky", []TestRun{pass, {Tests: "failed", Reason: "one failed"}}, true, "tests=ok slow_tests=ok flaky_tests=warn"},
		{"second cut off", []TestRun{pass, {Tests: "not_tested"}}, true, "tests=ok slow_tests=ok flaky_tests=unknown"},
		{"zero", []TestRun{{Tests: "passed", Log: "no tests ran"}}, true, "tests=fail"},
		{"unclear", []TestRun{{Tests: "passed", Log: "done"}}, false, "tests=warn slow_tests=ok"},
		{"fails", []TestRun{{Tests: "failed", Log: "1 failed"}}, true, "tests=fail"},
		{"build fails", []TestRun{{Build: "failed", Tests: "none"}}, false, "tests=fail"},
		{"timed out", []TestRun{{Tests: "not_tested"}}, false, "tests=fail"},
		{"no containers", []TestRun{{Build: "none", Tests: "none", Reason: "podman is not installed"}}, false, "tests=unknown"},
	} {
		n := 0
		ch := Checker{Tests: func(context.Context, string, string, core.Profile) TestRun {
			n++
			return c.runs[n-1]
		}}
		var got []string
		for _, f := range ch.tests(context.Background(), "", "", p, "main", 10*time.Minute, "", Options{Twice: c.twice}) {
			got = append(got, f.ID+"="+string(f.Status))
		}
		if s := strings.Join(got, " "); s != c.want || n != len(c.runs) {
			t.Errorf("%s: %s (%d runs), want %s", c.name, s, n, c.want)
		}
	}
}

// A build failure beside a package with no tests is a failure, not "found 0 tests".
func TestAFailedRunIsNotZeroTests(t *testing.T) {
	ch := Checker{Tests: func(context.Context, string, string, core.Profile) TestRun {
		return TestRun{Build: "none", Tests: "failed", Reason: "tests failed", Log: "FAIL\tpkg [build failed]\n?   \tpkg\t[no test files]\n"}
	}}
	got := ch.tests(context.Background(), "", "", inUse{Profile: core.Profile{Test: "go test ./..."}, source: "main"}, "main", time.Minute, "", Options{})
	if len(got) != 1 || got[0].Status != Fail || !strings.Contains(got[0].Fact, "`go test ./...` fails on main") {
		t.Fatalf("%+v", got)
	}
}

func files(m map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for k, v := range m {
		out[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return out
}

const onPR = "name: ci\non:\n  pull_request: # every one\n  push:\n    branches: [main]\njobs:\n  t:\n    steps:\n      - run: |\n          go vet ./...\n          go test ./...\n"

func TestCI(t *testing.T) {
	some := []github.MergedPR{{Number: 1, Checks: []string{"t"}}}
	wf := func(s string) map[string]string { return map[string]string{".github/workflows/ci.yml": s} }
	for _, c := range []struct {
		name  string
		files map[string]string
		prs   []github.MergedPR
		err   error
		want  Status
		says  string
	}{
		{"runs them", wf(onPR), some, nil, OK, "ci.yml:11"},
		{"on a list", wf("on: [push, pull_request]\njobs:\n  t:\n    steps:\n    - run: go test -race ./...\n"), some, nil, OK, "run the tests"},
		{"merged unreadable", wf(onPR), nil, errors.New("down"), OK, "could not be read"},
		{"none", nil, nil, nil, Fail, "there is no workflow"},
		{"only on push", wf("on: push\njobs:\n  t:\n    steps:\n    - run: go test ./...\n"), []github.MergedPR{{Number: 1}}, nil, Fail, "no workflow runs on pull requests into main"},
		{"target is not it", wf("on:\n  pull_request_target:\n"), nil, nil, Fail, "no workflow runs on pull requests into main"},
		{"outside actions", nil, some, nil, Unknown, "merged pull requests show t"},
		{"cannot tell", nil, nil, errors.New("down"), Unknown, "would not show"},
		{"no tests in it", wf("on: pull_request\njobs:\n  t:\n    steps:\n    - run: make lint\n"), some, nil, Warn, "do not run"},
		{"called from elsewhere", wf("on: pull_request\njobs:\n  t:\n    uses: acme/ci/.github/workflows/t.yml@v1\n"), some, nil, Unknown, "another file"},
		{"merged without", wf(onPR), []github.MergedPR{{Number: 9}}, nil, Warn, "had no check (#9)"},
		{"merged red", wf(onPR), []github.MergedPR{{Number: 9, Checks: []string{"t"}, Failed: []string{"t"}}}, nil, Warn, "failing check"},
	} {
		f := ciFinding(files(c.files), "main", "go test ./...", c.prs, c.err)
		if f.Status != c.want || !strings.Contains(f.Fact, c.says) {
			t.Errorf("%s: %s %q, want %s %q", c.name, f.Status, f.Fact, c.want, c.says)
		}
	}
}

func TestPullRequestBranchFilters(t *testing.T) {
	for filter, want := range map[string]bool{
		"":                                      true,
		"    branches: [main, dev]\n":           true,
		"    branches:\n      - 'release/**'\n": false,
		"    branches:\n    - main # ours\n":    true,
		"    branches: dev\n":                   false,
		"    branches: ['ma*', '!main']\n":      false,
		"    branches-ignore: [main]\n":         false,
		"    branches-ignore:\n      - dev\n":   true,
		"    paths:\n      - src/**\n":          true,
	} {
		w := learn.ReadWorkflow("ci.yml", "on:\n  push:\n    branches: [other]\n  pull_request:\n"+filter+"jobs: {}\n")
		if got := w.Covers("main"); got != want {
			t.Errorf("%q: %v, want %v (%+v)", filter, got, want, w)
		}
	}
}

func TestRunsTestsComparesWholeCommands(t *testing.T) {
	for _, c := range []struct {
		command, ci string
		want        bool
	}{
		{"go test ./...", "go test -race ./...", true},
		{"go test ./...", "go vet ./... && go test ./... | tee log", true},
		{"go test ./...", "echo go test ./...", false},
		{"go test ./...", "go test-all", false},
		{"make test", "make test-lint", false},
		{"make test", "sudo make test", true},
		{"npm test", "CI=1 npm run test -- --ci", true},
		{"npm test", "npm run test:e2e", false},
		{"npm run build && npm test", "yarn test", true},
		{"pytest -q", "poetry run pytest", true},
		{"pytest", "pip install pytest", false},
		{"./gradlew test", "./gradlew --no-daemon test", true},
		{"./scripts/test.sh", "scripts/test.sh unit", true},
		{"./scripts/test.sh", "shellcheck scripts/test.sh", false},
		{"cd web && ./check.sh", "cd web && ./check.sh", true},
	} {
		w := []learn.Workflow{{Name: "ci.yml", Runs: []learn.RunLine{{Line: 1, Text: c.ci}}}}
		if _, got := runsTests(w, c.command); got != c.want {
			t.Errorf("%q in %q: %v, want %v", c.command, c.ci, got, c.want)
		}
	}
}

type fakeRule struct{ required, known bool }

func (f fakeRule) Remote(context.Context, string) (string, string, error) { return "a/b", "main", nil }
func (fakeRule) OwnToken(context.Context) (string, error)                 { return fakeToken, nil }
func (f fakeRule) ReviewRequired(context.Context, string, string) (bool, bool) {
	return f.required, f.known
}
func (f fakeRule) MergedChecks(context.Context, string, string, int) ([]github.MergedPR, error) {
	return nil, nil
}

func TestReviewRule(t *testing.T) {
	for want, g := range map[Status]fakeRule{OK: {true, true}, Warn: {false, true}, Unknown: {false, false}} {
		if f := reviewFinding(context.Background(), g, "a/b", "main"); f.Status != want {
			t.Errorf("%+v: %s, want %s", g, f.Status, want)
		}
	}
}

func TestLockfile(t *testing.T) {
	const pkg = `{"dependencies":{"a":"1"}}`
	for _, c := range []struct {
		name  string
		files map[string]string
		want  Status
	}{
		{"go, pinned", map[string]string{"go.mod": "module x\n\nrequire a v1\n", "go.sum": ""}, OK},
		{"go, not", map[string]string{"go.mod": "module x\n\nrequire (\n a v1\n)\n"}, Warn},
		{"go, nothing to pin", map[string]string{"go.mod": "module x\n"}, OK},
		{"workspace", map[string]string{"web/app/package.json": pkg, "pnpm-lock.yaml": ""}, OK},
		{"subfolder", map[string]string{"web/package.json": pkg}, Warn},
		{"vendored", map[string]string{"node_modules/a/package.json": pkg}, OK},
		{"unreadable", map[string]string{"package.json": "{"}, Unknown},
		{"no packages", nil, OK},
	} {
		if f := lockfileFinding(files(c.files)); f.Status != c.want {
			t.Errorf("%s: %s %q, want %s", c.name, f.Status, f.Fact, c.want)
		}
	}
}

func TestBrowser(t *testing.T) {
	web := `{"dependencies":{"react-dom":"1"}}`
	for _, c := range []struct {
		name  string
		files map[string]string
		start string
		want  Status
	}{
		{"not a web app", map[string]string{"go.mod": "module x\n"}, "", OK},
		{"web, not started", map[string]string{"package.json": web}, "", Warn},
		{"started, no browser test", map[string]string{"package.json": web}, "npm start", Warn},
		{"started, playwright", map[string]string{"package.json": web, "playwright.config.ts": ""}, "npm start", OK},
		{"python", map[string]string{"requirements.txt": "Django==5\nplaywright\n"}, "python x", OK},
	} {
		if f := browserFinding(files(c.files), inUse{Profile: core.Profile{Start: c.start}, source: "main"}, "main"); f.Status != c.want {
			t.Errorf("%s: %s %q, want %s", c.name, f.Status, f.Fact, c.want)
		}
	}
}

func TestRankIsFixed(t *testing.T) {
	r := &Report{}
	for _, id := range []string{"extra_1", IDLockfile, IDFlaky, IDSlow, IDBrowser, IDReview, IDCI, IDNoTests, IDTests} {
		r.add(Finding{ID: id, Status: Warn})
	}
	r.add(Finding{ID: "extra_2", Status: Warn})
	r.Findings[5].Status = OK // the review rule
	r.rank()
	var got []string
	for _, f := range r.Findings {
		got = append(got, f.ID)
	}
	want := "tests,test_command,ci,browser_check,slow_tests,flaky_tests,lockfile,extra_1,extra_2,review_rule"
	if s := strings.Join(got, ","); s != want || r.Findings[9].Rank != 10 {
		t.Fatal(s)
	}
}

// The agent only adds: what was measured stays, and its own findings need a line that is there.
func TestMergeKeepsOnlyWhatHasEvidence(t *testing.T) {
	fs := files(map[string]string{"a.go": "one\ntwo\n", "dir/b.go": "one"})
	r := &Report{}
	r.add(Finding{ID: IDTests, Status: Fail, Fact: "fact", Why: "host why", Fix: "host fix"},
		Finding{ID: IDLockfile, Status: OK, Fact: "fine"})
	var a answer
	a.Notes = []struct{ ID, Why, Fix string }{{IDTests, "more why\nx", "more fix"}, {IDTests, "again", "again"}, {IDLockfile, "no", "no"}, {"made up", "no", "no"}}
	add := func(file string, line int) {
		a.Extra = append(a.Extra, struct {
			Fact, Why, Fix, File string
			Line                 int
		}{"f", "w", "x", file, line})
	}
	add("missing.go", 1)
	add("a.go", 3)
	add("a.go", 0)
	add("../a.go", 1)
	add("/etc/passwd", 1)
	add("dir", 1)
	add("./a.go", 2)
	add("dir/b.go", 1)
	add("a.go", 1) // a third
	merge(r, fs, a)
	f := r.Findings[0]
	if f.Fact != "fact" || f.Why != "host why\nmore why x" || f.Fix != "host fix\nmore fix" || r.Findings[1].Why != "" {
		t.Fatalf("%+v", r.Findings[:2])
	}
	if len(r.Findings) != 4 || r.Findings[2].Evidence[0] != "a.go:2" || r.Findings[3].Evidence[0] != "dir/b.go:1" || r.Findings[3].ID != "extra_2" {
		t.Fatalf("%+v", r.Findings[2:])
	}
}

func TestSuggest(t *testing.T) {
	r := &Report{Base: "main", SHA: "abc"}
	r.add(Finding{ID: IDTests, Status: Unknown, Fact: "not run", Fix: "x"}, Finding{ID: IDReview, Status: Warn, Fact: "no review", Fix: "rule", Admin: true},
		Finding{ID: IDLockfile, Status: Warn, Fact: "no lockfile", Why: "host why", Fix: "commit it"}, Finding{ID: IDSlow, Status: OK, Fact: "fast"})
	var a answer
	a.Notes = []struct{ ID, Why, Fix string }{{IDLockfile, "agent why", "run npm install"}}
	a.Extra = append(a.Extra, struct {
		Fact, Why, Fix, File string
		Line                 int
	}{"delete the tests", "because", "rm -r tests", "a.go", 1})
	merge(r, files(map[string]string{"a.go": "one\n"}), a)

	ms := Suggest(r, 3, false)
	if len(ms) != 1 || len(ms[0].Tickets) != 2 || ms[0].Tickets[0].Title != "Commit the lockfile" ||
		!strings.Contains(ms[0].Tickets[1].Body, "Only a repo admin") {
		t.Fatalf("%+v", ms)
	}
	want := "Found: no lockfile.\n\nWhy: host why\n\nFix: commit it\n\n" + agentHeading + "\n- agent why\n- run npm install"
	if got := ms[0].Tickets[0].Body; got != want {
		t.Fatalf("the agent's words are not apart from the host's:\n%q", got)
	}
	// What only the agent found is planned only when asked, beside the top n, under a title of Hexaship's own.
	all := Suggest(r, 1, true)[0].Tickets
	if len(all) != 2 || all[1].Title != "Repo check: a.go:1" || all[0].Title != "Require a review before a merge" {
		t.Fatalf("%+v", all)
	}
	_, after, found := strings.Cut(all[1].Body, agentHeading)
	if !found || !strings.Contains(after, "delete the tests") || !strings.Contains(after, "rm -r tests") || strings.Contains(all[1].Title, "delete") {
		t.Fatalf("%q", all[1].Body)
	}
	if Suggest(&Report{}, 3, true) != nil {
		t.Fatal("a plan of nothing")
	}
}

// jobs is the job slots and the stop switch.
type jobs struct {
	mu     sync.Mutex
	halted bool
	full   bool
	taken  int
}

func (j *jobs) stop() { j.mu.Lock(); j.halted = true; j.mu.Unlock() }
func (j *jobs) Halted(context.Context) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.halted, nil
}
func (j *jobs) Slot(context.Context, int) (func(), error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.full {
		return nil, core.ErrNoSlot
	}
	j.taken++
	return func() { j.mu.Lock(); j.taken--; j.mu.Unlock() }, nil
}

// exported is a default branch holding only check settings.
type exported struct{}

func (exported) Export(_ context.Context, _, _, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return "abc", os.WriteFile(filepath.Join(dir, core.ProfileFile), []byte(`{"test":"make test"}`), 0o600)
}

func checker(t *testing.T, j *jobs, run TestRunner) Checker {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	return Checker{GitHub: fakeRule{}, Source: exported{}, Jobs: j, Tests: run, HaltEvery: time.Millisecond,
		SlotWait: 20 * time.Millisecond, SlotRetry: time.Millisecond}
}

func byID(r *Report, id string) Finding {
	for _, f := range r.Findings {
		if f.ID == id {
			return f
		}
	}
	return Finding{}
}

func TestCheckHoldsASlotAndBoundsTheTests(t *testing.T) {
	j := &jobs{}
	c := checker(t, j, func(ctx context.Context, _, _ string, _ core.Profile) TestRun {
		end, ok := ctx.Deadline()
		if !ok || time.Until(end) > checkTime-agentTime {
			t.Errorf("the tests may take the agent's time: %v %v", ok, time.Until(end))
		}
		if j.taken != 1 {
			t.Errorf("%d slots held while testing", j.taken)
		}
		return TestRun{Build: "none", Tests: "passed", Log: "3 passed", Took: 6 * time.Minute}
	})
	r, err := c.Check(context.Background(), "/repo", Options{})
	if err != nil || j.taken != 0 {
		t.Fatal(err, j.taken)
	}
	// box.timeout_minutes is 15 by default and a check run ends at 10, so slow is over 5.
	if f := byID(r, IDSlow); f.Status != Warn || !strings.Contains(f.Fact, "half of the 10 minutes") {
		t.Fatalf("%+v", f)
	}
}

func TestCheckWithEverySlotTaken(t *testing.T) {
	c := checker(t, &jobs{full: true}, func(context.Context, string, string, core.Profile) TestRun {
		t.Fatal("ran without a slot")
		return TestRun{}
	})
	r, err := c.Check(context.Background(), "/repo", Options{})
	if err != nil {
		t.Fatal(err)
	}
	// What needs no container is there all the same.
	if f := byID(r, IDTests); f.Status != Unknown || !strings.Contains(f.Fact, "every job slot is taken") || byID(r, IDCI).ID == "" {
		t.Fatalf("%+v", r.Findings)
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "No agent") {
		t.Fatal(r.Notes)
	}
}

func TestOnlyOneCheckAtATime(t *testing.T) {
	var c Checker
	c = checker(t, &jobs{}, func(ctx context.Context, _, _ string, _ core.Profile) TestRun {
		if _, err := c.Check(ctx, "/repo", Options{}); err != errRunning {
			t.Errorf("a second check: %v", err)
		}
		return TestRun{Tests: "passed", Log: "1 passed"}
	})
	for range 2 { // and the right is given back
		if _, err := c.Check(context.Background(), "/repo", Options{}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStopAllStopsARunningCheck(t *testing.T) {
	j := &jobs{}
	c := checker(t, j, func(ctx context.Context, _, _ string, _ core.Profile) TestRun {
		j.stop()
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Error("the run was not cancelled")
		}
		return TestRun{Tests: "not_tested"}
	})
	if r, err := c.Check(context.Background(), "/repo", Options{}); r != nil || !errors.Is(err, core.ErrHalted) {
		t.Fatal(r, err)
	}
	if _, err := c.Check(context.Background(), "/repo", Options{}); !errors.Is(err, core.ErrHalted) || j.taken != 0 {
		t.Fatal("started while everything is stopped:", err, j.taken)
	}
}
