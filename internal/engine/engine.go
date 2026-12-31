// Package engine is the job state machine. It never prints; callers read the saved job and its events.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/health"
	"github.com/hexaship/hexaship/internal/prtext"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/reporules"
	"github.com/hexaship/hexaship/internal/scrub"
)

// Workspace is the separate copy of the repo for one job (package work).
type Workspace interface {
	Create(ctx context.Context, repoDir, remote, base, branch, dir string) (baseSHA string, err error)
	Changed(ctx context.Context, dir, baseSHA string) ([]string, error)
	ChangedIn(ctx context.Context, dir, baseSHA, head string) (files []string, err error) // between two commits only
	CommitAll(ctx context.Context, dir, msg string) (head string, err error)
	Head(ctx context.Context, dir string) (string, error)
	ReadBase(ctx context.Context, repoDir, base, path string) ([]byte, error)
	// Changes is the wanted files that differ between two commits of the job's copy, with both contents.
	Changes(ctx context.Context, dir, base, head string, want func(path string) bool) ([]receipt.Change, error)
	Remove(ctx context.Context, repoDir, dir string) error
	// Checkout makes a clean copy of the committed work for the gate. Import takes the gate's version back.
	Checkout(ctx context.Context, dir string) (clean string, err error)
	Import(ctx context.Context, dir, bareRepo, sha string) error
	// Export makes a clean, plain copy of the base branch's committed files at dir (no git folder, nothing of the
	// person's checkout) and returns the commit it is. Planning reads that copy and nothing else.
	Export(ctx context.Context, repoDir, base, dir string) (sha string, err error)
	// PutFile writes one file into the job's copy and commits it alone, never through anything an agent left there, and returns
	// the head. ReadCommit reads one plain file of a commit of the job's copy.
	PutFile(ctx context.Context, dir, name string, data []byte, msg string) (head string, err error)
	ReadCommit(ctx context.Context, dir, commit, name string) ([]byte, error)
}

// Checker turns the checks and the profile into one script the gate can run (package check).
type Checker interface {
	Prepare(dir string, p core.Profile, checks json.RawMessage, hexaship string, needs core.Needs) (script string, err error)
}

