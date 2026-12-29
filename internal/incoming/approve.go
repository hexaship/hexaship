package incoming

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// ApprovalOn says whether the person has switched approving on for the repo, and on whose authority. Only a yes typed at a
// terminal switches it on: a switch made with words passed on (allowed before this rule) counts as off.
func ApprovalOn(records []core.Record, remote string) (on bool, by string) {
	on, by, _ = approvalSwitch(records, remote)
	return on, by
}

// OnByPassedOnWords says whether the newest switch for the repo was an "on" made with words passed on, which no longer counts.
func OnByPassedOnWords(records []core.Record, remote string) bool {
	_, _, relayed := approvalSwitch(records, remote)
	return relayed
}

func approvalSwitch(records []core.Record, remote string) (on bool, by string, relayed bool) {
	for _, r := range records {
		if r.Remote != remote {
			continue
		}
		switch r.Action {
		case "approval-on":
			on, by, relayed = r.By == TypedCall, "", r.By != TypedCall
			if on {
				by = r.By + " on " + r.At.Format("2 Jan 2006")
			}
		case "approval-off":
			on, by, relayed = false, "", false
		}
	}
	return on, by, relayed
}

// Outdated says whether the verdict was made by older rules than these, so it says nothing until the version is checked again.
func Outdated(v core.Verdict) bool { return v.CheckVersion < CheckVersion }

// TypedCall is who gave a decision the person typed. Any other wording was passed on by someone else.
const TypedCall = "you, at the terminal"

// Comparison is one pull request where both Hexaship and the person answered.
type Comparison struct{ Agreed, Yes bool }

// Compared lists, oldest call first, whether the two said the same on each pull request that was really tested and reviewed,
// by these rules, and has a call the person typed on that version. Each pull request counts once, with its newest call. When
// the newest was passed on instead, an agreement no longer counts; a typed disagreement stays, so passed-on words cannot
// clear it.
func Compared(records []core.Record, verdicts []core.Verdict, remote string) (same []Comparison) {
	var order []int
	answers := map[int]Comparison{}
	for _, r := range records {
		if r.Remote != remote || (r.Action != "call: yes" && r.Action != "call: no") {
			continue
		}
		if r.By != TypedCall {
			if answers[r.PR].Agreed {
				order = slices.DeleteFunc(order, func(n int) bool { return n == r.PR })
				delete(answers, r.PR)
			}
			continue
		}
		var v *core.Verdict
		for i := range verdicts {
			if x := &verdicts[i]; x.PR == r.PR && x.Head == r.Head && x.Base == r.Base {
				v = x
			}
		}
		if v == nil || !v.Tested || !v.Complete || Outdated(*v) {
			continue
		}
		order = append(slices.DeleteFunc(order, func(n int) bool { return n == r.PR }), r.PR)
		yes := r.Action == "call: yes"
		answers[r.PR] = Comparison{Agreed: v.Passed == yes, Yes: yes}
	}
	for _, n := range order {
		same = append(same, answers[n])
	}
	return same
}

// Agreed counts those where both said the same.
func Agreed(same []Comparison) (n int) {
	for _, c := range same {
		if c.Agreed {
			n++
		}
	}
	return n
}

// personSaidNo says whether the person's newest call on the pull request, on any version, is no.
func personSaidNo(records []core.Record, remote string, pr int) bool {
	no := false
	for _, r := range records {
		if r.Remote == remote && r.PR == pr && (r.Action == "call: yes" || r.Action == "call: no") {
			no = r.Action == "call: no"
		}
	}
	return no
}

const staleHelp = "In the repo's rules for %s on GitHub, turn on \"dismiss stale pull request approvals when new commits are pushed\"."

// mustDismissStale refuses unless GitHub confirms an approval cannot outlive the commit it was given for.
func mustDismissStale(ctx context.Context, gh GitHub, remote, branch string) error {
	ok, err := gh.DismissesStale(ctx, remote, branch)
	switch {
	case err != nil:
		return fmt.Errorf("GitHub could not say whether old approvals are dismissed on %s: %w. "+staleHelp, branch, err, branch)
	case !ok:
		return fmt.Errorf("An approval on %s would stay after a new commit. "+staleHelp, remote, branch)
	}
	return nil
}

