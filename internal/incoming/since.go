package incoming

// `hexaship check --since`: everything merged into the main branch from a date on, tested and reviewed as one change by the
// same steps as one pull request. It only reads: nothing is approved, merged, pushed or posted.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/risk"
)

// MergedLister reads merged pull requests from GitHub.
type MergedLister interface {
	// MergedSince lists pull requests merged at or after since, into any branch; it may stop once it has more than max.
	MergedSince(ctx context.Context, remote string, since time.Time, max int) ([]core.MergedPull, error)
	// PRFiles lists every file a pull request changes, both names of a rename; GitHub stops at 3000.
	PRFiles(ctx context.Context, remote string, n int) ([]string, error)
	// PRCommits lists a pull request's commits as they were on its branch; GitHub stops at 250.
	PRCommits(ctx context.Context, remote string, n int) ([]string, error)
}

// History reads how the main branch got to where it is.
type History interface {
	// Since places the range: merged holds the commits of what was merged since, none of which may be behind its start.
	Since(ctx context.Context, repoDir, remote, tip string, since time.Time, merged map[string]bool) (Span, error)
	Unchanged(ctx context.Context, remote, base, tip string, files []string) (bool, error)
}

// Span is what reached the main branch since a time.
type Span struct {
	Base            string            // where the main branch stood before; empty when it has no such commit
	Commits         map[string]string // every commit since Base, with its message
	Rules           []byte            // the rules file at Base; nil when there is none
	ProfileChanged  bool              // .hexaship.json is not what it was at Base
	NoProfileBefore bool              // and there was none then
}

// Nothing is the answer when there is nothing to check; it is not a failure.
type Nothing string

func (n Nothing) Error() string { return string(n) }

// maxMerged is the most pull requests one receipt covers. More is refused, never cut short.
const maxMerged = 100

// GitHub lists no more than these of one pull request: at them, there may be more.
const (
	maxPRCommits = 250
	maxPRFiles   = 3000
)

// batched is one merged pull request on its way onto the receipt.
type batched struct {
	core.MergedPull
	saidBy string // what says it reverted this one
	files  []string
	unread bool // its files could not be read
}

