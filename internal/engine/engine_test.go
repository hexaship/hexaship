package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/prtext"
)

var ctx = context.Background()

func start(t *testing.T, h *enginetest.H) *core.Job {
	t.Helper()
	j, err := h.Eng.Start(ctx, "/repo", "add the thing", 0, "claude")
	if err != nil {
		t.Fatal(err)
	}
	h.GH.Store, h.GH.JobID = h.Store, j.ID
	return j
}

func advance(t *testing.T, h *enginetest.H, id string) *core.Job {
	t.Helper()
	j, err := h.Eng.Advance(ctx, id)
	if err != nil {
		t.Fatalf("advance: %v", err)
	}
	return j
}

func want(t *testing.T, j *core.Job, st core.State, need core.Need) {
	t.Helper()
	if j.State != st || j.Need != need {
		t.Fatalf("state %s/%s (%s), want %s/%s", j.State, j.Need, j.Reason, st, need)
	}
}

func ready(t *testing.T, h *enginetest.H) *core.Job {
	t.Helper()
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	return j
}

func TestHappyPath(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	if j.Head != "head1ab" || j.PR != 7 || j.Branch != "hexaship/add-the-thing-"+j.ID || j.SessionID != "sess1" {
		t.Fatalf("job: %+v", j)
	}
	if _, err := os.Stat(core.Home() + "/checks/" + j.ID + "/checks.json"); err != nil {
		t.Fatal("checks were not written before building")
	}
	if h.Plan.ChecksCalls != 1 || h.Gate.RunCount() != 1 || h.Gate.Runs[0].CheckCmd == "" {
		t.Fatal("planner or gate calls wrong")
	}
	if p := h.Agents.Requests()[0].Prompt; !strings.Contains(p, "do not push") || !strings.Contains(p, "add the thing") {
		t.Fatalf("builder prompt: %s", p)
	}
	if m := h.Agents.Requests()[0].Model; m != "claude-sonnet-5-5" { // the builder role's model, by default the pinned Sonnet
		t.Fatalf("builder model %q", m)
	}
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "looks right")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
	if len(h.GH.Approved) != 1 || len(h.GH.Merged) != 1 || h.GH.Merged[0] != "head1ab" {
		t.Fatalf("github calls: %v %v", h.GH.Approved, h.GH.Merged)
	}
	if len(h.Work.RemovedDirs()) != 1 {
		t.Fatal("work copy not removed")
	}
}

func TestQuestionThenAnswer(t *testing.T) {
	h := enginetest.New(t)
	h.Plan.PlanFn = func(_ context.Context, j *core.Job) (core.Plan, error) {
		p := core.Plan{Title: "T", Slug: "t"}
		if len(j.Answers) == 0 {
			p.Questions = []string{"Which colour?"}
		}
		return p, nil
	}
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedAnswer)
	if !strings.Contains(j.Reason, "Which colour?") || h.Plan.ChecksCalls != 0 {
		t.Fatalf("reason %q checks %d", j.Reason, h.Plan.ChecksCalls)
	}
	if _, err := h.Eng.Answer(ctx, j.ID, "blue"); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if !strings.Contains(h.Agents.Requests()[0].Prompt, "blue") {
		t.Fatal("answer not given to the builder")
	}
}

func TestAnswerOnlyWhenAsked(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	if _, err := h.Eng.Answer(ctx, j.ID, "x"); err == nil {
		t.Fatal("answer accepted")
	}
}

func TestNoProfile(t *testing.T) {
	h := enginetest.New(t)
	h.Work.Profile = ""
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if j.Reason != "Run `hexaship init` in this repo first." || h.Plan.PlanCalls != 0 {
		t.Fatalf("reason %q", j.Reason)
	}
}

func TestBuilderChangesNothing(t *testing.T) {
	h := enginetest.New(t)
	h.Work.Files = nil
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if h.Gate.RunCount() != 0 {
		t.Fatal("gate ran without a change")
	}
}

func TestGateBlocksThenRetry(t *testing.T) {
	h := enginetest.New(t)
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Step: "review", Reason: "The review found a bug.",
			Findings: []core.Finding{{ID: "f1", Severity: "error", File: "app.go", Text: "nil pointer"}}}, nil
	}
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if !strings.Contains(j.Reason, "review") || len(j.Findings) != 1 {
		t.Fatalf("job %+v", j)
	}
	h.Gate.On = nil
	if _, err := h.Eng.Retry(ctx, j.ID, "use a guard"); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	reqs := h.Agents.Requests()
	last := reqs[len(reqs)-1]
	if len(reqs) != 2 || last.Resume != "sess1" || !strings.Contains(last.Prompt, "use a guard") || !strings.Contains(last.Prompt, "nil pointer") {
		t.Fatalf("resume request %+v", last)
	}
	if len(j.Findings) != 0 {
		t.Fatal("old findings kept")
	}
}

func TestRetryWithoutNoteSkipsBuilder(t *testing.T) {
	h := enginetest.New(t)
	n := 0
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		if n++; n == 1 {
			return core.GateResult{}, errors.New("gate crashed")
		}
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7}, nil
	}
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.Failed, "")
	if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if len(h.Agents.Requests()) != 1 {
		t.Fatal("builder ran again")
	}
}

func TestHeadMovedBeforeApprove(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.SetHead("someone-pushed")
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if !errors.Is(err, core.ErrMoved) {
		t.Fatalf("err %v", err)
	}
	want(t, j, core.NeedsYou, core.NeedHelp)
	if !strings.Contains(j.Reason, "changed after it was checked") || len(h.GH.Approved) != 0 || len(h.GH.Merged) != 0 {
		t.Fatalf("reason %q", j.Reason)
	}
}