// Call records the person's own yes or no on the exact version they name. It touches nothing on GitHub. by says how the person
// gave it; the command makes sure it was a person.
func Call(ctx context.Context, s core.IncomingStore, remote string, pr int, commit string, yes bool, by, why string) (core.Verdict, error) {
	vs, err := s.Verdicts(ctx, remote)
	if err != nil {
		return core.Verdict{}, err
	}
	var v *core.Verdict
	for i := range vs {
		if vs[i].PR == pr && len(commit) >= 7 && strings.HasPrefix(vs[i].Head, strings.ToLower(commit)) {
			v = &vs[i]
		}
	}
	if v == nil {
		return core.Verdict{}, fmt.Errorf("Hexaship has no verdict for #%d at version %s. Run `hexaship prs` to see the versions it tested.", pr, commit)
	}
	action := "call: no"
	if yes {
		action = "call: yes"
	}
	if why == "" {
		why = "no reason given"
	}
	return *v, s.AddRecord(ctx, core.Record{Remote: remote, PR: pr, Head: v.Head, Base: v.Base, Action: action, By: by, Why: why})
}

// CanSwitchOn says whether the calls so far would let approving be switched on: enough compared, all agreed, one of them yes.
func CanSwitchOn(same []Comparison) bool {
	if len(same) < MinCompared {
		return false
	}
	last := same[len(same)-MinCompared:]
	return Agreed(last) == MinCompared && slices.ContainsFunc(last, func(c Comparison) bool { return c.Yes })
}

// SetApproval switches approving on or off for a repo. On needs the person's yes typed at a terminal (by is TypedCall), GitHub to dismiss stale approvals on the branch, and the
// person and Hexaship to have agreed on each of the last MinCompared compared pull requests.
func SetApproval(ctx context.Context, s core.IncomingStore, gh GitHub, remote, branch string, on bool, by string) error {
	records, err := s.Records(ctx)
	if err != nil {
		return err
	}
	vs, err := s.Verdicts(ctx, remote)
	if err != nil {
		return err
	}
	r := core.Record{Remote: remote, Action: "approval-off", By: by, Why: "switched off"}
	if on {
		same := Compared(records, vs, remote)
		if len(same) < MinCompared {
			return fmt.Errorf("Approval stays off: %d of the %d pull requests needed were tested, reviewed and have your own call, typed at your terminal (one passed on with --said does not count). Run `hexaship prs`, then `hexaship decide <number> <commit> yes|no`.", len(same), MinCompared)
		}
		if last := same[len(same)-MinCompared:]; Agreed(last) < MinCompared {
			return fmt.Errorf("Approval stays off: you and Hexaship agreed on only %d of your last %d calls, and all of them must agree.", Agreed(last), MinCompared)
		}
		if !slices.ContainsFunc(same[len(same)-MinCompared:], func(c Comparison) bool { return c.Yes }) {
			return fmt.Errorf("Approval stays off: your last %d calls are all no, so a recommendation to approve was never compared with yours.", MinCompared)
		}
		if by != TypedCall { // asked after the reasons above, so the person hears the real one first
			return errors.New("Approval stays off: only a yes you type at a terminal switches it on. Run `hexaship settings approvals on` there and type yes; --said is not enough.")
		}
		if err := mustDismissStale(ctx, gh, remote, branch); err != nil {
			return err
		}
		r.Action, r.Why = "approval-on", fmt.Sprintf("your last %d calls all agreed with Hexaship", MinCompared)
	}
	return s.AddRecord(ctx, r)
}

// blocked says why this verdict cannot be approved; empty means it can.
func blocked(v core.Verdict, p core.IncomingPR, me string, records []core.Record) string {
	switch {
	case !v.Complete || !v.Passed:
		return "it did not pass"
	case len(v.Person) > 0:
		return "only you may decide on it"
	case v.Head != p.Head:
		return "the pull request moved"
	case p.Draft:
		return "it is still a draft"
	case p.AutoMerge:
		return "auto-merge is on, so approving would merge it"
	case me == "" || strings.EqualFold(me, p.Author):
		return "GitHub does not let you approve your own pull request"
	case personSaidNo(records, v.Remote, v.PR):
		return "you said no to this pull request; `hexaship decide` with yes changes that"
	case unreadSince(records, v):
		return "its test results could not be read last time, so it is tested again first"
	}
	return ""
}

const ciFailedWhy = "a check on GitHub failed"

// unreadWhy is the take-back when the test results could not be read. The version is then approved again only on a test made
// after it: the results that could not be read are not trusted again just because the next read worked.
const unreadWhy = "its test results could not be read"

// unreadSince says whether this version's approval was taken back because its test results could not be read, after this
// verdict was made: then it is tested again before anything is approved.
func unreadSince(records []core.Record, v core.Verdict) bool {
	out := false
	for _, r := range records {
		if r.Remote == v.Remote && r.PR == v.PR && r.Head == v.Head && r.Action == "approval-cancelled" {
			// any such take-back since the verdict counts, whatever came after it; also when GitHub had already dropped it
			out = out || strings.HasSuffix(r.Why, unreadWhy) && !r.At.Before(v.At)
		}
	}
	return out
}

