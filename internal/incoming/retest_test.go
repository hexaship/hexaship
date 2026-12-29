package incoming_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
)

// approvedByOlderRules approves #1, then leaves its verdict as one from before the rules were numbered, as an approval that
// `watch` gave before the test delta was checked: the next pass tests the same version again.
func approvedByOlderRules(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.on()
	r.open(1, "ann")
	r.once()
	if len(r.gh.approved) != 1 {
		t.Fatalf("approved %v", r.gh.approved)
	}
	old := r.verdict(1)
	old.CheckVersion = 0
	if err := r.store.SaveVerdict(ctx, old); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) lastCancel() core.Record {
	r.t.Helper()
	rs, _ := r.store.Records(ctx)
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].Action == "approval-cancelled" {
			return rs[i]
		}
	}
	r.t.Fatal("no approval was cancelled")
	return core.Record{}
}

// An approval already on GitHub is taken back when the same version, tested again, no longer allows it.
func TestRetestThatNoLongerPassesTakesTheApprovalBack(t *testing.T) {
	cases := map[string]struct {
		set  func(r *rig)
		says string
	}{
		"fails":      {func(r *rig) { r.tester.passed = false }, "did not pass"},
		"unfinished": {func(r *rig) { r.tester.complete = false }, "could not finish"},
		"yours now":  {func(r *rig) { r.src.ch.Files = []string{"billing/x.go"} }, "only you may decide"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := approvedByOlderRules(t)
			before := r.tester.calls
			c.set(r)
			r.once()
			if r.tester.calls != before+1 {
				t.Fatal("the version was not tested again")
			}
			if len(r.gh.dismissed) != 1 || len(r.gh.reviews) != 0 || len(r.gh.approved) != 1 {
				t.Fatalf("dismissed %v standing %v approved %v", r.gh.dismissed, r.gh.reviews, r.gh.approved)
			}
			if got := r.lastCancel(); got.PR != 1 || got.Head != sha(1) || !strings.Contains(got.Why, c.says) {
				t.Fatalf("%+v", got)
			}
			// Nothing comes back on the next pass while the verdict stands.
			r.once()
			if len(r.gh.approved) != 1 || len(r.gh.reviews) != 0 {
				t.Fatalf("approved again: %v", r.gh.approved)
			}
		})
	}
}

// A retest that passes again leaves the approval alone and does not approve twice.
func TestRetestThatPassesKeepsTheApproval(t *testing.T) {
	r := approvedByOlderRules(t)
	r.once()
	if len(r.gh.dismissed) != 0 || len(r.gh.approved) != 1 || len(r.gh.reviews) != 1 {
		t.Fatalf("dismissed %v approved %v", r.gh.dismissed, r.gh.approved)
	}
}

// A usage limit that stops the retest says nothing about the version: the approval stays until a real test says otherwise.
func TestRetestStoppedByAUsageLimitKeepsTheApproval(t *testing.T) {
	r := approvedByOlderRules(t)
	now := time.Now()
	r.w.Now = func() time.Time { return now }
	limit := true
	r.agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) {
		if limit {
			return core.AgentResult{}, core.ErrLimit
		}
		return core.AgentResult{JSON: json.RawMessage(r.answer)}, nil
	}
	r.once()
	if v := r.verdict(1); !v.Waiting {
		t.Fatalf("%+v", v)
	}
	if len(r.gh.dismissed) != 0 {
		t.Fatalf("dismissed %v", r.gh.dismissed)
	}
	limit, now = false, now.Add(time.Hour)
	r.answer = `{"recommend":"reject","summary":"Deletes data.","problems":[{"severity":"error","file":"a.go","text":"drops notes"}],"touches":[]}`
	r.once()
	if len(r.gh.dismissed) != 1 || len(r.gh.approved) != 1 {
		t.Fatalf("dismissed %v approved %v", r.gh.dismissed, r.gh.approved)
	}
}

// A failing verdict already stored while the approval still stands, say after a take-back that could not reach GitHub, is
// acted on first thing in the next pass, even while everything is stopped.
func TestStoredFailingRetestIsTakenBackFirst(t *testing.T) {
	r := approvedByOlderRules(t)
	failed := r.verdict(1)
	failed.Passed, failed.CheckVersion = false, incoming.CheckVersion
	if err := r.store.SaveVerdict(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetHalted(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.w.Once(ctx, "/repo"); !errors.Is(err, core.ErrHalted) {
		t.Fatalf("%v", err)
	}
	if len(r.gh.dismissed) != 1 || !strings.Contains(r.lastCancel().Why, "did not pass") {
		t.Fatalf("dismissed %v", r.gh.dismissed)
	}
}
