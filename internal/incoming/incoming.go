// Package incoming watches pull requests other people opened: it tests each exact version in a locked box, writes a verdict,
// and, only once the person has switched that on for the repo, approves from their account. It never merges.
package incoming

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
)

// MinCompared is how many pull requests need both Hexaship's recommendation and the person's own call before approval can be
// switched on.
const MinCompared = 5

const (
	maxTries   = 3                // for a version that could not be tested
	retryAfter = 10 * time.Minute // between those tries
	marker     = "Hexaship approved this version"
)

// GitHub is what watching needs from GitHub, all with the person's own login.
type GitHub interface {
	Remote(ctx context.Context, repoDir string) (remote, defaultBranch string, err error)
	OpenPRs(ctx context.Context, remote string) ([]core.IncomingPR, error)
	PullRequest(ctx context.Context, remote string, n int) (core.IncomingPR, error)
	CanWrite(ctx context.Context, remote, login string) (bool, error)
	BranchHead(ctx context.Context, remote, branch string) (string, error)
	Me(ctx context.Context) (string, error)
	ApproveReview(ctx context.Context, remote string, n int, head, body string) error
	MyReviews(ctx context.Context, remote string, n int) ([]core.Review, error)
	DismissesStale(ctx context.Context, remote, branch string) (bool, error)
	Dismiss(ctx context.Context, remote string, n int, id int64, why string) error
}

// Watcher looks after one checkout's repo.
type Watcher struct {
	GH     GitHub
	Store  core.IncomingStore
	Source Source
	Tester Tester
	Agents core.Agents
	Local  Local            // the checkout `check` reads; nil is git
	Say    func(string)     // optional progress
	Poll   time.Duration    // how often a running test looks for the stop switch; default 1s
	Now    func() time.Time // optional
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Watcher) say(format string, a ...any) {
	if w.Say != nil {
		w.Say(fmt.Sprintf(format, a...))
	}
}

func (w *Watcher) halted(ctx context.Context) bool {
	h, err := w.Store.Halted(ctx)
	return h || err != nil
}

// Status is one open pull request and what Hexaship made of it.
type Status struct {
	PR      core.IncomingPR `json:"pr"`
	State   string          `json:"state"` // tested, waiting or not tested
	Note    string          `json:"note"`
	Verdict *core.Verdict   `json:"verdict,omitempty"`
}

// latest is the newest verdict for this version on this base, and how many tries count against it.
func latest(vs []core.Verdict, pr int, head, base string) (v *core.Verdict, tries int) {
	for i := range vs {
		if vs[i].PR == pr && vs[i].Head == head && vs[i].Base == base {
			v = &vs[i]
			if !v.Waiting {
				tries++
			}
		}
	}
	return v, tries
}

// eligible says why a pull request is not tested; empty means it is. Not knowing counts as not allowed.
func (w *Watcher) eligible(ctx context.Context, remote, base string, p core.IncomingPR) string {
	if !strings.EqualFold(p.HeadRepo, remote) {
		return "it comes from a fork"
	}
	if p.Base != base {
		return fmt.Sprintf("it merges into %q, not %s", p.Base, base)
	}
	ok, err := w.GH.CanWrite(ctx, remote, p.Author)
	if err != nil {
		return "GitHub could not say whether " + p.Author + " may write here: " + err.Error()
	}
	if !ok {
		return p.Author + " does not have write access to this repo"
	}
	return ""
}