// notGreen says why GitHub's checks do not allow an approval; empty means they passed.
func notGreen(p core.IncomingPR) string {
	switch p.CI {
	case core.CIPassed:
		return ""
	case core.CIFailed, core.CIPending:
		return "GitHub's checks have not passed"
	case core.CINone:
		return "GitHub reports no checks on it, so nothing shows that it passed" // as for a job: an empty list is no pass
	}
	return "GitHub's checks could not be read"
}

// tried says whether this version on this base already had an approval attempt that still stands.
func tried(records []core.Record, v core.Verdict) bool {
	out := false
	for _, r := range records {
		if r.Remote == v.Remote && r.PR == v.PR && r.Head == v.Head && r.Base == v.Base {
			switch r.Action {
			case "approve":
				out = true
			case "approval-cancelled", "approve-stopped":
				out = false
			}
		}
	}
	return out
}

// approve leaves an approval from the person's account when, and only when, every condition holds right now.
func (w *Watcher) approve(ctx context.Context, remote, base string, p core.IncomingPR, v core.Verdict) (string, error) {
	records, err := w.Store.Records(ctx)
	if err != nil {
		return "", err
	}
	on, authority := ApprovalOn(records, remote)
	if !on {
		return "", nil // recommend only
	}
	// Asked only now: with no login chosen, testing and listing go on and only approving refuses.
	me, err := w.GH.Me(ctx)
	if err != nil {
		return "not approved: " + err.Error(), nil
	}
	if why := blocked(v, p, me, records); why != "" {
		return "not approved: " + why, nil
	}
	if tried(records, v) {
		return "", nil
	}
	// Everything is read again: testing takes minutes.
	now, err := w.GH.PullRequest(ctx, remote, p.Number)
	if err != nil {
		return "not approved: " + err.Error(), nil
	}
	if now.State != "open" || now.Head != v.Head || now.Author != p.Author || now.Draft {
		return "not approved: the pull request changed", nil
	}
	if why := w.eligible(ctx, remote, base, now); why != "" {
		return "not approved: " + why, nil
	}
	if why := notGreen(now); why != "" { // nothing is recorded, so it is approved once they pass, without testing again
		return "not approved: " + why, nil
	}
	if tip, err := w.GH.BranchHead(ctx, remote, base); err != nil || tip != v.Base {
		return "not approved: the main branch moved; it is tested again next time", nil
	}
	if err := mustDismissStale(ctx, w.GH, remote, base); err != nil {
		return "not approved: " + err.Error(), nil
	}
	// The person's own review on GitHub counts: an approval from their account would replace their request for changes.
	reviews, err := w.GH.MyReviews(ctx, remote, v.PR)
	if err != nil {
		return "not approved: your own reviews could not be read: " + err.Error(), nil
	}
	latest := ""
	for _, r := range reviews {
		if r.State == "APPROVED" || r.State == "CHANGES_REQUESTED" {
			latest = r.State
		}
	}
	if latest == "CHANGES_REQUESTED" {
		return "not approved: you requested changes on GitHub", nil
	}
	if records, err = w.Store.Records(ctx); err != nil {
		return "", err
	}
	if on, authority = ApprovalOn(records, remote); !on || blocked(v, now, me, records) != "" {
		return "not approved: you changed your mind while it was tested", nil
	}
	rec := core.Record{Remote: remote, PR: v.PR, Head: v.Head, Base: v.Base, Action: "approve",
		By:  "hexaship, under approval switched on by " + authority,
		Why: "the checks and the review passed and nothing in it is reserved for you"}
	if err := w.Store.AddRecord(ctx, rec); err != nil { // written before anything happens on GitHub
		return "", err
	}
	if w.halted(ctx) {
		rec.Action, rec.By, rec.Why = "approve-stopped", "hexaship", "the stop switch was on"
		return "not approved: everything is stopped", w.Store.AddRecord(ctx, rec)
	}
	body := fmt.Sprintf("%s (%s) after testing it on base %s: %s", marker, v.Head, short(v.Base), rec.Why)
	if err := w.GH.ApproveReview(ctx, remote, v.PR, v.Head, body); err != nil {
		rec.Action, rec.By, rec.Why = "approve-failed", "hexaship", err.Error()
		if errors.Is(err, core.ErrHalted) {
			rec.Action, rec.Why = "approve-stopped", "the stop switch was on"
		}
		return "not approved: " + rec.Why, w.Store.AddRecord(ctx, rec)
	}
	rec.Action = "approved"
	if err := w.Store.AddRecord(ctx, rec); err != nil {
		return "", err
	}
	// Anything that changed while the approval was on its way must not keep it.
	why := ""
	after, err := w.GH.PullRequest(ctx, remote, v.PR)
	if records, rerr := w.Store.Records(ctx); rerr != nil {
		why = "the records could not be read"
	} else if on, _ := ApprovalOn(records, remote); !on || w.halted(ctx) {
		why = "approving was stopped"
	}
	if err != nil || after.Head != v.Head {
		why = "a new commit arrived"
	} else if after.CI == core.CIFailed {
		why = ciFailedWhy
	}
	if why != "" {
		if _, err := w.dismiss(ctx, remote, v.PR, why); err != nil {
			return "", err
		}
		return "approval cancelled: " + why, nil
	}
	w.say("#%d approved at %s.", v.PR, short(v.Head))
	return "approved from your account; anyone who may merge can merge it now", nil
}

