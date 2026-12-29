package cli_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
)

func TestPersonOnlyCommands(t *testing.T) {
	r := newRig(t)
	for _, args := range [][]string{
		{"approvals", "on"}, {"approvals", "on", "--said", "yes"}, {"decide", "1", "abcdef1", "yes"}, {"decide", "1", "abcdef1", "yes", "--said", "ok"}, {"resume"},
	} {
		r.envVar, r.tty = []string{"HEXASHIP_AGENT=1"}, true
		r.code(1, args...)
		if !strings.Contains(r.errb.String(), "agent") {
			t.Fatalf("%v: %s", args, r.errb)
		}
	}
	// Without a terminal it takes the person's own words.
	r.envVar, r.tty = nil, false
	for _, args := range [][]string{{"approvals", "on"}, {"decide", "1", "abcdef1", "yes"}} {
		if code := r.run(args...); code == 0 || code == 2 {
			t.Fatalf("%v: exit %d %s", args, code, r.errb)
		}
	}
}

func TestLiftingTheStopIsThePersons(t *testing.T) {
	r := newRig(t)
	r.tty = false
	r.code(0, "stop", "--all", "--json")
	if strings.Contains(r.out.String(), `"next": "hexaship resume"`) {
		t.Fatal(r.out)
	}
	r.code(1, "resume", "--json")
	if h, _ := r.h.Store.Halted(ctx); !h {
		t.Fatal("lifted without the person")
	}
	r.code(0, "resume", "--said", "carry on")
	if h, _ := r.h.Store.Halted(ctx); h {
		t.Fatal("still stopped")
	}
}

func TestResumeWithAnEmptyIDLiftsNothing(t *testing.T) {
	r := newRig(t)
	r.code(0, "stop", "--all")
	for _, inside := range [][]string{nil, {"HEXASHIP_AGENT=1"}} {
		r.envVar = inside
		for _, args := range [][]string{{"resume", ""}, {"resume", "", "--json"}, {"resume", " "}, {"resume", "", "--said", "go"}} {
			r.code(2, args...)
			if on, _ := r.h.Store.Halted(ctx); !on {
				t.Fatalf("%q lifted the stop", args)
			}
		}
	}
}

// Switching approvals on takes a yes typed at a terminal, as Approve for me does: the person's words passed on are not enough.
func TestApprovalsOnNeedsATerminal(t *testing.T) {
	r := newRig(t)
	r.envVar, r.tty = nil, false
	r.code(1, "settings", "approvals", "on", "--said", "yes, switch it on")
	if !strings.Contains(r.errb.String(), "--said is not enough") {
		t.Fatal(r.errb)
	}
}

type switchGH struct{ *checkGH }

func (switchGH) DismissesStale(context.Context, string, string) (bool, error) { return true, nil }

// switchRig is a repo where the person typed n calls that agreed with Hexaship.
func switchRig(t *testing.T, n int) (*rig, core.IncomingStore) {
	r, gh := checkCLI(t)
	w, err := r.app.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	db, agents := w.Store, w.Agents
	r.app.NewWatcher = func() (*incoming.Watcher, error) {
		return &incoming.Watcher{GH: switchGH{gh}, Store: db, Source: checkSrc{}, Tester: checkTester{}, Agents: agents}, nil
	}
	for pr := 1; pr <= n; pr++ {
		head := fmt.Sprintf("%040d", pr)
		v := core.Verdict{Remote: "o/n", PR: pr, Head: head, Base: "b", Passed: true, Complete: true, Tested: true, CheckVersion: incoming.CheckVersion}
		if err := db.SaveVerdict(ctx, v); err != nil {
			t.Fatal(err)
		}
		if err := db.AddRecord(ctx, core.Record{Remote: "o/n", PR: pr, Head: head, Base: "b", Action: "call: yes", By: incoming.TypedCall}); err != nil {
			t.Fatal(err)
		}
	}
	return r, db
}

func switchedOn(t *testing.T, db core.IncomingStore) []core.Record {
	t.Helper()
	records, _ := db.Records(ctx)
	var out []core.Record
	for _, rec := range records {
		if rec.Action == "approval-on" {
			out = append(out, rec)
		}
	}
	return out
}

func TestApprovalsOnTakesATypedYes(t *testing.T) {
	// An agent's shell with a terminal is not a person at one.
	r, db := switchRig(t, incoming.MinCompared)
	r.envVar, r.tty = []string{"CLAUDECODE=1"}, true
	r.code(1, "settings", "approvals", "on", "--said", "yes")
	if !strings.Contains(r.errb.String(), "--said is not enough") || len(switchedOn(t, db)) != 0 {
		t.Fatal(r.errb)
	}
	// A no at the prompt leaves it off.
	r.envVar = nil
	r.app.In = strings.NewReader("no\n")
	r.code(1, "settings", "approvals", "on")
	if len(switchedOn(t, db)) != 0 {
		t.Fatal("switched on after a no")
	}
	// At a terminal, --said changes nothing: it is the typed yes that switches it on.
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "settings", "approvals", "on", "--said", "go ahead")
	if on := switchedOn(t, db); len(on) != 1 || on[0].By != incoming.TypedCall || !strings.Contains(r.errb.String(), "Type yes") {
		t.Fatalf("%+v %s", on, r.errb)
	}
}

// With too few calls there is no prompt, nothing is switched on, and the person hears the real reason.
func TestApprovalsOnWithoutEnoughCallsNeverSwitchesOn(t *testing.T) {
	r, db := switchRig(t, incoming.MinCompared-1)
	r.tty = true
	r.app.In = strings.NewReader("yes\n")
	r.code(1, "settings", "approvals", "on", "--said", "yes")
	if strings.Contains(r.errb.String(), "Type yes") || !strings.Contains(r.errb.String(), "4 of the 5") || len(switchedOn(t, db)) != 0 {
		t.Fatal(r.errb)
	}
}

// An older install switched on with words passed on is told it no longer counts.
func TestApprovalsSwitchedOnWithPassedOnWordsIsOff(t *testing.T) {
	r, db := switchRig(t, incoming.MinCompared)
	if err := db.AddRecord(ctx, core.Record{Remote: "o/n", Action: "approval-on", By: `you (your words: "yes")`}); err != nil {
		t.Fatal(err)
	}
	r.code(0, "settings", "approvals")
	if out := r.out.String(); !strings.Contains(out, "Approving is off") || !strings.Contains(out, "no longer counts") {
		t.Fatal(out)
	}
}
