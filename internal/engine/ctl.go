package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/prtext"
	"github.com/hexaship/hexaship/internal/scrub"
)

// ErrRecheck means the job went back to checking because the main branch moved; the caller starts the worker.
var ErrRecheck = errors.New("checking again")

const behindReason = "The main branch moved since this was checked. Checking again; you will be asked once more."

func needsYou(j *core.Job, n core.Need) bool { return j.State == core.NeedsYou && j.Need == n }

// Answer gives the planner what only the person could decide.
func (e *Engine) Answer(ctx context.Context, id, text string) (*core.Job, error) {
	text = strings.TrimSpace(text)
	j, err := e.Store.Job(ctx, id)
	if err != nil {
		return nil, err
	}
	if !needsYou(j, core.NeedAnswer) {
		return j, plain(nil, "This job is not asking a question. Run `hexaship status` to see what it needs.")
	}
	if text == "" {
		return j, plain(nil, "Write your answer after the job id.")
	}
	return e.setRaw(ctx, id, core.Planning, "", "", func(j *core.Job) {
		j.Answers = append(j.Answers, text)
		j.Plan = core.Plan{}
	})
}

// Retry tries again from help or failed. The note goes to the builder, resuming its session, then the gate runs again. The
// checks stay as they are: a note of unknown origin never rewrites them (see RetryAs).
func (e *Engine) Retry(ctx context.Context, id, note string) (*core.Job, error) {
	return e.RetryAs(ctx, id, note, false)
}

// RetryAs is Retry that says whether the note is the person's own. Only then are the browser checks written again with it, since
// rewriting them is the one way to drop a check, and checks must come from outside whoever builds the change: an agent that
// is failing a check could otherwise ask for it to go. Any other note goes to the builder and the reviewer only.
func (e *Engine) RetryAs(ctx context.Context, id, note string, person bool) (*core.Job, error) {
	j, err := e.Store.Job(ctx, id)
	if err != nil {
		return nil, err
	}
	if (needsYou(j, core.NeedApproval) || needsYou(j, core.NeedPush)) && strings.TrimSpace(note) == "" { // check the same work again, e.g. after main moved
		return e.setRaw(ctx, id, core.Checking, "", "", func(j *core.Job) { j.Passed = "" })
	}
	if !(needsYou(j, core.NeedHelp) || needsYou(j, core.NeedApproval) || needsYou(j, core.NeedPush) || j.State == core.Failed) {
		return j, plain(nil, "Only a job that waits for you or failed can be retried. Run `hexaship status`.")
	}
	note = strings.TrimSpace(note)
	if note != "" { // the reviewer is told too, so an answered question is not asked again
		e.note(ctx, id, "told", note)
		e.learnRetry(ctx, j, note, person)
		if person {
			// Every retry with the person's note has the checks planned again with it (plan), so no guess is made about
			// whether the note is "about a check". The planner keeps the checks the note does not touch.
			e.note(ctx, id, "checknote", note)
		}
	}
	unseen, seen := e.pendingNote(ctx, id) // a retry whose building never began, e.g. after a re-plan that failed
	found := 0
	// A box that ran out of space or watchers: nothing in the findings is for the builder (not the failure lines, not a
	// reviewer's notes), so a plain retry checks the same version again.
	boxStop := slices.ContainsFunc(j.Findings, func(f core.Finding) bool { return f.Step == core.StepBox })
	for _, f := range j.Findings {
		if boxStop {
			break
		}
		// For the person: the builder cannot mend what the check box cannot run, and .hexaship.json is not its to write.
		if f.Step == core.StepNotTested || f.Step == core.StepSettings || f.Step == core.StepBox {
			continue
		}
		found++
		note += fmt.Sprintf("\n- %s %s: %s", f.Severity, f.File, f.Text)
	}
	note = strings.TrimSpace(note)
	redo := e.checksRedoPending(ctx, id) // also after a plan that failed before it could, so a plain retry still does it
	switch {
	case j.Plan.Title == "":
		return e.setRaw(ctx, id, core.Planning, "", "", nil)
	case note == "" && !redo && j.WorkDir != "" && j.Head != "":
		return e.setRaw(ctx, id, core.Checking, "", "", func(j *core.Job) { j.Passed = "" })
	}
	switch {
	case note == "" && seen:
		note = unseen // the builder has not seen it yet; it is still what to tell it
	case note == "":
		note = "Try again."
		e.note(ctx, id, "retry", note)
	default:
		if found > 0 {
			note = "The checks found these problems. Fix them.\n" + note
		}
		e.note(ctx, id, "retry", note)
	}
	next := core.Building
	if redo { // planning writes the checks again, from the base commit, then goes on to build
		next = core.Planning
	}
	return e.setRaw(ctx, id, next, "", "", func(j *core.Job) { j.Head, j.Passed, j.Findings = "", "", nil })
}

