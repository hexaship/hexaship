package incoming_test

import (
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
)

// Neither shape of verdict from before the rules were numbered counts: without a test delta, or with one.
func TestOnlyVerdictsByTheseRulesCount(t *testing.T) {
	var records []core.Record
	var verdicts []core.Verdict
	add := func(pr, version int, delta []string) {
		records = append(records, core.Record{Remote: "o/n", PR: pr, Head: "h", Base: "b", Action: "call: yes", By: incoming.TypedCall})
		verdicts = append(verdicts, core.Verdict{Remote: "o/n", PR: pr, Head: "h", Base: "b", Passed: true, Complete: true, Tested: true,
			TestDelta: delta, CheckVersion: version})
	}
	add(1, 0, nil)
	add(2, 0, []string{"No change"})
	if same := incoming.Compared(records, verdicts, "o/n"); len(same) != 0 {
		t.Fatalf("%+v", same)
	}
	add(3, incoming.CheckVersion, []string{"No change"})
	if same := incoming.Compared(records, verdicts, "o/n"); len(same) != 1 {
		t.Fatalf("%+v", same)
	}
}

// A newest call that was passed on takes an agreement out, and cannot take a disagreement out.
func TestAPassedOnCallAfterATypedOne(t *testing.T) {
	v := []core.Verdict{{Remote: "o/n", PR: 1, Head: "h", Base: "b", Passed: true, Complete: true, Tested: true, CheckVersion: incoming.CheckVersion}}
	call := func(action, by string) core.Record {
		return core.Record{Remote: "o/n", PR: 1, Head: "h", Base: "b", Action: action, By: by}
	}
	yes, no := call("call: yes", incoming.TypedCall), call("call: no", incoming.TypedCall)
	for _, by := range []string{`you (your words: "no")`, "some new wording"} {
		if same := incoming.Compared([]core.Record{yes, call("call: no", by)}, v, "o/n"); len(same) != 0 {
			t.Fatalf("%s: %+v", by, same)
		}
		if same := incoming.Compared([]core.Record{no, call("call: yes", by)}, v, "o/n"); len(same) != 1 || same[0].Agreed {
			t.Fatalf("%s: %+v", by, same)
		}
		if same := incoming.Compared([]core.Record{yes, call("call: no", by), yes}, v, "o/n"); len(same) != 1 {
			t.Fatalf("%s: %+v", by, same)
		}
	}
}

// Watching tests again what either shape of older verdict was made on.
func TestAnOlderVerdictIsTestedAgain(t *testing.T) {
	for _, delta := range [][]string{nil, {"No change"}} {
		r := newRig(t)
		r.open(1, "ann")
		r.once()
		old := r.verdict(1)
		old.CheckVersion, old.TestDelta = 0, delta
		if err := r.store.SaveVerdict(ctx, old); err != nil {
			t.Fatal(err)
		}
		before := r.tester.calls
		r.once()
		if r.tester.calls != before+1 || r.verdict(1).CheckVersion != incoming.CheckVersion {
			t.Fatalf("%q: %d tests, %+v", delta, r.tester.calls-before, r.verdict(1))
		}
	}
}
