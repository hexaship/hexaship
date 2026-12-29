package cli_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
)

const older = "checked by an older version, retry to check it again"

// A job that waits with no receipt for its version says why, in show and in the inbox.
func TestAWaitingJobWithNoReceiptSaysItWasCheckedByAnOlderVersion(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.code(0, "inbox")
	if strings.Contains(r.out.String(), older) {
		t.Fatal(r.out)
	}
	// The latest check left no receipt, as with a job from before receipts.
	if err := r.h.Store.AddEvent(ctx, core.Event{JobID: id, At: time.Now(), Kind: "for-me-check"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"show", id}, {"inbox"}, {"show", id, "--json"}} {
		r.code(0, args...)
		if out := r.out.String(); !strings.Contains(out, older) || !strings.Contains(out, "hexaship retry "+id) ||
			strings.Contains(out, "Show the person") || strings.Contains(out, "hexaship approve") {
			t.Fatalf("%v: %s", args, out)
		}
	}
}

// A pass from before the tests were compared is not shown as a recommendation.
func TestPrsDoesNotRecommendAnOldPass(t *testing.T) {
	r, _ := checkCLI(t)
	w, err := r.app.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	v := core.Verdict{Remote: "o/n", PR: 7, Head: strings.Repeat("b", 40), Base: strings.Repeat("a", 40), Passed: true, Complete: true, Tested: true}
	if err := w.Store.SaveVerdict(ctx, v); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"prs", "7"}, {"prs", "7", "--json"}} {
		r.code(0, args...)
		if out := r.out.String(); !strings.Contains(out, older) || strings.Contains(out, "Recommendation: approve") ||
			strings.Contains(out, `"recommendation": "approve"`) || strings.Contains(out, "Your call") {
			t.Fatalf("%v: %s", args, out)
		}
	}
	r.code(0, "decide", "7", v.Head, "yes", "--said", "yes")
	if out := r.out.String(); !strings.Contains(out, "hexaship watch --once") || strings.Contains(out, "retry") {
		t.Fatal(out)
	}
}

// A call passed on with --said does not count toward switching approving on; one typed at a terminal does.
func TestARelayedCallIsNotCompared(t *testing.T) {
	r, _ := checkCLI(t)
	w, err := r.app.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	head, base := strings.Repeat("b", 40), strings.Repeat("a", 40)
	v := core.Verdict{Remote: "o/n", PR: 7, Head: head, Base: base, Passed: true, Complete: true, Tested: true, CheckVersion: incoming.CheckVersion}
	if err := w.Store.SaveVerdict(ctx, v); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		records, _ := w.Store.Records(ctx)
		return len(incoming.Compared(records, []core.Verdict{v}, "o/n"))
	}
	r.tty = false
	r.code(0, "decide", "7", head, "yes", "--said", "yes")
	r.tty = true
	r.code(0, "decide", "7", head, "yes", "--said", "yes")
	if n := count(); n != 0 {
		t.Fatalf("relayed calls counted: %d", n)
	}
	r.code(0, "decide", "7", head, "yes")
	if n := count(); n != 1 {
		t.Fatalf("typed call not counted: %d", n)
	}
}