// Stop stops one job. A running process sees it within a second.
func (e *Engine) Stop(ctx context.Context, id string) (*core.Job, error) {
	j, err := e.Store.Job(ctx, id)
	if err != nil {
		return nil, err
	}
	switch j.State {
	case core.Merged, core.Stopped, core.Failed:
		return j, nil
	}
	j, err = e.setRaw(ctx, id, core.Stopped, "", "Stopped by you. Run `hexaship resume "+id+"` to continue.", nil)
	if err == nil && j.Head != "" {
		_ = e.Gate.Stop(ctx, j)
	}
	return j, err
}

// StopAll is the halt switch: every running job stops and Advance refuses until Resume. An approval that was not yet merged is
// dropped, so lifting the switch never merges anything on its own.
func (e *Engine) StopAll(ctx context.Context, by ...string) error {
	if err := e.Store.SetHalted(ctx, true); err != nil {
		return err
	}
	// Recorded at once, so that it stands even if lifted before the jobs below are through: "Approve for me" goes by it. A
	// failure to write it is told at the end, after every job has been dropped.
	recorded := e.record(ctx, core.Record{Action: "stop-all", By: whoRan(by), Why: "all approvals and merges stopped"})
	jobs, err := e.Store.Jobs(ctx)
	if err != nil {
		return err
	}
	// Every job is dropped before anything is told: saying it updates the job's ticket, and GitHub can be slow.
	var dropped []string
	defer func() {
		for _, id := range dropped {
			e.note(ctx, id, "state", describe(core.NeedsYou, core.NeedApproval, pausedReason))
		}
	}()
	for _, j := range jobs {
		if j.State != core.Merging {
			continue
		}
		notRun, _ := e.notRun(ctx, j.ID) // read before the change: the store is busy inside it
		// Looked at again inside the change: a job that merged meanwhile stays merged.
		notMerging := errors.New("no longer merging")
		_, err := e.Store.Update(ctx, j.ID, func(j *core.Job) error {
			if j.State != core.Merging {
				return notMerging
			}
			j.State, j.Need, j.Reason = core.NeedsYou, core.NeedApproval, scrub.String(approvalSays(j.Findings, notRun, pausedReason))
			return nil
		})
		if errors.Is(err, notMerging) {
			continue
		}
		if err != nil {
			return err
		}
		dropped = append(dropped, j.ID)
		// Recorded, so a merge already on its way cannot go on after a quick stop and resume.
		if err := e.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "approval-stopped", By: "hexaship", Why: "the stop switch was on", At: e.now()}); err != nil {
			return err
		}
	}
	return recorded
}

const pausedReason = "Paused before merging. Once the person has lifted the stop, approve it again."

// whoRan is how the caller says the command reached it.
func whoRan(by []string) string {
	if len(by) > 0 && by[0] != "" {
		return by[0]
	}
	return "not recorded"
}

// record keeps a decision that belongs to no job, when the store can.
func (e *Engine) record(ctx context.Context, r core.Record) error {
	if s, ok := e.Store.(core.Recorder); ok {
		r.At = e.now()
		return s.AddRecord(ctx, r)
	}
	return nil
}

// halted is asked right before anything that approves or merges. Not knowing counts as halted.
func (e *Engine) halted(ctx context.Context) bool {
	h, err := e.Store.Halted(ctx)
	return h || err != nil
}

// paused gives an approval back because the stop switch came on before the merge.
func (e *Engine) paused(ctx context.Context, j *core.Job) (*core.Job, error) {
	ctx = context.WithoutCancel(ctx)
	if err := e.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "approval-stopped", By: "hexaship", Why: "the stop switch was on", At: e.now()}); err != nil {
		return j, err
	}
	notRun, _ := e.notRun(ctx, j.ID)
	nj, err := e.setRaw(ctx, j.ID, core.NeedsYou, core.NeedApproval, approvalSays(j.Findings, notRun, pausedReason), nil)
	if err != nil {
		return j, err
	}
	return nj, plain(ErrHalted, "%s", pausedReason)
}

