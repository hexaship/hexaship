package engine_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

func checksOf(t *testing.T, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(core.Home(), "checks", id, "checks.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A retry with a note has the checks planned again with that note and the checks so far, so a wrong check can be mended. The
// planner is given the clean copy of the base commit, never the builder's work: checks stay from outside the change.
func TestRetryNoteRewritesTheChecks(t *testing.T) {
	h := enginetest.New(t)
	h.Plan.ChecksFn = func(_ context.Context, j *core.Job) (json.RawMessage, error) {
		if j.CheckNote == "" {
			return json.RawMessage(`{"scenarios":[{"name":"wrong one","steps":[]},{"name":"fine","steps":[]}]}`), nil
		}
		return json.RawMessage(`{"scenarios":[{"name":"right one","steps":[]},{"name":"fine","steps":[]}]}`), nil
	}
	j := ready(t, h)
	if h.Plan.ChecksCalls != 1 || !strings.Contains(checksOf(t, j.ID), "wrong one") {
		t.Fatalf("first plan: %d calls, %s", h.Plan.ChecksCalls, checksOf(t, j.ID))
	}
	if _, err := h.Eng.RetryAs(ctx, j.ID, "the check named wrong one is wrong, it asks for a title nobody stated", true); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if h.Plan.ChecksCalls != 2 {
		t.Fatalf("checks planned %d times, want 2", h.Plan.ChecksCalls)
	}
	jobs := h.Plan.Jobs()
	last := jobs[len(jobs)-1]
	if !strings.Contains(last.CheckNote, "wrong one is wrong") || !strings.Contains(string(last.OldChecks), "wrong one") {
		t.Fatalf("planner saw note %q and checks %q", last.CheckNote, last.OldChecks)
	}
	if last.WorkDir == "" || last.WorkDir == j.WorkDir || last.RepoDir != "" {
		t.Fatalf("the planner worked in %q (builder copy %q), repo %q", last.WorkDir, j.WorkDir, last.RepoDir)
	}
	if got := checksOf(t, j.ID); strings.Contains(got, "wrong one") || !strings.Contains(got, "right one") {
		t.Fatalf("checks after the retry: %s", got)
	}
	// The builder was told the note as before, and the new checks are what the gate runs.
	reqs := h.Agents.Requests()
	if len(reqs) != 2 || !strings.Contains(reqs[1].Prompt, "wrong one is wrong") {
		t.Fatalf("builder requests %+v", reqs)
	}
}

// A retry without a note keeps the checks as they are, and a done rewrite is not done again by the next plain retry.
func TestRetryWithoutNoteKeepsTheChecks(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
		t.Fatal(err)
	}
	advance(t, h, j.ID)
	if h.Plan.ChecksCalls != 1 {
		t.Fatalf("checks planned %d times after a plain retry", h.Plan.ChecksCalls)
	}
	if _, err := h.Eng.RetryAs(ctx, j.ID, "make the button bigger", true); err != nil {
		t.Fatal(err)
	}
	advance(t, h, j.ID)
	if h.Plan.ChecksCalls != 2 {
		t.Fatalf("checks planned %d times after a note", h.Plan.ChecksCalls)
	}
	if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
		t.Fatal(err)
	}
	advance(t, h, j.ID)
	if h.Plan.ChecksCalls != 2 {
		t.Fatalf("a plain retry planned the checks again: %d", h.Plan.ChecksCalls)
	}
}

// If the planner fails on the rewrite, the next retry, with or without a note, still does it before building.
func TestRetryChecksRewriteSurvivesAFailure(t *testing.T) {
	h := enginetest.New(t)
	fail := false
	h.Plan.ChecksFn = func(_ context.Context, j *core.Job) (json.RawMessage, error) {
		if fail && j.CheckNote != "" {
			fail = false
			return nil, os.ErrDeadlineExceeded
		}
		return json.RawMessage(`{"scenarios":[{"name":"a","steps":[]}]}`), nil
	}
	j := ready(t, h)
	fail = true
	if _, err := h.Eng.RetryAs(ctx, j.ID, "that check is wrong", true); err != nil {
		t.Fatal(err)
	}
	if j, _ = h.Eng.Advance(ctx, j.ID); j.State != core.Failed {
		t.Fatalf("state %s", j.State)
	}
	if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if h.Plan.ChecksCalls != 3 {
		t.Fatalf("checks planned %d times, want 3", h.Plan.ChecksCalls)
	}
}

