package engine_test

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

// A check on GitHub that failed or has not finished stops the merge, and the person is told which of the two it is.
func TestGitHubCIFailingOrPendingDoesNotMerge(t *testing.T) {
	for name, c := range map[string]struct {
		failed bool
		says   string
	}{"failing": {true, "a check that failed"}, "pending": {false, "checks running"}} {
		h := enginetest.New(t)
		j := ready(t, h)
		h.GH.NotPassing, h.GH.Failed = true, c.failed
		j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
		if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(j.Reason, c.says) {
			t.Fatalf("%s: %v / %s", name, err, j.Reason)
		}
		want(t, j, core.NeedsYou, core.NeedApproval)
		ds, _ := h.Store.Decisions(ctx, j.ID)
		if len(ds)+len(h.GH.Approved)+len(h.GH.Merged) != 0 {
			t.Fatalf("%s: %v %v %v", name, ds, h.GH.Approved, h.GH.Merged)
		}
	}
}

// A check that turns red, or starts, between the engine's look and the merge reads the same as one seen at that look.
func TestGitHubCIFoundAtMergeSaysTheSame(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		failed bool
	}{"failed": {core.ErrChecksFailed, true}, "pending": {core.ErrChecksPending, false}} {
		approve := func(set func(*enginetest.H)) string {
			h := enginetest.New(t)
			j := ready(t, h)
			set(h)
			j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
			if err == nil || len(h.GH.Merged) != 0 {
				t.Fatalf("%s: merged %v, %v", name, h.GH.Merged, err)
			}
			want(t, j, core.NeedsYou, core.NeedApproval)
			return j.Reason
		}
		early := approve(func(h *enginetest.H) { h.GH.NotPassing, h.GH.Failed = true, c.failed })
		late := approve(func(h *enginetest.H) { h.GH.MergeErr = c.err })
		if early != late || (c.failed && strings.Contains(late, "Wait for it")) {
			t.Errorf("%s:\nearly %q\nlate  %q", name, early, late)
		}
	}
}
