package incoming_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
)

// Only a yes typed at a terminal switches approving on, and one switched on with words passed on, before that rule, is off.
func TestOnlyATypedYesSwitchesApprovingOn(t *testing.T) {
	r := newRig(t)
	for i := 30; i < 30+incoming.MinCompared; i++ {
		r.open(i, "ann")
	}
	r.once()
	for i := 30; i < 30+incoming.MinCompared; i++ {
		if _, err := incoming.Call(ctx, r.store, "o/n", i, sha(i), true, incoming.TypedCall, ""); err != nil {
			t.Fatal(err)
		}
		delete(r.gh.prs, i)
	}
	err := incoming.SetApproval(ctx, r.store, r.gh, "o/n", "main", true, `you (your words: "yes")`)
	if err == nil || !strings.Contains(err.Error(), "--said is not enough") {
		t.Fatalf("%v", err)
	}
	// An older install's switch, made with words passed on, is written in the records as it was.
	if err := r.store.AddRecord(ctx, core.Record{Remote: "o/n", Action: "approval-on", By: `you (your words: "yes")`, Why: "agreed"}); err != nil {
		t.Fatal(err)
	}
	records, _ := r.store.Records(ctx)
	if on, _ := incoming.ApprovalOn(records, "o/n"); on || !incoming.OnByPassedOnWords(records, "o/n") {
		t.Fatal("a switch made with words passed on still counts")
	}
	r.open(1, "ann")
	r.once()
	if len(r.gh.approved) != 0 {
		t.Fatalf("approved %v", r.gh.approved)
	}
	if err := incoming.SetApproval(ctx, r.store, r.gh, "o/n", "main", true, incoming.TypedCall); err != nil {
		t.Fatal(err)
	}
	records, _ = r.store.Records(ctx)
	if on, by := incoming.ApprovalOn(records, "o/n"); !on || !strings.HasPrefix(by, incoming.TypedCall) || incoming.OnByPassedOnWords(records, "o/n") {
		t.Fatalf("on %v by %q", on, by)
	}
	r.once()
	if len(r.gh.approved) != 1 {
		t.Fatalf("approved %v", r.gh.approved)
	}
}

// The real reason comes first: with too few calls, words passed on hear that, not only that --said is not enough.
func TestSwitchingOnSaysTheRealReasonFirst(t *testing.T) {
	r := newRig(t)
	err := incoming.SetApproval(ctx, r.store, r.gh, "o/n", "main", true, `you (your words: "yes")`)
	if err == nil || !strings.Contains(err.Error(), "0 of the 5") {
		t.Fatalf("%v", err)
	}
}

// What was approved while approving stood on words passed on is taken back by the next pass.
func TestApprovalsUnderPassedOnWordsAreTakenBack(t *testing.T) {
	r := newRig(t)
	r.on()
	r.open(1, "ann")
	r.once()
	if len(r.gh.approved) != 1 {
		t.Fatalf("approved %v", r.gh.approved)
	}
	if err := r.store.AddRecord(ctx, core.Record{Remote: "o/n", Action: "approval-on", By: `you (your words: "yes")`}); err != nil {
		t.Fatal(err)
	}
	// Taken back even while everything is stopped, and then settled: the switch is recorded off, so later passes do not look again.
	if err := r.store.SetHalted(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.w.Once(ctx, "/repo"); err == nil {
		t.Fatal("ran while stopped")
	}
	records, _ := r.store.Records(ctx)
	if len(r.gh.dismissed) != 1 || len(r.gh.approved) != 1 || incoming.OnByPassedOnWords(records, "o/n") {
		t.Fatalf("dismissed %v approved %v", r.gh.dismissed, r.gh.approved)
	}
	if last := records[len(records)-1]; last.Action != "approval-off" || last.By != "hexaship" {
		t.Fatalf("%+v", last)
	}
}

// A typed yes after a switch made with words passed on counts again, and nothing is taken back for it.
func TestATypedYesAfterPassedOnWordsCounts(t *testing.T) {
	r := newRig(t)
	r.on()
	if err := r.store.AddRecord(ctx, core.Record{Remote: "o/n", Action: "approval-on", By: `you (your words: "yes")`}); err != nil {
		t.Fatal(err)
	}
	if err := incoming.SetApproval(ctx, r.store, r.gh, "o/n", "main", true, incoming.TypedCall); err != nil {
		t.Fatal(err)
	}
	r.open(1, "ann")
	r.once()
	r.once()
	if len(r.gh.approved) != 1 || len(r.gh.dismissed) != 0 {
		t.Fatalf("approved %v dismissed %v", r.gh.approved, r.gh.dismissed)
	}
}

// While an approval cannot be taken back, the switch is not settled, and the next pass tries again.
func TestPassedOnSwitchSettlesOnlyWhenAllIsTakenBack(t *testing.T) {
	r := newRig(t)
	r.on()
	r.open(1, "ann")
	r.once()
	if err := r.store.AddRecord(ctx, core.Record{Remote: "o/n", Action: "approval-on", By: `you (your words: "yes")`}); err != nil {
		t.Fatal(err)
	}
	r.gh.mineErr = errors.New("GitHub is down")
	r.once()
	records, _ := r.store.Records(ctx)
	if len(r.gh.dismissed) != 0 || !incoming.OnByPassedOnWords(records, "o/n") {
		t.Fatalf("dismissed %v, settled while an approval stood", r.gh.dismissed)
	}
	r.gh.mineErr = nil
	r.once()
	r.once()
	records, _ = r.store.Records(ctx)
	if len(r.gh.dismissed) != 1 || incoming.OnByPassedOnWords(records, "o/n") || len(r.gh.approved) != 1 {
		t.Fatalf("dismissed %v approved %v", r.gh.dismissed, r.gh.approved)
	}
}
