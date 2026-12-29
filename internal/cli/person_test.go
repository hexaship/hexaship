package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

func sensitiveRig(t *testing.T, r *rig, file string) string {
	t.Helper()
	r.h.Work.Files, r.h.GH.Files = []string{file}, []string{file}
	return r.ready()
}

// Over MCP, the answer to approving a sensitive job is the dashboard link, and nothing is approved.
func TestMCPApproveOfASensitiveJobAnswersWithTheDashboardLink(t *testing.T) {
	r := newRig(t)
	id := sensitiveRig(t, r, "src/billing/charge.go")
	texts, errs := r.mcpSession(tool("approve", map[string]any{"id": id, "commit": "head1ab", "said": "yes, merge it"}))
	if !errs[0] || !noAddress(texts[0]) || !strings.Contains(texts[0], "payments") {
		t.Fatalf("%v %v", texts, errs)
	}
	if len(r.h.GH.Merged) != 0 || len(r.h.GH.Approved) != 0 {
		t.Fatal("approved by relayed words")
	}
	if ds, _ := r.h.Store.Decisions(ctx, id); len(ds) != 0 {
		t.Fatalf("%+v", ds)
	}
	r.code(0, "inbox")
	if !noAddress(r.out.String()) || strings.Contains(r.out.String(), "--said") {
		t.Fatal(r.out.String())
	}
}

// At a terminal a sensitive job is asked about even with --yes; without one it is refused, whatever is passed on.
func TestCLIApproveOfASensitiveJobNeedsATerminal(t *testing.T) {
	r := newRig(t)
	id := sensitiveRig(t, r, "auth/login.go")
	r.code(1, "approve", id, "head1ab", "--said", "yes")
	if !noAddress(r.errb.String()) || len(r.h.GH.Merged) != 0 {
		t.Fatal(r.errb.String())
	}
	r.tty = true
	r.app.In = strings.NewReader("no\n")
	r.code(1, "approve", id, "head1ab", "--yes")
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "approve", id, "head1ab")
	ds, _ := r.h.Store.Decisions(ctx, id)
	if len(ds) != 1 || ds[0].Via != core.ViaTerminal {
		t.Fatalf("%+v", ds)
	}
}

// An ordinary job keeps approval over MCP, recorded and shown as relayed.
func TestMCPApproveOfAnOrdinaryJobIsRecordedAsRelayed(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	texts, errs := r.mcpSession(tool("approve", map[string]any{"id": id, "commit": "head1ab", "said": "Yes, ship it"}))
	if errs[0] {
		t.Fatal(texts)
	}
	r.code(0, "show", id)
	if !strings.Contains(r.out.String(), "approve by person (relayed)") || !strings.Contains(r.out.String(), "Your yes was relayed") {
		t.Fatal(r.out.String())
	}
	r.code(0, "decisions")
	if !strings.Contains(r.out.String(), "you, relayed by an agent or script") {
		t.Fatal(r.out.String())
	}
}

// The dashboard's button counts as the person: for the push of a pipeline change and then for the merge.
func TestDashboardAllowsThePushAndApproves(t *testing.T) {
	r := real(t)
	r.h.Work.Files, r.h.GH.Files = []string{".github/workflows/ci.yml"}, []string{".github/workflows/ci.yml"}
	id := r.job("change the pipeline")
	if j := r.stored(id); j.Need != core.NeedPush {
		t.Fatalf("%+v", j)
	}
	r.code(1, "approve", id, "head1ab", "--said", "push it")
	p := r.page()
	yes := func() {
		t.Helper()
		if code, body := p.post("/api/job/"+id+"/approve", m{"commit": "head1ab", "text": "yes"}); code != 200 {
			t.Fatal(code, body)
		}
	}
	yes()
	if j := r.stored(id); j.State != core.Checking || !slices.Contains(r.spawn, id) {
		t.Fatalf("%+v %v", j, r.spawn)
	}
	if _, err := r.h.Eng.Advance(ctx, id); err != nil {
		t.Fatal(err)
	}
	yes()
	if j := r.stored(id); j.State != core.Merged {
		t.Fatalf("%+v", j)
	}
	ds, _ := r.h.Eng.Store.Decisions(ctx, id) // the real store keeps how each arrived
	if len(ds) != 2 || ds[0].Action != "allow-push" || ds[0].Via != core.ViaDashboard || ds[1].Action != "approve" || ds[1].Via != core.ViaDashboard {
		t.Fatalf("%+v", ds)
	}
}