// dismiss takes back every approval Hexaship left on a pull request and says how many it took. When there is none left,
// GitHub having dropped it already or it never having arrived, that is recorded instead.
func (w *Watcher) dismiss(ctx context.Context, remote string, pr int, why string) (taken int, err error) {
	reviews, err := w.GH.MyReviews(ctx, remote, pr)
	if err != nil {
		return 0, fmt.Errorf("Could not look for an approval on #%d to take back (%w). Check it on GitHub now.", pr, err)
	}
	records, err := w.Store.Records(ctx)
	if err != nil {
		return 0, err
	}
	cancelled := func(head, base, by, why string) error {
		// stamped by the watcher's clock, the one verdicts are stamped with, since unreadSince compares the two
		return w.Store.AddRecord(ctx, core.Record{Remote: remote, PR: pr, Head: head, Base: base, Action: "approval-cancelled", By: by, Why: why, At: w.now()})
	}
	for _, r := range reviews {
		if r.State != "APPROVED" || !strings.HasPrefix(r.Body, marker) {
			continue
		}
		if err := w.GH.Dismiss(ctx, remote, pr, r.ID, "Hexaship took its approval back: "+why+"."); err != nil {
			return taken, fmt.Errorf("Could not take the approval of #%d back (%w). Dismiss it on GitHub now.", pr, err)
		}
		base := ""
		for _, x := range records {
			if x.Remote == remote && x.PR == pr && x.Head == r.Commit && x.Action == "approve" {
				base = x.Base
			}
		}
		if err := cancelled(r.Commit, base, "hexaship", why); err != nil {
			return taken, err
		}
		taken++
		w.say("#%d: approval of %s cancelled: %s.", pr, short(r.Commit), why)
	}
	if last, ok := standing(records, remote)[pr]; ok && taken == 0 {
		return 0, cancelled(last.Head, last.Base, "GitHub", "no approval by Hexaship was on it any more; "+why)
	}
	return taken, nil
}

// ApprovalStatus describes the last recorded approval for a watched pull request.
type ApprovalStatus struct {
	Remote string `json:"remote"`
	PR     int    `json:"pr"`
	Status string `json:"status"`
}

func approvalState(r core.Record) string {
	switch r.Action {
	case "approve", "approved": // "approved" confirms it landed after any intervening cancellation.
		return "approved"
	case "approval-cancelled":
		return "cancelled"
	}
	return ""
}

// ApprovalStatuses returns one entry per pull request in order of first appearance.
func ApprovalStatuses(records []core.Record) []ApprovalStatus {
	type key struct {
		remote string
		pr     int
	}
	index := make(map[key]int)
	var out []ApprovalStatus
	for _, r := range records {
		if r.Remote == "" || r.PR <= 0 {
			continue
		}
		var state string
		switch r.Action {
		case "approve", "approve-failed":
			state = "not confirmed"
		case "approve-stopped":
			state = "not approved"
		case "approved":
			state = "approved"
		case "approval-cancelled":
			state = "cancelled"
		default:
			continue
		}
		k := key{r.Remote, r.PR}
		if i, ok := index[k]; ok {
			out[i].Status = state
		} else {
			index[k] = len(out)
			out = append(out, ApprovalStatus{r.Remote, r.PR, state})
		}
	}
	return out
}

// standing is the newest approval record per pull request of a repo that was not cancelled since.
func standing(records []core.Record, remote string) map[int]core.Record {
	out := map[int]core.Record{}
	for _, r := range records {
		if r.Remote != remote {
			continue
		}
		switch approvalState(r) {
		case "approved":
			out[r.PR] = r
		case "cancelled":
			delete(out, r.PR)
		}
	}
	return out
}

