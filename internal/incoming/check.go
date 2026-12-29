package incoming

// `hexaship check`: one version, tested and reviewed on request by the same steps as a watched pull request. It saves no
// verdict and approves nothing, so asking never changes what `watch` does.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/work"
)

// Local reads the person's own checkout.
type Local interface {
	Current(ctx context.Context, repoDir string) (branch, head string, dirty bool, err error)
	Within(ctx context.Context, repoDir, commit, tip string) bool
}

func (Git) Current(ctx context.Context, repoDir string) (string, string, bool, error) {
	return work.Current(ctx, repoDir)
}

func (Git) Within(ctx context.Context, repoDir, commit, tip string) bool {
	return work.Within(ctx, repoDir, commit, tip)
}

// Poster puts a receipt on a pull request, in Hexaship's one receipt comment there.
type Poster interface {
	PostReceipt(ctx context.Context, remote string, pr int, body string) (url string, err error)
}

// Target is what to check: a pull request, else a branch on GitHub, else the branch the checkout is on.
type Target struct {
	PR     int
	Branch string
}

// Check tests and reviews one version as it is on GitHub and says what came of it.
func (w *Watcher) Check(ctx context.Context, repoDir string, t Target) (Receipt, error) {
	var none Receipt
	start := w.now()
	if w.halted(ctx) {
		return none, core.ErrHalted
	}
	remote, base, err := w.GH.Remote(ctx, repoDir)
	if err != nil {
		return none, err
	}
	tip, err := w.GH.BranchHead(ctx, remote, base)
	if err != nil {
		return none, err
	}
	var p core.IncomingPR
	var branch string
	var notes []string
	if t.PR > 0 {
		if p, err = w.GH.PullRequest(ctx, remote, t.PR); err != nil {
			return none, err
		}
		if !strings.EqualFold(p.State, "open") {
			return none, fmt.Errorf("#%d is not open, so there is nothing to check before a merge.", t.PR)
		}
		if why := w.eligible(ctx, remote, base, p); why != "" {
			return none, fmt.Errorf("#%d is not checked: %s. Hexaship runs only code from people who may write to %s, on pull requests into %s.", t.PR, why, remote, base)
		}
		branch = p.Branch
	} else if p, branch, notes, err = w.branch(ctx, repoDir, remote, base, t.Branch); err != nil {
		return none, err
	}

	release, err := lock(remote)
	if err != nil {
		return none, err
	}
	defer release()
	cctx, stop := w.stoppable(ctx)
	defer stop()
	w.say("Checking %s at %s. This can take several minutes.", about(p.Number, branch), short(p.Head))
	v := w.test(cctx, repoDir, remote, tip, p)
	if err := cctx.Err(); err != nil {
		if w.halted(ctx) {
			return none, core.ErrHalted
		}
		return none, err
	}
	r := receipt(v, base)
	r.Branch, r.URL, r.Notes = branch, p.URL, notes
	r.Seconds = int(w.now().Sub(start).Seconds())
	return r, nil
}

func about(pr int, branch string) string {
	if pr > 0 {
		return fmt.Sprintf("#%d", pr)
	}
	return "branch " + branch
}

// branch finds the version of a branch that GitHub holds, which is the only one a box ever sees, and its pull request.
func (w *Watcher) branch(ctx context.Context, repoDir, remote, base, name string) (p core.IncomingPR, branch string, notes []string, err error) {
	local := w.Local
	if local == nil {
		local = Git{}
	}
	cur, head, dirty, lerr := local.Current(ctx, repoDir)
	if name == "" {
		switch {
		case lerr != nil:
			return p, "", nil, fmt.Errorf("Could not read this checkout: %w", lerr)
		case cur == "":
			return p, "", nil, errors.New("This checkout is on no branch. Switch to one, or run `hexaship check --branch <name>`.")
		}
		name = cur
	}
	if name == base {
		return p, "", nil, fmt.Errorf("%s is the main branch, so there is no change to check. Switch to your branch, or run `hexaship check --branch <name>`.", base)
	}
	tip, err := w.GH.BranchHead(ctx, remote, name)
	if errors.Is(err, core.ErrNotFound) {
		return p, "", nil, fmt.Errorf("Branch %s is not on GitHub, and Hexaship checks only what GitHub has. Run `git push -u origin %s`, then `hexaship check` again.", name, name)
	}
	if err != nil {
		return p, "", nil, err
	}
	if lerr == nil && name == cur {
		if head != tip {
			if !local.Within(ctx, repoDir, head, tip) {
				return p, "", nil, fmt.Errorf("Your %s has commits that GitHub does not, and Hexaship checks only what GitHub has. Run `git push` (after `git pull` if GitHub is ahead too), then `hexaship check` again.", name)
			}
			notes = append(notes, "GitHub's copy of "+name+" is ahead of this checkout; GitHub's was checked.")
		}
		if dirty {
			notes = append(notes, "Changes in this folder that are in no commit were not checked.")
		}
	}
	prs, err := w.GH.OpenPRs(ctx, remote)
	if err != nil {
		return p, "", nil, err
	}
	elsewhere := ""
	for _, q := range prs {
		if q.Branch != name || !strings.EqualFold(q.HeadRepo, remote) {
			continue
		}
		if q.Base == base {
			if q.Head != "" && q.Head != tip {
				notes = append(notes, fmt.Sprintf("#%d moved while this ran: its list showed %s, the branch is now at %s; %s was checked.", q.Number, short(q.Head), short(tip), short(tip)))
			}
			q.Head = tip
			return q, name, notes, nil
		}
		elsewhere = fmt.Sprintf("#%d merges %s into %s; this checked it against %s, and nothing is posted there.", q.Number, name, q.Base, base)
	}
	if elsewhere != "" {
		notes = append(notes, elsewhere)
	}
	return core.IncomingPR{Head: tip, HeadRepo: remote, Base: base}, name, notes, nil
}