// Error is a plain sentence meant for the person.
type Error struct {
	Msg string
	Err error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

func plain(err error, format string, a ...any) error {
	return &Error{Msg: fmt.Sprintf(format, a...), Err: err}
}

var (
	ErrBusy   = errors.New("This job is already running.")
	ErrHalted = core.ErrHalted
	errStop   = errors.New("stopped")
)

const (
	approvalReason = "Checked and ready for your yes."
	noProfile      = "Run `hexaship init` in this repo first."
	noWayToTest    = "This repo has no web page to open and no test command, so a change cannot be checked. Add \"test\" to .hexaship.json on the main branch."
)

type Engine struct {
	Store   core.Store
	Agents  core.Agents
	Planner core.Planner
	Work    Workspace
	Check   Checker
	Gate    core.Gate
	GitHub  core.GitHub
	Self    string // path of the hexaship program, for the check script
	// Untested names the tests the check box cannot run that these changed files need, from the rules file on the main branch
	// (nil when there is none). See package risk.
	Untested func(rules []byte, files []string) []string
	// Reserved says why only the person may decide on a change (see package risk). Without it nothing merges by itself.
	Reserved func(rules []byte, files, touches []string) []string
	// Marked names the changed files the repo's own rules put under what only a person may approve (see package risk).
	Marked func(rules []byte, files []string) (map[string][]string, error)

	// For "Approve for me" (autoapprove.go): how long GitHub gets to start its checks (default 1 minute), how often it is
	// asked then (20s), and how long its checks may take (15 minutes).
	Settle, Look, ChecksWait time.Duration

	// For the repo's own rules (repolines.go): how long the required checks are watched after a push (default 8 minutes),
	// how often they are read (15s), and how long an edit's re-run gets to be listed (45s).
	RulesWait, RulesPoll, RulesSettle time.Duration

	ChecksFresh time.Duration // how long one process keeps what Ready heard from GitHub (the dashboard); 0 asks every time
	checks      checksCache

	// For the watch after a merge (mergewatch.go): how often main and the health URL are read (default 30s), the pause between two
	// reads, the health probe, all replaced in tests.
	WatchEvery time.Duration
	Pause      func(ctx context.Context, d time.Duration) error
	Probe      func(ctx context.Context, url string) health.Answer

	Poll      time.Duration         // how often a running job looks for stop and halt; default 1s
	SlotRetry time.Duration         // how often a waiting job looks for a free slot; default 2s
	Progress  func(id, text string) // optional, called for every event
	Now       func() time.Time
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) note(ctx context.Context, id, kind, text string) {
	text = scrub.String(text) // errors quote what git and other tools printed
	_ = e.Store.AddEvent(context.WithoutCancel(ctx), core.Event{JobID: id, At: e.now(), Kind: kind, Text: text})
	if kind == "state" {
		defer e.ticket(ctx, id)
	}
	if e.Progress != nil && kind != "base" && kind != "built" && kind != "planbase" && kind != "reviewed" && kind != "told" && !Bookkeeping(kind) {
		e.Progress(id, text)
	}
}

// upd changes a job, but never revives one that was stopped meanwhile.
func (e *Engine) upd(ctx context.Context, id string, fn func(*core.Job)) (*core.Job, error) {
	return e.Store.Update(ctx, id, func(j *core.Job) error {
		if j.State == core.Stopped {
			return errStop
		}
		fn(j)
		return nil
	})
}

func (e *Engine) set(ctx context.Context, id string, st core.State, need core.Need, reason string, fn func(*core.Job)) error {
	reason = scrub.String(reason)
	_, err := e.upd(ctx, id, func(j *core.Job) {
		j.State, j.Need, j.Reason = st, need, reason
		if fn != nil {
			fn(j)
		}
	})
	if err == nil {
		e.note(ctx, id, "state", describe(st, need, reason))
	}
	return err
}

// setRaw is for commands from the person; it works on any state.
func (e *Engine) setRaw(ctx context.Context, id string, st core.State, need core.Need, reason string, fn func(*core.Job)) (*core.Job, error) {
	reason = scrub.String(reason)
	j, err := e.Store.Update(ctx, id, func(j *core.Job) error {
		j.State, j.Need, j.Reason = st, need, reason
		if fn != nil {
			fn(j)
		}
		return nil
	})
	if err == nil {
		e.note(ctx, id, "state", describe(st, need, reason))
	}
	return j, err
}

func describe(st core.State, need core.Need, reason string) string {
	s := string(st)
	if st == core.NeedsYou {
		s += " (" + string(need) + ")"
	}
	if reason != "" {
		s += ": " + reason
	}
	return s
}

func (e *Engine) checksDir(id string) string  { return filepath.Join(core.Home(), "checks", id) }
func (e *Engine) workDir(id string) string    { return filepath.Join(core.Home(), "work", id) }
func (e *Engine) checksFile(id string) string { return filepath.Join(e.checksDir(id), "checks.json") }

// Start creates a job. Advance moves it.
func (e *Engine) Start(ctx context.Context, repoDir, request string, ticket int, builder string) (*core.Job, error) {
	if h, _ := e.Store.Halted(ctx); h {
		return nil, ErrHalted
	}
	remote, base, err := e.GitHub.Remote(ctx, repoDir)
	if err != nil {
		return nil, plain(err, "%s", core.NotARepo())
	}
	request = strings.TrimSpace(request)
	if ticket > 0 && request == "" {
		title, body, err := e.GitHub.Issue(ctx, remote, ticket)
		if err != nil {
			return nil, plain(err, "Could not read issue #%d. Check the number and run `hexaship doctor`.", ticket)
		}
		request = ticketRequest(title, body)
	}
	if request == "" {
		return nil, plain(nil, "Say what to build, for example: hexaship build \"add a login page\".")
	}
	have := e.Agents.Available(ctx)
	roles, _ := core.ReadSettings().RolesFor(have) // what was chosen; used only for what is ready
	if builder == "" {
		if len(have) == 0 {
			return nil, plain(nil, "No coding tool is ready. Run `hexaship doctor`.")
		}
		builder = have[0]
		for _, t := range have {
			if t == "claude" {
				builder = t
			}
		}
		if slices.Contains(have, roles.Builder.Tool) {
			builder = roles.Builder.Tool
		}
	}
	if !slices.Contains(have, builder) {
		return nil, plain(nil, "%s is not ready. Run `hexaship doctor`.", builder)
	}
	other := "" // the other ready tool
	for _, t := range have {
		if t != builder && other == "" {
			other = t
		}
	}
	reviewer, planner := other, builder
	switch {
	case roles.Builder.Tool != builder: // a builder named for this job, or one that is not ready: the other tool reviews, as before
	case roles.Reviewer.Tool == "none":
		reviewer = ""
	case slices.Contains(have, roles.Reviewer.Tool): // the same tool as the builder too, on its own model
		reviewer = roles.Reviewer.Tool
	}
	if roles.Builder.Tool == builder && slices.Contains(have, roles.Planner.Tool) {
		planner = roles.Planner.Tool
	}
	j := &core.Job{RepoDir: repoDir, Remote: remote, Request: request, Ticket: ticket, Builder: builder,
		Reviewer: reviewer, Planner: planner, Base: base, State: core.Planning}
	if err := e.Store.CreateJob(ctx, j); err != nil {
		return nil, err
	}
	e.note(ctx, j.ID, "state", "planning")
	return j, nil
}

// Running tells whether some process holds the job right now.
func (e *Engine) Running(ctx context.Context, id string) bool {
	release, err := e.Store.Claim(ctx, id)
	if err != nil {
		return true
	}
	release()
	return false
}

// Advance claims the job and moves it as far as it can. Running it again continues after a kill.
func (e *Engine) Advance(ctx context.Context, id string) (*core.Job, error) {
	for {
		j, mine, err := e.advance(ctx, id)
		if err != nil || !mine {
			return j, err
		}
		// The claim and the slot are let go: while GitHub's checks run, the person can still say yes or no.
		again := false
		if j, again, err = e.approveForMe(ctx, id); err != nil || !again {
			return j, err
		}
	}
}

// advance is one claimed run. mine says the job was just checked and the person's standing yes may merge it.
func (e *Engine) advance(ctx context.Context, id string) (_ *core.Job, mine bool, _ error) {
	j, err := e.Store.Job(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if h, _ := e.Store.Halted(ctx); h {
		return j, false, ErrHalted
	}
	release, err := e.Store.Claim(ctx, id)
	if err != nil {
		return j, false, plain(ErrBusy, "This job is already running. Run `hexaship status` to follow it.")
	}
	defer release()

	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var halted, stopping atomic.Bool
	go e.watch(wctx, cancel, id, &halted, &stopping)

	var free func() // the slot, once this job has one
	defer func() {
		if free != nil {
			free()
		}
	}()

	for {
		if j, err = e.Store.Job(ctx, id); err != nil {
			return j, false, err
		}
		if wctx.Err() != nil {
			break
		}
		// Asked inside the loop: a merge that goes back to checking needs a slot too. Merging itself needs none.
		if free == nil && (j.State == core.Planning || j.State == core.Building || j.State == core.Checking) {
			if free, err = e.slot(wctx, id); err != nil {
				if ctx.Err() != nil {
					return j, false, ctx.Err()
				}
				if wctx.Err() != nil {
					break
				}
				return j, false, err
			}
			// The wait can be long: the switch and the job are read again before anything runs.
			if h, _ := e.Store.Halted(ctx); h {
				halted.Store(true)
				break
			}
			continue
		}
		switch j.State {
		case core.Planning:
			err = e.plan(wctx, j)
		case core.Building:
			err = e.build(wctx, j)
		case core.Checking:
			if mine, err = e.check(wctx, j); err == nil && mine {
				j, err = e.Store.Job(ctx, id)
				return j, err == nil, err
			}
		case core.Merging:
			_, ferr := e.finish(wctx, j) // finish saves its own outcome
			if nj, _ := e.Store.Job(ctx, id); ferr != nil && nj != nil && nj.State == core.Merging {
				err = ferr
			}
		default:
			return j, false, nil
		}
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return j, false, ctx.Err()
		}
		// stopping: the run can end with an error before the watcher has cancelled wctx.
		if errors.Is(err, errStop) || wctx.Err() != nil || stopping.Load() {
			break
		}
		if herr := e.handle(ctx, j, err); herr != nil {
			return j, false, herr
		}
	}
	j, _ = e.Store.Job(ctx, id)
	if halted.Load() {
		return j, false, ErrHalted
	}
	return j, false, nil
}

// slot waits until this machine has room for one more running job (jobs.max_running). Jobs get slots in the order they asked:
// one that finds nobody in line and a slot free takes it at once, any other takes its place in line behind the jobs there, and
// only the one at the front is given a free slot. So waiting jobs start in the order they queued and a new job never jumps ahead
// of one that waits. A job that comes back for a slot later (a merge that goes back to checking, a resume after it needed the
// person) is a new ask and joins at the back. A job at the front whose process stops asking (stopped with Ctrl-Z, or stuck) is
// passed over after three rounds (and at least a second, so a busy machine does not lose a job its place), so it cannot hold
// the line up.
func (e *Engine) slot(ctx context.Context, id string) (func(), error) {
	d := e.SlotRetry
	if d <= 0 {
		d = 2 * time.Second
	}
	stale := max(3*d, time.Second)
	defer e.Store.Leave(id)
	const lookFast = 20 // rounds of looking every 100 ms after the place in line changed, then every d
	told, behind, fast := false, -1, 0
	for round := 0; ; round++ {
		limit := core.ReadSettings().Jobs.MaxRunning
		release, ahead, err := e.Store.Enter(ctx, id, limit, stale)
		if !errors.Is(err, core.ErrNoSlot) {
			return release, err
		}
		// A job behind another is only said to wait from the third round: the one ahead may take the free slot at once.
		if (ahead == 0 || round > 1) && !told {
			told = true
			e.note(ctx, id, "info", WaitingFor(limit))
		}
		// Behind other jobs, look soon at first and whenever the line moved: the one ahead may be gone. At the front, every d.
		pause := d
		if ahead != behind {
			behind, fast = ahead, lookFast
		}
		if ahead > 0 && fast > 0 {
			fast--
			pause = min(d, 100*time.Millisecond)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pause):
		}
	}
}

