package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"

	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

const readyWords = "ready for your yes"

var ciStates = map[string]struct {
	notPassing, failed bool
	state, says        string
}{
	"green":   {false, false, "", "Checked and ready for your yes."},
	"pending": {true, false, "pending", "Waiting for GitHub checks to finish (2 running)."},
	"red":     {true, true, "failed", "GitHub checks failed: test. Run them again on GitHub, or run `hexaship retry j1 --note \"what to change\"`."},
}

// A job is never called ready for a yes while GitHub's checks are running or failed, when it is set to wait or later.
func TestReadyOnlyWithGreenGitHubChecks(t *testing.T) {
	for name, c := range ciStates {
		h := enginetest.New(t)
		h.GH.NotPassing, h.GH.Failed = c.notPassing, c.failed
		j := ready(t, h)
		if j.Reason != c.says {
			t.Errorf("%s: stored %q", name, j.Reason)
		}
		reason, state := h.Eng.Ready(ctx, j)
		if reason != c.says || state != c.state {
			t.Errorf("%s: says %q (%s)", name, reason, state)
		}
		evs, _ := h.Store.Events(ctx, j.ID)
		for _, ev := range evs {
			if name != "green" && strings.Contains(ev.Text, readyWords) {
				t.Errorf("%s: history says %q", name, ev.Text)
			}
		}
		// What GitHub says later is what the job says.
		for later, l := range ciStates {
			h.GH.NotPassing, h.GH.Failed = l.notPassing, l.failed
			if reason, state := h.Eng.Ready(ctx, j); reason != l.says || state != l.state {
				t.Errorf("%s then %s: %q (%s)", name, later, reason, state)
			}
		}
	}
}

func TestNotKnowingTheChecksIsNotReady(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.ChecksErr = errors.New("offline")
	if reason, state := h.Eng.Ready(ctx, j); state != "unknown" || strings.Contains(reason, readyWords) {
		t.Errorf("%q (%s)", reason, state)
	}
	h.GH.ChecksErr = nil
	h.GH.SetHead("newer99")
	if reason, state := h.Eng.Ready(ctx, j); state != "moved" || strings.Contains(reason, readyWords) {
		t.Errorf("%q (%s)", reason, state)
	}
}

// What an earlier approve said about the checks gives way to where they stand now.
func TestAHeldYesSaysWhereTheChecksStandNow(t *testing.T) {
	h := enginetest.New(t)
	h.Plan.Notes = []string{"Left out: the list stays: it could fail on a correct change."}
	j := ready(t, h)
	h.GH.NotPassing = true
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes")
	if err == nil {
		t.Fatal("merged")
	}
	const left = " Browser check not run: the list stays: it could fail on a correct change."
	if reason, _ := h.Eng.Ready(ctx, j); reason != "Waiting for GitHub checks to finish (2 running)."+left {
		t.Errorf("pending: %q", reason)
	}
	h.GH.NotPassing = false
	if reason, _ := h.Eng.Ready(ctx, j); reason != "Checked and ready for your yes."+left {
		t.Errorf("green: %q", reason)
	}
}

// Approve for me says the same when it leaves a job to the person over GitHub's checks.
func TestApproveForMeNeverCallsARedJobReady(t *testing.T) {
	for name, c := range ciStates {
		if name == "green" {
			continue
		}
		h := forMe(t)
		h.GH.NotPassing, h.GH.Failed = c.notPassing, c.failed
		j := advance(t, h, start(t, h).ID)
		waits(t, h, j)
		if !strings.HasPrefix(j.Reason, c.says+" Approve for me did not merge it: ") || strings.Contains(j.Reason, readyWords) {
			t.Errorf("%s: %q", name, j.Reason)
		}
	}
}

// The ticket comment is not rewritten when checks finish, so it says what stays true.
func TestTicketWaitsForGitHubChecks(t *testing.T) {
	g := &ticketGH{}
	h, j := ticketJob(t, g)
	h.GH.NotPassing = true
	advance(t, h, j.ID)
	if last := g.texts[len(g.texts)-1]; !strings.Contains(last, "A yes can merge pull request #7 once its GitHub checks pass.") {
		t.Errorf("%q", last)
	}
}