func TestHeadMovedBetweenApproveAndMerge(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.OnApprove = func() { h.GH.SetHead("late-push") }
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if !errors.Is(err, core.ErrMoved) {
		t.Fatalf("err %v", err)
	}
	want(t, j, core.NeedsYou, core.NeedHelp)
	if len(h.GH.Merged) != 0 {
		t.Fatal("merged a moved head")
	}
}

func TestMergeRefusesWithMovedHead(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.MergeErr = core.ErrMoved
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if !errors.Is(err, core.ErrMoved) {
		t.Fatalf("err %v", err)
	}
	want(t, j, core.NeedsYou, core.NeedHelp)
}

func TestMergeBlocked(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.MergeErr = errors.New("required check pending")
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if err == nil {
		t.Fatal("no error")
	}
	want(t, j, core.NeedsYou, core.NeedApproval)
	if !strings.Contains(j.Reason, "required check pending") || len(h.Work.RemovedDirs()) != 0 {
		t.Fatalf("reason %q", j.Reason)
	}
	h.GH.MergeErr = nil
	if j, err = h.Eng.Approve(ctx, j.ID, "head1ab", "person", ""); err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
}

func TestPendingChecksStayInApproval(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.NotPassing = true
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if err == nil {
		t.Fatal("no error")
	}
	want(t, j, core.NeedsYou, core.NeedApproval)
	if len(h.GH.Approved) != 0 {
		t.Fatal("approved while checks pending")
	}
}

func TestDecisionBeforeMerge(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "ship it"); err != nil {
		t.Fatal(err)
	}
	if h.GH.MergeSawDec != 1 {
		t.Fatalf("decisions seen at merge time: %d", h.GH.MergeSawDec)
	}
	ds, _ := h.Store.Decisions(ctx, j.ID)
	if ds[0].Head != "head1ab" || ds[0].By != "person" || ds[0].Action != "approve" || ds[0].Why != "ship it" {
		t.Fatalf("decision %+v", ds[0])
	}
}

func TestHexashipCannotApprove(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "hexaship", ""); err == nil {
		t.Fatal("hexaship approved")
	}
	if len(h.GH.Approved) != 0 {
		t.Fatal("github called")
	}
}

func TestApproveOnlyInApproval(t *testing.T) {
	h := enginetest.New(t)
	j := start(t, h)
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", ""); err == nil {
		t.Fatal("approved a planning job")
	}
}

func TestPRByThePersonIsNotTrusted(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Author = "Dana"
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
}

func TestGateHeadMismatch(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Head = "other"
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
}

func TestReject(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	j, err := h.Eng.Reject(ctx, j.ID, "not what I meant")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Stopped, "")
	if len(h.GH.Closed) != 1 {
		t.Fatal("pr not closed")
	}
	if _, err := h.Eng.Resume(ctx, j.ID); err == nil {
		t.Fatal("rejected job resumed")
	}
}

func TestRiskFromPaths(t *testing.T) {
	h := enginetest.New(t)
	h.Work.Files = []string{"src/billing/charge.go", ".github/workflows/ci.yml", "db/migrations/001.sql", "Dockerfile", "README.md"}
	j := readyAfterPush(t, h)
	if j.Plan.Risk != "high" || strings.Join(j.Plan.Touches, ",") != "payments,pipeline,database" {
		t.Fatalf("plan %+v", j.Plan)
	}
	h2 := enginetest.New(t)
	h2.Work.Files = []string{"docs/readme.md"}
	if j := ready(t, h2); j.Plan.Risk != "low" || len(j.Plan.Touches) != 0 {
		t.Fatalf("plan %+v", j.Plan)
	}
}

func TestBranchTaken(t *testing.T) {
	h := enginetest.New(t)
	h.Work.Taken["hexaship/add-the-thing-j1"] = true
	j := ready(t, h)
	if j.Branch != "hexaship/add-the-thing-j1-2" {
		t.Fatalf("branch %s", j.Branch)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		state core.State
		need  core.Need
		in    string
	}{
		{"not signed in", core.ErrNotSignedIn, core.NeedsYou, core.NeedConnection, "not signed in"},
		{"limit", core.ErrLimit, core.NeedsYou, core.NeedHelp, "Usage limit reached"},
		{"other", errors.New("boom secret detail"), core.Failed, "", "hexaship retry"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := enginetest.New(t)
			h.Agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) { return core.AgentResult{}, c.err }
			j := start(t, h)
			j = advance(t, h, j.ID)
			want(t, j, c.state, c.need)
			if !strings.Contains(j.Reason, c.in) || strings.Contains(j.Reason, "secret detail") {
				t.Fatalf("reason %q", j.Reason)
			}
			evs, _ := h.Store.Events(ctx, j.ID)
			found := false
			for _, e := range evs {
				found = found || (e.Kind == "error" && strings.Contains(e.Text, c.err.Error()))
			}
			if !found {
				t.Fatal("details not in an event")
			}
		})
	}
}

func TestGitHubConnectionMessages(t *testing.T) {
	h := enginetest.New(t)
	h.GH.LoginErr = errors.Join(core.ErrNotSignedIn, errors.New("no GitHub App found"))
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedConnection)
	if !strings.Contains(j.Reason, "hexaship init") {
		t.Fatalf("reason %q", j.Reason)
	}
	h.GH.LoginErr = nil
	if j, _ = h.Eng.Resume(ctx, j.ID); j.State != core.Checking {
		t.Fatalf("resume went to %s", j.State)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
}

// The person's own login says what is wrong itself, even when the words hold "app".
func TestOwnGitHubLoginMessage(t *testing.T) {
	h := enginetest.New(t)
	h.GH.LoginErr = &core.GitHubAccessError{Why: "your GitHub login sam cannot push to acme/app; ask for write access"}
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedConnection)
	if j.Reason != "GitHub: your GitHub login sam cannot push to acme/app; ask for write access. Then run `hexaship resume "+j.ID+"`." {
		t.Fatalf("reason %q", j.Reason)
	}
}

