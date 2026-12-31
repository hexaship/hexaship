package engine

// "Approve for me": the person's standing yes, set outside every repo (core.ApproveForMe). It only ever stands in for the
// click: it merges through approveAs, the same way as their own yes, and only a job with nothing left to look at. It never
// posts a review on GitHub. Whatever cannot be told counts against merging.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/scrub"
)

// ByApproveForMe is who a decision names when the setting made it.
const ByApproveForMe = "approve-for-me"

const (
	mergingForYou = "Checked. Approve for me merges this once GitHub's own checks pass. If it still waits after about 15 minutes, approve it yourself."
	needsAReview  = "this repo needs a review; Approve for me does not give one"
	mostForMe     = 3 // a main branch that keeps moving is not chased for ever
	forMeEvent    = "for-me"
	// The last two are bookkeeping and no part of a job's history (see Hidden). checkEvent marks the start of every check,
	// clearedEvent the version that check left to the setting.
	checkEvent   = "for-me-check"
	clearedEvent = "for-me-cleared"
)

// Bookkeeping says whether an event only tells the engine where a job stands ("Approve for me", and what it wrote itself). It is never part of a job's story.
func Bookkeeping(kind string) bool {
	return kind == checkEvent || kind == clearedEvent || kind == headEvent || kind == settingsEvent || kind == "checknote" || kind == "checksdone" || kind == receiptEvent || kind == modelEvent || kind == profileEvent || kind == sensitiveEvent || kind == sentBackEvent || kind == stepEvent || kind == askedHostsEvent
}

// Hidden says whether `show` leaves an event out of a job's history.
func Hidden(kind string) bool {
	switch kind {
	case "base", "built", "planbase":
		return true
	}
	return Bookkeeping(kind)
}

// reviewers is the part of GitHub that reads reviews and review rules. The setting needs it: without it nothing merges.
type reviewers interface {
	AllReviews(ctx context.Context, remote string, n int) ([]core.Review, error)
	// ReviewRequired reads the rules of branch. known is false when GitHub would not show enough to say none is required.
	ReviewRequired(ctx context.Context, remote, branch string) (required, known bool)
	CanWrite(ctx context.Context, remote, login string) (bool, error)
}

// forMeOn is the setting as it counts: in config.json, and the newest switch of it in the records.
func (e *Engine) forMeOn(ctx context.Context) (core.ApproveForMe, bool, error) {
	s := core.ReadSettings().ApproveForMe
	if !s.Active() {
		return s, false, nil
	}
	r, ok := e.Store.(core.Recorder)
	if !ok {
		return s, false, nil
	}
	records, err := r.Records(ctx)
	if err != nil {
		return s, false, err
	}
	return s, s.Recorded(records), nil
}

// clearance is the version the latest check left to the setting (empty when it left it to the person) and when that check
// started.
func (e *Engine) clearance(ctx context.Context, id string) (head string, started time.Time, err error) {
	evs, err := e.Store.Events(ctx, id)
	if err != nil {
		return "", time.Time{}, errors.New("the job's history could not be read")
	}
	for _, ev := range evs {
		switch ev.Kind {
		case checkEvent:
			head, started = "", ev.At
		case clearedEvent:
			head = ev.Text
		}
	}
	return head, started, nil
}

// sameAsCleared says why the job is no longer exactly what its latest check left to the setting. Nil means it is.
func (e *Engine) sameAsCleared(ctx context.Context, j *core.Job) error {
	head, started, err := e.clearance(ctx, j.ID)
	if err != nil {
		return err
	}
	if head == "" || j.Head != head || j.Passed != head || len(j.Findings) > 0 {
		return errors.New("the job is no longer what was checked for it")
	}
	// stop --all and resume can both fall between two looks: the record stays.
	r, ok := e.Store.(core.Recorder)
	if !ok {
		return errors.New("Hexaship cannot tell whether everything was stopped")
	}
	records, err := r.Records(ctx)
	if err != nil {
		return errors.New("Hexaship cannot tell whether everything was stopped")
	}
	if slices.ContainsFunc(records, func(r core.Record) bool { return r.Action == "stop-all" && !r.At.Before(started) }) {
		return errors.New("everything was stopped after it was checked")
	}
	return nil
}