// Withdraw takes back the approvals Hexaship left on a repo's open pull requests. left names those that still stand.
func (w *Watcher) Withdraw(ctx context.Context, remote, why string) (taken int, left []string, err error) {
	records, err := w.Store.Records(ctx)
	if err != nil {
		return 0, nil, err
	}
	for pr := range standing(records, remote) {
		p, err := w.GH.PullRequest(ctx, remote, pr)
		if err == nil && p.State != "open" {
			continue
		}
		n := 0
		if err == nil {
			n, err = w.dismiss(ctx, remote, pr, why)
		}
		switch {
		case err != nil:
			left = append(left, fmt.Sprintf("%s#%d", remote, pr))
		case n > 0:
			taken++
		}
	}
	slices.Sort(left)
	return taken, left, nil
}

// cancelStale takes back every approval whose pull request is no longer what was approved.
func (w *Watcher) cancelStale(ctx context.Context, remote, base, tip string, prs []core.IncomingPR) error {
	records, err := w.Store.Records(ctx)
	if err != nil {
		return err
	}
	open := standing(records, remote)
	vs, verr := w.Store.Verdicts(ctx, remote) // unreadable: no approval is kept on the strength of a test nobody can read
	var unread error
	for _, p := range prs {
		last, ok := open[p.Number]
		if !ok {
			continue
		}
		why := ""
		switch {
		case p.Head != last.Head:
			why = "a new commit arrived"
		case p.Base != base:
			why = "it now merges into another branch"
		case tip != last.Base:
			why = "the main branch moved since it was tested"
		case verr != nil: // before any other reason: this one decides that the version is tested again before a new approval
			why = unreadWhy
		case p.Draft:
			why = "it went back to draft"
		case p.AutoMerge:
			why = "auto-merge was switched on"
		case personSaidNo(records, remote, p.Number):
			why = "you said no to it"
		}
		if why == "" { // as for testing it: a fork, or an author without write access (or GitHub not saying), is not approved
			if not := w.eligible(ctx, remote, base, p); not != "" {
				why = "it is no longer one Hexaship tests: " + not
			}
		}
		if why == "" {
			why = retested(vs, last)
		}
		if why == "" { // the list carries no checks: each approved pull request is read for them
			now, err := w.GH.PullRequest(ctx, remote, p.Number)
			if err != nil { // the others are still looked at
				unread = fmt.Errorf("Could not check the approval of #%d (%w).", p.Number, err)
				continue
			}
			switch {
			case now.Head != last.Head:
				why = "a new commit arrived"
			case now.Draft:
				why = "it went back to draft"
			case now.CI == core.CIFailed:
				why = ciFailedWhy
			case now.CI == core.CINone: // nothing shows that it passed, as for an approval that was never given
				why = "GitHub reports no checks on it"
			case now.CI == "": // unreadable: the approval stays, and the person is told; the pass goes on
				w.say("#%d: could not read GitHub's checks, so its approval stays and was not confirmed against them. Look at it on GitHub.", p.Number)
			}
			// CIPassed and CIPending need nothing: new checks on the same version are left to GitHub's own rules.
		}
		if why == "" {
			continue
		}
		if _, err := w.dismiss(ctx, remote, p.Number, why); err != nil {
			return err
		}
	}
	return unread
}

// retested says why the newest test of the approved version, on the base it was approved on, no longer allows the approval:
// a version tested again, by newer rules or other settings, that now fails, could not be tested or is the person's to decide.
// A test a usage limit stopped says nothing, so the newest one that ran counts. Empty when that still passes.
func retested(vs []core.Verdict, approved core.Record) string {
	var v *core.Verdict
	for i := range vs {
		if x := &vs[i]; x.PR == approved.PR && x.Head == approved.Head && x.Base == approved.Base && !x.Waiting {
			v = x
		}
	}
	if v == nil {
		return ""
	}
	switch {
	case !v.Complete:
		return "it was tested again and the test could not finish"
	case !v.Passed:
		return "it was tested again and did not pass"
	case len(v.Person) > 0:
		return "it was tested again and only you may decide on it now"
	}
	return ""
}

// sweep reads the repo again and takes back what no longer stands. It runs between tests, which can take many minutes.
func (w *Watcher) sweep(ctx context.Context, remote, base string) error {
	tip, err := w.GH.BranchHead(ctx, remote, base)
	if err != nil {
		return err
	}
	prs, err := w.GH.OpenPRs(ctx, remote)
	if err != nil {
		return err
	}
	return w.cancelStale(ctx, remote, base, tip, prs)
}
