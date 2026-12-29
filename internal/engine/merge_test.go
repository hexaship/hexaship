package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

// merging leaves a job as a process that died between the yes and the merge would.
func merging(t *testing.T, h *enginetest.H, approved bool) *core.Job {
	t.Helper()
	j := ready(t, h)
	if approved {
		if err := h.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "approve", By: "person", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Store.Update(ctx, j.ID, func(j *core.Job) error { j.State, j.Need = core.Merging, ""; return nil }); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestResumedMergeRunsApprovesChecks(t *testing.T) {
	for name, set := range map[string]func(*enginetest.H){
		"checks running": func(h *enginetest.H) { h.GH.NotPassing = true },
		"conflict":       func(h *enginetest.H) { h.GH.Mergeable = "CONFLICTING" },
		"review refused": func(h *enginetest.H) { h.GH.ApproveErr = errors.New("no") },
	} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t)
			j := merging(t, h, true)
			set(h)
			j = advance(t, h, j.ID)
			want(t, j, core.NeedsYou, core.NeedApproval)
			if len(h.GH.Merged) != 0 {
				t.Fatalf("merged %v", h.GH.Merged)
			}
		})
	}
	t.Run("no recorded yes", func(t *testing.T) {
		h := enginetest.New(t)
		j := advance(t, h, merging(t, h, false).ID)
		want(t, j, core.NeedsYou, core.NeedApproval)
		if len(h.GH.Merged)+len(h.GH.Approved) != 0 {
			t.Fatal("approved or merged without a yes")
		}
	})
}

func TestStopSwitchRightBeforeEveryGitHubCall(t *testing.T) {
	// The switch comes on while the review is being posted: the merge must not follow.
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.OnApprove = func() { h.Store.SetHalted(ctx, true) }
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if !errors.Is(err, engine.ErrHalted) || len(h.GH.Merged) != 0 {
		t.Fatalf("err %v merged %v", err, h.GH.Merged)
	}
	want(t, j, core.NeedsYou, core.NeedApproval)
	// Lifting it merges nothing by itself.
	if err := h.Eng.ResumeAll(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if len(h.GH.Merged) != 0 {
		t.Fatal("merged after resume without a new yes")
	}
}

func TestStopAllDropsAnUnfinishedMerge(t *testing.T) {
	h := enginetest.New(t)
	j := merging(t, h, true)
	if err := h.Eng.StopAll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.Eng.ResumeAll(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	j = advance(t, h, j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if len(h.GH.Merged) != 0 || !strings.Contains(j.Reason, "approve it again") {
		t.Fatalf("%v %q", h.GH.Merged, j.Reason)
	}
}

// mergedMeanwhile shows StopAll a job as merging that has merged by the time it writes.
type mergedMeanwhile struct{ *enginetest.Store }

func (s mergedMeanwhile) Jobs(ctx context.Context) ([]*core.Job, error) {
	jobs, err := s.Store.Jobs(ctx)
	for _, j := range jobs {
		j.State = core.Merging
	}
	return jobs, err
}

func TestStopAllLeavesAMergedJobAlone(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	if _, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", ""); err != nil {
		t.Fatal(err)
	}
	h.Eng.Store = mergedMeanwhile{h.Store}
	if err := h.Eng.StopAll(ctx); err != nil {
		t.Fatal(err)
	}
	cur, _ := h.Store.Job(ctx, j.ID)
	want(t, cur, core.Merged, "")
}

func TestQuickStopAndResumeStillCancelsAMergeOnItsWay(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.OnApprove = func() {
		if err := h.Eng.StopAll(ctx); err != nil {
			t.Error(err)
		}
		if err := h.Eng.ResumeAll(ctx, "test"); err != nil {
			t.Error(err)
		}
	}
	h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if len(h.GH.Merged) != 0 {
		t.Fatal("merged after stop --all")
	}
}

func TestNoJobPathReachesTheStopSwitch(t *testing.T) {
	h := enginetest.New(t)
	if err := h.Eng.StopAll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Eng.Resume(ctx, ""); err == nil {
		t.Fatal("an empty id was taken")
	}
	if err := h.Eng.ResumeAll(ctx, " "); err == nil {
		t.Fatal("lifted by nobody")
	}
	if on, _ := h.Store.Halted(ctx); !on {
		t.Fatal("the stop was lifted")
	}
}
