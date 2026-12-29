package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

func failedGate(head string, lines ...string) func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
	return func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		res := core.GateResult{Step: "test", Head: head, Reason: "The final version did not pass our checks."}
		for _, l := range lines {
			res.Findings = append(res.Findings, core.Finding{ID: "c1", Step: "test", Severity: "error", Text: l})
		}
		return res, nil
	}
}

// Failed and not run are both a stop: the job waits for help, lists what happened, and cannot be approved or merged.
func TestFailedOrUnrunChecksCannotBeApproved(t *testing.T) {
	for _, line := range []string{"FAIL tests: boom", "FAIL build: boom", "FAIL the thing shows: no thing", "NOT TESTED everything: no containers"} {
		h := enginetest.New(t)
		h.Gate.On = failedGate("head1ab", line)
		j := advance(t, h, start(t, h).ID)
		want(t, j, core.NeedsYou, core.NeedHelp)
		if j.Passed != "" || len(j.Findings) != 1 || j.Findings[0].Text != line || !strings.Contains(j.Reason, "Stopped at test") {
			t.Fatalf("%s: %+v", line, j)
		}
		if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "ship it"); err == nil {
			t.Fatalf("%s: approved", line)
		}
		if j, err := h.Eng.Resume(ctx, j.ID); err != nil || j.State == core.NeedsYou {
			t.Fatalf("%s: resume skips the checks: %v %+v", line, err, j)
		}
		if len(h.GH.Approved)+len(h.GH.Merged) != 0 {
			t.Fatalf("%s: GitHub was told yes", line)
		}
	}
}

// An earlier version's pass does not carry over to a later version that fails.
func TestAnEarlierPassDoesNotCarryOver(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.Gate.On = failedGate("head2cd", "FAIL tests: boom")
	h.GH.SetHead("head2cd")
	if _, err := h.Eng.Retry(ctx, j.ID, "change it"); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if j.Passed != "" {
		t.Fatalf("passed %q", j.Passed)
	}
	for _, commit := range []string{"head1ab", "head2cd"} {
		if _, err := h.Eng.Approve(ctx, j.ID, commit, "person", ""); err == nil {
			t.Fatalf("%s approved", commit)
		}
	}
	if len(h.GH.Approved)+len(h.GH.Merged) != 0 {
		t.Fatal("GitHub was told yes")
	}
}

// A box that ran out of space is not the change's fault: a plain retry checks the same version again, and the builder is never
// sent the box's message as something to fix.
func TestPlainRetryAfterABoxLimitChecksTheSameVersion(t *testing.T) {
	h := enginetest.New(t)
	why := "The checks stopped because the box ran out of disk space in its home folder (512 MB, emptied after every run)."
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Step: "test", Head: "head1ab", Reason: why,
			Findings: []core.Finding{{ID: "c0", Step: core.StepBox, Severity: "error", Text: why},
				{ID: "c1", Step: core.StepBox, Severity: "error", Text: "FAIL build: ENOSPC"},
				{ID: "r1", Step: "review", Severity: "warning", File: "a.ts", Text: "name this better"}}}, nil // a reviewer's note too
	}
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if !strings.Contains(j.Reason, "retry "+j.ID+"` to check the same version again") || !strings.Contains(j.Reason, "has to work differently") {
		t.Fatalf("reason: %s", j.Reason)
	}
	built := len(h.Agents.Requests())
	h.Gate.On = nil // the box has room now
	if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if n := len(h.Agents.Requests()); n != built {
		t.Fatalf("the builder was asked again (%d requests, was %d): %+v", n, built, h.Agents.Requests()[n-1].Prompt)
	}
	if h.Gate.RunCount() != 2 {
		t.Fatalf("gate ran %d times", h.Gate.RunCount())
	}
}

// A retry with the person's note after a box stop: the builder gets their note as it is, with none of the findings and no
// "Fix them".
func TestRetryWithANoteAfterABoxLimitSendsOnlyTheNote(t *testing.T) {
	h := enginetest.New(t)
	why := "The checks stopped because the box ran out of disk space in its /tmp folder (512 MB, emptied after every run)."
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Step: "test", Head: "head1ab", Reason: why,
			Findings: []core.Finding{{ID: "c0", Step: core.StepBox, Severity: "error", Text: why},
				{ID: "c1", Step: core.StepBox, Severity: "error", Text: "FAIL build: ENOSPC"},
				{ID: "r1", Step: "review", Severity: "warning", File: "a.ts", Text: "name this better"}}}, nil
	}
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	h.Gate.On = nil
	note := "write the Metro cache under /cache, not /tmp"
	if _, err := h.Eng.Retry(ctx, j.ID, note); err != nil {
		t.Fatal(err)
	}
	advance(t, h, j.ID)
	reqs := h.Agents.Requests()
	last := reqs[len(reqs)-1].Prompt
	if !strings.Contains(last, note) {
		t.Fatalf("the note did not reach the builder: %s", last)
	}
	for _, not := range []string{"Fix them", why, "FAIL build: ENOSPC", "name this better"} {
		if strings.Contains(last, not) {
			t.Fatalf("the builder was sent %q:\n%s", not, last)
		}
	}
}
