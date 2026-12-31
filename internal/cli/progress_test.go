package cli_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// The lines approve prints for a merge, in order.
var mergeLines = []string{
	"Checking before merging, this can take a minute...",
	"  Checking the pull request is still the version you looked at, and its checks",
	"  Posting your approval, where the pull request takes one",
	"  Reading the pull request again before merging",
	"  Merging, after one last look at its checks and the main branch",
	"  Removing the job's working copy",
}

// What a merge says after "Merged.": the watch of main that goes on in the background.
const watchSaid = "Hexaship goes on watching main's CI, deploys and health for 30 minutes. If something goes red it is in `hexaship inbox`.\n"

func TestApprovePrintsItsSteps(t *testing.T) {
	want := strings.Join(mergeLines, "\n") + "\nMerged. Job j1 is done.\n" + watchSaid
	for name, c := range map[string]struct {
		tty  bool
		args []string
	}{
		"at a terminal":    {true, []string{"approve", "j1", "head1ab"}},
		"with no terminal": {false, []string{"approve", "j1", "head1ab", "--said", "yes"}},
	} {
		r := newRig(t)
		r.ready()
		r.tty, r.app.OutTTY, r.app.ErrTTY = c.tty, c.tty, c.tty
		r.code(0, c.args...)
		if got := r.out.String(); got != want {
			t.Errorf("%s:\n%q\nwant\n%q", name, got, want)
		}
		if strings.ContainsAny(r.out.String()+r.errb.String(), "\x1b\r") {
			t.Errorf("%s: not plain lines: %q %q", name, r.out, r.errb)
		}
	}
}

func TestApproveJSONKeepsStepsOffStdout(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.code(0, "approve", id, "head1ab", "--said", "yes", "--json")
	var got struct{ ID, Message string }
	if err := json.Unmarshal(r.out.Bytes(), &got); err != nil || got.ID != id || !strings.HasPrefix(got.Message, "Merged.") {
		t.Fatalf("%v: %q", err, r.out)
	}
	if errb := r.errb.String(); errb != strings.Join(mergeLines, "\n")+"\n"+watchSaid {
		t.Fatalf("stderr: %q", errb)
	}
}

func TestApproveStepsSayTheTimeSoFar(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.h.GH.OnApprove = func() { time.Sleep(1100 * time.Millisecond) }
	r.code(0, "approve", id, "head1ab", "--said", "yes")
	out := r.out.String()
	if !regexp.MustCompile(`  Reading the pull request again before merging \(\d+s\)\n`).MatchString(out) || strings.Contains(out, "you looked at, and its checks (") {
		t.Fatalf("%q", out)
	}
}

// A yes that is refused before anything starts prints no step.
func TestApproveRefusedPrintsNoStep(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.code(1, "approve", id, "abcdef1234", "--said", "yes")
	if out := r.out.String() + r.errb.String(); strings.Contains(out, "merging") {
		t.Fatalf("%q", out)
	}
}

// A yes refused for what GitHub says was never called a merge.
func TestApproveRefusedForFailingChecksNeverSaysMerging(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.h.GH.NotPassing, r.h.GH.Failed = true, true
	r.code(1, "approve", id, "head1ab", "--said", "yes")
	if want := strings.Join(mergeLines[:2], "\n") + "\n"; r.out.String() != want {
		t.Fatalf("out: %q, want %q", r.out, want)
	}
	if errb := r.errb.String(); !strings.Contains(errb, "a check that failed") {
		t.Fatalf("stderr: %q", errb)
	}
	if out := r.out.String() + r.errb.String(); strings.Contains(out, "Merging") || strings.Contains(out, "Merged") || len(r.h.GH.Merged) != 0 {
		t.Fatalf("%q, merged %v", out, r.h.GH.Merged)
	}
}

// A job left checking or merging with no worker is interrupted: nothing is running, so no step is named.
func TestDashboardInterruptedJobNamesNoStep(t *testing.T) {
	r := real(t)
	id := r.job("add the thing")
	p := r.page()
	for _, state := range []core.State{core.Checking, core.Merging} {
		if _, err := r.h.Eng.Store.Update(ctx, id, func(j *core.Job) error { j.State, j.Need = state, ""; return nil }); err != nil {
			t.Fatal(err)
		}
		if err := r.h.Eng.Store.AddEvent(ctx, core.Event{JobID: id, Kind: "step", Text: "Running the checks"}); err != nil {
			t.Fatal(err)
		}
		code, body := p.get("/api/job/" + id)
		if code != 200 || !strings.Contains(body, `"interrupted":true`) || strings.Contains(body, `"doing"`) {
			t.Fatalf("%s: %d %s", state, code, body)
		}
	}
}

// The job's JSON names the step under way while a worker checks or merges, and no longer once it is done.
func TestDashboardJobSaysItsStep(t *testing.T) {
	r := real(t)
	entered, release := make(chan struct{}), make(chan struct{})
	hold := func() { entered <- struct{}{}; <-release }
	r.h.Gate.On = func(_ context.Context, req core.GateRequest, progress func(string)) (core.GateResult, error) {
		req.Step("Running the checks")
		progress("Running the checks")
		progress("The checks passed") // how it went, not a step
		hold()
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7, PRURL: "https://github.com/acme/app/pull/7", Review: "passed"}, nil
	}
	p := r.page()
	j, err := r.h.Eng.Start(ctx, "/repo", "add the thing", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	type doing struct{ Step, Since string }
	read := func(want string) {
		t.Helper()
		var one struct {
			Extra struct{ Doing *doing } `json:"extra"`
			Story []struct{ Kind string }
		}
		var all struct {
			Jobs []struct{ Doing *doing }
		}
		for path, v := range map[string]any{"/api/job/" + j.ID: &one, "/api/jobs": &all} {
			if code, body := p.get(path); code != 200 || json.Unmarshal([]byte(body), v) != nil {
				t.Fatalf("%s: %d %s", path, code, body)
			}
		}
		for _, d := range []*doing{one.Extra.Doing, all.Jobs[0].Doing} {
			if want == "" {
				if d != nil {
					t.Fatalf("a step on a job that waits or is done: %+v", d)
				}
				continue
			}
			if d == nil || d.Step != want {
				t.Fatalf("step %+v, want %q", d, want)
			}
			if _, err := time.Parse(time.RFC3339Nano, d.Since); err != nil {
				t.Fatalf("since: %v", err)
			}
		}
		for _, m := range one.Story {
			if m.Kind == "step" {
				t.Fatal("a step is in the job's story")
			}
		}
	}
	done := make(chan error, 1)
	go func() { _, err := r.h.Eng.Advance(ctx, j.ID); done <- err }()
	<-entered
	read("Running the checks")
	release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	read("")

	r.h.GH.OnMerge = hold
	go func() { _, err := r.h.Eng.ApproveVia(ctx, j.ID, "head1ab", core.ViaTerminal, ""); done <- err }()
	<-entered
	read("Merging, after one last look at its checks and the main branch")
	release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	read("")
}