// A browser check that was left out is said where the yes is asked for, on the pull request and next to the yes in the record.
func TestLeftOutChecksAreSaidWithTheYes(t *testing.T) {
	h := enginetest.New(t)
	passes(t, h, clean())
	h.Plan.Notes = []string{"Left out: the list stays: it could fail on a correct change.", "Left out: it counts: no page shows that."}
	j := ready(t, h)
	const says = "Browser check not run: the list stays: it could fail on a correct change; it counts: no page shows that."
	if j.Reason != "Checked and ready for your yes. "+says {
		t.Errorf("reason %q", j.Reason)
	}
	for _, line := range []string{"- Browser check not run: the list stays: it could fail on a correct change.\n",
		"- Browser check not run: it counts: no page shows that.\n"} {
		if !strings.Contains(h.GH.Body, line) {
			t.Errorf("pull request text:\n%s", h.GH.Body)
		}
	}
	// Kept through a stop and a resume.
	if _, err := h.Eng.Stop(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	j, err := h.Eng.Resume(ctx, j.ID)
	if err != nil || !strings.HasSuffix(j.Reason, says) {
		t.Fatalf("%v: %q", err, j.Reason)
	}
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes"); err != nil {
		t.Fatal(err)
	}
	ds, _ := h.Store.Decisions(ctx, j.ID)
	const recorded = "Browser checks not run when the yes was given: the list stays: it could fail on a correct change; it counts: no page shows that."
	if len(ds) != 2 || ds[0].Action != "not-run" || ds[0].Why != recorded || ds[0].Head != "head1ab" ||
		ds[1].Action != "approve" || ds[1].Why != "yes" {
		t.Errorf("record %+v", ds)
	}
}

// Right after a push an empty list of checks is no pass: not said to be one, and not approved.
func TestNoChecksYetIsNotReady(t *testing.T) {
	const starting = "Waiting for GitHub checks to start."
	for name, c := range map[string]struct {
		workflows bool
		after     time.Duration // how long after the push an empty list counts
	}{"no workflows": {false, time.Minute}, "workflows": {true, 5 * time.Minute}} {
		h := enginetest.New(t)
		now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		h.Eng.Now, h.Eng.Settle = func() time.Time { return now }, 0 // the real settle, one minute
		h.GH.NoChecks, h.GH.Workflows = true, c.workflows
		j := ready(t, h)
		if j.Reason != starting {
			t.Errorf("%s: stored %q", name, j.Reason)
		}
		start := now
		now = start.Add(c.after - time.Second)
		if reason, state := h.Eng.Ready(ctx, j); reason != starting || state != "pending" {
			t.Errorf("%s: %q (%s)", name, reason, state)
		}
		const refused = starting + " Say yes again once they start."
		j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes")
		if err == nil || err.Error() != refused || j.Reason != refused || len(h.GH.Approved)+len(h.GH.Merged) != 0 {
			t.Fatalf("%s: %v / %q / %v %v", name, err, j.Reason, h.GH.Approved, h.GH.Merged)
		}
		if ds, _ := h.Store.Decisions(ctx, j.ID); len(ds) != 0 {
			t.Errorf("%s: record %+v", name, ds)
		}
		now = start.Add(c.after)
		later := "Checked and ready for your yes."
		if c.workflows { // still offered, and it says that none reported
			later += " No GitHub checks reported on this version."
		}
		if reason, state := h.Eng.Ready(ctx, j); reason != later || state != "" {
			t.Errorf("%s later: %q (%s)", name, reason, state)
		}
		// Kept when the job is set to wait again, and said once.
		if _, err := h.Eng.Stop(ctx, j.ID); err != nil {
			t.Fatal(err)
		}
		if j, err = h.Eng.Resume(ctx, j.ID); err != nil || j.Reason != later {
			t.Fatalf("%s resumed: %v %q", name, err, j.Reason)
		}
		if reason, _ := h.Eng.Ready(ctx, j); reason != later {
			t.Errorf("%s resumed: %q", name, reason)
		}
		j, err = h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want(t, j, core.Merged, "")
	}
}

// Approve for me goes by the same rule.
func TestApproveForMeWaitsForChecksToStart(t *testing.T) {
	h := forMe(t)
	h.GH.NoChecks = true // the clock of forMe stands still, so GitHub never gets its time
	j := advance(t, h, start(t, h).ID)
	waits(t, h, j)
	if !strings.HasPrefix(j.Reason, "Waiting for GitHub checks to start. Approve for me did not merge it: ") {
		t.Errorf("%q", j.Reason)
	}
	h = forMe(t)
	h.GH.NoChecks, h.Eng.Now = true, nil // a running clock: past the settle there are none to wait for
	want(t, advance(t, h, start(t, h).ID), core.Merged, "")
}

func waiting(t *testing.T) (*enginetest.H, *core.Job) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.ChecksCalls = 0
	return h, j
}