// CheckSince checks everything merged into the main branch since a time. label is that time as the person wrote it.
func (w *Watcher) CheckSince(ctx context.Context, repoDir string, since time.Time, label string) (Receipt, error) {
	var none Receipt
	start := w.now()
	if w.halted(ctx) {
		return none, core.ErrHalted
	}
	if since.After(start) {
		return none, Nothing(label + " is in the future, so nothing was merged since: nothing to check.")
	}
	lister, ok := w.GH.(MergedLister)
	var history History = Git{}
	if h, ok := w.Source.(History); ok {
		history = h
	}
	if !ok {
		return none, errors.New("This build cannot list merged pull requests.")
	}
	remote, base, err := w.GH.Remote(ctx, repoDir)
	if err != nil {
		return none, err
	}
	// The list is read on both sides of the branch's head: whatever the head holds is on the second one, and what is only on
	// the second and not in the head was merged after it.
	listed := func() ([]core.MergedPull, error) { return lister.MergedSince(ctx, remote, since, maxMerged) }
	first, err := listed()
	if err != nil {
		return none, err
	}
	tip, err := w.GH.BranchHead(ctx, remote, base)
	if err != nil {
		return none, err
	}
	merged, err := listed()
	if err != nil {
		return none, err
	}
	early := map[int]bool{}
	for _, p := range first {
		early[p.Number] = true
		if !slices.ContainsFunc(merged, func(q core.MergedPull) bool { return q.Number == p.Number }) {
			merged = append(merged, p)
		}
	}
	if len(merged) > maxMerged {
		return none, fmt.Errorf("More than %d pull requests were merged since %s, too many for one check. Choose a later date.", maxMerged, label)
	}
	nothing := Nothing(fmt.Sprintf("No pull request was merged into %s since %s: nothing to check.", base, label))
	if len(merged) == 0 {
		return none, nothing
	}

	release, err := lock(remote)
	if err != nil {
		return none, err
	}
	defer release()
	cctx, stop := w.stoppable(ctx)
	defer stop()
	stopped := func() error {
		if w.halted(ctx) {
			return core.ErrHalted
		}
		return cctx.Err()
	}
	// A commit's date is whatever its author wrote, so the start of the range is also kept behind every commit these brought.
	commits, unsure := map[string]bool{}, []core.MergedPull{}
	for _, p := range merged {
		if p.Commit != "" {
			commits[p.Commit] = true
		}
		if p.Base != base && p.Head == base {
			continue // the main branch merged into another: those commits are its own, older ones
		}
		shas, err := lister.PRCommits(cctx, remote, p.Number)
		if serr := stopped(); serr != nil {
			return none, serr
		}
		if err != nil {
			return none, fmt.Errorf("Could not read the commits of #%d, so where the range starts cannot be placed safely: %w", p.Number, err)
		}
		if len(shas) >= maxPRCommits {
			unsure = append(unsure, p)
		}
		for _, c := range shas {
			commits[c] = true
		}
	}
	span, err := history.Since(cctx, repoDir, remote, tip, since, commits)
	if err != nil {
		return none, err
	}
	if span.Base == "" {
		return none, fmt.Errorf("%s has no commit from before %s that is clear of what was merged since, so there is nothing to compare with. Choose a later date.", base, label)
	}
	found, left, missed, inMain := sortMerged(remote, base, merged, early, span)
	if len(found) == 0 && !inMain {
		return none, nothing
	}

	covered := []batched{}
	for _, p := range found {
		p.files, err = lister.PRFiles(cctx, remote, p.Number)
		p.unread = err != nil
		if serr := stopped(); serr != nil {
			return none, serr
		}
		// What a message or a description says is only text: it is taken out when its files are back to how they were.
		if p.saidBy != "" && !p.unread && len(p.files) > 0 && len(p.files) < maxPRFiles {
			same, err := history.Unchanged(cctx, remote, span.Base, tip, p.files)
			if err != nil {
				return none, err
			}
			if same {
				left = append(left, fmt.Sprintf("#%d %s: reverted by %s and its files are as they were before, so nothing of it is in what was checked", p.Number, oneLine(p.Title), p.saidBy))
				continue
			}
		}
		covered = append(covered, p)
	}

	titles := []string{}
	for _, p := range covered {
		titles = append(titles, fmt.Sprintf("#%d %s", p.Number, oneLine(p.Title)))
	}
	title := fmt.Sprintf("Everything merged into %s since %s: %s", base, label, strings.Join(titles, "; "))
	if len(title) > 500 {
		title = strings.ToValidUTF8(title[:500], "")
	}
	w.say("Checking everything on %s since %s (%d pull requests) at %s. This can take several minutes.", base, label, len(covered), short(tip))
	// One version against the commit from before the date: its settings and rules are read there, never from what is checked.
	v := w.test(cctx, repoDir, remote, span.Base, core.IncomingPR{Head: tip, HeadRepo: remote, Base: base, Title: title})
	if err := stopped(); err != nil {
		return none, err
	}
	r := receipt(v, base)
	r.Since = label

	var rules risk.Rules
	if span.Rules != nil {
		rules, _ = risk.Parse(span.Rules) // unreadable rules are already on the receipt, for a person
	}
	for _, p := range covered {
		c := Covered{Number: p.Number, Title: p.Title, URL: p.URL, SaidReverted: p.saidBy}
		if p.Base != base {
			c.Into = p.Base
		}
		if p.unread {
			c.Risk = []string{"its list of files could not be read; see the combined change"}
		} else {
			c.Risk = risk.Assess(rules, p.files, nil)
		}
		r.PullRequests = append(r.PullRequests, c)
	}

	r.NotChecked = append(r.NotChecked, left...)
	r.NotChecked = append(r.NotChecked, fmt.Sprintf("commits pushed straight to %s with a date before %s: the range starts by commit dates, so one of those may be older than its start", base, label))
	fail := func(problem string) { // not tested counts as failed
		r.Complete, r.Passed, r.Result = false, false, "could not be checked in full"
		r.Problems = append(r.Problems, problem)
	}
	if missed > 0 {
		fail(fmt.Sprintf("not every change merged into %s could be checked (%d left out; see Not checked)", base, missed))
	}
	for _, p := range unsure {
		r.NotChecked = append(r.NotChecked, fmt.Sprintf("#%d %s: GitHub lists only %d of its commits, so some may be older than the start of the range", p.Number, oneLine(p.Title), maxPRCommits))
	}
	if len(unsure) > 0 {
		fail("where the range starts could not be placed safely (see Not checked)")
	}
	r.Notes = append(r.Notes, fmt.Sprintf("Checked as one change: %s now, against commit %s, where it stood before %s and these pull requests.", base, short(span.Base), label))
	switch {
	case span.NoProfileBefore:
		r.Notes = append(r.Notes, base+" had no .hexaship.json before "+label+", and checks never come from the changes being checked. Choose a date after it was added.")
	case span.ProfileChanged:
		r.Notes = append(r.Notes, ".hexaship.json changed since "+label+"; the checks that ran are the ones "+base+" had before.")
	}
	if slices.Contains(r.Problems, tooBig) {
		r.Notes = append(r.Notes, "Choose a later date for a change small enough to review.")
	}
	r.Seconds = int(w.now().Sub(start).Seconds())
	return r, nil
}