// WaitingFor tells the person why a job does not run yet.
func WaitingFor(limit int) string {
	jobs := "jobs run"
	if limit == 1 {
		jobs = "job runs"
	}
	return fmt.Sprintf("Waiting for a free slot: at most %d %s at once on this computer (jobs.max_running in %s).", limit, jobs,
		filepath.Join(core.Home(), "config.json"))
}

// watch cancels a running job when it is stopped or the halt switch is on.
func (e *Engine) watch(ctx context.Context, cancel context.CancelFunc, id string, halted, stopping *atomic.Bool) {
	d := e.Poll
	if d <= 0 {
		d = time.Second
	}
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		stop := false
		if h, err := e.Store.Halted(ctx); err == nil && h {
			halted.Store(true)
			stop = true
		}
		j, err := e.Store.Job(ctx, id)
		if err == nil && j.State == core.Stopped {
			stop = true
		}
		if stop {
			stopping.Store(true)
			if err == nil && j.State == core.Checking {
				_ = e.Gate.Stop(context.WithoutCancel(ctx), j)
			}
			cancel()
			return
		}
	}
}

// handle turns an unexpected error into a state the person can act on. It returns an error only when saving fails.
func (e *Engine) handle(ctx context.Context, j *core.Job, err error) error {
	e.note(ctx, j.ID, "error", err.Error())
	ctx = context.WithoutCancel(ctx)
	var perr error
	var late *core.TimeoutError
	doing := map[core.State]string{core.Planning: "planning", core.Building: "building",
		core.Checking: "checking", core.Merging: "merging"}[j.State]
	if doing == "" {
		doing = "working"
	}
	switch {
	case errors.As(err, &late):
		_, perr = e.setRaw(ctx, j.ID, core.Failed, "", late.Ran(strings.ToUpper(doing[:1])+doing[1:], j.ID), nil)
	case errors.Is(err, core.ErrNotSignedIn):
		perr = e.connection(ctx, j, err)
	case errors.Is(err, core.ErrLimit):
		_, perr = e.setRaw(ctx, j.ID, core.NeedsYou, core.NeedHelp,
			"Usage limit reached, run `hexaship resume "+j.ID+"` later.", nil)
	default:
		_, perr = e.setRaw(ctx, j.ID, core.Failed, "", fmt.Sprintf(
			"Hexaship hit an error while %s; run `hexaship retry %s` to try again, details are in `hexaship show %s`.", doing, j.ID, j.ID), nil)
	}
	return perr
}

func (e *Engine) connection(ctx context.Context, j *core.Job, err error) error {
	var reason string
	var ae *core.AgentError
	var ge *core.GitHubAccessError
	switch {
	case errors.As(err, &ae):
		reason = toolSignIn(ae.Tool, j.ID)
	case errors.As(err, &ge):
		reason = fmt.Sprintf("GitHub: %s. Then run `hexaship resume %s`.", ge.Why, j.ID)
	case j.State == core.Planning || j.State == core.Building:
		reason = toolSignIn(j.Builder, j.ID)
	case strings.Contains(strings.ToLower(err.Error()), "app"):
		reason = fmt.Sprintf("Hexaship's GitHub App is not set up. Run `hexaship init --github app` (or `--app-env <file>`, or `--github own` to use your own login), then `hexaship resume %s`.", j.ID)
	default:
		reason = fmt.Sprintf("GitHub sign-in is missing. Run `gh auth login`, then `hexaship resume %s`.", j.ID)
	}
	_, perr := e.setRaw(ctx, j.ID, core.NeedsYou, core.NeedConnection, reason, nil)
	return perr
}

// toolSignIn is what the person reads when a coding tool cannot sign in. Hexaship never renews a login or a token itself.
func toolSignIn(tool, id string) string {
	if tool == "claude" {
		return fmt.Sprintf("claude is not signed in: its token is missing or no longer works (`hexaship doctor --verbose` says if it is saved). Make one with `claude setup-token`, save it with `hexaship init --claude-token-file -`, then run `hexaship resume %s`.", id)
	}
	return fmt.Sprintf("%s is not signed in, or its login has run out. Open %s once on this computer, then run `hexaship resume %s`.", tool, tool, id)
}

func (e *Engine) planDir(id string) string { return filepath.Join(core.Home(), "work", id+".plan") }