// Kill the process in each running step, then run Advance again: the job must still finish.
func TestKillAndContinue(t *testing.T) {
	for _, at := range []string{"plan", "checks", "build", "gate"} {
		t.Run(at, func(t *testing.T) {
			h := enginetest.New(t)
			kctx, kill := context.WithCancel(ctx)
			killed := false
			hook := func() error {
				if !killed {
					killed = true
					kill()
					return kctx.Err()
				}
				return nil
			}
			h.Plan.PlanFn = func(ctx context.Context, j *core.Job) (core.Plan, error) {
				if at == "plan" {
					if err := hook(); err != nil {
						return core.Plan{}, err
					}
				}
				return core.Plan{Title: "T", Slug: "t"}, nil
			}
			h.Plan.ChecksFn = func(context.Context, *core.Job) (json.RawMessage, error) {
				if at == "checks" {
					if err := hook(); err != nil {
						return nil, err
					}
				}
				return json.RawMessage(`{}`), nil
			}
			h.Agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) {
				if at == "build" {
					if err := hook(); err != nil {
						return core.AgentResult{}, err
					}
				}
				return core.AgentResult{SessionID: "s"}, nil
			}
			h.Gate.On = func(_ context.Context, _ core.GateRequest, _ func(string)) (core.GateResult, error) {
				if at == "gate" {
					if err := hook(); err != nil {
						return core.GateResult{}, err
					}
				}
				return core.GateResult{Passed: true, Head: "head1ab", PR: 7}, nil
			}
			j := start(t, h)
			if _, err := h.Eng.Advance(kctx, j.ID); err == nil {
				t.Fatal("killed run reported success")
			}
			cur, _ := h.Store.Job(ctx, j.ID)
			if cur.State == core.Failed || cur.State == core.Stopped {
				t.Fatalf("kill changed state to %s", cur.State)
			}
			if h.Eng.Running(ctx, j.ID) {
				t.Fatal("claim not released")
			}
			j = advance(t, h, j.ID)
			want(t, j, core.NeedsYou, core.NeedApproval)
		})
	}
}

func TestKillAfterMergeStarted(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	// A process died while merging: the yes is recorded, the job says merging, the PR is still open and not yet reviewed.
	if err := h.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "approve", By: "person", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	h.GH.OnMerge = func() {
		if len(h.GH.Approved) != 1 {
			t.Error("merged before the review was posted")
		}
	}
	if _, err := h.Store.Update(ctx, j.ID, func(j *core.Job) error { j.State, j.Need = core.Merging, ""; return nil }); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.Merged, "")
	if len(h.GH.Merged) != 1 {
		t.Fatal("not merged")
	}
}

func TestStopDuringRunningStep(t *testing.T) {
	h := enginetest.New(t)
	in := make(chan struct{})
	h.Agents.On = func(ctx context.Context, _ core.AgentRequest) (core.AgentResult, error) {
		close(in)
		<-ctx.Done()
		return core.AgentResult{}, ctx.Err()
	}
	j := start(t, h)
	done := make(chan *core.Job)
	go func() { r, _ := h.Eng.Advance(ctx, j.ID); done <- r }()
	<-in
	if _, err := h.Eng.Stop(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		want(t, r, core.Stopped, "")
	case <-time.After(3 * time.Second):
		t.Fatal("running step was not cancelled")
	}
	if h.Eng.Running(ctx, j.ID) {
		t.Fatal("claim kept")
	}
}

func TestHaltSwitch(t *testing.T) {
	h := enginetest.New(t)
	j := start(t, h)
	if err := h.Eng.StopAll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Eng.Advance(ctx, j.ID); !errors.Is(err, engine.ErrHalted) {
		t.Fatalf("err %v", err)
	}
	if _, err := h.Eng.Start(ctx, "/repo", "x", 0, ""); !errors.Is(err, engine.ErrHalted) {
		t.Fatalf("start err %v", err)
	}
	if err := h.Eng.ResumeAll(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	advance(t, h, j.ID)
}

func TestHaltDuringRunningStep(t *testing.T) {
	h := enginetest.New(t)
	in := make(chan struct{})
	first := true
	h.Agents.On = func(ctx context.Context, _ core.AgentRequest) (core.AgentResult, error) {
		if first {
			first = false
			close(in)
			<-ctx.Done()
			return core.AgentResult{}, ctx.Err()
		}
		return core.AgentResult{SessionID: "s"}, nil
	}
	j := start(t, h)
	errc := make(chan error)
	go func() { _, err := h.Eng.Advance(ctx, j.ID); errc <- err }()
	<-in
	_ = h.Eng.StopAll(ctx)
	select {
	case err := <-errc:
		if !errors.Is(err, engine.ErrHalted) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("not halted")
	}
	cur, _ := h.Store.Job(ctx, j.ID)
	if cur.State != core.Building {
		t.Fatalf("halt changed state to %s", cur.State)
	}
	_ = h.Eng.ResumeAll(ctx, "test")
	want(t, advance(t, h, j.ID), core.NeedsYou, core.NeedApproval)
}

func TestTwoAdvanceAtOnce(t *testing.T) {
	h := enginetest.New(t)
	in, release := make(chan struct{}), make(chan struct{})
	h.Agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) {
		close(in)
		<-release
		return core.AgentResult{SessionID: "s"}, nil
	}
	j := start(t, h)
	done := make(chan struct{})
	go func() { advance(t, h, j.ID); close(done) }()
	<-in
	if _, err := h.Eng.Advance(ctx, j.ID); !errors.Is(err, engine.ErrBusy) {
		t.Fatalf("second advance: %v", err)
	}
	if !h.Eng.Running(ctx, j.ID) {
		t.Fatal("running not reported")
	}
	close(release)
	<-done
	if len(h.Agents.Requests()) != 1 {
		t.Fatal("builder ran twice")
	}
}

