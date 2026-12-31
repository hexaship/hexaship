package incoming_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
)

type checkout struct {
	branch, head  string
	dirty, within bool
}

func (c checkout) Current(context.Context, string) (string, string, bool, error) {
	return c.branch, c.head, c.dirty, nil
}
func (c checkout) Within(context.Context, string, string, string) bool { return c.within }

// branches answers for branch tips by name; a name it does not hold is not on GitHub.
type branches struct {
	*gh
	tips map[string]string
}

func (b branches) BranchHead(_ context.Context, _, name string) (string, error) {
	if s, ok := b.tips[name]; ok {
		return s, nil
	}
	return "", core.ErrNotFound
}

func checkRig(t *testing.T, c checkout) (*rig, branches) {
	r := newRig(t)
	b := branches{r.gh, map[string]string{"main": sha(100), "fix": sha(1)}}
	r.w.GH, r.w.Local = b, c
	return r, b
}

func TestCheckABranch(t *testing.T) {
	r, _ := checkRig(t, checkout{branch: "fix", head: sha(1), dirty: true})
	r.src.ch.Subjects = []string{"Add a line"}
	got, err := r.w.Check(ctx, ".", incoming.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Head != sha(1) || got.PR != 0 || got.Branch != "fix" || !got.Passed || got.Result != "passed what was checked" {
		t.Fatalf("%+v", got)
	}
	// Honest even when everything passed: what was not set up and what no check looks at.
	all := strings.Join(got.NotChecked, "\n")
	for _, want := range []string{"a build:", "any page in a browser", "what its title or commits say"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in %q", want, all)
		}
	}
	if !strings.Contains(strings.Join(got.Notes, " "), "in no commit") {
		t.Error(got.Notes)
	}
	// Asking changes nothing: nothing is kept for `watch` to approve on.
	if vs, _ := r.store.Verdicts(ctx, "o/n"); len(vs) != 0 || len(r.gh.approved) != 0 {
		t.Fatalf("kept %v, approved %v", vs, r.gh.approved)
	}
}

func TestCheckUsesTheBranchsPullRequest(t *testing.T) {
	r, _ := checkRig(t, checkout{branch: "fix", head: sha(1)})
	p := r.open(7, "ann")
	p.Branch, p.Head, p.URL = "fix", sha(1), "https://github.com/o/n/pull/7"
	r.gh.prs[7] = p
	got, err := r.w.Check(ctx, ".", incoming.Target{})
	if err != nil || got.PR != 7 || got.URL != p.URL {
		t.Fatal(got, err)
	}
	// By number, and one that merges elsewhere or comes from outside is refused.
	if got, err = r.w.Check(ctx, ".", incoming.Target{PR: 7}); err != nil || got.PR != 7 || got.Branch != "fix" {
		t.Fatal(got, err)
	}
	calls := r.tester.calls
	for _, change := range []func(*core.IncomingPR){
		func(p *core.IncomingPR) { p.HeadRepo = "other/n" },
		func(p *core.IncomingPR) { p.Author = "stranger" },
		func(p *core.IncomingPR) { p.Base = "release" },
		func(p *core.IncomingPR) { p.State = "closed" },
	} {
		q := p
		change(&q)
		r.gh.prs[7] = q
		if _, err := r.w.Check(ctx, ".", incoming.Target{PR: 7}); err == nil {
			t.Errorf("checked %+v", q)
		}
	}
	if r.tester.calls != calls {
		t.Error("code of a refused pull request ran")
	}
}