// What was heard is kept for ChecksFresh, for the same version and the same state of the job.
func TestReadyAsksGitHubAgainOnlyWhenItHasTo(t *testing.T) {
	h, j := waiting(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h.Eng.Now, h.Eng.ChecksFresh = func() time.Time { return now }, 20*time.Second
	ask := func(what string, calls int) {
		t.Helper()
		h.Eng.Ready(ctx, j)
		if h.GH.ChecksCalls != calls {
			t.Fatalf("%s: asked %d times, want %d", what, h.GH.ChecksCalls, calls)
		}
	}
	ask("first", 1)
	ask("again", 1)
	now = now.Add(19 * time.Second)
	ask("still fresh", 1)
	now = now.Add(time.Second)
	ask("expired", 2)
	j.Head, j.Passed = "newer99", "newer99"
	ask("new head", 3)
	j.Updated = j.Updated.Add(time.Second)
	ask("the job changed", 4)
	done := *j
	done.State, done.Need = core.Merged, ""
	h.Eng.Ready(ctx, &done) // a finished job is forgotten
	ask("forgotten", 5)
}

// Two who ask at once share one question to GitHub.
func TestReadyAsksOnceForThoseAskingTogether(t *testing.T) {
	h, j := waiting(t)
	entered, release := make(chan struct{}), make(chan struct{})
	h.GH.NotPassing = true
	h.GH.OnChecks = func() {
		entered <- struct{}{}
		<-release
	}
	says := make(chan string)
	ask := func() {
		reason, _ := h.Eng.Ready(ctx, j)
		says <- reason
	}
	go ask()
	<-entered
	go ask()
	select {
	case <-entered:
		t.Fatal("asked twice")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	for range 2 {
		if got := <-says; got != "Waiting for GitHub checks to finish (2 running)." {
			t.Errorf("%q", got)
		}
	}
}

// The record of the yes says once for a version what had not run, and a history that cannot be read merges nothing.
func TestTheNotRunRecord(t *testing.T) {
	h := enginetest.New(t)
	h.Plan.Notes = []string{"Left out: a: why.", "Left out: a: why."}
	j := ready(t, h)
	h.Store.EventsErr = errors.New("disk")
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes"); err == nil || len(h.GH.Merged) != 0 {
		t.Fatalf("%v %v", err, h.GH.Merged)
	}
	h.Store.EventsErr = nil
	h.GH.MergeErr = errors.New("not now")
	for range 2 {
		if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes"); err == nil {
			t.Fatal("merged")
		}
	}
	ds, _ := h.Store.Decisions(ctx, j.ID)
	var got []string
	for _, d := range ds {
		if d.Action == "not-run" {
			got = append(got, d.Why)
		}
	}
	if len(got) != 1 || got[0] != "Browser checks not run when the yes was given: a: why." {
		t.Errorf("%q", got)
	}
}

// The ticket does not promise a merge for a version that is no longer the one checked.
func TestTicketAfterThePullRequestChanged(t *testing.T) {
	g := &ticketGH{}
	h, j := ticketJob(t, g)
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7}, nil
	}
	moved := &movedGH{ticketGH: g}
	h.Eng.GitHub = moved
	advance(t, h, j.ID)
	if last := g.texts[len(g.texts)-1]; !strings.Contains(last, "changed afterwards") || strings.Contains(last, "checks pass") {
		t.Errorf("%q", last)
	}
}

// movedGH sees a newer version whenever the checks are read.
type movedGH struct{ *ticketGH }

func (g *movedGH) Checks(context.Context, string, int) (core.Checks, error) {
	return core.Checks{Head: "newer99", Total: 1}, nil
}

// Workflows that never report on the version leave it to the person: the setting does not merge it, their yes does.
func TestApproveForMeLeavesSilentWorkflowsToYou(t *testing.T) {
	h := forMe(t)
	h.GH.NoChecks, h.GH.Workflows = true, true
	h.Eng.Now, h.Eng.ChecksWait = nil, time.Second // a running clock, long enough to outlast the five settles
	j := advance(t, h, start(t, h).ID)
	waits(t, h, j)
	const says = "Checked and ready for your yes. Approve for me did not merge it: its GitHub workflows never reported on this version. " +
		"No GitHub checks reported on this version."
	if reason, state := h.Eng.Ready(ctx, j); j.Reason != says || reason != says || state != "" {
		t.Errorf("stored %q, says %q (%s)", j.Reason, reason, state)
	}
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
}
