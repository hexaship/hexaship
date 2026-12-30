package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/risk"
)

const onDate = "2026-01-02T03:00:00+08:00"

// switchOn does what `settings approve-for-me on` does: the record, then config.json.
func switchOn(t *testing.T, h *enginetest.H) {
	t.Helper()
	at, err := time.Parse(time.RFC3339, onDate)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Store.AddRecord(ctx, core.Record{Action: core.RecordForMeOn, By: "you", Why: "merge the clean ones for me", At: at}); err != nil {
		t.Fatal(err)
	}
	if err := core.SaveApproveForMe(&core.ApproveForMe{On: true, Said: "merge the clean ones for me", Date: onDate}); err != nil {
		t.Fatal(err)
	}
}

func switchOff(t *testing.T) {
	t.Helper()
	if err := core.SaveApproveForMe(nil); err != nil {
		t.Error(err)
	}
}

func clean() *check.Result {
	return &check.Result{Head: "head1ab", Passed: 2, Build: "passed", Tests: "passed",
		Scenarios: []check.Scenario{{Name: "the thing shows up", Status: "passed"}}}
}

// passes makes the gate pass and leave r as the check result (none when nil), with findings to show the person.
func passes(t *testing.T, h *enginetest.H, r *check.Result, findings ...core.Finding) {
	passesAt(t, h, "head1ab", r, findings...)
}

// passesAt is passes for the version head.
func passesAt(t *testing.T, h *enginetest.H, head string, r *check.Result, findings ...core.Finding) {
	h.Gate.On = func(_ context.Context, req core.GateRequest, _ func(string)) (core.GateResult, error) {
		if r != nil {
			b, _ := json.Marshal(r)
			if err := os.WriteFile(filepath.Join(filepath.Dir(req.CheckCmd), "result.json"), b, 0o600); err != nil {
				t.Error(err)
			}
		}
		return core.GateResult{Passed: true, Head: head, PR: 7, PRURL: "https://github.com/acme/app/pull/7", Findings: findings,
			Builder: "claude (claude-sonnet-5-6)", Reviewer: reviewedBy, Review: "passed"}, nil
	}
}

// reviewedBy is the reviewer the fake gate reports: the same tool as the builder on a stronger model, the default.
var reviewedBy = "claude (claude-opus-5-6)"

// Roles that give the builder and reviewer the same tool and model leave the job to the person, whatever the runs reported.
func TestApproveForMeGoesByTheRolesToo(t *testing.T) {
	h := forMe(t)
	same := core.Role{Tool: "claude", Model: core.DefaultSonnet}
	if err := core.SaveRoles(core.Roles{Planner: same, Builder: same, Reviewer: same}); err != nil {
		t.Fatal(err)
	}
	h.Agents.Tools = []string{"claude"}
	j := advance(t, h, start(t, h).ID)
	waits(t, h, j)
	if !strings.Contains(j.Reason, "the same tool and model built it and reviewed it") {
		t.Fatalf("reason %q", j.Reason)
	}
}

// A reviewer of "none" is the builder reviewing its own work: never merged for the person, even when the runs report two
// different models: the builder on Opus 5.5 while the tool default is Sonnet.
func TestApproveForMeNeverMergesReviewerNone(t *testing.T) {
	h := forMe(t)
	if err := core.SaveRoles(core.Roles{Planner: core.Role{Tool: "claude", Model: core.DefaultSonnet}, Builder: core.Role{Tool: "claude", Model: core.DefaultOpus},
		Reviewer: core.Role{Tool: "none"}}); err != nil {
		t.Fatal(err)
	}
	h.Agents.Tools = []string{"claude", "codex"}
	j := advance(t, h, start(t, h).ID) // the fake gate reports a reviewer that is not the builder
	waits(t, h, j)
	if j.Reviewer != "" || !strings.Contains(j.Reason, "the same tool and model built it and reviewed it") {
		t.Fatalf("reviewer %q reason %q", j.Reviewer, j.Reason)
	}
}

// Approve for me needs a second look: another tool, or the same tool on another model. The builder passing its own work, or
// no review at all, leaves the job to the person.
func TestApproveForMeNeedsAReviewerOtherThanTheBuilder(t *testing.T) {
	for reviewer, why := range map[string]string{
		"codex (its own default model)": "",
		"claude (claude-opus-5-6)":      "",
		"claude (claude-sonnet-5-6)":    "the same tool and model built it and reviewed it",
		"":                              "no review ran on this version",
	} {
		t.Run(reviewer, func(t *testing.T) {
			old := reviewedBy
			reviewedBy = reviewer
			defer func() { reviewedBy = old }()
			h := forMe(t)
			j := advance(t, h, start(t, h).ID)
			if why == "" {
				want(t, j, core.Merged, "")
				return
			}
			waits(t, h, j)
			if !strings.Contains(j.Reason, "Approve for me left this to you: "+why+".") {
				t.Fatalf("reason %q", j.Reason)
			}
		})
	}
}

