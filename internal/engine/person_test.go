package engine_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

// allowPush is the person's yes, at a terminal, to the push a job waits for, and the run that follows.
func allowPush(t *testing.T, h *enginetest.H, j *core.Job) *core.Job {
	t.Helper()
	want(t, j, core.NeedsYou, core.NeedPush)
	if _, err := h.Eng.ApproveVia(ctx, j.ID, j.Head, core.ViaTerminal, "push it"); err != nil {
		t.Fatal(err)
	}
	return advance(t, h, j.ID)
}

// readyAfterPush takes a job that edits the pipeline to where it waits for the yes to merge.
func readyAfterPush(t *testing.T, h *enginetest.H) *core.Job {
	t.Helper()
	j := allowPush(t, h, advance(t, h, start(t, h).ID))
	want(t, j, core.NeedsYou, core.NeedApproval)
	return j
}

func touching(t *testing.T, files ...string) *enginetest.H {
	h := enginetest.New(t)
	h.Work.Files, h.GH.Files = files, files
	return h
}

// A change to the pipeline is not pushed until a person allows that exact commit, and words passed on do not allow it.
func TestPipelineChangeAsksBeforeThePush(t *testing.T) {
	h := touching(t, ".github/workflows/ci.yml")
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedPush)
	if j.PR != 0 || j.Passed != "" || j.Head != "head1ab" || !strings.Contains(j.Reason, ".github/workflows/ci.yml") {
		t.Fatalf("job: %+v", j)
	}
	_, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes, push")
	if !errors.Is(err, engine.ErrPersonOnly) || !strings.Contains(err.Error(), "dashboard") || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "/#/job/") {
		t.Fatalf("relayed: %v", err)
	}
	if _, err := h.Eng.ApproveVia(ctx, j.ID, "abcdef0", core.ViaDashboard, "yes"); err == nil {
		t.Fatal("allowed another version")
	}
	if ds, _ := h.Store.Decisions(ctx, j.ID); len(ds) != 0 {
		t.Fatalf("decisions: %+v", ds)
	}
	j, err = h.Eng.ApproveVia(ctx, j.ID, "head1ab", core.ViaDashboard, "yes")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Checking, "")
	if len(h.GH.Merged) != 0 {
		t.Fatal("allowing the push merged")
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	ds, _ := h.Store.Decisions(ctx, j.ID)
	if len(ds) != 1 || ds[0].Action != "allow-push" || ds[0].Head != "head1ab" || ds[0].Via != core.ViaDashboard {
		t.Fatalf("decisions: %+v", ds)
	}
}

// The yes to push is for one commit: a new one is asked about again.
func TestANewCommitAsksAboutThePushAgain(t *testing.T) {
	h := touching(t, "Makefile")
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedPush)
	if err := h.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: "older11", Action: "allow-push", By: "person"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
		t.Fatal(err)
	}
	want(t, advance(t, h, j.ID), core.NeedsYou, core.NeedPush)
}

// The repo's own rules can name pipeline files; the check settings Hexaship itself wrote are not asked about.
func TestWhatCountsForThePushAsk(t *testing.T) {
	h := touching(t, "tools/release.go")
	h.Work.Rules = `{"pipeline":["tools"]}`
	want(t, advance(t, h, start(t, h).ID), core.NeedsYou, core.NeedPush)
	want(t, ready(t, touching(t, "src/billing/charge.go")), core.NeedsYou, core.NeedApproval) // payments: no push ask
}