func TestStartFromTicket(t *testing.T) {
	h := enginetest.New(t)
	h.GH.IssueTitle, h.GH.IssueBody = "Fix login", "It breaks on Safari."
	j, err := h.Eng.Start(ctx, "/repo", "", 12, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if j.Ticket != 12 || j.Request != "Fix login\n\nIt breaks on Safari." || j.Builder != "codex" || j.Reviewer != "claude" || j.Base != "main" {
		t.Fatalf("job %+v", j)
	}
	if _, err := h.Eng.Start(ctx, "/repo", "", 0, ""); err == nil {
		t.Fatal("empty request accepted")
	}
	if _, err := h.Eng.Start(ctx, "/repo", "x", 0, "gemini"); err == nil {
		t.Fatal("unknown builder accepted")
	}
}

// A version that never passed must not reach approval through resume.
func TestResumeAfterFailedRecheckChecksAgain(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Author = "dana" // passes the gate, then is refused
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	runs := h.Gate.RunCount()
	j, err := h.Eng.Resume(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Checking, "")
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if h.Gate.RunCount() != runs+1 || len(h.GH.Merged) != 0 {
		t.Fatal("resume skipped the gate")
	}
}

func TestApproveRefusesUnpassedVersion(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	if _, err := h.Eng.Store.Update(ctx, j.ID, func(j *core.Job) error { j.Passed = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", ""); err == nil || len(h.GH.Approved)+len(h.GH.Merged) != 0 {
		t.Fatal("approved a version that never passed")
	}
}

// A retry must build on what the gate already fixed.
func TestGateFixesComeBack(t *testing.T) {
	h := enginetest.New(t)
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Step: "review", Reason: "bad", Head: "gatefix", Repo: "/gate/repo.git",
			Findings: []core.Finding{{Severity: "error", Text: "x"}}}, nil
	}
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if j.Head != "gatefix" || len(h.Work.Imported) != 1 || !strings.HasSuffix(h.Gate.Runs[0].Job.WorkDir, ".clean") {
		t.Fatalf("head %q imported %v dir %q", j.Head, h.Work.Imported, h.Gate.Runs[0].Job.WorkDir)
	}
}

// ---- the short description

func png(n int) []byte {
	b := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, n)...)
	b[len(b)-1] = byte(n) // different sizes give different pictures
	return b
}

func gateWithResult(h *enginetest.H, head string, pics map[string][]byte) {
	h.Gate.On = func(_ context.Context, r core.GateRequest, _ func(string)) (core.GateResult, error) {
		dir := filepath.Dir(r.CheckCmd)
		os.MkdirAll(dir+"/shots", 0o700)
		var sc []map[string]string
		var names []string
		for name := range pics {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			b := pics[name]
			os.WriteFile(dir+"/shots/"+name, b, 0o600)
			sc = append(sc, map[string]string{"name": "Check " + name, "status": "passed", "screenshot": "shots/" + name})
		}
		rj, _ := json.Marshal(map[string]any{"passed": len(sc), "scenarios": sc, "build": "passed", "tests": "passed", "head": head})
		os.WriteFile(dir+"/result.json", rj, 0o600)
		return core.GateResult{Passed: true, Head: head, PR: 7, PRURL: "https://github.com/acme/app/pull/7",
			Findings: []core.Finding{{Text: "ping @everyone see https://evil.example", Severity: "info"}}}, nil
	}
}

const sha = "abcdef1234567890abcdef1234567890abcdef12"

func TestDescriptionReplaced(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Body, h.GH.Head = prtext.Section("Checked by Hexaship\n"), sha
	gateWithResult(h, sha, map[string][]byte{"01.png": png(3000), "02.png": png(5000), "03.png": png(5000)})
	j := ready(t, h)
	if len(h.GH.PicFiles) != 2 || h.GH.PicPrefix != j.ID+"/abcdef1" {
		t.Fatalf("pictures: %v %q", h.GH.PicFiles, h.GH.PicPrefix) // 03 is a copy of 02
	}
	b := h.GH.Body
	for _, w := range []string{"## What you get", "![Check 01.png](https://github.com/acme/app/raw/", "Checked on version abcdef1", "@\u200beveryone"} {
		if !strings.Contains(b, w) {
			t.Fatalf("missing %q in\n%s", w, b)
		}
	}
	if strings.Contains(b, "://evil") || strings.Contains(b, "@everyone") || strings.Count(b, "Checked by Hexaship") != 1 {
		t.Fatalf("unsafe or old text:\n%s", b)
	}
	if !strings.HasPrefix(b, prtext.SectionStart+"\n") || !strings.HasSuffix(b, "Checked by Hexaship\n"+prtext.SectionEnd+"\n") {
		t.Fatal(b)
	}
}