// sameRoles says the settings give the job's builder and reviewer the same tool and model. It is checked as well as what the
// runs reported, which comes from the tool and could name two models for one.
func sameRoles(j *core.Job) bool {
	s := core.ReadSettings()
	roles, _ := s.RolesFrom()
	tool := j.Reviewer
	if tool == "" { // the builder's tool reviews
		if roles.Reviewer.Tool == "none" { // chosen as the builder reviewing its own work, on its own model (core.RoleModel)
			return true
		}
		tool = j.Builder
	}
	b := core.Role{Tool: j.Builder, Model: s.ModelFor(roles.Builder, j.Builder)}
	return b.Same(core.Role{Tool: tool, Model: s.ModelFor(roles.Reviewer, tool)})
}

// leftToYou says why a job that passed the gate still waits for the person. Empty means nothing does.
func (e *Engine) leftToYou(ctx context.Context, j *core.Job, prof core.Profile, res core.GateResult, rc receipt.Receipt, files []string, listed bool,
	touches []string, risk string, rr core.RepoRules) string {
	if why := rc.Delta.Blocks(); len(why) > 0 { // said first: it is about what the checks themselves cover
		return strings.Join(why, "; ")
	}
	if rr.Unreadable { // who may approve what is not known, so an approval line cannot be judged
		return "the repo's rules could not be read"
	}
	if len(res.Findings) > 0 {
		return "the review or the checks left something for you to read"
	}
	// A second look, by another tool or another model: the builder passing its own work is not enough.
	switch {
	case rc.Review == "":
		return "no review ran on this version"
	case !independent(rc.Builder, res.Reviewer), sameRoles(j):
		return "the same tool and model built it and reviewed it"
	}
	evs, err := e.Store.Events(ctx, j.ID) // read here: e.events would pass a failure off as no history
	if err != nil {
		return "the job's history could not be read"
	}
	if slices.ContainsFunc(evs, func(ev core.Event) bool { return ev.Kind == "note" && ev.Text != "" }) {
		return "part of the request was not turned into a check"
	}
	// A reject whose job then went on after a failed attempt (a retry): the setting never acts on it, and says so now.
	ds, err := e.Store.Decisions(ctx, j.ID)
	if err != nil {
		return "its decisions could not be read"
	}
	if slices.ContainsFunc(ds, func(d core.Decision) bool { return d.Action == "reject" }) {
		return "you rejected an earlier version of it"
	}
	if !listed || len(files) == 0 {
		return "the list of changed files is not complete"
	}
	// Every check the repo has must have run on exactly this version and passed.
	r, err := check.ReadResult(e.checksDir(j.ID))
	if err != nil || r.Head == "" || r.Head != res.Head || r.Failed != 0 || r.NotTested != 0 ||
		prof.Build != "" && r.Build != "passed" || prof.Test != "" && r.Tests != "passed" || prof.Migrate != "" && r.Migrate != "passed" || prof.Start != "" && r.Passed == 0 ||
		slices.ContainsFunc(r.Scenarios, func(s check.Scenario) bool { return s.Status != "passed" }) {
		return "there is no complete, passing check result for this version"
	}
	if e.Reserved == nil {
		return "Hexaship cannot tell what this change touches"
	}
	rules, err := e.Work.ReadBase(ctx, j.RepoDir, j.Base, ".hexaship.rules.json")
	switch {
	case errors.Is(err, core.ErrNotFound):
		rules = nil
	case err != nil:
		return "the repo's rules could not be read"
	default:
		rules = append([]byte{}, rules...) // an empty file is still a file
	}
	if why := e.Reserved(rules, files, touches); len(why) > 0 {
		return strings.Join(why, "; ")
	}
	if risk != "low" && risk != "medium" {
		return "the plan rates it " + risk + " risk"
	}
	n := 0
	for _, ev := range evs {
		if ev.Kind == forMeEvent {
			n++
		}
	}
	if n >= mostForMe {
		return fmt.Sprintf("it already tried %d times to merge this job", n)
	}
	return ""
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// approveForMe waits for GitHub's own checks, then merges as a yes would. The job waits for the person all along, so they
// can still decide, and it goes on waiting whenever this does not merge. again means main moved and the job is to be checked
// again.
func (e *Engine) approveForMe(ctx context.Context, id string) (_ *core.Job, again bool, _ error) {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var halted, stopping atomic.Bool
	go e.watch(wctx, cancel, id, &halted, &stopping)

	stand := func(why string) (*core.Job, bool, error) {
		if why != "" {
			e.waitsForYou(context.WithoutCancel(ctx), id, why)
		}
		j, err := e.Store.Job(ctx, id)
		if err == nil && halted.Load() {
			err = ErrHalted
		}
		return j, false, err
	}

	why, ok := e.waitForGitHub(wctx, id)
	switch {
	case ctx.Err() != nil:
		j, _ := e.Store.Job(context.WithoutCancel(ctx), id)
		return j, false, ctx.Err()
	case halted.Load() || e.halted(ctx):
		halted.Store(true)
		return stand("the stop switch is on")
	case !ok:
		return stand(why)
	}
	release, err := e.Store.Claim(ctx, id)
	if err != nil { // the person is deciding right now
		j, err := e.Store.Job(ctx, id)
		return j, false, err
	}
	defer release()
	j, err := e.Store.Job(ctx, id)
	if err != nil || !needsYou(j, core.NeedApproval) || j.Passed == "" {
		return j, false, err
	}
	// A reject writes its decision first, before the job itself changes.
	if ds, err := e.Store.Decisions(ctx, id); err != nil || slices.ContainsFunc(ds, func(d core.Decision) bool { return d.Action == "reject" }) {
		return j, false, err
	}
	// The job must still be what this setting was given: a retry meanwhile may have checked it again and left it to you.
	if j.Reason != mergingForYou {
		return j, false, nil // something else spoke since; its words stay
	}
	if err := e.sameAsCleared(ctx, j); err != nil {
		return stand(err.Error())
	}
	on, ok, err := e.forMeOn(ctx)
	if err != nil {
		return stand("the record of your switching it on could not be read")
	}
	if !ok {
		return stand("it was switched off")
	}
	e.note(ctx, id, forMeEvent, "Approve for me is merging it.") // counted: see mostForMe
	note := fmt.Sprintf("Approve for me, switched on %s with the words %q", on.Date, on.Said)
	// Not cut off by the watcher: a merge on its way is never killed halfway. The guard asks everything before each write.
	_, err = e.approveAs(ctx, j, j.Passed, ByApproveForMe, "", note)
	after, gerr := e.Store.Job(context.WithoutCancel(ctx), id)
	if gerr != nil {
		return j, false, gerr
	}
	switch {
	case err == nil:
		return after, false, nil
	case halted.Load() || errors.Is(err, ErrHalted):
		halted.Store(true)
		return stand("")
	case errors.Is(err, ErrRecheck):
		return after, true, nil
	}
	// It did not merge: the setting's yes does not linger, and the person reads why.
	if derr := e.Store.AddDecision(ctx, core.Decision{JobID: id, Head: j.Head, Action: "approval-stopped", By: "hexaship",
		Why: scrub.String("Approve for me did not merge it: " + err.Error()), At: e.now()}); derr != nil {
		return after, false, derr
	}
	if errors.Is(err, errTaken) {
		return stand("") // whoever changed the job had the last word, and it stays
	}
	return stand(err.Error())
}

// waitForGitHub returns when GitHub is ready for a merge (ok), or why the person has to decide. No why and not ok means the
// job moved on without us.
func (e *Engine) waitForGitHub(ctx context.Context, id string) (why string, ok bool) {
	settle, look := e.settle(), or(e.Look, 20*time.Second)
	first, err := e.Store.Job(ctx, id)
	if err != nil {
		return "", false
	}
	end := time.Now().Add(settle + or(e.ChecksWait, 15*time.Minute))
	for wait := settle; ; wait = look {
		select {
		case <-ctx.Done():
			return "", false
		case <-time.After(wait):
		}
		j, err := e.Store.Job(ctx, id)
		// Someone or something else moved the job or had the last word on it: leave it as it says.
		if err != nil || !needsYou(j, core.NeedApproval) || j.Head != first.Head || j.Reason != mergingForYou {
			return "", false
		}
		if err := e.sameAsCleared(ctx, j); err != nil {
			return err.Error(), false
		}
		if _, ok, err := e.forMeOn(ctx); err != nil {
			return "the record of your switching it on could not be read", false
		} else if !ok {
			return "it was switched off", false
		}
		pr, err := e.GitHub.PR(ctx, j.Remote, j.PR)
		switch {
		case err != nil:
			why = "GitHub could not be asked about the pull request"
		case pr.State != "OPEN" || pr.Head != j.Head || pr.Base != j.Base || pr.Behind > 0:
			return "", true // the yes itself handles each of these
		default:
			// Looked at every time: there is no point waiting for checks when the reviews already say no.
			if err := e.reviewsAllow(ctx, j); err != nil {
				return err.Error(), false
			}
			switch {
			case pr.ChecksFailed:
				return "a check on GitHub did not pass", false
			case !pr.ChecksPassing:
				why = "GitHub's own checks did not finish in time"
			case pr.Mergeable == "UNKNOWN":
				why = "GitHub did not say in time whether it can be merged"
			default:
				// The same rule as everywhere (checksNow): an empty list is not a pass until GitHub had time to start.
				switch state, _ := e.checksNow(ctx, id, j.Remote, j.PR, j.Head); state {
				case "":
					return "", true
				case checksSilent:
					return neverReported, false
				}
				why = "GitHub's own checks did not finish in time"
			}
		}
		if !time.Now().Before(end) {
			return why, false
		}
	}
}

// reviewsAllow keeps the setting from merging over anybody's objection on GitHub, and from merging
// where the repo wants a review that nobody has given: the setting gives none. With either login, it goes on only when
// someone has approved, or it is sure the repo asks for no review (a repo admin's own login could get past the rule).
func (e *Engine) reviewsAllow(ctx context.Context, j *core.Job) error {
	no := func(why string) error { return plain(core.ErrWithdrawn, "%s", why) }
	pr, err := e.GitHub.PR(ctx, j.Remote, j.PR)
	if err != nil {
		return no("GitHub could not be asked about reviews")
	}
	if pr.ReviewDecision == "CHANGES_REQUESTED" {
		return no("someone asked for changes on the pull request")
	}
	g, ok := e.GitHub.(reviewers)
	if !ok {
		return no("the reviews on GitHub could not be read")
	}
	// GitHub leaves reviewDecision empty where no review is required, so every review is read: anyone's request for changes
	// counts until that person approves or it is dismissed.
	reviews, err := g.AllReviews(ctx, j.Remote, j.PR)
	if err != nil {
		return no("the reviews on GitHub could not be read")
	}
	latest := map[string]core.Review{}
	for _, r := range reviews {
		if r.State == "APPROVED" || r.State == "CHANGES_REQUESTED" { // a dismissed one has another state
			who := r.User
			if who == "" {
				who = fmt.Sprintf("#%d", r.ID) // an account that is gone: nothing later speaks for it
			}
			latest[who] = r
		}
	}
	for _, r := range latest {
		if r.State == "CHANGES_REQUESTED" {
			return no("a review on GitHub asks for changes")
		}
	}
	switch pr.ReviewDecision {
	case "APPROVED":
		// A repo can keep approvals of older commits, and anyone may approve on a public one without it counting: somebody's
		// latest approval must be of this very version, and theirs must be able to write here.
		for _, r := range latest {
			if r.State != "APPROVED" || r.Commit != j.Head || r.User == "" {
				continue
			}
			if can, err := g.CanWrite(ctx, j.Remote, r.User); err == nil && can { // not knowing does not count
				return nil
			}
		}
	case "":
		required, known := g.ReviewRequired(ctx, j.Remote, j.Base)
		switch {
		case required:
			return no(needsAReview)
		case !known:
			return no("Hexaship cannot tell whether this repo needs a review, and Approve for me does not give one")
		}
		return nil
	}
	return no(needsAReview)
}

// stillForMe is asked right before the setting merges: the stop switch, the setting and the job, as they are now.
func (e *Engine) stillForMe(ctx context.Context, id, head string) error {
	if e.halted(ctx) {
		return core.ErrHalted
	}
	if _, ok, err := e.forMeOn(ctx); err != nil || !ok {
		return plain(core.ErrWithdrawn, "it was switched off")
	}
	if err := e.rejected(ctx, id); err != nil {
		return err
	}
	j, err := e.Store.Job(ctx, id)
	if err != nil || j.State != core.Merging || j.Head != head {
		return plain(core.ErrWithdrawn, "the job changed meanwhile")
	}
	if err := e.sameAsCleared(ctx, j); err != nil { // also for a merge a dead process left behind
		return plain(core.ErrWithdrawn, "%s", err.Error())
	}
	return nil
}

// rejected refuses the setting a job the person has said no to, or when that cannot be told. A reject writes its decision
// before anything else, so one still on its way is seen too, and the person's no always wins over the setting's yes.
func (e *Engine) rejected(ctx context.Context, id string) error {
	ds, err := e.Store.Decisions(ctx, id)
	if err != nil {
		return plain(core.ErrWithdrawn, "its decisions could not be read")
	}
	if slices.ContainsFunc(ds, func(d core.Decision) bool { return d.Action == "reject" }) {
		return plain(core.ErrWithdrawn, "you rejected it")
	}
	return nil
}

func (e *Engine) guardForMe(ctx context.Context, j *core.Job) context.Context {
	id, head := j.ID, j.Head
	return core.WithGuard(ctx, func(ctx context.Context) error { return e.stillForMe(ctx, id, head) })
}

var errTaken = errors.New("the job changed meanwhile")

// take moves a job to merging only if it still waits for a yes on the same version.
func (e *Engine) take(ctx context.Context, j *core.Job) error {
	_, err := e.Store.Update(ctx, j.ID, func(c *core.Job) error {
		if !needsYou(c, core.NeedApproval) || c.Head != j.Head || c.Passed != j.Head || c.Reason != mergingForYou || len(c.Findings) > 0 {
			return errTaken
		}
		c.State, c.Need, c.Reason = core.Merging, "", ""
		return nil
	})
	if err == nil {
		e.note(ctx, j.ID, "state", describe(core.Merging, "", ""))
	}
	return err
}

// withdrawn gives the setting's yes up at the last moment. A job something else already moved (stopped, say) stays as it is.
func (e *Engine) withdrawn(ctx context.Context, j *core.Job, cause error) (*core.Job, error) {
	ctx = context.WithoutCancel(ctx)
	if err := e.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "approval-stopped", By: "hexaship", Why: scrub.String("Approve for me did not merge it: " + cause.Error()), At: e.now()}); err != nil {
		return j, err
	}
	state, words := e.checksNow(ctx, j.ID, j.Remote, j.PR, j.Head)
	notRun, _ := e.notRun(ctx, j.ID)
	reason := scrub.String(withChecks(approvalSays(j.Findings, notRun, approvalReason+" Approve for me did not merge it: "+cause.Error()+"."), state, words))
	moved := errors.New("moved on")
	nj, err := e.Store.Update(ctx, j.ID, func(c *core.Job) error {
		if c.State != core.Merging {
			return moved
		}
		c.State, c.Need, c.Reason = core.NeedsYou, core.NeedApproval, reason
		return nil
	})
	switch {
	case errors.Is(err, moved):
		nj, err = e.Store.Job(ctx, j.ID)
	case err == nil:
		e.note(ctx, j.ID, "state", describe(core.NeedsYou, core.NeedApproval, reason))
	}
	if err != nil {
		return j, err
	}
	return nj, plain(cause, "%s", cause.Error())
}

// waitsForYou says on a job that still waits why the setting left it there.
func (e *Engine) waitsForYou(ctx context.Context, id, why string) {
	seen, err := e.Store.Job(ctx, id)
	if err != nil {
		return
	}
	// Asked before the change: the store is busy inside it.
	state, words := e.checksNow(ctx, id, seen.Remote, seen.PR, seen.Head)
	notRun, _ := e.notRun(ctx, id)
	reason := ""
	_, err = e.Store.Update(ctx, id, func(j *core.Job) error {
		if !needsYou(j, core.NeedApproval) || j.Head != seen.Head {
			return errTaken
		}
		reason = scrub.String(withChecks(approvalSays(j.Findings, notRun, approvalReason+" Approve for me did not merge it: "+strings.TrimSuffix(why, ".")+"."), state, words))
		j.Reason = reason
		return nil
	})
	if err == nil {
		e.note(ctx, id, "state", describe(core.NeedsYou, core.NeedApproval, reason))
	}
}