// Agents run their commands in a pseudo-terminal, so a terminal alone is not a person: their shell's marks make it relayed.
func TestAnAgentsShellWithATerminalIsRelayed(t *testing.T) {
	for _, mark := range []string{"CLAUDECODE=1", "GEMINI_CLI=1", "CODEX_CI=1", "CODEX_SANDBOX=seatbelt", "CODEX_THREAD_ID=abc"} {
		t.Run(mark, func(t *testing.T) {
			r := newRig(t)
			id := sensitiveRig(t, r, "auth/login.go")
			r.tty, r.envVar = true, []string{mark}
			r.app.In = strings.NewReader("yes\n")
			r.code(1, "approve", id, "head1ab")
			if !noAddress(r.errb.String()) || len(r.h.GH.Merged) != 0 {
				t.Fatal(r.errb.String())
			}
			if ds, _ := r.h.Store.Decisions(ctx, id); len(ds) != 0 {
				t.Fatalf("%+v", ds)
			}
		})
	}
	t.Run("an ordinary job is recorded as relayed, and needs their words", func(t *testing.T) {
		r := newRig(t)
		id := r.ready()
		r.tty, r.envVar = true, []string{"GEMINI_CLI=1"}
		r.code(1, "approve", id, "head1ab")
		r.code(0, "approve", id, "head1ab", "--said", "yes, ship it")
		if ds, _ := r.h.Store.Decisions(ctx, id); len(ds) != 1 || ds[0].Via != core.ViaRelayed {
			t.Fatalf("%+v", ds)
		}
	})
	t.Run("a variable set to 0 is no mark", func(t *testing.T) {
		r := newRig(t)
		id := r.ready()
		r.tty, r.envVar = true, []string{"CLAUDECODE=0"}
		r.app.In = strings.NewReader("yes\n")
		r.code(0, "approve", id, "head1ab")
		if ds, _ := r.h.Store.Decisions(ctx, id); len(ds) != 1 || ds[0].Via != core.ViaTerminal {
			t.Fatalf("%+v", ds)
		}
	})
}

// --yes does not allow a push either: the question about the pipeline change is asked at the terminal.
func TestYesAtATerminalStillAsksBeforeAPush(t *testing.T) {
	r := real(t)
	r.h.Work.Files, r.h.GH.Files = []string{".github/workflows/ci.yml"}, []string{".github/workflows/ci.yml"}
	id := r.job("change the pipeline")
	r.tty = true
	r.app.In = strings.NewReader("no\n")
	r.code(1, "approve", id, "head1ab", "--yes")
	if !strings.Contains(r.errb.String(), "Push job") || r.stored(id).Need != core.NeedPush {
		t.Fatal(r.errb.String())
	}
	if ds, _ := r.h.Eng.Store.Decisions(ctx, id); len(ds) != 0 {
		t.Fatalf("%+v", ds)
	}
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "approve", id, "head1ab", "--yes")
	if ds, _ := r.h.Eng.Store.Decisions(ctx, id); len(ds) != 1 || ds[0].Action != "allow-push" || ds[0].Via != core.ViaTerminal {
		t.Fatalf("%+v", ds)
	}
}

// Approve for me goes on for every job after, so an agent's shell with a terminal on stdin cannot switch it on.
func TestAnAgentsShellCannotSwitchOnApproveForMe(t *testing.T) {
	r := newRig(t)
	r.tty, r.envVar = true, []string{"CLAUDECODE=1"}
	r.app.In = strings.NewReader("yes\n")
	r.code(1, "settings", "approve-for-me", "on")
	if !strings.Contains(r.errb.String(), "only be switched on at a terminal") {
		t.Fatal(r.errb.String())
	}
}

// noAddress says the text sends the person to their dashboard without saying where it is: an agent reads it.
func noAddress(text string) bool {
	return strings.Contains(text, "dashboard") && !strings.Contains(text, "127.0.0.1") && !strings.Contains(text, "localhost") && !strings.Contains(text, "/#/job/")
}