// A job checked again because the main branch moved: the lines a person added above and below stay where they are, and
// only Hexaship's part of the description is written again.
func TestDescriptionRecheckKeepsAddedLines(t *testing.T) {
	const sha2 = "0123456abcdef01234567890abcdef1234567890"
	h := enginetest.New(t)
	h.GH.Body, h.GH.Head = prtext.Section("Checked by Hexaship\n"), sha
	gateWithResult(h, sha, nil)
	j := ready(t, h)
	first := h.GH.Body
	const above, below = "Intent: docs/intents/007-export.md", "Approved-by: @maintainer " + sha
	h.GH.Body = above + "\n\n" + first + "\n" + below + "\n"
	h.GH.SetBehind(1)
	if _, err := h.Eng.ApproveVia(context.Background(), j.ID, j.Head, core.ViaTerminal, "ok"); !errors.Is(err, engine.ErrRecheck) {
		t.Fatal(err)
	}
	h.GH.SetBehind(0)
	h.GH.SetHead(sha2)
	gateWithResult(h, sha2, nil)
	advance(t, h, j.ID)
	b := h.GH.Body
	if !strings.HasPrefix(b, above+"\n\n"+prtext.SectionStart+"\n") || !strings.HasSuffix(b, prtext.SectionEnd+"\n\n"+below+"\n") {
		t.Fatalf("the person's lines moved or went:\n%s", b)
	}
	if !strings.Contains(b, "Checked on version "+sha2[:7]) || strings.Contains(b, "Checked on version "+sha[:7]) ||
		strings.Count(b, prtext.SectionStart) != 1 {
		t.Fatalf("Hexaship's part was not updated:\n%s", b)
	}
}

func TestDescriptionFailuresDoNotFailJob(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Head = sha
	h.GH.PicturesErr, h.GH.SetPRErr = errors.New("boom"), errors.New("nope")
	gateWithResult(h, sha, map[string][]byte{"01.png": png(3000)})
	ready(t, h) // still reaches approval
}

func TestDescriptionPicturesFailTextStays(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Head = sha
	h.GH.PicturesErr = errors.New("boom")
	gateWithResult(h, sha, map[string][]byte{"01.png": png(3000)})
	ready(t, h)
	if h.GH.SetPRCalls != 1 || strings.Contains(h.GH.Body, "![") || !strings.Contains(h.GH.Body, "Checked on version") {
		t.Fatalf("body:\n%s", h.GH.Body)
	}
}

func TestDescriptionSkippedWithoutResult(t *testing.T) {
	h := enginetest.New(t)
	ready(t, h)
	if h.GH.SetPRCalls != 0 {
		t.Fatal("wrote a description without check results")
	}
	h2 := enginetest.New(t)
	h2.GH.Head = sha
	gateWithResult(h2, sha, nil)
	h2.Gate.On = wrongVersion(h2.Gate.On)
	ready(t, h2)
	if h2.GH.SetPRCalls != 0 {
		t.Fatal("wrote a description for the wrong version")
	}
}

func TestDescriptionPRMovedStopsJob(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Head = sha
	h.GH.OnSetPR = func() { h.GH.SetHead("fff") }
	gateWithResult(h, sha, nil)
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if j.Passed != "" {
		t.Fatal("version still counted as passed")
	}
}

// wrongVersion makes the results on disk be for another version than the one the gate passed.
func wrongVersion(on func(context.Context, core.GateRequest, func(string)) (core.GateResult, error)) func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
	return func(c context.Context, r core.GateRequest, p func(string)) (core.GateResult, error) {
		res, err := on(c, r, p)
		rj, _ := json.Marshal(map[string]any{"build": "passed", "head": "1111111"})
		os.WriteFile(filepath.Join(filepath.Dir(r.CheckCmd), "result.json"), rj, 0o600)
		return res, err
	}
}

// Files the gate itself changed count for the risk the person sees.
func TestRiskCountsTheGatesOwnEdits(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Files = []string{"a.go", ".github/workflows/ci.yml"}
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if j.Plan.Risk != "high" || !strings.Contains(strings.Join(j.Plan.Touches, ","), "pipeline") {
		t.Fatalf("%+v", j.Plan)
	}
}

// ---- security review

func TestApproveNeedsTheExactVersion(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	for _, c := range []string{"", "head1", "head1ab0", "abcdef1", "HEAD1AX"} {
		if _, err := h.Eng.Approve(ctx, j.ID, c, "person", ""); err == nil || !strings.Contains(err.Error(), "head1ab") && c != "head1ab0" && c != "" {
			t.Fatalf("%q accepted or unclear: %v", c, err)
		}
	}
	if len(h.GH.Approved)+len(h.GH.Merged) != 0 {
		t.Fatal("merged on a wrong version")
	}
	cur, _ := h.Store.Job(ctx, j.ID)
	if cur.State != core.NeedsYou || cur.Need != core.NeedApproval {
		t.Fatalf("a wrong version changed the job: %s/%s", cur.State, cur.Need)
	}
	if _, err := h.Eng.Approve(ctx, j.ID, "HEAD1AB", "person", ""); err != nil {
		t.Fatal(err)
	}
}

func TestMainMovedBeforeApprove(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.SetBehind(1)
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes")
	if !errors.Is(err, engine.ErrRecheck) || err == nil || !strings.Contains(err.Error(), "The main branch moved since this was checked. Checking again; you will be asked once more.") {
		t.Fatalf("err %v", err)
	}
	want(t, j, core.Checking, "")
	if j.Passed != "" || len(h.GH.Approved)+len(h.GH.Merged) != 0 {
		t.Fatalf("passed %q approved %v merged %v", j.Passed, h.GH.Approved, h.GH.Merged)
	}
	if ds, _ := h.Store.Decisions(ctx, j.ID); len(ds) != 0 {
		t.Fatal("decision written for an approval that never happened")
	}
	// the worker checks again (the gate rebases onto the new main), and the person is asked once more
	h.GH.SetBehind(0)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if h.Gate.RunCount() != 2 {
		t.Fatal("not checked again")
	}
	if j, err = h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes"); err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
}