// forMe is a fake world where the setting is on and the change is clean.
func forMe(t *testing.T) *enginetest.H {
	h := enginetest.New(t)
	switchOn(t, h)
	passes(t, h, clean())
	return h
}

func waits(t *testing.T, h *enginetest.H, j *core.Job) {
	t.Helper()
	want(t, j, core.NeedsYou, core.NeedApproval)
	if len(h.GH.Merged) != 0 {
		t.Fatalf("merged %v", h.GH.Merged)
	}
}

// The person's own yes judges GitHub's checks by the required ones; Approve for me never does (any failure waits).
func TestOnlyThePersonsYesGoesByRequiredChecks(t *testing.T) {
	h := forMe(t)
	advance(t, h, start(t, h).ID)
	if len(h.GH.RequiredOnly) != 1 || h.GH.RequiredOnly[0] {
		t.Fatalf("Approve for me: %v", h.GH.RequiredOnly)
	}
	h = enginetest.New(t)
	passes(t, h, clean())
	j := advance(t, h, start(t, h).ID)
	if _, err := h.Eng.Approve(ctx, j.ID, j.Head, "person", "yes"); err != nil {
		t.Fatal(err)
	}
	if len(h.GH.RequiredOnly) != 1 || !h.GH.RequiredOnly[0] {
		t.Fatalf("the person: %v", h.GH.RequiredOnly)
	}
}

func TestApproveForMeMergesACleanJob(t *testing.T) {
	h := forMe(t)
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.Merged, "")
	if len(h.GH.Approved) != 0 || len(h.GH.Merged) != 1 || h.GH.Merged[0] != "head1ab" { // it merges and posts no review
		t.Fatalf("github calls: %v %v", h.GH.Approved, h.GH.Merged)
	}
	ds, _ := h.Store.Decisions(ctx, j.ID)
	if len(ds) != 1 || ds[0].Action != "approve" || ds[0].By != engine.ByApproveForMe || ds[0].Head != "head1ab" ||
		!strings.Contains(ds[0].Why, `"merge the clean ones for me"`) || !strings.Contains(ds[0].Why, "2026-01-02") {
		t.Fatalf("decisions %+v", ds)
	}
}

