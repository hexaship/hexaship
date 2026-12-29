package engine_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/risk"
)

type ticketGH struct {
	*enginetest.GitHub
	body   string
	texts  []string
	closed []int
	err    error
}

func (g *ticketGH) Issue(context.Context, string, int) (string, string, error) {
	return "Add the thing", g.body, nil
}
func (g *ticketGH) TicketStatus(_ context.Context, _ string, n int, text string) error {
	g.texts = append(g.texts, fmt.Sprintf("#%d %s", n, text))
	return g.err
}
func (g *ticketGH) CloseTicket(_ context.Context, _ string, n int) error {
	g.closed = append(g.closed, n)
	return g.err
}

func ticketJob(t *testing.T, g *ticketGH) (*enginetest.H, *core.Job) {
	h := enginetest.New(t)
	g.GitHub = h.GH
	h.Eng.GitHub = g
	j, err := h.Eng.Start(ctx, "/repo", "", 12, "claude")
	if err != nil {
		t.Fatal(err)
	}
	h.GH.Store, h.GH.JobID = h.Store, j.ID
	return h, j
}

func TestTicketFollowsTheJobAndCloses(t *testing.T) {
	g := &ticketGH{body: "Please. Thanks.\u202e"}
	h, j := ticketJob(t, g)
	if j.Request != "Add the thing\n\nPlease. Thanks." {
		t.Fatalf("odd characters reached the request: %q", j.Request)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if len(g.closed) != 0 {
		t.Fatal("closed before the merge")
	}
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(g.texts, "\n")
	for _, w := range []string{"#12 ", "Planning", "Building", "Checking", "Built and checked. Waiting for a yes to merge pull request #7.", "Done. Merged pull request #7"} {
		if !strings.Contains(all, w) {
			t.Fatalf("ticket never said %q:\n%s", w, all)
		}
	}
	if len(g.closed) != 1 || g.closed[0] != 12 {
		t.Fatalf("closed %v", g.closed)
	}
}

func TestTicketWarnsWithoutSharingUntestedPaths(t *testing.T) {
	g := &ticketGH{}
	h, j := ticketJob(t, g)
	const path = "internal/box/@name #1.go"
	h.Eng.Untested = risk.UntestedBy
	h.Work.Files, h.Work.Rules = []string{path}, untestedRules
	h.GH.Files = h.Work.Files
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if !strings.Contains(j.Reason, path) {
		t.Fatalf("expected hostile path in job reason: %q", j.Reason)
	}
	for _, text := range g.texts {
		if strings.Contains(text, "@name") || strings.Contains(text, " #1.go") {
			t.Fatalf("ticket exposed a file name: %q", text)
		}
	}
	got := g.texts[len(g.texts)-1]
	if !strings.Contains(got, "NOT TESTED: Some checks did not run. See the pull request and run them before approving. Waiting for a yes to merge pull request #7.") {
		t.Fatalf("missing approval warning: %q", got)
	}
}

func TestTicketFailureNeverFailsTheJob(t *testing.T) {
	g := &ticketGH{err: errors.New("GitHub is down")}
	h, j := ticketJob(t, g)
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "yes")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
	evs, _ := h.Store.Events(ctx, j.ID)
	if !strings.Contains(fmt.Sprint(evs), "Close it on GitHub") {
		t.Fatal("the person was not told to close the ticket")
	}
}

func TestTicketNeverCarriesThePlan(t *testing.T) {
	g := &ticketGH{}
	h, j := ticketJob(t, g)
	h.Plan.PlanFn = func(context.Context, *core.Job) (core.Plan, error) {
		return core.Plan{Title: "SECRETPLAN", Slug: "s", Questions: []string{"SECRETQUESTION?"}}, nil
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedAnswer)
	if all := strings.Join(g.texts, "\n"); strings.Contains(all, "SECRET") {
		t.Fatal(all)
	}
}