func scen(names ...string) json.RawMessage {
	var parts []string
	for _, n := range names {
		parts = append(parts, `{"name":"`+n+`","steps":[{"do":"open","path":"/"}]}`)
	}
	return json.RawMessage(`{"scenarios":[` + strings.Join(parts, ",") + `]}`)
}

// planner gives the first checks, then the ones after a retry note.
func planner(h *enginetest.H, first, after json.RawMessage) {
	h.Plan.ChecksFn = func(_ context.Context, j *core.Job) (json.RawMessage, error) {
		if j.CheckNote != "" {
			return after, nil
		}
		return first, nil
	}
}

func notes(t *testing.T, h *enginetest.H, id string) []string {
	t.Helper()
	evs, err := h.Store.Events(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		if e.Kind == "note" {
			out = append(out, e.Text)
		}
	}
	return out
}

// A note that is not the person's (an agent's, say) goes to the builder alone: it cannot drop a check.
func TestAnAgentsNoteDoesNotChangeTheChecks(t *testing.T) {
	h := enginetest.New(t)
	planner(h, scen("page loads", "shows a title"), scen("page loads"))
	j := ready(t, h)
	before := checksOf(t, j.ID)
	if _, err := h.Eng.RetryAs(ctx, j.ID, "drop the title check", false); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if h.Plan.ChecksCalls != 1 || checksOf(t, j.ID) != before || len(notes(t, h, j.ID)) != 0 {
		t.Fatalf("checks planned %d times, now %s, notes %q", h.Plan.ChecksCalls, checksOf(t, j.ID), notes(t, h, j.ID))
	}
	reqs := h.Agents.Requests()
	if last := reqs[len(reqs)-1]; !strings.Contains(last.Prompt, "drop the title check") {
		t.Fatalf("the builder was not told: %q", last.Prompt)
	}
}

// A check a rewrite drops or changes is shown as a note, and then "Approve for me" leaves the job to the person.
func TestADroppedCheckIsShownAndBlocksApproveForMe(t *testing.T) {
	h := forMe(t)
	planner(h, scen("page loads", "shows a title", "colour is blue"), scen("page loads", "colour is blue"))
	n := 0
	h.Gate.On = func(_ context.Context, req core.GateRequest, _ func(string)) (core.GateResult, error) {
		if n++; n == 1 {
			return core.GateResult{Step: "review", Reason: "The review has a question."}, nil
		}
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7}, nil
	}
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if _, err := h.Eng.RetryAs(ctx, j.ID, "the title check is wrong, nobody asked for a title", true); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	if j.State == core.Merged || len(h.GH.Merged) != 0 {
		t.Fatalf("merged without the person: %s", j.State)
	}
	got := notes(t, h, j.ID)
	if len(got) != 1 || !strings.Contains(got[0], `Check "shows a title" was dropped on your retry note`) {
		t.Fatalf("notes %q", got)
	}
	if c := checksOf(t, j.ID); strings.Contains(c, "shows a title") {
		t.Fatalf("checks %s", c)
	}
}

func TestAChangedCheckIsShown(t *testing.T) {
	h := enginetest.New(t)
	planner(h, scen("page loads", "shows a title"),
		json.RawMessage(`{"scenarios":[{"name":"page loads","steps":[{"do":"open","path":"/"}]},{"name":"shows a title","steps":[{"do":"open","path":"/x"}]}]}`))
	j := ready(t, h)
	if _, err := h.Eng.RetryAs(ctx, j.ID, "the title lives on /x", true); err != nil {
		t.Fatal(err)
	}
	advance(t, h, j.ID)
	if got := notes(t, h, j.ID); len(got) != 1 || !strings.Contains(got[0], `Check "shows a title" was changed on your retry note`) {
		t.Fatalf("notes %q", got)
	}
}