func (e *Engine) plan(ctx context.Context, j *core.Job) error {
	prof, _, why, err := e.profile(ctx, j)
	if err != nil {
		return err
	}
	if why != "" {
		return e.set(ctx, j.ID, core.NeedsYou, core.NeedHelp, why, nil)
	}
	needChecks := false
	old, statErr := os.ReadFile(e.checksFile(j.ID))
	if statErr != nil {
		needChecks = true
	}
	checkNote, redo := e.pendingCheckNote(ctx, j.ID)
	if j.Plan.Title == "" || needChecks || redo {
		// The planner works on a clean copy of the base commit, never in the person's checkout.
		dir := e.planDir(j.ID)
		_ = os.RemoveAll(dir)
		defer os.RemoveAll(dir)
		sha, err := e.Work.Export(ctx, j.RepoDir, j.Base, dir)
		if err != nil {
			return err
		}
		e.note(ctx, j.ID, "planbase", sha)
		pj := *j
		pj.WorkDir, pj.RepoDir = dir, ""
		pj.Rules = reporules.ForPrompt(e.rulesFrom(ctx, j, dir)) // read from the main branch, as the planner reads it
		pj.Memory = e.notes(ctx, j)
		if j.Plan.Title == "" {
			p, err := e.Planner.Plan(ctx, &pj)
			if err != nil {
				return err
			}
			p = normalize(p, j.Request)
			if len(p.Questions) > 0 && len(j.Answers) < 3 {
				return e.set(ctx, j.ID, core.NeedsYou, core.NeedAnswer,
					"Before building, one thing only you can decide: "+strings.Join(p.Questions, " "),
					func(j *core.Job) { j.Plan = p })
			}
			p.Questions = nil
			if _, err := e.upd(ctx, j.ID, func(j *core.Job) { j.Plan = p }); err != nil {
				return err
			}
			j.Plan = p
			e.note(ctx, j.ID, "plan", p.Title)
		}
		if needChecks || redo {
			// Browser checks need a web page. Without one they could only be reported as not tested.
			raw, notes, err := json.RawMessage(`{"scenarios":[]}`), []string(nil), error(nil)
			if !needChecks && prof.Start == "" {
				raw = old // nothing to plan against now; what was there stays
			}
			if prof.Start != "" {
				// The planner runs on the clean copy of the base commit, as for a first plan: checks never come from the
				// builder or from its work. A retry note and the checks so far are the person's words and the planner's own.
				if redo {
					pj.CheckNote, pj.OldChecks = checkNote, old
				}
				raw, notes, err = e.Planner.ChecksWithNotes(ctx, &pj)
			}
			if err != nil {
				return err
			}
			if redo && prof.Start != "" && len(old) > 0 {
				// A rewrite is never silent: every check it dropped or changed is a note, which keeps "Approve for me" out
				// (leftToYou) and goes into the pull request text. It may not take the checks away wholesale.
				diff, refuse, err := compareChecks(old, raw)
				if err != nil {
					return err
				}
				if refuse != "" {
					e.note(ctx, j.ID, "checksdone", "") // considered; the checks stay as they were, the builder still gets the note
					return e.set(ctx, j.ID, core.NeedsYou, core.NeedHelp, refuse, nil)
				}
				for _, n := range diff {
					e.note(ctx, j.ID, "note", n)
				}
			}
			if err := os.MkdirAll(e.checksDir(j.ID), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(e.checksFile(j.ID), raw, 0o600); err != nil {
				return err
			}
			for _, n := range notes {
				if n = strings.TrimSpace(n); n != "" {
					e.note(ctx, j.ID, "note", n)
				}
			}
			e.note(ctx, j.ID, "checksdone", "")
		}
	}
	return e.set(ctx, j.ID, core.Building, "", "", nil)
}

func normalize(p core.Plan, request string) core.Plan {
	if strings.TrimSpace(p.Title) == "" {
		t, _, _ := strings.Cut(strings.TrimSpace(request), "\n")
		if len(t) > 60 {
			t = t[:60]
		}
		p.Title = t
	}
	if p.Slug = slugify(p.Slug); p.Slug == "" {
		p.Slug = slugify(p.Title)
	}
	if p.Slug == "" {
		p.Slug = "change"
	}
	if p.Slug == "pictures" || p.Slug == "hexaship-pictures" { // never the name of Hexaship's picture branch, or its look-alike
		p.Slug = "pictures-change"
	}
	if p.Risk == "" {
		p.Risk = "low"
	}
	return p
}

func slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-")
	}
	return out
}

func (e *Engine) events(ctx context.Context, id string) []core.Event {
	evs, _ := e.Store.Events(ctx, id)
	return evs
}

// checksRedoPending is the person's latest retry note, when the checks have not been planned again with it yet.
func (e *Engine) checksRedoPending(ctx context.Context, id string) bool {
	_, found := e.pendingCheckNote(ctx, id)
	return found
}

func (e *Engine) pendingCheckNote(ctx context.Context, id string) (string, bool) {
	note, found := "", false
	for _, ev := range e.events(ctx, id) {
		switch ev.Kind {
		case "checknote":
			note, found = ev.Text, true
		case "checksdone":
			found = false
		}
	}
	return note, found
}

// pendingNote is the retry note the builder has not seen yet.
func (e *Engine) pendingNote(ctx context.Context, id string) (string, bool) {
	note, found := "", false
	for _, ev := range e.events(ctx, id) {
		switch ev.Kind {
		case "retry":
			note, found = ev.Text, true
		case "built":
			found = false
		}
	}
	return note, found
}

func (e *Engine) eventText(ctx context.Context, id, kind string) string {
	s := ""
	for _, ev := range e.events(ctx, id) {
		if ev.Kind == kind {
			s = ev.Text
		}
	}
	return s
}

func (e *Engine) baseSHA(ctx context.Context, id string) string { return e.eventText(ctx, id, "base") }

func (e *Engine) build(ctx context.Context, j *core.Job) error {
	if j.WorkDir == "" {
		dir := e.workDir(j.ID)
		if _, err := os.Stat(dir); err == nil { // left over from a killed run
			_ = e.Work.Remove(ctx, j.RepoDir, dir)
		}
		var sha, branch string
		var err error
		for i := 0; i < 4; i++ {
			branch = "hexaship/" + j.Plan.Slug + "-" + j.ID // two jobs with one title never share a branch
			if i > 0 {
				branch += "-" + strconv.Itoa(i+1)
			}
			if sha, err = e.Work.Create(ctx, j.RepoDir, j.Remote, j.Base, branch, dir); err == nil || ctx.Err() != nil {
				break
			}
		}
		if err != nil {
			return err
		}
		e.note(ctx, j.ID, "base", sha)
		if pb := e.eventText(ctx, j.ID, "planbase"); pb != "" && pb != sha {
			e.note(ctx, j.ID, "info", "The main branch moved after planning; the build starts from the newer version.")
		}
		if j, err = e.upd(ctx, j.ID, func(j *core.Job) { j.WorkDir, j.Branch = dir, branch }); err != nil {
			return err
		}
	}
	if note, ok := e.pendingNote(ctx, j.ID); ok || j.SessionID == "" {
		bj := *j
		if j.SessionID == "" { // a fresh builder reads the repo's rules once, from the main branch; a resumed session has them and the notes already
			rules, needs := e.mainBranch(ctx, j)
			e.keepNode(ctx, j, needs)
			bj.Rules = reporules.ForPrompt(rules)
			bj.Memory = e.notes(ctx, j)
		}
		req := core.AgentRequest{Tool: j.Builder, Model: core.RoleModel("builder", j.Builder), Dir: j.WorkDir,
			Prompt: builderPrompt(&bj, note, j.SessionID != "")}
		if j.SessionID != "" {
			req.Resume = j.SessionID
		}
		res, err := e.Agents.Run(ctx, req)
		if err != nil {
			return err
		}
		e.note(ctx, j.ID, modelEvent, builderSaid+receipt.Named(req.Tool, res.Model))
		e.note(ctx, j.ID, profileEvent, builderSaid+core.RoleSoul("builder").Name)
		for _, host := range res.Blocked { // said, not asked: the checks ask when the build or tests need it
			e.note(ctx, j.ID, "info", "blocked: "+host+" (the builder's box tried to reach it; an agent's box gets package files only)")
		}
		if _, err := e.upd(ctx, j.ID, func(j *core.Job) {
			if res.SessionID != "" {
				j.SessionID = res.SessionID
			}
		}); err != nil {
			return err
		}
		e.note(ctx, j.ID, "built", "")
	}
	head, err := e.Work.CommitAll(ctx, j.WorkDir, j.Plan.Title)
	if err != nil {
		return err
	}
	files, err := e.Work.Changed(ctx, j.WorkDir, e.baseSHA(ctx, j.ID))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return e.set(ctx, j.ID, core.NeedsYou, core.NeedHelp,
			"The builder finished without changing anything. Add detail to the request and retry.", nil)
	}
	return e.set(ctx, j.ID, core.Checking, "", "", func(j *core.Job) {
		j.Head, j.Passed = head, ""
		j.Plan.Touches, j.Plan.Risk = Risk(j.Plan.Touches, j.Plan.Risk, files)
	})
}