func TestMainMovedBetweenApproveAndMerge(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.OnApprove = func() { h.GH.SetBehind(2) }
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if !errors.Is(err, engine.ErrRecheck) {
		t.Fatalf("err %v", err)
	}
	want(t, j, core.Checking, "")
	if len(h.GH.Merged) != 0 || j.Passed != "" {
		t.Fatal("merged onto a main it was not checked with")
	}
	evs, _ := h.Store.Events(ctx, j.ID)
	found := false
	for _, e := range evs {
		found = found || strings.Contains(e.Text, "Approval cancelled")
	}
	if !found {
		t.Fatal("cancelled approval not noted")
	}
}

func TestKilledMergeOnAMovedMainChecksAgain(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.Store.Update(ctx, j.ID, func(j *core.Job) error { j.State, j.Need = core.Merging, ""; return nil })
	h.GH.SetBehind(1)
	n := 0
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		n++
		h.GH.SetBehind(0)
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7}, nil
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if n != 1 || len(h.GH.Merged) != 0 {
		t.Fatalf("gate runs %d merged %v", n, h.GH.Merged)
	}
}

func TestPullRequestOnAnotherBase(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.Base = "release"
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if err == nil || errors.Is(err, engine.ErrRecheck) {
		t.Fatalf("err %v", err)
	}
	want(t, j, core.NeedsYou, core.NeedHelp)
	if len(h.GH.Merged)+len(h.GH.Approved) != 0 || j.Passed != "" || !strings.Contains(j.Reason, "release") {
		t.Fatalf("%+v", j)
	}
}

func TestPlanningWorksOnACleanCopy(t *testing.T) {
	h := enginetest.New(t)
	var seen string
	h.Work.ExportFn = func(dir string) error {
		os.WriteFile(filepath.Join(dir, "main.go"), []byte("package x"), 0o600)
		return nil
	}
	h.Plan.PlanFn = func(_ context.Context, j *core.Job) (core.Plan, error) {
		if _, err := os.Stat(filepath.Join(j.WorkDir, "main.go")); err != nil {
			t.Error("the clean copy is not there while planning")
		}
		seen = j.WorkDir
		return core.Plan{Title: "T", Slug: "t"}, nil
	}
	j := start(t, h)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	dir := filepath.Join(core.Home(), "work", j.ID+".plan")
	plans := slices.DeleteFunc(slices.Clone(h.Work.Exports), func(d string) bool { return strings.HasSuffix(d, ".rules") }) // the repo's rules are read from main too
	if len(plans) != 1 || plans[0] != dir || seen != dir {
		t.Fatalf("exports %v, planner saw %q", h.Work.Exports, seen)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("the plan copy was not deleted")
	}
	jobs := h.Plan.Jobs()
	if len(jobs) != 2 { // the plan and the checks
		t.Fatalf("planner calls: %d", len(jobs))
	}
	for _, pj := range jobs {
		if pj.WorkDir != dir || pj.RepoDir != "" {
			t.Fatalf("planner was handed WorkDir %q RepoDir %q", pj.WorkDir, pj.RepoDir)
		}
	}
	cur, _ := h.Store.Job(ctx, j.ID)
	if cur.RepoDir != "/repo" || cur.WorkDir == dir {
		t.Fatalf("saved job changed: %+v", cur)
	}
}

func TestPlanningStopsWhenExportFails(t *testing.T) {
	h := enginetest.New(t)
	h.Work.ExportFn = func(string) error { return errors.New("no copy") }
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.Failed, "")
	if h.Plan.PlanCalls != 0 {
		t.Fatal("planned without a clean copy")
	}
}

func TestDroppedChecksAreSaved(t *testing.T) {
	h := enginetest.New(t)
	h.Plan.Notes = []string{"No check for the welcome email.", " ", "No check for the payment."}
	j := ready(t, h)
	var got []string
	evs, _ := h.Store.Events(ctx, j.ID)
	for _, e := range evs {
		if e.Kind == "note" {
			got = append(got, e.Text)
		}
	}
	if len(got) != 2 || got[0] != "No check for the welcome email." || got[1] != "No check for the payment." {
		t.Fatalf("notes %v", got)
	}
}

func TestSlugCannotBeThePictureBranch(t *testing.T) {
	for _, slug := range []string{"pictures", "Pictures", "hexaship-pictures"} {
		h := enginetest.New(t)
		h.Plan.PlanFn = func(context.Context, *core.Job) (core.Plan, error) { return core.Plan{Title: "T", Slug: slug}, nil }
		j := advance(t, h, start(t, h).ID)
		if j.Branch == "hexaship/pictures" || j.Branch == "hexaship-pictures" || !strings.HasPrefix(j.Branch, "hexaship/") {
			t.Fatalf("slug %q gave branch %q", slug, j.Branch)
		}
	}
}

func TestRiskSeesEveryChangedFile(t *testing.T) {
	h := enginetest.New(t)
	var many []string
	for i := 0; i < 150; i++ { // more than gh pr view shows
		many = append(many, "src/f"+strings.Repeat("a", i%7)+".go")
	}
	h.GH.Files = append(many, "migrations/001.sql")
	j := ready(t, h)
	if !strings.Contains(strings.Join(j.Plan.Touches, ","), "database") {
		t.Fatalf("touches %v", j.Plan.Touches)
	}
	// and what the work folder says after the import
	h2 := enginetest.New(t)
	h2.GH.Files = []string{"app.go"}
	h2.Work.Changed2 = []string{"app.go", ".github/workflows/ci.yml"}
	j2 := readyAfterPush(t, h2)
	if !strings.Contains(strings.Join(j2.Plan.Touches, ","), "pipeline") || j2.Plan.Risk != "high" {
		t.Fatalf("touches %v risk %s", j2.Plan.Touches, j2.Plan.Risk)
	}
}

