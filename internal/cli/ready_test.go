package cli_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every surface that shows a job waiting for a yes says what it waits on while GitHub's checks are not green.
func TestSurfacesNeverCallAJobReadyWithoutGreenChecks(t *testing.T) {
	for name, c := range map[string]struct {
		notPassing, failed     bool
		checks, says, next, on string
	}{
		"green":   {says: "Checked and ready for your yes.", next: "Show the person"},
		"pending": {notPassing: true, checks: "pending", says: "Waiting for GitHub checks to finish (2 running).", next: "wait, then run hexaship inbox", on: "waiting for GitHub checks"},
		"red":     {notPassing: true, failed: true, checks: "failed", says: "GitHub checks failed: test.", next: "hexaship retry j1 --note", on: "GitHub checks failed"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.ready() // set to wait while green: what GitHub says now still counts
			r.h.GH.NotPassing, r.h.GH.Failed = c.notPassing, c.failed
			check := func(what, got string, want ...string) {
				t.Helper()
				for _, w := range want {
					if !strings.Contains(got, w) {
						t.Errorf("%s: no %q in\n%s", what, w, got)
					}
				}
				if c.checks != "" && (strings.Contains(got, "hexaship approve") || strings.Contains(got, "Show the person")) {
					t.Errorf("%s asks for a yes:\n%s", what, got)
				}
			}
			r.code(0, "inbox")
			check("inbox", r.out.String(), c.says, c.next)
			r.code(0, "status")
			check("status", r.out.String(), c.on)

			texts, _ := r.mcpSession(tool("inbox", nil))
			var got struct {
				Jobs []struct{ Reason, Next, Checks string }
			}
			if err := json.Unmarshal([]byte(texts[0]), &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Jobs) != 1 || got.Jobs[0].Checks != c.checks || !strings.HasPrefix(got.Jobs[0].Reason, c.says) ||
				!strings.HasPrefix(got.Jobs[0].Next, c.next) {
				t.Errorf("mcp: %s", texts[0])
			}

			_, body := r.page().get("/api/jobs")
			if c.checks == "" && strings.Contains(body, `"checks"`) || c.checks != "" && !strings.Contains(body, `"checks":"`+c.checks+`"`) {
				t.Errorf("dashboard: %s", body)
			}
			if c.checks != "" && strings.Contains(body, "ready for your yes") {
				t.Errorf("dashboard says ready: %s", body)
			}
		})
	}
}

func TestInboxSaysWhichBrowserCheckWasNotRun(t *testing.T) {
	r := newRig(t)
	r.h.Plan.Notes = []string{"Left out: the list stays: it could fail on a correct change."}
	r.ready()
	const says = "Browser check not run: the list stays: it could fail on a correct change."
	r.code(0, "inbox")
	if !strings.Contains(r.out.String(), says) {
		t.Error(r.out)
	}
	r.code(0, "inbox", "--json")
	if !strings.Contains(r.out.String(), says) {
		t.Error(r.out)
	}
}

// Showing several waiting jobs asks GitHub about them side by side, not one after another.
func TestWaitingJobsAreAskedAboutTogether(t *testing.T) {
	r := newRig(t)
	r.ready()
	r.ready()
	both := make(chan struct{})
	var mu sync.Mutex
	inside, alone := 0, false
	r.h.GH.OnChecks = func() {
		mu.Lock()
		inside++
		if inside == 2 {
			close(both)
		}
		mu.Unlock()
		select {
		case <-both:
		case <-time.After(2 * time.Second):
			mu.Lock()
			alone = true
			mu.Unlock()
		}
	}
	r.code(0, "inbox")
	if alone || inside != 2 {
		t.Fatalf("one after another: %d asked", inside)
	}
}