func TestApproveForMeLeavesTheRestToYou(t *testing.T) {
	result := func(change func(*check.Result)) func(*testing.T, *enginetest.H) {
		return func(t *testing.T, h *enginetest.H) {
			r := clean()
			change(r)
			passes(t, h, r)
		}
	}
	finding := func(f core.Finding) func(*testing.T, *enginetest.H) {
		return func(t *testing.T, h *enginetest.H) { passes(t, h, clean(), f) }
	}
	files := func(f string) func(*testing.T, *enginetest.H) {
		return func(_ *testing.T, h *enginetest.H) { h.Work.Files = []string{"app.go", f} }
	}
	planned := func(p core.Plan) func(*testing.T, *enginetest.H) {
		return func(_ *testing.T, h *enginetest.H) {
			p.Title, p.Slug = "T", "t"
			h.Plan.PlanFn = func(context.Context, *core.Job) (core.Plan, error) { return p, nil }
		}
	}
	cases := map[string]struct {
		set  func(*testing.T, *enginetest.H)
		says string
	}{
		"a warning": {finding(core.Finding{Step: "review", Severity: "warning", Text: "odd"}), "something for you to read"},
		"a note":    {finding(core.Finding{Step: "review", Severity: "info", Text: "fyi"}), "something for you to read"},
		"not tested by rule": {func(_ *testing.T, h *enginetest.H) {
			h.Eng.Untested, h.Work.Rules = risk.UntestedBy, `{"not_tested":{"the mail test":["app.go"]}}`
		}, "NOT TESTED"},
		"not made a check":   {func(_ *testing.T, h *enginetest.H) { h.Plan.Notes = []string{"the email was not checked"} }, "not turned into a check"},
		"a failed check":     {result(func(r *check.Result) { r.Failed = 1 }), "no complete, passing check result"},
		"a check not run":    {result(func(r *check.Result) { r.NotTested = 1 }), "no complete, passing check result"},
		"tests not run":      {result(func(r *check.Result) { r.Tests = "none" }), "no complete, passing check result"},
		"another version":    {result(func(r *check.Result) { r.Head = "old" }), "no complete, passing check result"},
		"no result":          {func(t *testing.T, h *enginetest.H) { passes(t, h, nil) }, "no complete, passing check result"},
		"payments":           {files("src/billing/charge.go"), "payments"},
		"sign-in":            {files("src/auth/check.go"), "sign-in"},
		"customer data":      {files("src/customers/list.go"), "customer data"},
		"ci":                 {files("ci/run.sh"), "built, tested or shipped"},
		"github workflow":    {files(".github/workflows/x.yml"), "built, tested or shipped"},
		"database":           {files("db/migrations/1.sql"), "database"},
		"hexaship files":     {files(".hexaship.rules.json"), "Hexaship's own settings"},
		"the repo's rule":    {func(_ *testing.T, h *enginetest.H) { h.Work.Rules = `{"person":["app.go"]}` }, "leave it to you"},
		"unreadable rules":   {func(_ *testing.T, h *enginetest.H) { h.Work.Rules = `{"persons":[]}` }, "cannot be read"},
		"the plan's touches": {planned(core.Plan{Risk: "low", Touches: []string{"payments"}}), "payments"},
		"something unknown":  {planned(core.Plan{Risk: "low", Touches: []string{"emails"}}), "emails"},
		"high risk":          {planned(core.Plan{Risk: "high"}), "high risk"},
		"no classifier":      {func(_ *testing.T, h *enginetest.H) { h.Eng.Reserved = nil }, "cannot tell what this change touches"},
		"a check on GitHub":  {func(_ *testing.T, h *enginetest.H) { h.GH.NotPassing, h.GH.Failed = true, true }, "did not pass"},
		"checks too slow":    {func(_ *testing.T, h *enginetest.H) { h.GH.NotPassing = true }, "did not finish in time"},
		"changes asked":      {func(_ *testing.T, h *enginetest.H) { h.GH.ReviewDecision = "CHANGES_REQUESTED" }, "asked for changes"},
		// GitHub says nothing in reviewDecision where no review is required.
		"somebody else asked for changes": {func(_ *testing.T, h *enginetest.H) {
			h.GH.Reviews = []core.Review{{User: "sam", State: "CHANGES_REQUESTED"}, {User: "me", State: "APPROVED"}, {User: "sam", State: "COMMENTED"}}
		}, "asks for changes"},
		"a gone account asked for changes": {func(_ *testing.T, h *enginetest.H) {
			h.GH.Reviews = []core.Review{{ID: 1, State: "CHANGES_REQUESTED"}, {ID: 2, State: "APPROVED"}}
		}, "asks for changes"},
		"reviews unreadable": {func(_ *testing.T, h *enginetest.H) { h.GH.ReviewsErr = errors.New("no") }, "could not be read"},
		"a review is needed": {func(_ *testing.T, h *enginetest.H) { h.GH.ReviewDecision = "REVIEW_REQUIRED" },
			"this repo needs a review; Approve for me does not give one"},
		"a review is needed, checks still running": {func(_ *testing.T, h *enginetest.H) {
			h.GH.ReviewDecision, h.GH.NotPassing = "REVIEW_REQUIRED", true
		}, "this repo needs a review; Approve for me does not give one"},
		// GitHub does not always say on the pull request (rulesets, an admin's login): the branch's rules do.
		// A repo that keeps stale approvals says "APPROVED" for a version nobody looked at.
		"an approval of an older commit": {func(_ *testing.T, h *enginetest.H) {
			h.GH.ReviewDecision = "APPROVED"
			h.GH.Reviews = []core.Review{{User: "sam", State: "APPROVED", Commit: "older"}}
		}, "this repo needs a review; Approve for me does not give one"},
		"the new version approved by someone who cannot write": {func(_ *testing.T, h *enginetest.H) {
			h.GH.ReviewDecision, h.GH.NoWrite = "APPROVED", map[string]bool{"stranger": true}
			h.GH.Reviews = []core.Review{{User: "sam", State: "APPROVED", Commit: "older"}, {User: "stranger", State: "APPROVED", Commit: "head1ab"}}
		}, "this repo needs a review; Approve for me does not give one"},
		"write access that cannot be told": {func(_ *testing.T, h *enginetest.H) {
			h.GH.ReviewDecision, h.GH.CanWriteErr = "APPROVED", errors.New("no")
			h.GH.Reviews = []core.Review{{User: "sam", State: "APPROVED", Commit: "head1ab"}}
		}, "this repo needs a review; Approve for me does not give one"},
		"approved by an account that is gone": {func(_ *testing.T, h *enginetest.H) {
			h.GH.ReviewDecision = "APPROVED"
			h.GH.Reviews = []core.Review{{ID: 1, State: "APPROVED", Commit: "head1ab"}}
		}, "this repo needs a review; Approve for me does not give one"},
		"approved, but by no review that can be seen": {func(_ *testing.T, h *enginetest.H) { h.GH.ReviewDecision = "APPROVED" },
			"this repo needs a review; Approve for me does not give one"},
		"the rules ask for a review": {func(_ *testing.T, h *enginetest.H) { h.GH.NeedsReview = true },
			"this repo needs a review; Approve for me does not give one"},
		"rules that cannot be seen": {func(_ *testing.T, h *enginetest.H) { h.GH.RulesUnknown = true },
			"cannot tell whether this repo needs a review"},
		// The merge reads GitHub's checks again as its last step (package github): the setting goes through that too.
		"a check turns red as it merges": {func(_ *testing.T, h *enginetest.H) { h.GH.MergeErr = core.ErrChecksFailed },
			"a check that failed"},
		"a check starts as it merges": {func(_ *testing.T, h *enginetest.H) { h.GH.MergeErr = core.ErrChecksPending }, "checks running"},
		"GitHub refuses the merge":    {func(_ *testing.T, h *enginetest.H) { h.GH.MergeErr = errors.New("protected branch") }, "protected branch"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := forMe(t)
			c.set(t, h)
			j := advance(t, h, start(t, h).ID)
			waits(t, h, j)
			if !strings.Contains(j.Reason, c.says) {
				t.Fatalf("reason %q", j.Reason)
			}
			// No yes of the setting's is left standing.
			ds, _ := h.Store.Decisions(ctx, j.ID)
			if len(ds) > 0 && ds[len(ds)-1].Action != "approval-stopped" {
				t.Fatalf("decisions %+v", ds)
			}
			if len(h.GH.Approved) != 0 {
				t.Fatalf("the setting posted a review: %v", h.GH.Approved)
			}
			// Running it again merges nothing.
			waits(t, h, advance(t, h, j.ID))
		})
	}
}

