package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
	"github.com/hexaship/hexaship/internal/core"
)

func writeResult(t *testing.T, id, body string) {
	t.Helper()
	dir := filepath.Join(core.Home(), "checks", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestShowSaysAFailedCheckFailed(t *testing.T) {
	r := newRig(t)
	r.app.Results = cli.Results
	r.h.Gate.On = func(_ context.Context, req core.GateRequest, _ func(string)) (core.GateResult, error) {
		// As the real gate leaves it: the result is there when the gate returns, which is when the receipt is made.
		writeResult(t, req.Job.ID, `{"failed":2,"not_tested":1,"head":"commit1","build":"passed","tests":"failed","scenarios":[
		{"name":"the thing shows","status":"failed","reason":"no thing"},{"name":"it is kept","status":"not_tested","reason":"ran out of time"}]}`)
		return core.GateResult{Step: "test", Reason: "The final version did not pass our checks (2 failed, 1 not tested).", Head: "commit1",
			Findings: []core.Finding{{ID: "c1", Step: "test", Severity: "error", Text: "FAIL tests: boom"}}}, nil
	}
	id := r.ready()
	r.code(0, "show", id)
	out := r.out.String()
	for _, w := range []string{"needs_you/help", "FAIL  the repo's own tests", "FAIL  the thing shows", "NOT TESTED  it is kept", "did not pass"} {
		if !strings.Contains(out, w) {
			t.Errorf("show lacks %q:\n%s", w, out)
		}
	}
	for _, w := range []string{"PASS  the repo's own tests", "PASS  the thing shows", "PASS  it is kept"} {
		if strings.Contains(out, w) {
			t.Errorf("show says %q:\n%s", w, out)
		}
	}
}

// A check run is for one version. After the job moved on to another one, the old passes are not shown as checked.
func TestShowNeverListsAnOlderVersionsPasses(t *testing.T) {
	r := newRig(t)
	r.app.Results = cli.Results
	r.h.Gate.On = func(_ context.Context, _ core.GateRequest, progress func(string)) (core.GateResult, error) {
		progress("The checks passed")
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7}, nil
	}
	id := r.ready()
	writeResult(t, id, `{"passed":3,"head":"head1ab","build":"passed","tests":"passed","scenarios":[{"name":"the thing shows","status":"passed"}]}`)
	// The next version is stopped by the review, before any check runs.
	r.h.GH.SetHead("head2cd")
	r.h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Step: "review", Reason: "The review found a bug.", Head: "head2cd"}, nil
	}
	if _, err := r.h.Eng.Retry(ctx, id, "change it"); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		for _, args := range [][]string{{"show", id}, {"show", id, "--json"}} {
			r.code(0, args...)
			if out := r.out.String(); strings.Contains(out, "PASS  ") || strings.Contains(out, "- The checks passed") || strings.Contains(out, `"checked": ["The checks passed`) {
				t.Errorf("%s, %v lists an older version's checks:\n%s", when, args, out)
			}
		}
	}
	check("being built")
	if _, err := r.h.Eng.Advance(ctx, id); err != nil {
		t.Fatal(err)
	}
	check("stopped by the review")
	// With no result at all the gate's own lines are shown, but only those of the latest run.
	os.RemoveAll(filepath.Join(core.Home(), "checks", id, "result.json"))
	check("no result")
}

// The stored send-backs reach `show` and its JSON receipt.
func TestShowSaysHowOftenItWasSentBack(t *testing.T) {
	r := newRig(t)
	r.h.Gate.On = func(c context.Context, req core.GateRequest, _ func(string)) (core.GateResult, error) {
		for _, head := range []string{"old1", "old1", "old2", "head1ab"} { // a version counts once, the one that passed not at all
			if err := req.SentBack(c, head, "tests failed"); err != nil {
				return core.GateResult{}, err
			}
		}
		r.h.GH.SetHead("head1ab")
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7}, nil
	}
	id := r.ready()
	r.code(0, "show", id)
	if out := r.out.String(); !strings.Contains(out, "Sent back twice before it passed: tests failed twice.") || strings.Contains(out, "sent-back") {
		t.Error(out)
	}
	r.code(0, "show", id, "--json")
	if out := r.out.String(); !strings.Contains(out, `"sent_back"`) || strings.Contains(out, `"sent-back"`) {
		t.Error(out)
	}
}