// List shows every open pull request without testing or approving anything.
func (w *Watcher) List(ctx context.Context, repoDir string) (remote string, out []Status, err error) {
	remote, base, err := w.GH.Remote(ctx, repoDir)
	if err != nil {
		return "", nil, err
	}
	tip, err := w.GH.BranchHead(ctx, remote, base)
	if err != nil {
		return remote, nil, err
	}
	prs, err := w.GH.OpenPRs(ctx, remote)
	if err != nil {
		return remote, nil, err
	}
	migrates := w.migratesOnce(ctx, repoDir, remote, tip)
	vs, err := w.Store.Verdicts(ctx, remote)
	if err != nil {
		return remote, nil, err
	}
	for _, p := range prs {
		s := Status{PR: p}
		if why := w.eligible(ctx, remote, base, p); why != "" {
			s.State, s.Note = "not tested", why
		} else if v, _ := latest(vs, p.Number, p.Head, tip); v != nil && !otherSettings(remote, v) && !staleForMigrations(v, migrates) {
			s.State, s.Note, s.Verdict = "tested", "recommendation: "+v.Recommend(), v
		} else {
			s.State, s.Note = "waiting", "this version is not tested yet; run `hexaship watch --once`"
		}
		out = append(out, s)
	}
	return remote, out, nil
}

// lock keeps two watchers off the same repo.
func lock(remote string) (release func(), err error) {
	dir := filepath.Join(core.Home(), "incoming", "locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, safeName(remote)+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("Another `hexaship watch` or `hexaship check` is busy with this repo. Try again when it is done.")
	}
	return func() { f.Close() }, nil
}

func safeName(remote string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, remote)
}