// ResumeAll lifts the halt switch, which lets approving and merging run again. by is how the person said so.
func (e *Engine) ResumeAll(ctx context.Context, by string) error {
	if strings.TrimSpace(by) == "" {
		return plain(nil, "Only the person can lift the stop.")
	}
	if err := e.Store.SetHalted(ctx, false); err != nil {
		return err
	}
	return e.record(ctx, core.Record{Action: "resume", By: by, Why: "work is allowed again"})
}

// Resume picks one job up where it stopped. It never touches the halt switch.
func (e *Engine) Resume(ctx context.Context, id string) (*core.Job, error) {
	if id == "" {
		return nil, plain(nil, "Say which job to resume. Run `hexaship status` to see the ids.")
	}
	j, err := e.Store.Job(ctx, id)
	if err != nil {
		return nil, err
	}
	switch {
	case j.State == core.Stopped, needsYou(j, core.NeedConnection), needsYou(j, core.NeedHelp):
	case j.State == core.Planning, j.State == core.Building, j.State == core.Checking, j.State == core.Merging:
		return j, nil // Advance continues it
	case j.State == core.Merged && j.Watch.Pending():
		return j, nil // Follow continues the watch of the merge
	default:
		return j, plain(nil, "Nothing to resume. Run `hexaship inbox` to see what waits for you.")
	}
	ds, _ := e.Store.Decisions(ctx, id)
	for _, d := range ds {
		if d.Action == "reject" {
			return j, plain(nil, "This job was rejected. Start a new one with `hexaship build`.")
		}
	}
	st, need, reason := core.Planning, core.Need(""), ""
	switch {
	case j.Plan.Title == "":
	case j.WorkDir == "" || j.Head == "":
		st = core.Building
	case j.PR == 0 || j.Passed == "" || j.Passed != j.Head:
		st = core.Checking
	default:
		state, words := e.checksNow(ctx, j.ID, j.Remote, j.PR, j.Head)
		notRun, _ := e.notRun(ctx, id)
		st, need, reason = core.NeedsYou, core.NeedApproval, withChecks(approvalSays(j.Findings, notRun, approvalReason), state, words)
	}
	return e.setRaw(ctx, id, st, need, reason, nil)
}

// Reject closes the PR and stops the job for good.
func (e *Engine) Reject(ctx context.Context, id, why string) (*core.Job, error) {
	j, err := e.Store.Job(ctx, id)
	if err != nil {
		return nil, err
	}
	if j.State == core.Merged || j.State == core.Stopped {
		return j, plain(nil, "This job is already finished.")
	}
	if err := e.Store.AddDecision(ctx, core.Decision{JobID: id, Head: j.Head, Action: "reject", By: "person", Why: why, At: e.now()}); err != nil {
		return j, err
	}
	e.learnRejected(ctx, j, why)
	if j.PR != 0 {
		if err := e.GitHub.ClosePR(ctx, j.Remote, j.PR, why); err != nil {
			return j, plain(err, "Could not close the pull request: %v. Close it on GitHub, then reject again.", err)
		}
	}
	_ = e.Gate.Stop(ctx, j)
	if j.WorkDir != "" {
		_ = e.Work.Remove(ctx, j.RepoDir, j.WorkDir)
	}
	nj, err := e.setRaw(ctx, id, core.Stopped, "", "Rejected. Start a new job with `hexaship build` when you are ready.", func(j *core.Job) { j.WorkDir = "" })
	if err != nil || nj.PR == 0 {
		return nj, err
	}
	// Last, and from the job as saved: nothing of this job is still running, so its branch cannot gain a commit from it.
	if said := e.dropBranch(ctx, nj); said != "" {
		e.note(ctx, id, "branch", said)
	}
	return nj, nil
}

// BranchNote is what Reject said about the job's branch on GitHub: deleted, or kept and why. Empty when there was nothing to say.
func (e *Engine) BranchNote(ctx context.Context, id string) string {
	return e.eventText(ctx, id, "branch")
}