func TestApproveForMeOffOrUnrecorded(t *testing.T) {
	for name, file := range map[string]string{
		"off":        ``,
		"bare on":    `{"approve_for_me":{"on":true}}`,
		"no date":    `{"approve_for_me":{"on":true,"said":"yes"}}`,
		"no words":   `{"approve_for_me":{"on":true,"said":" ","date":"2026-12-24T03:00:00+08:00"}}`,
		"words only": `{"approve_for_me":{"said":"yes","date":"2026-12-24T03:00:00+08:00"}}`,
		"not JSON":   `{"approve_for_me":{"on":true,"said":"yes","date":"2026-12-24T03:00:00+08:00"},`,
		"wrong type": `{"approve_for_me":true}`,
		"by hand":    `{"approve_for_me":{"on":true,"said":"yes","date":"2026-01-02T03:00:00+08:00"}}`,
		"future":     `{"approve_for_me":{"on":true,"said":"yes","date":"2099-01-02T03:00:00+08:00"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t)
			passes(t, h, clean())
			if file != "" {
				if err := os.WriteFile(filepath.Join(core.Home(), "config.json"), []byte(file), 0o600); err != nil {
					t.Fatal(err)
				}
				if name != "words only" && name != "by hand" && core.CheckSettings() == nil {
					t.Fatal("doctor would say nothing")
				}
			}
			j := advance(t, h, start(t, h).ID)
			waits(t, h, j)
			if j.Reason != "Checked and ready for your yes." || len(h.GH.Approved) != 0 {
				t.Fatalf("reason %q", j.Reason)
			}
		})
	}
}

// Stop and "off" count at the moment of the merge, wherever it has got to.
func TestApproveForMeTakenBackInFlight(t *testing.T) {
	takes := map[string]func(*testing.T, *enginetest.H){
		"stop all": func(t *testing.T, h *enginetest.H) {
			if err := h.Eng.StopAll(ctx); err != nil {
				t.Error(err)
			}
		},
		"switched off": func(t *testing.T, _ *enginetest.H) { switchOff(t) },
		"stop the job": func(t *testing.T, h *enginetest.H) {
			if _, err := h.Eng.Stop(ctx, "j1"); err != nil {
				t.Error(err)
			}
		},
	}
	moments := map[string]func(*enginetest.H, func()){
		"waiting for checks": func(h *enginetest.H, f func()) { // the check itself looks three times; the fourth look is the wait's
			n := 0
			h.GH.NotPassing = true
			h.GH.OnPR = func() {
				if n++; n == 4 {
					f()
				}
			}
		},
		// Looks at the pull request: the check's three, the wait's two, the yes, the merge's own, then its reviews.
		"looking at reviews": func(h *enginetest.H, f func()) {
			n := 0
			h.GH.OnPR = func() {
				if n++; n == 8 {
					f()
				}
			}
		},
		"merging": func(h *enginetest.H, f func()) { h.GH.OnMerge = f },
	}
	for what, take := range takes {
		for when, at := range moments {
			t.Run(what+" while "+when, func(t *testing.T) {
				h := forMe(t)
				h.Eng.ChecksWait = 5 * time.Second
				at(h, func() { take(t, h) })
				j := start(t, h)
				_, err := h.Eng.Advance(ctx, j.ID)
				if err != nil && !errors.Is(err, engine.ErrHalted) {
					t.Fatal(err)
				}
				j, _ = h.Store.Job(ctx, j.ID)
				if len(h.GH.Merged) != 0 {
					t.Fatalf("merged %v", h.GH.Merged)
				}
				if what == "stop the job" {
					want(t, j, core.Stopped, "")
				} else {
					want(t, j, core.NeedsYou, core.NeedApproval)
				}
			})
		}
	}
}

func TestApproveForMeNewCommitCancels(t *testing.T) {
	for name, at := range map[string]func(*enginetest.H){
		"before the decision": func(h *enginetest.H) {
			n := 0
			h.GH.OnPR = func() {
				if n++; n == 4 {
					h.GH.SetHead("late-push")
				}
			}
		},
		"after the decision": func(h *enginetest.H) { // the merge's own look, after the yes was written
			n := 0
			h.GH.OnPR = func() {
				if n++; n == 7 {
					h.GH.SetHead("late-push")
				}
			}
		},
		"as GitHub merges": func(h *enginetest.H) { h.GH.MergeErr = core.ErrMoved }, // GitHub refuses that version
	} {
		t.Run(name, func(t *testing.T) {
			h := forMe(t)
			at(h)
			j := advance(t, h, start(t, h).ID)
			want(t, j, core.NeedsYou, core.NeedHelp)
			if len(h.GH.Merged) != 0 || j.Passed != "" {
				t.Fatalf("merged %v", h.GH.Merged)
			}
		})
	}
}

func TestApproveForMeStopsChasingAMovingMainBranch(t *testing.T) {
	h := forMe(t)
	j := start(t, h)
	// Behind only when the merge is tried, never when the gate has just checked.
	h.GH.OnPR = func() {
		if cur, _ := h.Store.Job(ctx, j.ID); cur.State == core.Checking {
			h.GH.SetBehind(0)
		} else {
			h.GH.SetBehind(1)
		}
	}
	j = advance(t, h, j.ID)
	waits(t, h, j)
	if h.Gate.RunCount() != 4 || !strings.Contains(j.Reason, "3 times") {
		t.Fatalf("gate runs %d, reason %q", h.Gate.RunCount(), j.Reason)
	}
}

// A process that died between the setting's yes and the merge: the setting is asked again.
func TestApproveForMeResumedMerge(t *testing.T) {
	for _, on := range []bool{true, false} {
		h := enginetest.New(t)
		j := ready(t, h)
		if err := h.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "approve", By: engine.ByApproveForMe, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.Store.Update(ctx, j.ID, func(j *core.Job) error { j.State, j.Need = core.Merging, ""; return nil }); err != nil {
			t.Fatal(err)
		}
		// What the check that the dead process ran left behind.
		for _, ev := range []core.Event{{Kind: "for-me-check"}, {Kind: "for-me-cleared", Text: j.Head}} {
			ev.JobID, ev.At = j.ID, time.Now()
			if err := h.Store.AddEvent(ctx, ev); err != nil {
				t.Fatal(err)
			}
		}
		if on {
			switchOn(t, h)
		}
		j = advance(t, h, j.ID)
		if on {
			want(t, j, core.Merged, "")
		} else {
			waits(t, h, j)
		}
	}
}

func TestOnlyTheSettingApprovesAsTheSetting(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	switchOn(t, h)
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", engine.ByApproveForMe, ""); err == nil {
		t.Fatal("approved")
	}
	// Switching it on does not merge what already waits.
	waits(t, h, advance(t, h, j.ID))
}

// While the setting waits for GitHub, the person can still decide; theirs is the only decision then.
func TestYourOwnDecisionWhileTheSettingWaits(t *testing.T) {
	for _, what := range []string{"approve", "reject"} {
		t.Run(what, func(t *testing.T) {
			h := forMe(t)
			h.Eng.ChecksWait = 5 * time.Second
			h.GH.NotPassing = true
			n := 0
			h.GH.OnPR = func() {
				if n++; n != 4 {
					return
				}
				h.GH.NotPassing = false
				var err error
				if what == "approve" {
					_, err = h.Eng.Approve(ctx, "j1", "head1ab", "person", "ship it")
				} else {
					_, err = h.Eng.Reject(ctx, "j1", "no")
				}
				if err != nil {
					t.Error(err)
				}
			}
			j := advance(t, h, start(t, h).ID)
			ds, _ := h.Store.Decisions(ctx, j.ID)
			if len(ds) != 1 || ds[0].By != "person" || len(h.GH.Merged) > 1 || (what == "reject") != (len(h.GH.Merged) == 0) {
				t.Fatalf("merged %v, decisions %+v", h.GH.Merged, ds)
			}
		})
	}
}

// Where a review is needed, the job waits and the person's own yes goes on as it always did.
func TestYourYesAfterAReviewIsNeeded(t *testing.T) {
	h := forMe(t)
	h.GH.NeedsReview = true
	j := advance(t, h, start(t, h).ID)
	waits(t, h, j)
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "ship it")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
	if len(h.GH.Approved) != 1 || len(h.GH.Merged) != 1 {
		t.Fatalf("approved %v, merged %v", h.GH.Approved, h.GH.Merged)
	}
}

// Someone else's approval meets the repo's rule; the setting still posts none of its own.
func TestApproveForMeWithSomeoneElsesApproval(t *testing.T) {
	h := forMe(t)
	h.GH.NeedsReview, h.GH.ReviewDecision = true, "APPROVED"
	h.GH.Reviews = []core.Review{{User: "sam", State: "APPROVED", Commit: "head1ab"}}
	want(t, advance(t, h, start(t, h).ID), core.Merged, "")
	if len(h.GH.Approved) != 0 {
		t.Fatalf("approved %v", h.GH.Approved)
	}
}

// firstWaitLook runs f at the fourth look at the pull request: the first one of the wait, after the check's own three.
func firstWaitLook(h *enginetest.H, f func()) {
	n := 0
	h.GH.OnPR = func() {
		if n++; n == 4 {
			f()
		}
	}
}

// The setting merges what its check cleared, never what the job has come to hold since, on the very same version.
func TestApproveForMeOnlyMergesWhatItCleared(t *testing.T) {
	left := "Checked and ready for your yes. Approve for me left this to you: it touches payments."
	warning := []core.Finding{{Step: "review", Severity: "warning", Text: "odd"}}
	change := func(f func(*core.Job)) func(*testing.T, *enginetest.H) {
		return func(t *testing.T, h *enginetest.H) {
			if _, err := h.Store.Update(ctx, "j1", func(j *core.Job) error { f(j); return nil }); err != nil {
				t.Error(err)
			}
		}
	}
	for name, since := range map[string]func(*testing.T, *enginetest.H){
		"findings and left to you": change(func(j *core.Job) { j.Findings, j.Reason = warning, left }),
		"findings":                 change(func(j *core.Job) { j.Findings = warning }),
		"left to you":              change(func(j *core.Job) { j.Reason = left }),
		"checked again": func(t *testing.T, h *enginetest.H) { // its clearance not written yet, or none given
			if err := h.Store.AddEvent(ctx, core.Event{JobID: "j1", Kind: "for-me-check", At: time.Now()}); err != nil {
				t.Error(err)
			}
		},
		"a real retry": func(t *testing.T, h *enginetest.H) {
			passes(t, h, clean(), warning...)
			if _, err := h.Eng.Retry(ctx, "j1", ""); err != nil {
				t.Error(err)
			}
			if _, err := h.Eng.Advance(ctx, "j1"); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := forMe(t)
			firstWaitLook(h, func() { since(t, h) })
			j := advance(t, h, start(t, h).ID)
			waits(t, h, j)
			ds, _ := h.Store.Decisions(ctx, j.ID)
			for _, d := range ds {
				if d.By == engine.ByApproveForMe && d.Action == "approve" {
					t.Fatalf("decisions %+v", ds)
				}
			}
		})
	}
}

// A request for changes that arrives at the last moment still counts; a dismissed or withdrawn one does not.
func TestApproveForMeReadsEveryReview(t *testing.T) {
	t.Run("right before the merge", func(t *testing.T) {
		h := forMe(t)
		n := 0
		h.GH.OnPR = func() {
			if n++; n == 8 {
				h.GH.Reviews = []core.Review{{User: "sam", State: "CHANGES_REQUESTED"}}
			}
		}
		j := advance(t, h, start(t, h).ID)
		waits(t, h, j)
		if n < 8 || !strings.Contains(j.Reason, "asks for changes") {
			t.Fatalf("looks %d, reason %q", n, j.Reason)
		}
	})
	t.Run("answered or dismissed", func(t *testing.T) {
		h := forMe(t)
		h.GH.Reviews = []core.Review{{User: "sam", State: "CHANGES_REQUESTED"}, {User: "sam", State: "APPROVED"},
			{User: "kim", State: "DISMISSED"}, {User: "kim", State: "COMMENTED"}}
		want(t, advance(t, h, start(t, h).ID), core.Merged, "")
	})
}

func TestApproveForMeWaitsWhenTheHistoryCannotBeRead(t *testing.T) {
	for name, look := range map[string]int{"at the check": 1, "while waiting": 4, "before the merge": 8} {
		t.Run(name, func(t *testing.T) {
			h := forMe(t)
			n := 0
			h.GH.OnPR = func() {
				if n++; n == look {
					h.Store.EventsErr = errors.New("disk")
				}
			}
			j := start(t, h)
			_, _ = h.Eng.Advance(ctx, j.ID)
			j, _ = h.Store.Job(ctx, j.ID)
			waits(t, h, j)
			if !strings.Contains(j.Reason, "history could not be read") {
				t.Fatalf("reason %q", j.Reason)
			}
		})
	}
}

// stop --all and resume between two looks leave no switch to see, only the record.
func TestApproveForMeAfterStopAllAndResume(t *testing.T) {
	stopAndGo := func(t *testing.T, h *enginetest.H) {
		if err := h.Eng.StopAll(ctx); err != nil {
			t.Error(err)
		}
		if err := h.Eng.ResumeAll(ctx, "test"); err != nil {
			t.Error(err)
		}
	}
	for name, look := range map[string]int{"during the check": 2, "while waiting": 4, "while merging": 8} {
		t.Run(name, func(t *testing.T) {
			h := forMe(t)
			h.Eng.Now, h.Eng.Poll = time.Now, time.Hour // the watcher never sees the switch
			n := 0
			h.GH.OnPR = func() {
				if n++; n == look {
					stopAndGo(t, h)
				}
			}
			j := start(t, h)
			j = advance(t, h, j.ID)
			waits(t, h, j)
			if n < look {
				t.Fatalf("looks %d", n)
			}
		})
	}
	t.Run("before the check", func(t *testing.T) {
		h := forMe(t)
		h.Eng.Now = time.Now
		j := start(t, h)
		stopAndGo(t, h)
		want(t, advance(t, h, j.ID), core.Merged, "")
	})
}

// The setting switched off in the records counts, even while config.json still says on.
func TestApproveForMeSwitchedOffInTheRecords(t *testing.T) {
	h := forMe(t)
	firstWaitLook(h, func() {
		if err := h.Store.AddRecord(ctx, core.Record{Action: core.RecordForMeOff, At: time.Now()}); err != nil {
			t.Error(err)
		}
	})
	j := advance(t, h, start(t, h).ID)
	waits(t, h, j)
	if !strings.Contains(j.Reason, "switched off") {
		t.Fatalf("reason %q", j.Reason)
	}
}

func TestBookkeepingIsNotShown(t *testing.T) {
	h := forMe(t)
	var said []string
	h.Eng.Progress = func(_, text string) { said = append(said, text) }
	j := advance(t, h, start(t, h).ID)
	for _, s := range said {
		if s == "" || s == j.Head {
			t.Fatalf("progress %q", said)
		}
	}
}

// The job changes between the setting's last look and its taking the job: the newer words stay.
func TestApproveForMeKeepsTheNewerWordsWhenItLosesTheJob(t *testing.T) {
	const newer = "Checked and ready for your yes. Approve for me left this to you: it touches payments."
	h := forMe(t)
	n := 0
	h.GH.OnPR = func() {
		if n++; n == 6 { // the yes's own look, just before the job is taken
			if _, err := h.Store.Update(ctx, "j1", func(j *core.Job) error { j.Reason = newer; return nil }); err != nil {
				t.Error(err)
			}
		}
	}
	j := advance(t, h, start(t, h).ID)
	waits(t, h, j)
	ds, _ := h.Store.Decisions(ctx, j.ID)
	if j.Reason != newer || len(ds) != 2 || ds[1].Action != "approval-stopped" {
		t.Fatalf("reason %q, decisions %+v", j.Reason, ds)
	}
}

// failingJobs fails StopAll after the switch is on, before any job is looked at.
type failingJobs struct{ *enginetest.Store }

func (failingJobs) Jobs(context.Context) ([]*core.Job, error) { return nil, errors.New("disk") }

func TestStopAllIsOnRecordBeforeTheJobs(t *testing.T) {
	h := enginetest.New(t)
	h.Eng.Store = failingJobs{h.Store}
	if err := h.Eng.StopAll(ctx); err == nil {
		t.Fatal("no error")
	}
	records, _ := h.Store.Records(ctx)
	if len(records) != 1 || records[0].Action != "stop-all" {
		t.Fatalf("records %+v", records)
	}
}

// The person's reject wins over the setting's yes, wherever the merge has got to: the whole reject, or only the decision it
// writes first.
func TestYourRejectBeatsTheSetting(t *testing.T) {
	moments := map[string]func(*enginetest.H, func()){
		"the yes's look":     func(h *enginetest.H, f func()) { atLook(h, 6, f) },
		"the merge's look":   func(h *enginetest.H, f func()) { atLook(h, 7, f) },
		"looking at reviews": func(h *enginetest.H, f func()) { atLook(h, 8, f) },
		"merging":            func(h *enginetest.H, f func()) { h.GH.OnMerge = f },
	}
	for when, at := range moments {
		for _, whole := range []bool{true, false} {
			name := when + ", the decision only"
			if whole {
				name = when + ", the whole reject"
			}
			t.Run(name, func(t *testing.T) {
				h := forMe(t)
				done := false
				at(h, func() {
					done = true
					if !whole {
						if err := h.Store.AddDecision(ctx, core.Decision{JobID: "j1", Head: "head1ab", Action: "reject", By: "person", At: time.Now()}); err != nil {
							t.Error(err)
						}
						return
					}
					if _, err := h.Eng.Reject(ctx, "j1", "no"); err != nil {
						t.Error(err)
					}
					h.GH.State = "CLOSED"
				})
				j := advance(t, h, start(t, h).ID)
				if !done || len(h.GH.Merged) != 0 {
					t.Fatalf("reached %v, merged %v", done, h.GH.Merged)
				}
				if whole {
					want(t, j, core.Stopped, "")
				} else {
					want(t, j, core.NeedsYou, core.NeedApproval)
				}
			})
		}
	}
}

// atLook runs f at the nth look at the pull request.
func atLook(h *enginetest.H, nth int, f func()) {
	n := 0
	h.GH.OnPR = func() {
		if n++; n == nth {
			f()
		}
	}
}

// The setting cannot tell whether the person said no when the decisions cannot be read: it never merges then.
func TestApproveForMeWaitsWhenTheDecisionsCannotBeRead(t *testing.T) {
	for name, look := range map[string]int{"at the check": 1, "while waiting": 4, "before the merge": 8} {
		t.Run(name, func(t *testing.T) {
			h := forMe(t)
			n := 0
			h.GH.OnPR = func() {
				if n++; n == look {
					h.Store.DecisionsErr = errors.New("disk")
				}
			}
			j := start(t, h)
			_, _ = h.Eng.Advance(ctx, j.ID)
			h.Store.DecisionsErr = nil
			j, _ = h.Store.Job(ctx, j.ID)
			waits(t, h, j)
			if look == 1 && !strings.Contains(j.Reason, "decisions could not be read") {
				t.Fatalf("reason %q", j.Reason)
			}
		})
	}
}

// A reject whose pull request could not be closed leaves the decision behind. The person's own yes after it still merges.
func TestYourYesAfterAFailedReject(t *testing.T) {
	h := forMe(t)
	h.GH.NeedsReview = true
	j := advance(t, h, start(t, h).ID)
	waits(t, h, j)
	h.GH.CloseErr = errors.New("GitHub is down")
	if _, err := h.Eng.Reject(ctx, j.ID, "no"); err == nil {
		t.Fatal("rejected")
	}
	h.GH.CloseErr = nil
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "ship it")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
	if len(h.GH.Merged) != 1 {
		t.Fatalf("merged %v", h.GH.Merged)
	}
}

// After a failed reject and a retry the setting never merges the job, and the job says so instead of saying it will. The
// person's own yes still does.
func TestRetryAfterAFailedRejectIsLeftToYou(t *testing.T) {
	h := forMe(t)
	h.GH.NeedsReview = true
	j := advance(t, h, start(t, h).ID)
	waits(t, h, j)
	h.GH.CloseErr = errors.New("GitHub is down")
	if _, err := h.Eng.Reject(ctx, j.ID, "no"); err == nil {
		t.Fatal("rejected")
	}
	h.GH.CloseErr, h.GH.NeedsReview = nil, false
	if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	waits(t, h, j)
	if strings.Contains(j.Reason, "Approve for me merges this") || !strings.Contains(j.Reason, "Approve for me left this to you: you rejected an earlier version of it.") {
		t.Fatalf("reason %q", j.Reason)
	}
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "ship it")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
	if len(h.GH.Merged) != 1 {
		t.Fatalf("merged %v", h.GH.Merged)
	}
}

// A merge a dead process left behind, for the setting's yes: its guard is asked before anything else is read, so a job the
// setting may no longer act on is not sent back to checking because main moved, and nothing merges.
func TestApproveForMeResumedMergeAsksTheGuardFirst(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	if err := h.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "approve", By: engine.ByApproveForMe, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store.Update(ctx, j.ID, func(j *core.Job) error { j.State, j.Need = core.Merging, ""; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []core.Event{{Kind: "for-me-check"}, {Kind: "for-me-cleared", Text: j.Head}} {
		ev.JobID, ev.At = j.ID, time.Now()
		if err := h.Store.AddEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	runs := h.Gate.RunCount()
	h.GH.SetBehind(1) // the setting is off, and main has moved
	j = advance(t, h, j.ID)
	waits(t, h, j)
	if h.Gate.RunCount() != runs || !strings.Contains(j.Reason, "switched off") {
		t.Fatalf("gate runs %d then %d, reason %q", runs, h.Gate.RunCount(), j.Reason)
	}
	// The dashboard names it by this prefix: it is not shown as a yes that was held back.
	ds, _ := h.Store.Decisions(ctx, j.ID)
	if last := ds[len(ds)-1]; last.Action != "approval-stopped" || !strings.HasPrefix(last.Why, "Approve for me did not merge it: ") {
		t.Fatalf("decisions %+v", ds)
	}
}
