package gate

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/explain"
)

// runSentBack is run, with what the gate said went back to the builder.
func (f *fixture) runSentBack() (why []string) {
	f.t.Helper()
	req := f.request()
	req.SentBack = func(_ context.Context, head, w string) error {
		if head == f.workHead() {
			f.t.Errorf("sent back %s, which the builder has not changed", head)
		}
		why = append(why, w)
		return nil
	}
	if _, err := f.gate().Run(context.Background(), req, nil); err != nil {
		f.t.Fatal(err)
	}
	return why
}

func TestSendBacksAreReported(t *testing.T) {
	bad := `{"reviewed":true,"problems":[{"severity":"error","file":"page.txt","text":"Wrong."}],"questions":[]}`
	t.Run("none", func(t *testing.T) {
		if got := newFixture(t, "new line").runSentBack(); len(got) != 0 {
			t.Fatal(got)
		}
	})
	t.Run("the builder changes nothing", func(t *testing.T) {
		if got := newFixture(t, "BROKEN").runSentBack(); len(got) != 0 {
			t.Fatal(got)
		}
	})
	t.Run("the fix errors", func(t *testing.T) {
		f := newFixture(t, "BROKEN")
		f.fail = func(r core.AgentRequest) error {
			if r.ReadOnly {
				return nil
			}
			return errors.New("no builder")
		}
		req := f.request()
		req.SentBack = func(context.Context, string, string) error {
			t.Error("recorded as sent back")
			return nil
		}
		if _, err := f.gate().Run(context.Background(), req, nil); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("the machine's fault", func(t *testing.T) {
		if got := newFixture(t, "UNTESTABLE").runSentBack(); len(got) != 0 {
			t.Fatal(got)
		}
	})
	t.Run("tests then review", func(t *testing.T) {
		f := newFixture(t, "BROKEN")
		f.reviews = []string{clean, bad, clean}
		n := 0
		f.fix = func(dir string) { n++; write(t, dir+"/page.txt", page+strings.Repeat("x\n", n)) }
		if got := f.runSentBack(); !slices.Equal(got, []string{"tests failed", "review asked for changes"}) {
			t.Fatal(got)
		}
	})
	t.Run("the last stop is not a send-back", func(t *testing.T) {
		f := newFixture(t, "wrong line")
		f.reviews = []string{bad}
		n := 0
		f.fix = func(dir string) { n++; write(t, dir+"/page.txt", page+strings.Repeat("x\n", n)) }
		if got := f.runSentBack(); len(got) != tries {
			t.Fatal(got)
		}
	})
}

func TestWhatFailed(t *testing.T) {
	failed := []check.Scenario{{Name: "a", Status: "failed"}}
	for want, r := range map[string]check.Result{
		"build failed":                                       {Build: "failed", Tests: "not_tested", Failed: 1},
		"browser checks failed":                              {Tests: "passed", Scenarios: failed, Failed: 1},
		"build, tests and browser checks failed":             {Build: "failed", Tests: "failed", Scenarios: failed},
		"a check could not be run":                           {NotTested: 1},
		"migrations failed":                                  {Build: "passed", Migrate: "failed", Failed: 1},
		"tests and migrations failed":                        {Tests: "failed", Migrate: "failed", Failed: 2},
		"build, tests, migrations and browser checks failed": {Build: "failed", Tests: "failed", Migrate: "failed", Scenarios: failed},
		"checks did not pass":                                {},
	} {
		if got := whatFailed(r); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// Only a profile with a migrate command makes the gate export the main branch for the check; the file is the host's own.
func TestOnlyAMigrateCommandAsksForTheMainBranch(t *testing.T) {
	s := &session{}
	for body, want := range map[string]bool{`{"build":"b","test":"t"}`: false, `{"migrate":"m"}`: true, `{"migrate":""}`: false, `not json`: false} {
		dir := t.TempDir()
		write(t, dir+"/profile.json", body)
		if got := s.wantsMain(dir); got != want {
			t.Errorf("%s: %v", body, got)
		}
	}
	if s.wantsMain(t.TempDir()) {
		t.Error("no profile, no main branch")
	}
}

// The check of a profile with a migrate command is given the main branch the change was merged into, as a plain export the host
// made and removes; one without gets nothing.
func TestTheCheckGetsTheMainBranchOnlyForMigrations(t *testing.T) {
	// a value this process was started with is never passed on: the folder is the gate's to name
	t.Setenv("HEXASHIP_CHECK_MAIN", "/somewhere/else")
	for _, c := range []struct{ name, profile, wantMain string }{
		{"with migrate", `{"test":"t","migrate":"m"}`, "page.txt"},
		{"without migrate", `{"test":"t"}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, "a new line")
			write(t, f.checks+"/profile.json", c.profile)
			write(t, f.checks+"/check.sh", "#!/bin/sh\ndir=$(dirname \"$0\")\n"+
				`echo "main=$HEXASHIP_CHECK_MAIN" >> "$dir/check.main"; [ -z "$HEXASHIP_CHECK_MAIN" ] || ls "$HEXASHIP_CHECK_MAIN" >> "$dir/check.main"`+"\n"+
				`echo '{"passed":1,"failed":0,"not_tested":0,"head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"`+"\n")
			os.Chmod(f.checks+"/check.sh", 0o755)
			if res, err := f.run(); err != nil || !res.Passed {
				t.Fatalf("%+v %v", res, err)
			}
			got := read(f.checks + "/check.main")
			if c.wantMain == "" {
				if got != "main=\n" {
					t.Fatalf("%q", got)
				}
				return
			}
			dir, rest, _ := strings.Cut(strings.TrimPrefix(got, "main="), "\n")
			if dir == "" || !strings.Contains(rest, c.wantMain) {
				t.Fatalf("%q", got)
			}
			if _, err := os.Stat(dir); err == nil {
				t.Errorf("%s is still there", dir)
			}
		})
	}
}

// A migrations box that was not made is "only the box" only when that is what the explanation is about.
func TestOnlyTheBoxChecksTheMigrationsStage(t *testing.T) {
	box := func(stage string) *explain.Failure { return &explain.Failure{Stage: stage, Box: true} }
	for name, c := range map[string]struct {
		r    check.Result
		want bool
	}{
		"migrations box, migrations not tested": {check.Result{Migrate: "not_tested", Why: box("migrations")}, true},
		"tests' box, migrations not tested":     {check.Result{Tests: "passed", Migrate: "not_tested", Why: box("tests")}, false},
		"no migrations involved":                {check.Result{Tests: "not_tested", Why: box("tests")}, true},
	} {
		if got := onlyTheBox(c.r); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