// dropBranch deletes the branch Hexaship made for a rejected job, once its pull request is closed, and says what it did.
// It deletes only a branch that is the job's own: named the way Hexaship names them, the head of that pull request in this
// same repo (never a fork), and still ending at the last commit Hexaship put there. Anything else is kept. It never fails the
// reject: the pull request is already closed.
func (e *Engine) dropBranch(ctx context.Context, j *core.Job) string {
	b := j.Branch
	if b == "" {
		return ""
	}
	kept := func(why string) string { return fmt.Sprintf("The branch %s was kept on GitHub: %s.", b, why) }
	if !jobBranch(j.ID).MatchString(b) {
		return kept("it is not a branch Hexaship made for this job")
	}
	ref, repo, err := e.GitHub.HeadBranch(ctx, j.Remote, j.PR)
	if err != nil {
		return kept("GitHub would not say which branch the pull request is from (" + err.Error() + ")")
	}
	if ref != b || !strings.EqualFold(repo, j.Remote) {
		return kept("the pull request is not made from it in " + j.Remote)
	}
	as, err := e.GitHub.Login(ctx, j.Remote)
	if err != nil {
		return kept(err.Error())
	}
	tip, ok, err := e.GitHub.BranchTip(ctx, j.Remote, b, as)
	if err != nil {
		return kept("GitHub would not show it (" + err.Error() + ")")
	}
	if !ok {
		return "" // gone already
	}
	if j.Head == "" || tip != j.Head {
		return kept("it holds commits that Hexaship did not make")
	}
	if err := e.GitHub.DeleteBranch(ctx, j.Remote, b, as); err != nil {
		return kept("GitHub would not delete it (" + err.Error() + "); delete it on GitHub if you do not need it")
	}
	return fmt.Sprintf("Deleted the branch %s on GitHub.", b)
}

// jobBranch matches the branch name build gives a job: hexaship/<slug>-<id>, with -2 to -4 when that name was taken.
func jobBranch(id string) *regexp.Regexp {
	return regexp.MustCompile(`^hexaship/[a-z0-9-]*-` + regexp.QuoteMeta(id) + `(-[2-4])?$`)
}

// Approve is ApproveVia for a yes that someone passed on: it is not accepted for what only a person may approve.
func (e *Engine) Approve(ctx context.Context, id, commit, by, why string) (*core.Job, error) {
	return e.approveBy(ctx, id, commit, by, core.ViaRelayed, why)
}

// ApproveVia merges the exact commit that was checked. commit is what the person saw (at least 7 characters) and must
// match that version. via says how their yes arrived. For a job that waits to be pushed (core.NeedPush) it allows the push
// of that commit instead, and merges nothing. Only a person can do it here; their standing yes is in autoapprove.go.
func (e *Engine) ApproveVia(ctx context.Context, id, commit, via, why string) (*core.Job, error) {
	return e.approveBy(ctx, id, commit, "person", via, why)
}

func (e *Engine) approveBy(ctx context.Context, id, commit, by, via, why string) (*core.Job, error) {
	if by == "hexaship" || by == ByApproveForMe {
		return nil, plain(nil, "Hexaship cannot approve its own work yet. Ask the person to approve job %s.", id)
	}
	if by == "" {
		by = "person"
	}
	ctx = core.RequiredOnly(ctx) // a person's own yes goes by the checks the repo requires, each by its latest run
	if e.halted(ctx) {
		return nil, plain(ErrHalted, "%s", ErrHalted.Error())
	}
	release, err := e.Store.Claim(ctx, id)
	if err != nil {
		return nil, plain(ErrBusy, "This job is busy. Run `hexaship status` and try again in a moment.")
	}
	defer release()
	j, err := e.Store.Job(ctx, id)
	if err != nil {
		return nil, err
	}
	push := needsYou(j, core.NeedPush)
	if via != core.ViaTerminal && via != core.ViaDashboard && (push || needsYou(j, core.NeedApproval)) {
		if what := e.PersonOnly(ctx, j); len(what) > 0 {
			return j, RefuseRelayed(j, e.PersonOnlyNamed(ctx, j))
		}
	}
	if push {
		return e.allowPush(ctx, j, commit, by, via, why)
	}
	return e.approveAs(ctx, j, commit, by, via, why)
}

