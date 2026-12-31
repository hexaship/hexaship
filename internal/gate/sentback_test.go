package gate

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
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