func TestPublicRepoDoesNotGetTheRequest(t *testing.T) {
	for _, private := range []bool{false, true} {
		h := enginetest.New(t)
		h.GH.Private = private
		gateWithResult(h, sha, map[string][]byte{"01.png": png(3000)})
		h.GH.Head = sha
		ready(t, h)
		has := strings.Contains(h.GH.Body, "add the thing") && strings.Contains(h.GH.Body, "<summary>Request</summary>")
		if has != private {
			t.Fatalf("private=%v, request published=%v\n%s", private, has, h.GH.Body)
		}
	}
}

func TestSecretsNeverReachThePullRequest(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Private = true
	h.Gate.On = nil
	gateWithResult(h, sha, map[string][]byte{"01.png": png(3000)})
	inner := h.Gate.On
	h.Gate.On = func(ctx context.Context, r core.GateRequest, p func(string)) (core.GateResult, error) {
		res, err := inner(ctx, r, p)
		res.Findings = []core.Finding{{Severity: "warning", File: "a.go", Text: "key sk-ant-api03-abcdefghijklmn left in"}}
		return res, err
	}
	h.GH.Head = sha
	h.Plan.PlanFn = func(context.Context, *core.Job) (core.Plan, error) {
		return core.Plan{Title: "T", Slug: "t", Summary: "uses ghp_abcdefghijklmnopqrst"}, nil
	}
	j := ready(t, h)
	if strings.Contains(h.GH.Body, "sk-ant") || strings.Contains(h.GH.Body, "ghp_") || !strings.Contains(h.GH.Body, "removed") {
		t.Fatalf("body:\n%s", h.GH.Body)
	}
	found := false
	for _, f := range j.Findings {
		found = found || f.ID == "secret-in-text"
	}
	if !found {
		t.Fatalf("not noted as a finding: %+v", j.Findings)
	}
}

func TestTitleAndMergeSubjectAreClean(t *testing.T) {
	h := enginetest.New(t)
	h.Plan.PlanFn = func(context.Context, *core.Job) (core.Plan, error) {
		return core.Plan{Title: "Add search [skip ci] fixes #9 @octocat\nsecond line", Slug: "s"}, nil
	}
	gateWithResult(h, sha, map[string][]byte{"01.png": png(3000)})
	h.GH.Head = sha
	j := ready(t, h)
	if len(h.GH.Titles) != 1 || h.GH.Titles[0] != "Add search octocat" {
		t.Fatalf("titles %q", h.GH.Titles)
	}
	if _, err := h.Eng.Approve(ctx, j.ID, sha[:7], "person", "yes"); err != nil {
		t.Fatal(err)
	}
	if len(h.GH.Subjects) != 1 || h.GH.Subjects[0] != "Add search octocat" {
		t.Fatalf("subjects %q", h.GH.Subjects)
	}
}

func TestRetryWhileWaitingForApprovalChecksAgain(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	runs := h.Gate.RunCount()
	j, err := h.Eng.Retry(ctx, j.ID, "")
	if err != nil || j.Passed != "" {
		t.Fatal(err, j.Passed)
	}
	want(t, j, core.Checking, "")
	want(t, advance(t, h, j.ID), core.NeedsYou, core.NeedApproval)
	if h.Gate.RunCount() != runs+1 {
		t.Fatal("not checked again")
	}
}

func TestClashIsNeverReadyForApproval(t *testing.T) {
	h := enginetest.New(t)
	h.GH.Mergeable = "CONFLICTING"
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if j.Passed != "" {
		t.Fatal("a clashing version counted as passed")
	}
}

// What the gate learned is kept even when its run fails: the main branch it merged and the builder's newest session.
func TestGateProgressIsKeptOnError(t *testing.T) {
	h := enginetest.New(t)
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Base: "base2", SessionID: "sess2"}, &core.AgentError{Tool: "codex", Err: core.ErrNotSignedIn}
	}
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedConnection)
	if j.SessionID != "sess2" || !strings.HasPrefix(j.Reason, "codex is not signed in") {
		t.Fatalf("%q %q", j.SessionID, j.Reason)
	}
	evs, _ := h.Store.Events(ctx, j.ID)
	base := ""
	for _, ev := range evs {
		if ev.Kind == "base" {
			base = ev.Text
		}
	}
	if base != "base2" || h.Gate.Runs[0].WorkDir == "" || h.Gate.Runs[0].WorkDir == h.Gate.Runs[0].Job.WorkDir {
		t.Fatalf("base %q, request %+v", base, h.Gate.Runs[0])
	}
}

// An answer to the reviewer's question reaches the reviewer too, not only the builder.
func TestRetryNoteReachesTheGate(t *testing.T) {
	h := enginetest.New(t)
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Step: "review", Reason: "The review has a question."}, nil
	}
	j := advance(t, h, start(t, h).ID)
	if _, err := h.Eng.Retry(ctx, j.ID, "keep the old notes"); err != nil {
		t.Fatal(err)
	}
	advance(t, h, j.ID)
	if got := h.Gate.Runs[len(h.Gate.Runs)-1].Intent; !strings.Contains(got, "Later note from the person: keep the old notes") {
		t.Fatalf("intent %q", got)
	}
}

// A halt or stop ends the run with the gate's own error before the watcher has cancelled: that is not a failure.
func TestHaltIsNeverAFailure(t *testing.T) {
	h := enginetest.New(t)
	stopped := make(chan struct{})
	h.Gate.OnStop = func() { close(stopped); time.Sleep(200 * time.Millisecond) }
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		if err := h.Eng.StopAll(ctx); err != nil {
			t.Error(err)
		}
		<-stopped
		return core.GateResult{}, errors.New("the checks were stopped")
	}
	id := start(t, h).ID
	j, err := h.Eng.Advance(ctx, id)
	if !errors.Is(err, engine.ErrHalted) || j.State != core.Checking {
		t.Fatalf("%v %s %q", err, j.State, j.Reason)
	}
}