// approveAs is the one way to a merge, for the person's yes and for their standing setting. The caller holds the claim.
func (e *Engine) approveAs(ctx context.Context, j *core.Job, commit, by, via, why string) (*core.Job, error) {
	id := j.ID
	if !needsYou(j, core.NeedApproval) {
		return j, plain(nil, "This job is not waiting for your approval. Run `hexaship inbox`.")
	}
	if j.Passed == "" || j.Passed != j.Head {
		return e.moved(ctx, j)
	}
	if len(commit) < 7 || !strings.HasPrefix(j.Passed, strings.ToLower(commit)) {
		return j, plain(nil, "That is not the version that was checked. Job %s is at version %s. Show the person the pull request again before approving.", id, j.Passed[:min(8, len(j.Passed))])
	}
	seen := "you looked at"
	if by == ByApproveForMe {
		seen = "that was checked"
	}
	e.step(ctx, id, "Checking the pull request is still the version "+seen+", and its checks")
	pr, err := e.GitHub.PR(ctx, j.Remote, j.PR)
	if by == ByApproveForMe { // before anything is made of what was read: a reject meanwhile closes the pull request
		if rerr := e.rejected(ctx, id); rerr != nil {
			return j, rerr
		}
	}
	if err != nil {
		return e.mergeErr(ctx, j, err)
	}
	if pr.State == "MERGED" && pr.Head == j.Head {
		return e.finish(ctx, j)
	}
	if pr.State != "OPEN" || pr.Head != j.Head {
		return e.moved(ctx, j)
	}
	if pr.ChecksNote != "" { // how the checks were judged, or which ones failed but are not required
		e.note(ctx, id, "info", pr.ChecksNote)
	}
	if pr.Base != j.Base {
		return e.otherBase(ctx, j, pr.Base)
	}
	if pr.Behind > 0 {
		return e.recheck(ctx, j)
	}
	if !pr.ChecksPassing || pr.Mergeable == "CONFLICTING" {
		return e.notReady(ctx, j, pr)
	}
	// PR calls an empty list passing; on a new version it may only be that GitHub has not started yet.
	if words := e.yesWaits(ctx, j, by); words != "" {
		return e.held(ctx, j, words)
	}
	if err := e.recordNotRun(ctx, j); err != nil {
		return j, err
	}
	// The decision is written before anything happens on GitHub.
	if err := e.Store.AddDecision(ctx, core.Decision{JobID: id, Head: j.Head, Action: "approve", By: by, Via: via, Why: why, At: e.now()}); err != nil {
		return j, err
	}
	if by == ByApproveForMe {
		// Nobody is here to have seen a change made meanwhile: the job is only taken while it still waits on this version.
		if err := e.take(ctx, j); err != nil {
			return j, err
		}
		ctx = e.guardForMe(ctx, j)
	} else if err := e.set(ctx, id, core.Merging, "", "", nil); err != nil {
		return j, err
	}
	if e.halted(ctx) {
		return e.paused(ctx, j)
	}
	if by != ByApproveForMe { // the setting never posts a review; finish asks what it needs to
		if err := e.postReview(ctx, j, why); err != nil {
			return e.mergeErr(ctx, j, err)
		}
	}
	return e.finish(ctx, j)
}

const relayedSays = "Your yes was relayed: an agent or script passed it on; it was not typed at a terminal or in the dashboard."

// relayed says whether the approval of the merged version was passed on by someone else.
func (e *Engine) relayed(ctx context.Context, j *core.Job) bool {
	ds, err := e.Store.Decisions(ctx, j.ID)
	via := ""
	for _, d := range ds {
		if d.Action == "approve" && d.Head == j.Head {
			via = d.Via
		}
	}
	return err == nil && via == core.ViaRelayed
}

// postReview leaves the person's approval on GitHub and remembers for which version it got there.
func (e *Engine) postReview(ctx context.Context, j *core.Job, why string) error {
	e.step(ctx, j.ID, "Posting your approval, where the pull request takes one")
	if err := e.GitHub.Approve(ctx, j.Remote, j.PR, j.Head, why); err != nil {
		return err
	}
	e.note(ctx, j.ID, "reviewed", j.Head)
	return nil
}

// approval is the recorded yes (the person's, or their standing setting's) for exactly the version that passed, unless it was
// cancelled since.
func (e *Engine) approval(ctx context.Context, j *core.Job) (why, by string, ok bool, err error) {
	ds, err := e.Store.Decisions(ctx, j.ID)
	if err != nil || j.Passed == "" || j.Passed != j.Head {
		return "", "", false, err
	}
	for _, d := range ds {
		switch {
		case d.Action == "approve" && d.Head == j.Head:
			why, by, ok = d.Why, d.By, true
		case d.Action == "approval-stopped" || d.Action == "reject":
			why, by, ok = "", "", false
		}
	}
	return why, by, ok, nil
}