// Once tests every new version, approves what may be approved and takes back approvals that no longer stand.
func (w *Watcher) Once(ctx context.Context, repoDir string) ([]Status, error) {
	remote, base, err := w.GH.Remote(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	release, err := lock(remote)
	if err != nil {
		return nil, err
	}
	defer release()
	// Copies a killed watcher left behind; the lock says nobody is using this repo's.
	old, _ := filepath.Glob(filepath.Join(core.Home(), "work", exportPrefix(remote)+"*"))
	for _, d := range old {
		_ = os.RemoveAll(d)
	}
	tip, err := w.GH.BranchHead(ctx, remote, base)
	if err != nil {
		return nil, err
	}
	prs, err := w.GH.OpenPRs(ctx, remote)
	if err != nil {
		return nil, err
	}
	migrates := w.migratesOnce(ctx, repoDir, remote, tip)
	// Taking a yes back comes first and happens even while everything is stopped.
	if err := w.cancelStale(ctx, remote, base, tip, prs); err != nil {
		return nil, err
	}
	// Approving switched on with words passed on, before only a typed yes could, no longer counts: what it approved is taken back.
	if records, err := w.Store.Records(ctx); err != nil {
		return nil, err
	} else if OnByPassedOnWords(records, remote) {
		const why = "approving was switched on with words passed on, which no longer counts"
		if _, left, err := w.Withdraw(ctx, remote, why); err != nil {
			return nil, err
		} else if len(left) > 0 {
			w.say("These approvals by Hexaship still stand, dismiss them on GitHub: %s.", strings.Join(left, ", "))
		} else if err := w.settle(ctx, remote, why); err != nil {
			return nil, err
		}
	}
	if w.halted(ctx) {
		return nil, core.ErrHalted
	}
	var out []Status
	for _, p := range prs {
		s := Status{PR: p}
		if why := w.eligible(ctx, remote, base, p); why != "" {
			s.State, s.Note = "not tested", why
			out = append(out, s)
			continue
		}
		vs, err := w.Store.Verdicts(ctx, remote)
		if err != nil {
			return out, err
		}
		v, n := latest(vs, p.Number, p.Head, tip)
		records, err := w.Store.Records(ctx)
		if err != nil {
			return out, err
		}
		tested := v == nil || otherSettings(remote, v) || staleForMigrations(v, migrates) || unreadSince(records, *v) ||
			!v.Complete && n < maxTries && w.now().Sub(v.At) >= retryAfter
		if tested {
			if v, err = w.testWatched(ctx, repoDir, remote, tip, p); err != nil {
				if w.halted(ctx) {
					return out, core.ErrHalted
				}
				return out, err
			}
			if err := w.sweep(ctx, remote, base); err != nil {
				return out, err
			}
		}
		s.State, s.Note, s.Verdict = "tested", "recommendation: "+v.Recommend(), v
		note, err := w.approve(ctx, remote, base, p, *v)
		if err != nil {
			return out, err
		}
		if note != "" {
			s.Note += "; " + note
		}
		out = append(out, s)
	}
	return out, nil
}

// settle records the switch off once all it approved is taken back, so the next pass does not look again. The records are
// read again first: a yes the person typed meanwhile is not undone.
func (w *Watcher) settle(ctx context.Context, remote, why string) error {
	records, err := w.Store.Records(ctx)
	if err != nil || !OnByPassedOnWords(records, remote) {
		return err
	}
	return w.Store.AddRecord(ctx, core.Record{Remote: remote, Action: "approval-off", By: "hexaship", Why: why})
}

// otherSettings says whether a verdict is out of date and the version must be tested again: it was made with this computer's
// check settings as they no longer are, or by older rules.
func otherSettings(remote string, v *core.Verdict) bool {
	if Outdated(*v) {
		return true
	}
	return v.Settings != "" && v.Settings != core.LocalFingerprint(remote)
}

// migrateReader is the part of a Source that can say whether the main branch's settings have a migrate command.
type migrateReader interface {
	Migrates(ctx context.Context, repoDir, remote, tip string) bool
}

// migratesOnce reads, at most once and only when asked, whether the main branch's settings at tip have a migrate command. One
// pass over the pull requests shares it, so the network is asked once per pass however many old verdicts there are.
func (w *Watcher) migratesOnce(ctx context.Context, repoDir, remote, tip string) func() bool {
	var done, val bool
	return func() bool {
		if !done {
			done = true
			if m, ok := w.Source.(migrateReader); ok {
				val = m.Migrates(ctx, repoDir, remote, tip)
			}
		}
		return val
	}
}

// staleForMigrations says whether a verdict from before the migrations check, which has no line of it, must be made again
// because the main branch's settings now have a migrate command (migrates, asked only for such a verdict). Everyone else's
// verdicts stay: CheckVersion is not raised. Once it is made again it carries MigrationsAware.
func staleForMigrations(v *core.Verdict, migrates func() bool) bool {
	if v.MigrationsAware || slices.ContainsFunc(v.Checks, func(l string) bool {
		for _, p := range []string{"PASS  ", "FAIL  ", notTested} {
			if rest, ok := strings.CutPrefix(l, p); ok && check.MigrationStep(rest) {
				return true
			}
		}
		return false
	}) {
		return false
	}
	return migrates()
}

// stoppable is ctx, cancelled as soon as the stop switch goes on. stop ends the watching.
func (w *Watcher) stoppable(ctx context.Context) (context.Context, func()) {
	cctx, cancel := context.WithCancel(ctx)
	d := w.Poll
	if d <= 0 {
		d = time.Second
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if w.halted(cctx) {
					cancel()
					return
				}
			}
		}
	}()
	return cctx, func() {
		close(done)
		cancel()
	}
}

// testWatched tests one version and keeps the verdict. The stop switch cancels it.
func (w *Watcher) testWatched(ctx context.Context, repoDir, remote, tip string, p core.IncomingPR) (*core.Verdict, error) {
	cctx, stop := w.stoppable(ctx)
	defer stop()
	w.say("Testing #%d at %s by %s.", p.Number, short(p.Head), p.Author)
	v := w.test(cctx, repoDir, remote, tip, p)
	if err := cctx.Err(); err != nil {
		return nil, err
	}
	if err := w.Store.SaveVerdict(ctx, v); err != nil {
		return nil, err
	}
	why := strings.Join(append(append([]string{}, v.Problems...), v.Person...), "; ")
	if why == "" {
		why = "the checks and the review passed"
	}
	if err := w.Store.AddRecord(ctx, core.Record{Remote: remote, PR: v.PR, Head: v.Head, Base: v.Base,
		Action: "recommend: " + v.Recommend(), By: "hexaship (advice only)", Why: why, At: v.At}); err != nil {
		return nil, err
	}
	w.say("#%d: %s. %s", p.Number, v.Recommend(), why)
	return &v, nil
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
