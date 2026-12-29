package incoming_test

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

func setCI(r *rig, n int, ci string) {
	p := r.gh.prs[n]
	p.CI = ci
	r.gh.prs[n] = p
}

// GitHub's own checks must have passed before Hexaship approves; once they do, it approves without testing again.
func TestNoApprovalUntilGitHubChecksPass(t *testing.T) {
	for name, c := range map[string]struct{ ci, says string }{
		"failed":  {core.CIFailed, "GitHub's checks have not passed"},
		"pending": {core.CIPending, "GitHub's checks have not passed"},
		"unread":  {"", "GitHub's checks could not be read"},
		// An empty list proves nothing: it fails closed, as a job of ours does.
		"none reported": {core.CINone, "GitHub reports no checks on it"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.on()
			r.open(1, "ann")
			setCI(r, 1, c.ci)
			out := r.once()
			if len(r.gh.approved) != 0 || len(out) != 1 || !strings.Contains(out[0].Note, c.says) {
				t.Fatalf("approved %v, %+v", r.gh.approved, out)
			}
			tested := r.tester.calls
			setCI(r, 1, core.CIPassed)
			r.once()
			if len(r.gh.approved) != 1 || r.tester.calls != tested {
				t.Fatalf("approved %v, tested %d then %d times", r.gh.approved, tested, r.tester.calls)
			}
		})
	}
}

// An approval is taken back when a check on GitHub goes red after it, and not for one that only runs again.
func TestApprovalTakenBackWhenGitHubChecksGoRed(t *testing.T) {
	r := newRig(t)
	r.on()
	r.open(1, "ann")
	r.once()
	setCI(r, 1, core.CIPending)
	r.once()
	if len(r.gh.approved) != 1 || len(r.gh.dismissed) != 0 {
		t.Fatalf("approved %v dismissed %v", r.gh.approved, r.gh.dismissed)
	}
	setCI(r, 1, core.CIFailed)
	r.once()
	if len(r.gh.dismissed) != 1 || len(r.gh.approved) != 1 {
		t.Fatalf("approved %v dismissed %v", r.gh.approved, r.gh.dismissed)
	}
	records, _ := r.store.Records(ctx)
	last := records[len(records)-1]
	for _, x := range records {
		if x.Action == "approval-cancelled" {
			last = x
		}
	}
	if last.Action != "approval-cancelled" || !strings.Contains(last.Why, "a check on GitHub failed") {
		t.Fatalf("%+v", last)
	}
}

func TestCheckTurningRedWhileApprovingIsTakenBack(t *testing.T) {
	r := newRig(t)
	r.on()
	r.open(1, "ann")
	r.gh.onApprove = func() { setCI(r, 1, core.CIFailed) }
	r.once()
	if len(r.gh.approved) != 1 || len(r.gh.dismissed) != 1 {
		t.Fatalf("approved %v dismissed %v", r.gh.approved, r.gh.dismissed)
	}
}

// A standing approval whose checks cannot be read is reported and stays; one with no checks reported is taken back. Neither
// stops the pass: another pull request in the same pass is still tested and approved.
func TestStandingApprovalWithoutReadableChecksDoesNotStopThePass(t *testing.T) {
	for name, c := range map[string]struct {
		ci        string
		dismissed bool
		said      string
	}{
		"unreadable":    {"", false, "could not read GitHub's checks"},
		"none reported": {core.CINone, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			var said []string
			r.w.Say = func(s string) { said = append(said, s) }
			r.on()
			r.open(1, "ann")
			r.once()
			if len(r.gh.approved) != 1 {
				t.Fatalf("approved %v", r.gh.approved)
			}
			setCI(r, 1, c.ci)
			r.open(2, "ann") // arrives in the same pass
			r.once()
			if (len(r.gh.dismissed) == 1) != c.dismissed || len(r.gh.approved) != 2 {
				t.Fatalf("approved %v dismissed %v", r.gh.approved, r.gh.dismissed)
			}
			if c.said != "" && !strings.Contains(strings.Join(said, "\n"), c.said) {
				t.Fatalf("said %q", said)
			}
			if c.dismissed {
				records, _ := r.store.Records(ctx)
				found := false
				for _, x := range records {
					found = found || x.Action == "approval-cancelled" && x.PR == 1 && strings.Contains(x.Why, "GitHub reports no checks on it")
				}
				if !found {
					t.Fatalf("records %+v", records)
				}
			}
		})
	}
}