// finish merges the exact head, after reading the PR again, and cleans up. It also continues a merge a dead process left
// behind, so it trusts nothing: every check Approve makes is made again, and the person's review is posted before any merge.
func (e *Engine) finish(ctx context.Context, j *core.Job) (*core.Job, error) {
	e.step(ctx, j.ID, "Reading the pull request again before merging")
	pr, err := e.GitHub.PR(ctx, j.Remote, j.PR)
	if err != nil {
		return e.mergeErr(ctx, j, err)
	}
	if pr.State != "MERGED" {
		// Who gave the yes is read first: a merge a dead process left behind has no guard yet, and the setting's must be
		// asked before any state check below, which could move a job that was rejected or stopped meanwhile.
		why, by, ok, err := e.approval(ctx, j)
		if err != nil {
			return j, err
		}
		if ok && by == ByApproveForMe {
			ctx = e.guardForMe(ctx, j)
		} else if !core.IsRequiredOnly(ctx) { // a merge left behind by a dead process: the person's yes, read again as theirs
			ctx = core.RequiredOnly(ctx)
			if pr, err = e.GitHub.PR(ctx, j.Remote, j.PR); err != nil {
				return e.mergeErr(ctx, j, err)
			}
		}
		// The setting's guard, when this is its merge: a job rejected or stopped meanwhile is not made to wait again.
		if err := core.Guarded(ctx); err != nil {
			return e.mergeErr(ctx, j, err)
		}
		if pr.State != "OPEN" || pr.Head != j.Head {
			return e.moved(ctx, j)
		}
		if pr.Base != j.Base {
			return e.otherBase(ctx, j, pr.Base)
		}
		if pr.Behind > 0 {
			return e.recheck(ctx, j)
		}
		if !pr.ChecksPassing || pr.Mergeable == "CONFLICTING" {
			return e.notReady(ctx, j, pr)
		}
		if !ok {
			return e.blocked(ctx, j, "There is no standing approval for this version")
		}
		if words := e.yesWaits(ctx, j, by); words != "" {
			return e.held(ctx, j, words)
		}
		forMe := by == ByApproveForMe
		if forMe { // installed above; asked again now, after what was read since
			if err := core.Guarded(ctx); err != nil {
				return e.mergeErr(ctx, j, err)
			}
		}
		if !forMe && e.eventText(ctx, j.ID, "reviewed") != j.Head {
			if e.halted(ctx) {
				return e.paused(ctx, j)
			}
			if err := e.postReview(ctx, j, why); err != nil {
				return e.mergeErr(ctx, j, err)
			}
		}
		if _, _, still, err := e.approval(ctx, j); err != nil || !still || e.halted(ctx) {
			return e.paused(ctx, j)
		}
		if forMe { // reviews first, then the stop switch, the setting and the job last of all
			if err := e.reviewsAllow(ctx, j); err != nil {
				return e.mergeErr(ctx, j, err)
			}
			if err := core.Guarded(ctx); err != nil {
				return e.mergeErr(ctx, j, err)
			}
		}
		e.step(ctx, j.ID, "Merging, after one last look at its checks and the main branch")
		if err := e.GitHub.Merge(ctx, j.Remote, j.PR, j.Head, prtext.Title(j.Plan.Title)); err != nil {
			return e.mergeErr(ctx, j, err)
		}
	}
	if j.WorkDir != "" {
		e.step(ctx, j.ID, "Removing the job's working copy")
		if err := e.Work.Remove(ctx, j.RepoDir, j.WorkDir); err != nil {
			e.note(ctx, j.ID, "info", "could not remove the work copy: "+err.Error())
		}
	}
	done := "Merged."
	if e.relayed(ctx, j) {
		done += " " + relayedSays
	}
	watch := e.beginWatch(ctx, j) // read right after the merge, so it is the merge's own commit
	err = e.set(ctx, j.ID, core.Merged, "", done, func(j *core.Job) { j.WorkDir, j.Watch = "", watch })
	nj, _ := e.Store.Job(ctx, j.ID)
	return nj, err
}