// sortMerged splits the merged pull requests into those whose changes are in what is checked, oldest first, and a line for
// each that is not, saying why. early are those listed before the head was read. missed counts those that should have been
// in it; inMain says whether any was merged into the main branch by the time of that head.
func sortMerged(remote, base string, merged []core.MergedPull, early map[int]bool, span Span) (covered []batched, left []string, missed int, inMain bool) {
	slices.SortStableFunc(merged, func(a, b core.MergedPull) int { return a.MergedAt.Compare(b.MergedAt) })
	by := revertedBy(remote, merged, span.Commits)
	for _, p := range merged {
		_, in := span.Commits[p.Commit]
		leave := func(why string) { left = append(left, fmt.Sprintf("#%d %s: %s", p.Number, oneLine(p.Title), why)) }
		later := p.Base == base && p.Commit != "" && !in && !early[p.Number]
		inMain = inMain || p.Base == base && !later
		switch {
		case p.Base != base && !in:
			leave("merged into " + p.Base + ", not " + base + ", and that merge is not in " + base + "'s history")
		case p.Commit == "":
			missed++
			leave("GitHub names no merge commit for it, so it could not be placed")
		case later:
			leave("merged after the version checked was read; run the check again to include it")
		case !in:
			missed++
			leave("its merge commit is not in " + base + "'s history (was " + base + " rewritten?)")
		default:
			covered = append(covered, batched{MergedPull: p, saidBy: by[p.Commit]})
		}
	}
	return covered, left, missed, inMain
}

var revertsCommit = regexp.MustCompile(`This reverts commit ([0-9a-f]{40})`)

// revertedBy names, for each commit that a later one took back, what took it back: git's own words in a commit message, or
// "Reverts owner/name#12" as GitHub writes it on a revert. A revert that was itself reverted takes nothing back.
func revertedBy(remote string, merged []core.MergedPull, commits map[string]string) map[string]string {
	reverts := regexp.MustCompile(`(?im)^\s*Reverts ` + regexp.QuoteMeta(remote) + `#(\d+)\b`)
	name := map[string]string{}
	commit := map[int]string{}
	for _, p := range merged {
		name[p.Commit], commit[p.Number] = "#"+strconv.Itoa(p.Number), p.Commit
	}
	takes := map[string][]string{} // commit -> the commits that revert it
	for c, msg := range commits {
		for _, m := range revertsCommit.FindAllStringSubmatch(msg, -1) {
			takes[m[1]] = append(takes[m[1]], c)
		}
	}
	for _, p := range merged {
		if _, in := commits[p.Commit]; !in {
			continue
		}
		for _, m := range reverts.FindAllStringSubmatch(p.Body, -1) {
			n, _ := strconv.Atoi(m[1])
			if t := commit[n]; t != "" && t != p.Commit {
				takes[t] = append(takes[t], p.Commit)
			}
		}
	}
	out, seen := map[string]string{}, map[string]bool{}
	var undone func(c string) bool
	undone = func(c string) bool {
		if seen[c] {
			return out[c] != ""
		}
		seen[c] = true
		slices.Sort(takes[c])
		for _, r := range takes[c] {
			if !undone(r) {
				if out[c] = name[r]; out[c] == "" {
					out[c] = "commit " + short(r)
				}
				return true
			}
		}
		return false
	}
	for c := range takes {
		undone(c)
	}
	return out
}