func builderPrompt(j *core.Job, note string, resume bool) string {
	const rules = "Commit your work, add or update tests, change only what is needed, do not push."
	if resume && note != "" {
		return note + "\n\n" + rules
	}
	var b strings.Builder
	b.WriteString("Request:\n" + j.Request + "\n")
	for i, a := range j.Answers {
		fmt.Fprintf(&b, "\nAnswer %d from the person:\n%s\n", i+1, a)
	}
	b.WriteString("\nPlan: " + j.Plan.Title + "\n" + j.Plan.Summary + "\n")
	for i, s := range j.Plan.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, s)
	}
	if j.Memory != "" {
		b.WriteString("\n" + j.Memory)
	}
	if note != "" {
		b.WriteString("\nNote:\n" + note + "\n")
	}
	if j.Rules != "" {
		b.WriteString("\n" + j.Rules + "When a rule asks for a file in the change (such as an intent page), write it. Do not write the pull request description: Hexaship writes the lines it may write after the checks, and never an owner's line.\n")
	}
	b.WriteString("\n" + rules)
	b.WriteString(core.SoulPrompt("builder", core.RoleSoul("builder")))
	return b.String()
}

func intent(j *core.Job) string {
	s := j.Request
	for _, a := range j.Answers {
		s += "\n\nAnswer: " + a
	}
	return s
}