func (e *Engine) moved(ctx context.Context, j *core.Job) (*core.Job, error) {
	reason := "The pull request changed after it was checked, so your approval is cancelled. Run `hexaship retry " + j.ID + "` to check the new version."
	nj, err := e.setRaw(ctx, j.ID, core.NeedsYou, core.NeedHelp, reason, func(j *core.Job) { j.Passed = "" })
	if err != nil {
		return j, err
	}
	return nj, plain(core.ErrMoved, "%s", reason)
}

// recheck sends a job back to the gate because main moved: what was tested is not what would be merged.
func (e *Engine) recheck(ctx context.Context, j *core.Job) (*core.Job, error) {
	e.note(ctx, j.ID, "info", "Approval cancelled: the main branch has commits this pull request was not checked with.")
	nj, err := e.setRaw(ctx, j.ID, core.Checking, "", behindReason, func(j *core.Job) { j.Passed = "" })
	if err != nil {
		return j, err
	}
	return nj, plain(ErrRecheck, "%s", behindReason)
}

func (e *Engine) otherBase(ctx context.Context, j *core.Job, base string) (*core.Job, error) {
	reason := fmt.Sprintf("The pull request now merges into %q, not %q, so your approval is cancelled. Put it back on %s on GitHub, then run `hexaship retry %s`.", base, j.Base, j.Base, j.ID)
	nj, err := e.setRaw(ctx, j.ID, core.NeedsYou, core.NeedHelp, reason, func(j *core.Job) { j.Passed = "" })
	if err != nil {
		return j, err
	}
	return nj, plain(core.ErrMoved, "%s", reason)
}

func (e *Engine) blocked(ctx context.Context, j *core.Job, why string) (*core.Job, error) {
	return e.held(ctx, j, fmt.Sprintf("%s. Wait for it, then run `hexaship inbox` to see what to do.", why))
}

// notReady keeps a job from merging while GitHub's checks or a conflict stand in the way. A failed check is called failed:
// waiting does not mend it.
func (e *Engine) notReady(ctx context.Context, j *core.Job, pr core.PR) (*core.Job, error) {
	switch {
	case pr.ChecksFailed:
		note := ""
		if pr.ChecksNote != "" { // how the checks were judged, when it is known
			note = " " + pr.ChecksNote
		}
		return e.held(ctx, j, fmt.Sprintf("GitHub shows a check that failed on the pull request, so it was not merged.%s Run the check again on GitHub and approve once it passes, or run `hexaship retry %s --note \"what to change\"`.", note, j.ID))
	case !pr.ChecksPassing:
		return e.blocked(ctx, j, "GitHub still has checks running")
	}
	return e.blocked(ctx, j, "GitHub shows a conflict")
}

// held leaves the job waiting for another yes, saying why this one did not merge it.
func (e *Engine) held(ctx context.Context, j *core.Job, reason string) (*core.Job, error) {
	notRun, _ := e.notRun(ctx, j.ID)
	nj, err := e.setRaw(ctx, j.ID, core.NeedsYou, core.NeedApproval, approvalSays(j.Findings, notRun, reason), nil)
	if err != nil {
		return j, err
	}
	return nj, plain(nil, "%s", reason)
}

func (e *Engine) mergeErr(ctx context.Context, j *core.Job, err error) (*core.Job, error) {
	switch {
	case errors.Is(err, core.ErrHalted):
		return e.paused(ctx, j)
	case errors.Is(err, core.ErrWithdrawn):
		return e.withdrawn(ctx, j, err)
	case errors.Is(err, core.ErrMoved):
		return e.moved(ctx, j)
	case errors.Is(err, core.ErrBehind):
		return e.recheck(ctx, j)
	case errors.Is(err, core.ErrChecksFailed): // turned red or started after we looked: say what notReady says
		return e.notReady(ctx, j, core.PR{ChecksFailed: true})
	case errors.Is(err, core.ErrChecksPending):
		return e.notReady(ctx, j, core.PR{})
	case errors.Is(err, core.ErrNotSignedIn), errors.Is(err, core.ErrLimit):
		return e.fail(ctx, j, err)
	}
	e.note(ctx, j.ID, "error", err.Error())
	return e.blocked(ctx, j, "GitHub did not merge it yet ("+err.Error()+")")
}

// fail is handle for callers that also want the job back.
func (e *Engine) fail(ctx context.Context, j *core.Job, err error) (*core.Job, error) {
	if herr := e.handle(ctx, j, err); herr != nil {
		return j, herr
	}
	nj, _ := e.Store.Job(ctx, j.ID)
	return nj, plain(err, "%s", nj.Reason)
}
