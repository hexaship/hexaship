package engine_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

// Reject deletes the branch Hexaship made for the job, and only that: a branch the person pushed to, one from a fork or one
// that is not the pull request's head stays, and what was kept is said.
func TestRejectBranch(t *testing.T) {
	for _, c := range []struct {
		name    string
		setup   func(h *enginetest.H, j *core.Job)
		deleted bool
		said    string // part of what Reject says; empty means it says nothing
	}{
		{"own branch", func(*enginetest.H, *core.Job) {}, true, "Deleted the branch hexaship/add-the-thing-"},
		{"person pushed on top", func(h *enginetest.H, j *core.Job) { h.GH.Tips[j.Branch] = "someone-elses-commit" }, false,
			"was kept on GitHub: it holds commits that Hexaship did not make."},
		{"pull request from a fork", func(h *enginetest.H, _ *core.Job) { h.GH.HeadRepo = "stranger/app" }, false,
			"was kept on GitHub: the pull request is not made from it in acme/app."},
		{"pull request from a deleted fork", func(h *enginetest.H, _ *core.Job) { h.GH.HeadRepo = "" }, false, "the pull request is not made from it"},
		{"head is another branch", func(h *enginetest.H, _ *core.Job) { h.GH.HeadRef = "their-branch" }, false, "the pull request is not made from it"},
		{"not a Hexaship branch name", func(h *enginetest.H, j *core.Job) {
			h.Store.Update(ctx, j.ID, func(j *core.Job) error { j.Branch = "main"; return nil })
			h.GH.HeadRef, h.GH.Tips = "main", map[string]string{"main": j.Head}
		}, false, "it is not a branch Hexaship made for this job"},
		{"another job's name", func(h *enginetest.H, j *core.Job) {
			b := "hexaship/add-the-thing-zzzz"
			h.Store.Update(ctx, j.ID, func(j *core.Job) error { j.Branch = b; return nil })
			h.GH.HeadRef, h.GH.Tips = b, map[string]string{b: j.Head}
		}, false, "it is not a branch Hexaship made for this job"},
		{"already gone", func(h *enginetest.H, _ *core.Job) { h.GH.Tips = map[string]string{} }, false, ""},
		{"github refuses", func(h *enginetest.H, _ *core.Job) { h.GH.DeleteErr = errors.New("branch is protected") }, false,
			"GitHub would not delete it (branch is protected)"},
		{"cannot read the branch", func(h *enginetest.H, _ *core.Job) { h.GH.BranchTipErr = errors.New("no access") }, false, "GitHub would not show it (no access)"},
		{"cannot read the pull request", func(h *enginetest.H, _ *core.Job) { h.GH.HeadBranchErr = errors.New("offline") }, false, "(offline)"},
		{"login not usable", func(h *enginetest.H, _ *core.Job) { h.GH.LoginErr = &core.GitHubAccessError{Why: "not signed in"} }, false, "not signed in"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := enginetest.New(t)
			j := ready(t, h)
			h.GH.HeadRef, h.GH.HeadRepo, h.GH.Tips = j.Branch, "acme/app", map[string]string{j.Branch: j.Head}
			c.setup(h, j)
			rj, err := h.Eng.Reject(ctx, j.ID, "no")
			if err != nil {
				t.Fatal(err) // the pull request is closed, so the reject itself never fails over the branch
			}
			want(t, rj, core.Stopped, "")
			if len(h.GH.Closed) != 1 {
				t.Fatal("pull request not closed")
			}
			if got := len(h.GH.Deleted) == 1 && h.GH.Deleted[0] == j.Branch; got != c.deleted || !c.deleted && len(h.GH.Deleted) != 0 {
				t.Fatalf("deleted %v, want deleted=%v", h.GH.Deleted, c.deleted)
			}
			said := h.Eng.BranchNote(ctx, j.ID)
			if (c.said == "") != (said == "") || !strings.Contains(said, c.said) {
				t.Fatalf("said %q, want it to hold %q", said, c.said)
			}
		})
	}
}

// With no pull request there is nothing to prove the branch is the job's, so nothing is deleted.
func TestRejectWithoutPullRequestDeletesNothing(t *testing.T) {
	h := enginetest.New(t)
	j := start(t, h)
	if _, err := h.Eng.Reject(ctx, j.ID, "no"); err != nil {
		t.Fatal(err)
	}
	if len(h.GH.Deleted) != 0 || h.Eng.BranchNote(ctx, j.ID) != "" {
		t.Fatal("touched a branch")
	}
}

// The branch goes last: by then the job is stopped and its gate has been told to stop, so nothing of it can push again.
func TestRejectDeletesBranchAfterStopping(t *testing.T) {
	h := enginetest.New(t)
	j := ready(t, h)
	h.GH.HeadRef, h.GH.HeadRepo, h.GH.Tips = j.Branch, "acme/app", map[string]string{j.Branch: j.Head}
	var state core.State
	var stopped int
	h.GH.OnDelete = func() {
		now, _ := h.Store.Job(ctx, j.ID)
		state, stopped = now.State, h.Gate.Stopped
	}
	if _, err := h.Eng.Reject(ctx, j.ID, "no"); err != nil {
		t.Fatal(err)
	}
	if state != core.Stopped || stopped != 1 || len(h.GH.Deleted) != 1 {
		t.Fatalf("at the delete: state %q, gate stopped %d times; deleted %v", state, stopped, h.GH.Deleted)
	}
}