// check runs the gate. mine says it left the job ready and "Approve for me" may merge it.
func (e *Engine) check(ctx context.Context, j *core.Job) (mine bool, _ error) {
	// Whatever an earlier check left to "Approve for me" ends here (autoapprove.go). Written before anything else.
	if err := e.Store.AddEvent(ctx, core.Event{JobID: j.ID, At: e.now(), Kind: checkEvent}); err != nil {
		return false, err
	}
	e.step(ctx, j.ID, "Preparing the checks")
	// Read here, from outside the change, for every run of the checks: main may have changed since planning.
	prof, chosen, why, err := e.profile(ctx, j)
	if err != nil {
		return false, err
	}
	if why != "" {
		return false, e.set(ctx, j.ID, core.NeedsYou, core.NeedHelp, why, nil)
	}
	checks, err := os.ReadFile(e.checksFile(j.ID))
	if err != nil {
		return false, err
	}
	// The repo's rules and what its boxes need, from the main branch, as everything that judges a change is.
	rules, needs := e.mainBranch(ctx, j)
	e.keepNode(ctx, j, needs)
	script, err := e.Check.Prepare(e.checksDir(j.ID), prof, checks, e.Self, needs)
	if err != nil {
		return false, err
	}
	gh, err := e.GitHub.Login(ctx, j.Remote)
	if err != nil {
		return false, err
	}
	// Anything an interrupted fix left in the working copy becomes a commit, and is reviewed and checked like the rest.
	head, err := e.Work.CommitAll(ctx, j.WorkDir, j.Plan.Title)
	if err != nil {
		return false, err
	}
	if put, err := e.keepSettings(ctx, j, chosen); err != nil {
		return false, err
	} else if put != "" {
		head = put
	}
	clean, err := e.Work.Checkout(ctx, j.WorkDir)
	if err != nil {
		return false, err
	}
	gj := *j
	gj.WorkDir = clean
	gj.Memory = e.reviewNotes(ctx, j)
	asked := intent(j)
	for _, ev := range e.events(ctx, j.ID) {
		if ev.Kind == "told" {
			asked += "\n\nLater note from the person: " + ev.Text
		}
	}
	var local []byte // this computer's settings, when the change carries them
	if chosen.Local != "" {
		local = chosen.Raw
	}
	// After a fix, what goes back is what this run checks with.
	tidy := func(ctx context.Context) error { _, err := e.keepSettings(ctx, j, chosen); return err }
	res, err := e.Gate.Run(ctx, core.GateRequest{Job: &gj, WorkDir: j.WorkDir, Intent: asked, CheckCmd: script,
		Settings: local, Tidy: tidy,
		Step:     func(text string) { e.step(ctx, j.ID, text) },
		SentBack: func(ctx context.Context, head, why string) error { return e.keepSentBack(ctx, j.ID, head, why) },
		Rules:    rules, // the reviewer judges the change knowing what the repo asks of it
		Lesson: func(ctx context.Context, findings []core.Finding, failed []string) {
			e.learnSentBack(ctx, j, findings, failed)
		},
		AskPush: func(ctx context.Context, base, head string) (string, error) {
			return e.askPush(ctx, j, local, base, head)
		}},
		func(s string) { e.note(ctx, j.ID, "gate", s) })
	// Kept even when the run failed: what the job changed is measured from the main branch it now contains, and the next fix
	// resumes the builder's newest session.
	if res.Base != "" && res.Base != e.baseSHA(ctx, j.ID) {
		e.note(ctx, j.ID, "base", res.Base)
	}
	if res.Builder != "" { // the builder fixed or merged something in this run
		e.note(ctx, j.ID, modelEvent, builderSaid+res.Builder)
		e.note(ctx, j.ID, profileEvent, builderSaid+res.BuilderProfile)
	}
	e.keepAskedHosts(ctx, j.ID, res.AskedHosts)
	if res.SessionID != "" && res.SessionID != j.SessionID {
		if _, uerr := e.upd(context.WithoutCancel(ctx), j.ID, func(j *core.Job) { j.SessionID = res.SessionID }); uerr != nil {
			return false, uerr
		}
	}
	if errors.Is(err, core.ErrSettingsMoved) {
		// Only when it can be read here too, or the same run would repeat for ever.
		now, cerr := e.chosen(ctx, j)
		if cerr != nil {
			return false, cerr
		}
		if now.Local == "" && now.Raw != nil {
			e.note(ctx, j.ID, "info", "The main branch now has .hexaship.json, so the checks start again with it.")
			return false, nil // still checking: Advance runs this again
		}
	}
	if err != nil {
		return false, err
	}
	// The gate already took its version into the working copy; this makes sure a retry builds on it.
	listed := true // whether the changed files below are all of them
	if res.Repo != "" && res.Head != "" && res.Head != head {
		if ierr := e.Work.Import(ctx, j.WorkDir, res.Repo, res.Head); ierr != nil {
			listed = false
			e.note(ctx, j.ID, "error", "could not take the gate's fixes back: "+ierr.Error())
		} else {
			head = res.Head
		}
	}
	if !res.Passed && res.Head != "" {
		e.keepReceipt(ctx, j.ID, e.makeReceipt(ctx, j, prof, res, head, listed))
	}
	help := func(reason string) error {
		return e.set(ctx, j.ID, core.NeedsYou, core.NeedHelp, reason, func(j *core.Job) { j.Head, j.Findings = head, res.Findings })
	}
	if res.Step == core.StepPush {
		files := []string(nil)
		if files, err = e.Work.Changed(ctx, j.WorkDir, e.baseSHA(ctx, j.ID)); err != nil {
			return false, err
		}
		if err := e.noteSensitive(ctx, j, files); err != nil {
			return false, err
		}
		reason := "Nothing was pushed to GitHub yet: " + res.Reason + ". Allow the push of this version? Only you can, in the dashboard or at your terminal."
		return false, e.set(ctx, j.ID, core.NeedsYou, core.NeedPush, reason, func(j *core.Job) {
			j.Head, j.Passed, j.Findings = res.Head, "", res.Findings // the version the gate wanted to push
			j.Plan.Touches, j.Plan.Risk = Risk(j.Plan.Touches, j.Plan.Risk, files)
		})
	}
	if !res.Passed {
		r := res.Reason
		if res.Step == core.StepSecret {
			return false, help(r)
		}
		if slices.ContainsFunc(res.Findings, func(f core.Finding) bool { return f.Step == core.StepBox }) {
			return false, help(r + " Once the box has what the check needs (room, a raised limit, a host you allow), run `hexaship retry " + j.ID + "` to check the same version " +
				"again; if the change itself has to work differently, run `hexaship retry " + j.ID + " --note \"what to change\"`.")
		}
		if res.Step != "" {
			r = "Stopped at " + res.Step + ": " + r
		}
		return false, help(r + " Fix it by hand or run `hexaship retry " + j.ID + " --note \"what to change\"`.")
	}
	// The version is pushed now: how long GitHub has had to start its checks counts from here (noChecks).
	if err := e.Store.AddEvent(ctx, core.Event{JobID: j.ID, At: e.now(), Kind: headEvent, Text: res.Head}); err != nil {
		return false, err
	}
	e.step(ctx, j.ID, "Reading the pull request")
	pr, err := e.GitHub.PR(ctx, j.Remote, res.PR)
	if err != nil {
		return false, err
	}
	if pr.Head != res.Head {
		return false, help("The pull request is not at the version that was checked. Run `hexaship retry " + j.ID + "` to check it again.")
	}
	if pr.Mergeable == "CONFLICTING" {
		return false, help("The change clashes with newer work on the main branch. Run `hexaship retry " + j.ID + "` to update and check it again.")
	}
	ours, err := e.GitHub.Opened(ctx, j.Remote, pr.Author)
	if err != nil {
		return false, err
	}
	if !ours {
		return false, help("The pull request was not opened by Hexaship, so its checks cannot be trusted.")
	}
	// Risk sees every changed file: GitHub's full list and whatever the work folder says after the import.
	files := pr.Files
	if changed, cerr := e.Work.Changed(ctx, j.WorkDir, e.baseSHA(ctx, j.ID)); cerr != nil {
		listed = false
		e.note(ctx, j.ID, "info", "could not list the changed files in the work copy: "+cerr.Error())
	} else {
		files = union(pr.Files, changed)
	}
	rc := e.makeReceipt(ctx, j, prof, res, res.Head, listed)
	planned := j.Plan.Touches
	if len(rc.Delta.Script) > 0 { // a changed test script is a change to how things are tested
		planned = union(planned, []string{"pipeline"})
	}
	j.Plan.Touches = planned
	e.keepReceipt(ctx, j.ID, rc)
	untested, err := e.untested(ctx, j, files)
	if err != nil {
		return false, err
	}
	if err := e.noteSensitive(ctx, j, files); err != nil {
		return false, err
	}
	adds, differs := e.settingsInPR(ctx, j, chosen, res.Head)
	var settings []string // what the pull request says about its .hexaship.json
	if adds {
		settings = append(settings, prtext.SettingsAdded)
	}
	if differs {
		settings = append(settings, prtext.SettingsDiffer)
		res.Findings = append([]core.Finding{{ID: "settings-differ", Step: core.StepSettings, Severity: "warning",
			Text: settingsStart + " the one in the pull request is not the same as the check settings it was checked with or the ones now in use. `hexaship retry " + j.ID + "` checks it again."}}, res.Findings...)
	}
	if len(untested) > 0 { // never a clean pass: said first, on the pull request and to the person
		var named []core.Finding
		for i, u := range untested {
			named = append(named, core.Finding{ID: "untested-" + strconv.Itoa(i+1), Step: core.StepNotTested, Severity: "warning", Text: "Not tested: " + u})
		}
		res.Findings = append(named, res.Findings...)
		e.note(ctx, j.ID, "info", approvalSays(res.Findings, nil, approvalReason))
	}
	rr := e.repoRules(ctx, j) // the repo's own CI and pull request rules, from the main branch
	e.step(ctx, j.ID, "Writing the pull request description")
	okDesc, extra := e.describe(ctx, j, res, pr, files, gh, settings, rc, rr)
	res.Findings = append(res.Findings, extra...)
	if !okDesc {
		return false, help("The pull request changed while Hexaship was writing its description. Run `hexaship retry " + j.ID + "` to check it again.")
	}
	// The lines its checks read, the lines only the person may write, and a required check that fails on a line.
	res.Findings = append(res.Findings, e.followRules(ctx, j, rr, res.PR, res.Head, files, gh)...)
	notRun, _ := e.notRun(ctx, j.ID) // unreadable: the setting leaves it to the person, and approving refuses (recordNotRun)
	reason := approvalSays(res.Findings, notRun, approvalReason)
	if _, on, err := e.forMeOn(ctx); on || err != nil {
		touches, risk := Risk(j.Plan.Touches, j.Plan.Risk, files)
		why := ""
		if err != nil {
			why = "the record of your switching it on could not be read"
		} else if why = e.leftToYou(ctx, j, prof, res, rc, files, listed, touches, risk, rr); why == "" {
			// The version this check clears, so that nothing later is merged in its place.
			if e.Store.AddEvent(ctx, core.Event{JobID: j.ID, At: e.now(), Kind: clearedEvent, Text: res.Head}) != nil {
				why = "the job's history could not be written"
			}
		}
		if why != "" {
			reason += " Approve for me left this to you: " + why + "."
		} else {
			mine, reason = true, mergingForYou
		}
	}
	if !mine { // the setting waits for GitHub itself, and says so
		state, words := e.checksNow(ctx, j.ID, j.Remote, res.PR, res.Head)
		reason = withChecks(reason, state, words)
	}
	err = e.set(ctx, j.ID, core.NeedsYou, core.NeedApproval, reason, func(j *core.Job) {
		j.Head, j.Passed, j.PR, j.PRURL, j.Findings = res.Head, res.Head, res.PR, res.PRURL, res.Findings
		// The builder may have changed more files while fixing.
		j.Plan.Touches, j.Plan.Risk = Risk(union(j.Plan.Touches, planned), j.Plan.Risk, files)
		if len(untested) > 0 {
			j.Plan.Risk = "high"
		}
	})
	return mine && err == nil, err
}

