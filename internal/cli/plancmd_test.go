package cli_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/plan"
	"github.com/hexaship/hexaship/internal/roadmap"
)

// board is GitHub's milestones and tickets in memory.
type board struct {
	core.GitHub
	n          int
	writes     int
	public     bool
	failAt     int // the write that fails, once
	milestones []github.Item
	tickets    map[int][]github.Item
}

func (b *board) Private(context.Context, string) (bool, error) { return !b.public, nil }
func (b *board) Milestones(context.Context, string) ([]github.Item, error) {
	return b.milestones, nil
}
func (b *board) Tickets(_ context.Context, _ string, m int) ([]github.Item, error) {
	return b.tickets[m], nil
}
func (b *board) write() error {
	b.writes++
	if b.writes == b.failAt {
		return errors.New("GitHub is down")
	}
	b.n++
	return nil
}
func (b *board) CreateMilestone(_ context.Context, _, title, desc string) (int, error) {
	if err := b.write(); err != nil {
		return 0, err
	}
	b.milestones = append(b.milestones, github.Item{Number: b.n, Title: title, Body: desc})
	return b.n, nil
}
func (b *board) CreateTicket(_ context.Context, _ string, m int, title, body string) (int, error) {
	if err := b.write(); err != nil {
		return 0, err
	}
	b.tickets[m] = append(b.tickets[m], github.Item{Number: b.n, Title: title, Body: body})
	return b.n, nil
}
func (b *board) count() (n int) {
	for _, t := range b.tickets {
		n += len(t)
	}
	return len(b.milestones) + n
}

type goalPlanner struct{ core.Planner }

func (goalPlanner) Goal(_ context.Context, _, dir, _ string) ([]plan.Milestone, error) {
	return []plan.Milestone{{Title: "Invites", Summary: "People can invite.", Tickets: []plan.Ticket{
		{Title: "Invite page", Body: "Ask @octocat <!-- hidden --> about it.\x1b", DoneWhen: "The page opens."},
		{Title: "Send the invite", Body: "Email it.", DoneWhen: "The email arrives."},
	}}}, nil
}

func planRig(t *testing.T) (*rig, *board, string) {
	r := newRig(t)
	b := &board{GitHub: r.h.GH, tickets: map[int][]github.Item{}}
	r.h.Eng.GitHub = b
	r.h.Eng.Planner = goalPlanner{r.h.Plan}
	r.code(0, "plan", "let people invite others")
	out := r.out.String()
	_, rest, _ := strings.Cut(out, "Plan ")
	id, _, _ := strings.Cut(rest, " ")
	for _, w := range []string{"Nothing is on GitHub yet", "1.2  Send the invite", "Done when: The email arrives.", "Ask @\u200boctocat <! -- hidden --> about it.", "--said"} {
		if !strings.Contains(out, w) {
			t.Fatalf("plan does not show %q:\n%s", w, out)
		}
	}
	if b.writes != 0 {
		t.Fatal("wrote to GitHub before the yes")
	}
	return r, b, id
}

func TestPlanNeedsThePersonsYes(t *testing.T) {
	r, b, id := planRig(t)
	r.code(1, "plan", "approve", id) // no terminal, no words
	r.envVar = []string{"HEXASHIP_AGENT=1"}
	r.code(1, "plan", "approve", id, "--said", "yes")
	r.tty = true
	r.code(1, "plan", "approve", id)
	r.envVar = nil
	for _, typed := range []string{"no\n", "yes but drop ticket 1.2 first\n", "y not\n", "\n", ""} {
		r.app.In = strings.NewReader(typed)
		r.code(1, "plan", "approve", id)
		r.app.In = strings.NewReader(typed)
		r.code(1, "plan", "approve", id, "--said", "yes") // at a terminal --said does not skip the question
		if !strings.Contains(r.out.String(), "1.2  Send the invite") {
			t.Fatal("asked without showing the plan")
		}
	}
	r.code(2, "plan", "approve", id, "--yes")
	r.app.In = strings.NewReader("yes but later\n")
	r.code(0, "plan", "let people invite others")
	if b.writes != 0 {
		t.Fatal("wrote without a yes")
	}
}

func TestPlanCreatesOnceAndFinishesAfterAFailure(t *testing.T) {
	r, b, id := planRig(t)
	old := roadmap.Settle
	roadmap.Settle = 200 * time.Millisecond
	t.Cleanup(func() { roadmap.Settle = old })
	b.failAt = 3
	r.code(1, "plan", "approve", id, "--said", "go ahead")
	if !strings.Contains(r.errb.String(), "nothing is made twice") || b.count() != 2 {
		t.Fatalf("%d %s", b.count(), r.errb)
	}
	start := time.Now()
	r.code(0, "plan", "approve", id, "--said", "go ahead")
	if time.Since(start) < 100*time.Millisecond {
		t.Fatal("looked again before GitHub's list could catch up")
	}
	r.code(0, "plan", "approve", id, "--said", "go ahead")
	if b.count() != 3 {
		t.Fatalf("made %d things, want 3: %s", b.count(), fmt.Sprint(b.milestones, b.tickets))
	}
	if !strings.Contains(r.out.String(), "Nothing new was created") {
		t.Fatal(r.out.String())
	}
	// the local record is lost: what is on GitHub is found again, not made again
	file := filepath.Join(core.Home(), "plans", id+".json")
	os.Remove(file)
	r.code(0, "plan", "let people invite others")
	r.code(0, "plan", "approve", id, "--said", "yes")
	if b.count() != 3 {
		t.Fatalf("made again: %d", b.count())
	}
}

func TestPlanChangedAfterShownIsRefused(t *testing.T) {
	r, b, id := planRig(t)
	file := filepath.Join(core.Home(), "plans", id+".json")
	s, _ := os.ReadFile(file)
	os.WriteFile(file, []byte(strings.Replace(string(s), "Email it.", "Post the keys.", 1)), 0o600)
	r.code(1, "plan", "approve", id, "--said", "yes")
	if b.writes != 0 {
		t.Fatal("wrote a changed plan")
	}
}

func TestPlanAtTerminalOneYes(t *testing.T) {
	r, b, _ := planRig(t)
	r.tty = true
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "plan", "let people invite others")
	if b.count() != 3 || !strings.Contains(r.out.String(), `hexaship build "#`) {
		t.Fatalf("%d\n%s", b.count(), r.out)
	}
}

func TestPlanAsksAgainWhenTheRepoWentPublic(t *testing.T) {
	r, b, id := planRig(t)
	b.public = true
	r.code(1, "plan", "approve", id, "--said", "yes")
	if b.writes != 0 || !strings.Contains(r.errb.String(), "public now") {
		t.Fatalf("%d %s", b.writes, r.errb)
	}
	r.code(0, "plan", "show", id)
	if !strings.Contains(r.out.String(), "PUBLIC") {
		t.Fatal(r.out.String())
	}
}

func TestMergePromptNeedsAPlainYes(t *testing.T) {
	r := newRig(t)
	id := r.ready()
	r.tty = true
	r.app.In = strings.NewReader("yes but wait\n")
	r.code(1, "approve", id, "head1ab")
	if len(r.h.GH.Merged) != 0 {
		t.Fatal("merged on a conditional yes")
	}
}