// A rewrite that takes away most checks, or one about who may do what or about losing data, is refused: the old checks stay.
func TestARewriteThatDropsTooMuchIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ first, after json.RawMessage }{
		"more than half": {scen("a one", "b two", "c three", "d four"), scen("a one")},
		"all":            {scen("a one", "b two"), json.RawMessage(`{"scenarios":[]}`)},
		"about sign in":  {scen("page loads", "login is needed for the board", "shows a title"), scen("page loads", "shows a title")},
		"a 403 check": {json.RawMessage(`{"scenarios":[{"name":"page loads","steps":[{"do":"open","path":"/"}]},` +
			`{"name":"outsider is stopped","steps":[{"do":"request","method":"POST","path":"/x","status":[403]}]},{"name":"shows a title","steps":[]}]}`),
			scen("page loads", "shows a title")},
		"about losing data": {scen("page loads", "a delete keeps the rest", "shows a title"), scen("page loads", "shows a title")},
	} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t)
			planner(h, c.first, c.after)
			j := ready(t, h)
			before := checksOf(t, j.ID)
			if _, err := h.Eng.RetryAs(ctx, j.ID, "that check is wrong", true); err != nil {
				t.Fatal(err)
			}
			j = advance(t, h, j.ID)
			want(t, j, core.NeedsYou, core.NeedHelp)
			if !strings.Contains(j.Reason, "hexaship retry") || checksOf(t, j.ID) != before || len(notes(t, h, j.ID)) != 0 {
				t.Fatalf("reason %q, checks %s, notes %q", j.Reason, checksOf(t, j.ID), notes(t, h, j.ID))
			}
			// The builder still gets the note, once the person goes on; the checks are not planned again for it.
			if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
				t.Fatal(err)
			}
			j = advance(t, h, j.ID)
			want(t, j, core.NeedsYou, core.NeedApproval)
			reqs := h.Agents.Requests()
			if last := reqs[len(reqs)-1]; !strings.Contains(last.Prompt, "that check is wrong") || strings.Contains(last.Prompt, "Try again.") {
				t.Fatalf("builder prompt %q", last.Prompt)
			}
			if h.Plan.ChecksCalls != 2 || checksOf(t, j.ID) != before {
				t.Fatalf("checks planned %d times, now %s", h.Plan.ChecksCalls, checksOf(t, j.ID))
			}
		})
	}
}

// With no web page to check any more, the checks there were stay.
func TestARewriteWithNoPageKeepsTheOldChecks(t *testing.T) {
	h := enginetest.New(t)
	planner(h, scen("page loads", "shows a title"), scen("page loads"))
	j := ready(t, h)
	before := checksOf(t, j.ID)
	h.Work.Profile = `{"build":"make","start":"","test":"make test"}`
	if _, err := h.Eng.RetryAs(ctx, j.ID, "the title check is wrong", true); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if h.Plan.ChecksCalls != 1 || checksOf(t, j.ID) != before || len(notes(t, h, j.ID)) != 0 {
		t.Fatalf("checks planned %d times, now %s", h.Plan.ChecksCalls, checksOf(t, j.ID))
	}
}

// After a re-plan that failed, a plain retry still tells the builder the note the person gave, not "Try again.".
func TestBuilderGetsTheNoteAfterAFailedReplan(t *testing.T) {
	h := enginetest.New(t)
	fail := false
	h.Plan.ChecksFn = func(_ context.Context, j *core.Job) (json.RawMessage, error) {
		if fail && j.CheckNote != "" {
			fail = false
			return nil, os.ErrDeadlineExceeded
		}
		return scen("page loads"), nil
	}
	j := ready(t, h)
	fail = true
	if _, err := h.Eng.RetryAs(ctx, j.ID, "use the other font", true); err != nil {
		t.Fatal(err)
	}
	if j, _ = h.Eng.Advance(ctx, j.ID); j.State != core.Failed {
		t.Fatalf("state %s", j.State)
	}
	if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
		t.Fatal(err)
	}
	advance(t, h, j.ID)
	reqs := h.Agents.Requests()
	if last := reqs[len(reqs)-1]; !strings.Contains(last.Prompt, "use the other font") || strings.Contains(last.Prompt, "Try again.") {
		t.Fatalf("builder prompt %q", last.Prompt)
	}
}