// What only a person may approve is refused when the yes is passed on, by the built-in names and by the repo's rules.
func TestSensitiveApprovalNeedsARealPerson(t *testing.T) {
	for file, what := range map[string]string{
		"src/billing/charge.go": "payments",
		"auth/session.go":       "sign-in",
		"app/customer.go":       "customer-data",
		"money/charge.go":       "payments", // by the repo's rules only
	} {
		h := touching(t, file)
		h.Work.Rules = `{"payments":["money"]}`
		j := ready(t, h)
		_, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes merge")
		shown := strings.ReplaceAll(what, "customer-data", "customer data")
		if !errors.Is(err, engine.ErrPersonOnly) || !strings.Contains(err.Error(), shown) || len(h.GH.Merged) != 0 || len(h.GH.Approved) != 0 {
			t.Fatalf("%s: %v %v", file, err, h.GH.Merged)
		}
		if ds, _ := h.Store.Decisions(ctx, j.ID); len(ds) != 0 {
			t.Fatalf("%s: %+v", file, ds)
		}
		for _, via := range []string{core.ViaTerminal, core.ViaDashboard} {
			h := touching(t, file)
			h.Work.Rules = `{"payments":["money"]}`
			j := ready(t, h)
			j, err := h.Eng.ApproveVia(ctx, j.ID, "head1ab", via, "yes")
			if err != nil {
				t.Fatalf("%s %s: %v", file, via, err)
			}
			want(t, j, core.Merged, "")
			if strings.Contains(j.Reason, "relayed") {
				t.Fatal(j.Reason)
			}
		}
	}
}

// An ordinary change keeps the yes passed on from chat, and says it was relayed.
func TestOrdinaryChangeTakesARelayedYes(t *testing.T) {
	h := touching(t, "app.go")
	j := ready(t, h)
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes, merge it")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
	if !strings.Contains(j.Reason, "relayed") {
		t.Fatalf("reason: %q", j.Reason)
	}
	ds, _ := h.Store.Decisions(ctx, j.ID)
	if len(ds) != 1 || ds[0].Via != core.ViaRelayed || ds[0].Why != "yes, merge it" {
		t.Fatalf("decisions: %+v", ds)
	}
}

// A refusal names the changed files that caused it, not only the category; a first job's .hexaship.json shows by name.
func TestRefusalNamesTheFiles(t *testing.T) {
	for _, tc := range []struct {
		files []string
		want  []string
	}{
		{[]string{"src/billing/charge.go", "README.md"}, []string{"payments (src/billing/charge.go)"}},
		{[]string{".hexaship.json"}, []string{"pipeline (.hexaship.json)"}},
		{[]string{"Makefile", ".github/workflows/a.yml", ".github/workflows/b.yml", ".github/workflows/c.yml"}, []string{"pipeline (", " and 1 more)"}},
	} {
		h := touching(t, tc.files...)
		j := advance(t, h, start(t, h).ID)
		_, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes")
		if !errors.Is(err, engine.ErrPersonOnly) {
			t.Fatalf("%v: %v", tc.files, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%v: %q missing from %v", tc.files, w, err)
			}
		}
	}
}

// A job checked by an older Hexaship, which kept no note of what the version touches, takes no relayed yes: what the repo's
// rules mark was never looked at for it. The person's own yes still merges it.
func TestAJobCheckedBeforeTheNoteTakesNoRelayedYes(t *testing.T) {
	old := func(h *enginetest.H) *core.Job {
		j := ready(t, h)
		c := *j
		if err := h.Store.CreateJob(ctx, &c); err != nil { // the same waiting job, as an older build left it: no events
			t.Fatal(err)
		}
		return &c
	}
	h := touching(t, "money/charge.go") // payments by the repo's rules only, so the plan does not name it
	h.Work.Rules = `{"payments":["money"]}`
	j := old(h)
	if evs, _ := h.Store.Events(ctx, j.ID); len(evs) != 0 {
		t.Fatalf("events: %+v", evs)
	}
	_, err := h.Eng.Approve(ctx, j.ID, j.Head, "person", "yes merge")
	if !errors.Is(err, engine.ErrPersonOnly) || !strings.Contains(err.Error(), "older Hexaship checked") || len(h.GH.Merged) != 0 {
		t.Fatalf("relayed: %v %v", err, h.GH.Merged)
	}
	if ds, _ := h.Store.Decisions(ctx, j.ID); len(ds) != 0 {
		t.Fatalf("decisions: %+v", ds)
	}
	h = touching(t, "app.go")
	j = old(h)
	j, err = h.Eng.ApproveVia(ctx, j.ID, j.Head, core.ViaTerminal, "yes")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
}