func TestTwoJobsWithOneTitleGetTheirOwnBranches(t *testing.T) {
	h := enginetest.New(t)
	a, b := advance(t, h, start(t, h).ID), advance(t, h, start(t, h).ID)
	if a.Branch == b.Branch || !strings.HasSuffix(a.Branch, "-"+a.ID) {
		t.Fatalf("%q %q", a.Branch, b.Branch)
	}
}

// slowTickets looks, each time a ticket is written, whether any job is still on its way to a merge.
type slowTickets struct {
	core.GitHub
	look func()
}

func (s slowTickets) TicketStatus(context.Context, string, int, string) error { s.look(); return nil }
func (s slowTickets) CloseTicket(context.Context, string, int) error          { return nil }

func TestStopAllDropsEveryJobBeforeAnyTicket(t *testing.T) {
	h := enginetest.New(t)
	a, b := ready(t, h), ready(t, h)
	for _, id := range []string{a.ID, b.ID} {
		if _, err := h.Store.Update(ctx, id, func(j *core.Job) error { j.State, j.Ticket = core.Merging, 3; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	told := 0
	h.Eng.GitHub = slowTickets{h.GH, func() {
		told++
		jobs, _ := h.Store.Jobs(ctx)
		for _, j := range jobs {
			if j.State == core.Merging {
				t.Errorf("job %s still merging while a ticket is written", j.ID)
			}
		}
	}}
	if err := h.Eng.StopAll(ctx); err != nil || told != 2 {
		t.Fatalf("%v, told %d", err, told)
	}
}

// The roles chosen (or the older agents choice) build, review and plan; a choice that is not ready falls back to the old rule,
// and with no valid choice Claude does all three, reviewing on another model.
func TestStartUsesTheChosenAgents(t *testing.T) {
	for _, c := range []struct {
		name            string
		have            []string
		file            string
		named           string
		builder, review string
		planner         string // empty: the builder
	}{
		{name: "no choice", have: []string{"claude", "codex"}, builder: "claude", review: "codex"},
		{name: "roles", have: []string{"claude", "codex"}, file: `{"roles":{"planner":{"tool":"codex"},"builder":{"tool":"claude","model":"sonnet"},"reviewer":{"tool":"codex"}}}`,
			builder: "claude", review: "codex", planner: "codex"},
		{name: "roles, same tool reviews", have: []string{"claude", "codex"}, file: `{"roles":{"planner":{"tool":"claude"},"builder":{"tool":"claude"},"reviewer":{"tool":"claude","model":"opus"}}}`,
			builder: "claude", review: "claude"},
		{name: "roles, no reviewer", have: []string{"claude"}, file: `{"roles":{"planner":{"tool":"claude"},"builder":{"tool":"claude"},"reviewer":{"tool":"none"}}}`,
			builder: "claude"},
		{name: "roles, planner not ready", have: []string{"claude"}, file: `{"roles":{"planner":{"tool":"codex"},"builder":{"tool":"claude"},"reviewer":{"tool":"claude","model":"opus"}}}`,
			builder: "claude", review: "claude"},
		{name: "roles win over the older choice", have: []string{"claude", "codex"}, file: `{"agents":{"builder":"codex","reviewer":"none"},"roles":{"planner":{"tool":"claude"},"builder":{"tool":"claude"},"reviewer":{"tool":"codex"}}}`,
			builder: "claude", review: "codex"},
		{name: "no choice, codex only", have: []string{"codex"}, builder: "codex"},
		{name: "codex alone", have: []string{"claude", "codex"}, file: `{"agents":{"builder":"codex","reviewer":"none"}}`, builder: "codex"},
		{name: "claude alone", have: []string{"claude", "codex"}, file: `{"agents":{"builder":"claude","reviewer":"none"}}`, builder: "claude"},
		{name: "both", have: []string{"claude", "codex"}, file: `{"agents":{"builder":"claude","reviewer":"codex"}}`, builder: "claude", review: "codex"},
		{name: "codex builds, claude reviews", have: []string{"claude", "codex"}, file: `{"agents":{"builder":"codex","reviewer":"claude"}}`, builder: "codex", review: "claude"},
		{name: "chosen tool not ready", have: []string{"claude"}, file: `{"agents":{"builder":"codex","reviewer":"none"}}`, builder: "claude"},
		{name: "reviewer not ready", have: []string{"claude"}, file: `{"agents":{"builder":"claude","reviewer":"codex"}}`, builder: "claude"},
		{name: "named for the job wins", have: []string{"claude", "codex"}, file: `{"agents":{"builder":"codex","reviewer":"none"}}`, named: "claude", builder: "claude", review: "codex"},
		{name: "invalid", have: []string{"claude", "codex"}, file: `{"agents":{"builder":"gemini","reviewer":"none"}}`, builder: "claude", review: "codex"},
		{name: "invalid roles, older choice used", have: []string{"claude", "codex"}, file: `{"agents":{"builder":"codex","reviewer":"none"},"roles":{"builder":{"tool":"gemini"}}}`, builder: "codex"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := enginetest.New(t)
			h.Agents.Tools = c.have
			if c.file != "" {
				if err := os.WriteFile(filepath.Join(core.Home(), "config.json"), []byte(c.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			j, err := h.Eng.Start(ctx, "/repo", "do it", 0, c.named)
			if err != nil {
				t.Fatal(err)
			}
			if c.planner == "" {
				c.planner = c.builder
			}
			if j.Builder != c.builder || j.Reviewer != c.review || j.Planner != c.planner {
				t.Fatalf("builder %q reviewer %q planner %q, want %q, %q and %q", j.Builder, j.Reviewer, j.Planner, c.builder, c.review, c.planner)
			}
		})
	}
}