// approvalSays is what a job that waits for a yes tells the person. Every such reason goes through here, built from the stored
// findings and the browser checks left out, so what was not tested is never lost on the way (a stop and a resume, a pause, a
// blocked merge).
func approvalSays(findings []core.Finding, notRun []string, reason string) string {
	var missed []string
	settings := ""
	for _, f := range findings {
		switch f.Step {
		case core.StepNotTested:
			missed = append(missed, strings.TrimPrefix(f.Text, "Not tested: "))
		case core.StepSettings:
			settings = " " + f.Text
		}
	}
	if len(missed) > 0 {
		if reason == approvalReason {
			reason = "Checked, but"
		}
		reason += " " + untestedStart + " " + strings.Join(missed, "; ") + ". Test that yourself before your yes."
	}
	reason += settings
	if len(notRun) > 0 {
		reason += " " + notRunSays(notRun)
	}
	return reason
}

// untested reads the rules from the main branch, never from the change.
func (e *Engine) untested(ctx context.Context, j *core.Job, files []string) ([]string, error) {
	if e.Untested == nil {
		return nil, nil
	}
	rules, err := e.Work.ReadBase(ctx, j.RepoDir, j.Base, ".hexaship.rules.json")
	if errors.Is(err, core.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return e.Untested(append([]byte{}, rules...), files), nil
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range [][]string{a, b} {
		for _, f := range l {
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// describe replaces the first, bare description with Hexaship's short one. A failure here never fails the job,
// it only leaves the first text and says so in an event. It returns false only when the pull request moved.
func (e *Engine) describe(ctx context.Context, j *core.Job, res core.GateResult, pr core.PR, files []string, gh string,
	settings []string, rc receipt.Receipt, rr core.RepoRules) (ok bool, extra []core.Finding) {
	cr, err := check.ReadResult(e.checksDir(j.ID))
	if errors.Is(err, os.ErrNotExist) {
		return true, nil // no browser checks ran for this job; the first text stays
	}
	if err != nil || cr.Head != res.Head {
		e.note(ctx, j.ID, "info", "The pull request keeps its first description: the check results are missing or are for another version.")
		return true, nil
	}
	jc := *j
	jc.Passed, jc.Findings = res.Head, res.Findings
	jc.Plan.Touches, jc.Plan.Risk = Risk(j.Plan.Touches, j.Plan.Risk, files)
	if slices.ContainsFunc(res.Findings, func(f core.Finding) bool { return f.Step == core.StepNotTested }) {
		jc.Plan.Risk = "high" // as the job itself will say
	}

	var pics []prtext.Picture
	if cands := prtext.Pick(e.checksDir(j.ID), cr); len(cands) > 0 {
		var files []string
		for _, c := range cands {
			files = append(files, c.File)
		}
		short := res.Head
		if len(short) > 7 {
			short = short[:7]
		}
		urls, err := e.GitHub.Pictures(ctx, j.Remote, gh, j.ID+"/"+short, files)
		if err != nil || len(urls) != len(cands) {
			e.note(ctx, j.ID, "info", "The pictures could not be added to the pull request; its text is still updated.")
		} else {
			for i, c := range cands {
				pics = append(pics, prtext.Picture{Name: c.Name, URL: urls[i]})
			}
		}
	}
	notRun, err := e.notRun(ctx, j.ID)
	if err != nil {
		e.note(ctx, j.ID, "info", "The pull request keeps its first description: the job's history could not be read.")
		return true, nil
	}
	body, removed := prtext.Body(jc, cr, pics, pr.Private, notRun...)
	body = prtext.WithSettings(prtext.WithReceipt(body, rc), settings...)
	if removed {
		msg := "Something that looked like a password or key was found in text for the pull request and was removed."
		e.note(ctx, j.ID, "info", msg)
		extra = append(extra, core.Finding{ID: "secret-in-text", Step: "description", Severity: "warning", Text: msg})
	}
	// Never a line only the person may write in Hexaship's own text.
	body, cut := reporules.Sanitize(rr, body)
	if cut {
		e.note(ctx, j.ID, "info", "A line only the repo's owner may write, or one its checks read, was left out of the pull request text.")
	}
	// Read again just before writing: what people added to the description stays, and only Hexaship's part changes.
	now, err := e.GitHub.PR(ctx, j.Remote, res.PR)
	if err != nil {
		e.note(ctx, j.ID, "info", "The pull request keeps its first description: it could not be read: "+err.Error())
		if rr.Unreadable || slices.ContainsFunc(rr.Body, func(b core.BodyRule) bool { return reporules.IsOwnerKey(rr, b.Key) }) {
			extra = append(extra, core.Finding{ID: "description-unread", Step: repoRulesStep, Severity: "warning",
				Text: "The pull request description could not be read, so check that any approval line in it is for this version."})
		}
		return true, extra
	}
	extra = append(extra, staleLines(rr, now.Body, res.Head, files)...)
	body = prtext.Keep(now.Body, body, j.Ticket, func(line string) bool { return reporules.OwnerLine(rr, line) })
	if strings.Contains(now.Body, reporules.BlockEnd) { // only lines that pass the same checks as new ones
		kept, _ := reporules.Lines(rr, reporules.Block(now.Body), res.Head)
		body = reporules.SetBlock(rr, body, reporules.Unwritten(prtext.Outside(body), kept))
	}
	if err := e.GitHub.SetPR(ctx, j.Remote, res.PR, prtext.Title(j.Plan.Title), body, gh); err != nil {
		e.note(ctx, j.ID, "info", "The pull request keeps its first description: "+err.Error())
		return true, extra
	}
	after, err := e.GitHub.PR(ctx, j.Remote, res.PR)
	if err != nil || after.Head != res.Head {
		return false, extra
	}
	e.note(ctx, j.ID, "info", "Wrote a short description on the pull request.")
	return true, extra
}

// Risk adds what the changed files touch to what the plan said, and raises the risk when needed.
func Risk(touches []string, risk string, files []string) ([]string, string) {
	set := map[string]bool{}
	for _, t := range touches {
		set[t] = true
	}
	for _, f := range files {
		for _, t := range fileRisk(f) {
			set[t] = true
		}
	}
	var out []string
	for _, t := range []string{"payments", "sign-in", "customer-data", "secrets", "pipeline", "database-data", "database"} {
		if set[t] {
			out = append(out, t)
			delete(set, t)
		}
	}
	var rest []string
	for t := range set { // anything the planner named that we do not know
		rest = append(rest, t)
	}
	sort.Strings(rest)
	out = append(out, rest...)
	if risk == "" {
		risk = "low"
	}
	for _, t := range out {
		if t != "database" {
			risk = "high"
		} else if risk == "low" {
			risk = "medium"
		}
	}
	return out, risk
}

var (
	// riskAnywhere match anywhere in a path, once the harmless words in riskHarmless are taken out of it ("author" is not
	// sign-in, "accounting" and "personalised" are not customer data, but "basicauth", "userprofile" and "unauthorized" still
	// are); riskWords only as a whole word of it ("sso" but not "lesson").
	riskAnywhere = map[string][]string{
		"sign-in":       {"auth", "login", "signin", "sign-in", "sign_in", "signup", "password", "passwd", "passport", "session", "credential", "permission"},
		"payments":      {"payment", "billing", "stripe", "checkout", "invoice", "subscription", "paypal", "refund", "payout"},
		"customer-data": {"customer", "account", "profile", "privacy", "gdpr", "personal"},
	}
	riskHarmless = regexp.MustCompile(`author(?:s|ed|ing|ship)?(?:[^a-z]|$)|accounting|accountab|personali[sz]|profiler|profiling`)
	riskWords    = map[string][]string{
		"sign-in":       {"sso", "saml", "jwt", "mfa", "2fa", "rbac", "acl", "token", "tokens"},
		"customer-data": {"user", "users", "pii", "member", "members"},
		"secrets":       {"secret", "secrets", "vault", "keystore", "kubeconfig"},
	}
	// Files that hold keys or passwords by what they are.
	secretNames   = []string{".netrc", ".pgpass", ".htpasswd", "htpasswd", "credentials", "credentials.json", "credentials.yml", "credentials.yaml", ".envrc", "kubeconfig", ".dockerconfigjson", ".git-credentials"}
	secretPrefix  = []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"}
	secretEndings = []string{".pem", ".key", ".p12", ".pfx", ".p8", ".ppk", ".jks", ".keystore", ".gpg", ".asc", ".ovpn", ".tfvars", ".tfstate"}
	// An example of an env file (.env.example, app.env.sample) shows the names, not the values.
	secretExamples = []string{"example", "sample", "template", "dist", "defaults"}
	// Anything that decides how a change is built, tested or shipped.
	pipelineDirs = []string{".github", ".circleci", ".gitlab", ".buildkite", ".husky", ".gitea", ".forgejo", "ci", "deploy", "deployment", "infra",
		"terraform", "k8s", "kubernetes", "helm", "scripts"}
	// Names are matched in lower case. They cover pipelines, deploys, who owns what, build definitions that run code and
	// test runner settings.
	pipelineNames = []string{"jenkinsfile", ".gitlab-ci.yml", ".gitlab-ci.yaml", ".travis.yml", "azure-pipelines.yml", "azure-pipelines.yaml",
		"bitbucket-pipelines.yml", ".drone.yml", "cloudbuild.yaml", "cloudbuild.yml", "cloudbuild.json", "buildspec.yml", ".goreleaser.yml",
		".goreleaser.yaml", "action.yml", "action.yaml", "vercel.json", "netlify.toml", "fly.toml", "render.yaml", "wrangler.toml",
		"serverless.yml", "codeowners", ".pre-commit-config.yaml", ".gitattributes",
		"makefile", "gnumakefile", "cmakelists.txt", "justfile", "taskfile.yml", "rakefile", "package.json", ".npmrc", ".gitmodules",
		"compose.yml", "compose.yaml", "procfile", "pyproject.toml", "setup.py", "setup.cfg", "build.rs", "pom.xml", "gradlew", "mvnw",
		"tox.ini", "noxfile.py", "conftest.py", "pytest.ini", ".mocharc.json", ".mocharc.js", ".mocharc.yml"}
	// Build definitions and tool settings that come with several endings.
	pipelinePrefixes = []string{"dockerfile", "containerfile", "docker-compose", ".hexaship", "build.gradle", "settings.gradle", "jest.config.",
		"vitest.config.", "vite.config.", "webpack.config.", "rollup.config.", "next.config.", "playwright.config.", "cypress.config.", "karma.conf."}
	camel = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	words = regexp.MustCompile(`[^a-z0-9]+`)
)

// fileRisk says what one changed file touches, from its name alone.
func fileRisk(name string) []string {
	name = filepath.ToSlash(name)
	f := strings.ToLower(name)
	base := filepath.Base(f)
	var out []string
	parts := strings.Split(f, "/")
	pipeline := slices.Contains(pipelineNames, base) || strings.HasSuffix(base, ".tf") ||
		slices.ContainsFunc(pipelinePrefixes, func(p string) bool { return strings.HasPrefix(base, p) })
	for _, d := range parts[:len(parts)-1] {
		pipeline = pipeline || slices.Contains(pipelineDirs, d)
	}
	if pipeline {
		out = append(out, "pipeline")
	}
	database := strings.HasSuffix(base, ".sql") || base == "schema.prisma" || base == "schema.rb" || base == "seeds.rb"
	for _, d := range parts[:len(parts)-1] {
		database = database || d == "migrations" || d == "migration" || d == "migrate" || d == "alembic" || d == "seeds" || d == "seeders"
	}
	if database {
		out = append(out, "database")
	}
	seg := words.Split(strings.ToLower(camel.ReplaceAllString(name, "${1}_${2}")), -1)
	// Camel case is split first, so "authorBio" reads "author_bio"; the split is taken back out for the match, so "signUp"
	// is still "signup".
	plain := riskHarmless.ReplaceAllString(strings.ToLower(camel.ReplaceAllString(name, "${1}_${2}")), "/")
	joined := strings.ReplaceAll(plain, "_", "")
	for _, t := range []string{"payments", "sign-in", "customer-data", "secrets"} {
		hit := t == "secrets" && secretFile(base)
		for _, w := range riskAnywhere[t] {
			hit = hit || strings.Contains(plain, w) || strings.Contains(joined, w)
		}
		for _, w := range riskWords[t] {
			hit = hit || slices.Contains(seg, w)
		}
		if hit {
			out = append(out, t)
		}
	}
	return out
}

// secretFile says whether a file, by its name, is the kind that holds keys or passwords: env files, private keys, key
// stores, certificates, credential files. An example of an env file is not; a key or certificate always is.
func secretFile(base string) bool {
	if slices.Contains(secretNames, base) || slices.ContainsFunc(secretPrefix, func(p string) bool { return strings.HasPrefix(base, p) }) ||
		slices.ContainsFunc(secretEndings, func(e string) bool { return strings.HasSuffix(base, e) }) {
		return true
	}
	if base != ".env" && !strings.HasPrefix(base, ".env.") && !strings.HasSuffix(base, ".env") {
		return false
	}
	parts := strings.FieldsFunc(base, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	return !slices.ContainsFunc(parts, func(p string) bool { return slices.Contains(secretExamples, p) })
}