func TestCheckOnlyWhatGitHubHas(t *testing.T) {
	for _, c := range []struct {
		name   string
		at     checkout
		target incoming.Target
		want   string // in the refusal; "" when it runs
	}{
		{"no branch", checkout{head: sha(1)}, incoming.Target{}, "on no branch"},
		{"main", checkout{branch: "main", head: sha(100)}, incoming.Target{}, "main branch"},
		{"never pushed", checkout{branch: "new", head: sha(2)}, incoming.Target{}, "git push -u origin new"},
		{"unpushed commits", checkout{branch: "fix", head: sha(2)}, incoming.Target{}, "git push"},
		{"behind GitHub", checkout{branch: "fix", head: sha(2), within: true}, incoming.Target{}, ""},
		{"another branch", checkout{branch: "mine", head: sha(2)}, incoming.Target{Branch: "fix"}, ""},
	} {
		r, _ := checkRig(t, c.at)
		got, err := r.w.Check(ctx, ".", c.target)
		if c.want == "" {
			if err != nil || got.Head != sha(1) {
				t.Errorf("%s: %+v %v", c.name, got, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) || r.tester.calls != 0 {
			t.Errorf("%s: %v (%d runs)", c.name, err, r.tester.calls)
		}
	}
}

func TestCheckSaysWhatDidNotRun(t *testing.T) {
	r, _ := checkRig(t, checkout{branch: "fix", head: sha(1)})
	r.agents.Tools = nil // no reviewer
	got, err := r.w.Check(ctx, ".", incoming.Target{})
	if err != nil || got.Complete || got.Result != "could not be checked in full" {
		t.Fatal(got, err)
	}
	if !slices.Contains(got.NotChecked, "a review of the code: none ran") {
		t.Error(got.NotChecked)
	}
}

func TestCheckStops(t *testing.T) {
	r, _ := checkRig(t, checkout{branch: "fix", head: sha(1)})
	if err := r.store.SetHalted(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.w.Check(ctx, ".", incoming.Target{}); !errors.Is(err, core.ErrHalted) || r.tester.calls != 0 {
		t.Fatal(err)
	}
}

func TestCheckNotCheckedStepsThatDidNotRun(t *testing.T) {
	for _, c := range []struct {
		name  string
		lines []string
		want  []string
		not   []string
	}{
		{"build failed", []string{"FAIL  build: exit 1"}, []string{"the repo's own tests: the build failed", "that the app starts: the build failed"}, nil},
		{"no start command", []string{"PASS  build", "PASS  tests"}, []string{"that the app starts: the check settings name no start command"}, []string{"the repo's own tests:"}},
		{"no tests line", []string{"PASS  build", "PASS  the app starts"}, []string{"the repo's own tests: the check settings name none"}, []string{"that the app starts"}},
		// A NOT TESTED line is the step's own line: it already says why, nothing is added on top.
		{"start not tested", []string{"PASS  build", "PASS  tests", "NOT TESTED  the app starts: no start command"}, []string{"the app starts: no start command"}, []string{"the check settings name no start command"}},
		{"tests not tested", []string{"PASS  build", "NOT TESTED  the repo's own tests: .hexaship.json names none", "PASS  the app starts"}, []string{"the repo's own tests: .hexaship.json names none"}, []string{"settings name none"}},
		{"build not tested", []string{"NOT TESTED  build: no podman", "PASS  tests", "PASS  the app starts"}, []string{"build: no podman"}, []string{"a build:"}},
		// Another line that only mentions tests is not the tests line.
		{"another line names tests", []string{"PASS  build", "NOT TESTED  scenario about tests: x", "PASS  the app starts"}, []string{"the repo's own tests: the check settings name none"}, nil},
		// A reason that mentions a step is not that step's own line.
		{"reason names a step", []string{"FAIL  tests: see  build: output", "PASS  the app starts"}, []string{"a build: the check settings name none"}, nil},
	} {
		r, _ := checkRig(t, checkout{branch: "fix", head: sha(1)})
		r.tester.lines = c.lines
		got, err := r.w.Check(ctx, ".", incoming.Target{})
		if err != nil {
			t.Fatal(c.name, err)
		}
		all := strings.Join(got.NotChecked, "\n")
		for _, w := range c.want {
			if !strings.Contains(all, w) {
				t.Errorf("%s: no %q in %q", c.name, w, all)
			}
		}
		for _, w := range c.not {
			if strings.Contains(all, w) {
				t.Errorf("%s: unexpected %q in %q", c.name, w, all)
			}
		}
	}
}

// A repo with no migrate command is told "migrations not checked", never passed; one with the check has its lines on the receipt,
// failed and not run alike, and the app-start line is not taken for answered by them.
func TestCheckSaysWhenMigrationsWereNotChecked(t *testing.T) {
	for _, c := range []struct {
		name  string
		lines []string
		want  string
		not   string
	}{
		{"none", []string{"PASS  build", "PASS  tests", "PASS  the app starts"}, "database migrations: the check settings name no migrate command; add `migrate` to .hexaship.json on the main branch to check them", ""},
		// a browser check called "migrations" is a page, not a step of the migrations check
		{"a page called migrations", []string{"PASS  build", "PASS  tests", "PASS  migrations page lists the files", "FAIL  migrations: it is empty", "PASS  migrations"}, "database migrations: the check settings name no migrate command", ""},
		{"passed", []string{"PASS  build", "PASS  tests", "PASS  migrations, main's migrate on an empty database (make db)", "PASS  the app starts"}, "", "database migrations"},
		{"failed", []string{"PASS  build", "FAIL  migrations, rollback (make down): the change's rollback command failed.", "PASS  the app starts"}, "", "database migrations"},
		{"not run", []string{"PASS  build", "NOT TESTED  migrations, the check: the build failed", "PASS  the app starts"}, "migrations, the check: the build failed", "no migrate command"},
	} {
		r, _ := checkRig(t, checkout{branch: "fix", head: sha(1)})
		r.tester.lines = c.lines
		got, err := r.w.Check(ctx, ".", incoming.Target{})
		if err != nil {
			t.Fatal(c.name, err)
		}
		all := strings.Join(got.NotChecked, "\n")
		if c.want != "" && !strings.Contains(all, c.want) || c.not != "" && strings.Contains(all, c.not) {
			t.Errorf("%s: %q", c.name, all)
		}
		if strings.Contains(all, "that the app starts") { // a migrations line is not a page, but the app did start
			t.Errorf("%s: %q", c.name, all)
		}
		if c.name == "failed" && len(got.Checks) != 3 {
			t.Errorf("%s: %+v", c.name, got.Checks)
		}
	}
}
