// Package repocheck says what keeps changes in a repo from being proven (`hexaship doctor --repo`). It reads the committed
// files of the default branch and GitHub only, never a pull request or a job's copy, and writes nothing to either. The
// findings are measured on the host, by its own reads and by OpenSSF Scorecard; one read-only agent may then only explain
// them. It never prints.
package repocheck

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
)

// Status is how one finding stands. Unknown means it could not be read, never that it is fine or missing.
type Status string

const (
	OK      Status = "ok"
	Warn    Status = "warn"
	Fail    Status = "fail"
	Unknown Status = "unknown"
)

// Finding is one line of the repo check. Why and Fix may hold more than one line: the host's first, then the agent's.
type Finding struct {
	ID       string   `json:"id"`
	Rank     int      `json:"rank"`
	Status   Status   `json:"status"`
	Fact     string   `json:"fact"`
	Why      string   `json:"why"`
	Fix      string   `json:"fix"`
	Evidence []string `json:"evidence"`
	Source   string   `json:"source"`   // who found it: SourceHexaship, SourceScorecard or SourceAgent
	Standard string   `json:"standard"` // a Scorecard check, a DORA capability, "Hexaship", or "" for the agent's
	Admin    bool     `json:"-"`        // only a repo admin can do the fix, in GitHub's settings

	agentWhy, agentFix string // the end of Why and Fix that the agent wrote
}

// The ids of the findings. IDExtra starts the agent's own, numbered from 1.
const (
	IDTests    = "tests"
	IDNoTests  = "test_command"
	IDCI       = "ci"
	IDReview   = "review_rule"
	IDBrowser  = "browser_check"
	IDSlow     = "slow_tests"
	IDFlaky    = "flaky_tests"
	IDLockfile = "lockfile"
	IDExtra    = "extra_"

	// OpenSSF Scorecard's: one a check, and IDScorecard when it could not run.
	IDScorecard           = "scorecard"
	IDScorecardWorkflow   = "scorecard_dangerous_workflow"
	IDScorecardToken      = "scorecard_token_permissions"
	IDScorecardProtection = "scorecard_branch_protection"
	IDScorecardReview     = "scorecard_code_review"
	IDScorecardCITests    = "scorecard_ci_tests"
	IDScorecardPinned     = "scorecard_pinned_dependencies"
	IDScorecardBinaries   = "scorecard_binary_artifacts"
)

// Who found a finding.
const (
	SourceHexaship  = "hexaship"
	SourceScorecard = "scorecard"
	SourceAgent     = "agent"
)

// standards is what each of the host's own findings follows.
var standards = map[string]string{IDTests: "DORA test automation", IDNoTests: "DORA test automation",
	IDCI: "DORA continuous integration", IDReview: "DORA code review practice", IDBrowser: "Hexaship",
	IDSlow: "DORA continuous integration", IDFlaky: "DORA test automation", IDLockfile: "Hexaship"}

// order is the ranking, most important first. It is fixed here and never chosen by the model; the agent's extras come last.
var order = []string{IDTests, IDNoTests, IDCI, IDReview, IDBrowser, IDSlow, IDFlaky, IDLockfile,
	IDScorecardWorkflow, IDScorecardToken, IDScorecardProtection, IDScorecardReview, IDScorecardCITests, IDScorecardPinned,
	IDScorecardBinaries, IDScorecard}

// Report is what one check of one repo found.
type Report struct {
	Repo     string    `json:"repo"`
	Base     string    `json:"base"`
	SHA      string    `json:"version"`
	Settings string    `json:"settings"`                // where the check settings come from: "main", "local", "none" or "unreadable"
	File     string    `json:"settings_file,omitempty"` // the file on this computer in use, or that cannot be used
	Findings []Finding `json:"findings"`
	Notes    []string  `json:"notes,omitempty"` // what was left out, in plain words
}

// GitHub is what this package reads, all with the person's own login.
type GitHub interface {
	Remote(ctx context.Context, repoDir string) (remote, defaultBranch string, err error)
	ReviewRequired(ctx context.Context, remote, branch string) (required, known bool)
	MergedChecks(ctx context.Context, remote, branch string, n int) ([]github.MergedPR, error)
	OwnToken(ctx context.Context) (string, error) // for Scorecard only; never shown or stored
}

// Source reads the default branch as it is on GitHub.
type Source interface {
	Export(ctx context.Context, repoDir, base, dir string) (sha string, err error)
}

// Checker is what one check needs.
type Checker struct {
	GitHub   GitHub
	Source   Source
	Agents   core.Agents
	Tests    TestRunner   // runs the test command in a check box; nil: tests cannot be run here
	Drive    DriveRunner  // builds, tests and starts the app in a check box, for TestDrive
	Progress func(string) // may be nil
	Jobs     Jobs         // the job slots and the stop switch
	// Scorecard runs OpenSSF Scorecard; nil: it is not run.
	Scorecard *Scorecard

	SlotWait, SlotRetry, HaltEvery time.Duration // 0: two minutes, two seconds, one second. Only tests change them.
}

// Options are the person's flags.
type Options struct {
	Quick bool // do not run the tests
	Twice bool // run passing tests a second time, to spot flaky ones

	NoScorecard bool // do not run OpenSSF Scorecard
}

// merged is how many merged pull requests are looked at.
const merged = 5

// inUse is the check settings in use and where they are from.
type inUse struct {
	core.Profile
	source  string // as Report.Settings
	file    string // the file on this computer, for "local" and an unreadable one
	ignored string // a file on this computer that the default branch's wins over
	why     string // why "unreadable"
}

// name is the settings file as a person finds it.
func (s inUse) name(base string) string {
	if s.file != "" {
		return s.file
	}
	return core.ProfileFile + " on " + base
}

// path is the settings file as evidence: in the repo, or on this computer.
func (s inUse) path() string {
	if s.file != "" {
		return s.file
	}
	return core.ProfileFile
}

// settings reads the check settings jobs here would use, by the one rule for it (core.ResolveProfile): the default
// branch's file, taken from the export of the version being checked, else the one saved on this computer.
func settings(files fs.FS, remote, base string) inUse {
	var main []byte
	switch fi, err := fs.Lstat(files, core.ProfileFile); {
	case errors.Is(err, fs.ErrNotExist):
	case err == nil && fi.Mode().IsRegular() && fi.Size() <= 1<<20:
		if main, err = fs.ReadFile(files, core.ProfileFile); err != nil {
			return inUse{source: "unreadable", why: core.ProfileFile + " on " + base + " could not be read"}
		}
		main = append([]byte{}, main...) // not nil: the branch has the file, even an empty one
	default:
		return inUse{source: "unreadable", why: core.ProfileFile + " on " + base + " is not a plain file of a sensible size"}
	}
	c, err := core.ResolveProfile(remote, main, main != nil)
	var local *core.LocalProfileError
	switch {
	case errors.As(err, &local):
		return inUse{source: "unreadable", file: local.Path, why: local.Why}
	case err != nil:
		return inUse{source: "unreadable", why: err.Error()}
	case c.Raw == nil:
		return inUse{source: "none"}
	}
	s := inUse{source: "main", file: c.Local, ignored: c.Ignored}
	if c.Local != "" {
		s.source = "local"
	}
	if json.Unmarshal(c.Raw, &s.Profile) != nil {
		return inUse{source: "unreadable", file: c.Local, why: "it is not readable JSON"}
	}
	return s
}

// Check looks at the repo of the checkout in repoDir. It refuses while everything is stopped or another check runs, and
// ends with core.ErrHalted when everything is stopped while it runs.
func (c Checker) Check(ctx context.Context, repoDir string, o Options) (r *Report, err error) {
	err = c.held(ctx, "repo check", func(ctx context.Context) error {
		r, err = c.check(ctx, repoDir, o)
		return err
	})
	if errors.Is(err, core.ErrHalted) {
		r = nil
	}
	return r, err
}

// held runs do the way a job is held: not while everything is stopped, alone on this computer, within a time limit, and
// cancelled by the stop switch. what is the run's name in the words a person reads.
func (c Checker) held(ctx context.Context, what string, do func(context.Context) error) error {
	if h, err := c.Jobs.Halted(ctx); h || err != nil {
		return core.ErrHalted
	}
	release, err := alone()
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, checkTime)
	defer cancel()
	ctx, done := c.untilStopped(ctx)
	defer done()
	err = do(ctx)
	// Asked once more: a stop that came between two looks counts too.
	if h, herr := c.Jobs.Halted(context.WithoutCancel(ctx)); h || herr != nil || errors.Is(context.Cause(ctx), core.ErrHalted) {
		return fmt.Errorf("The %s was stopped, and nothing was changed. %w", what, core.ErrHalted)
	}
	return err
}

// export puts a plain copy of the branch as GitHub has it in a folder of its own, which done removes.
func (c Checker) export(ctx context.Context, repoDir, remote, base string) (dir, sha string, done func(), err error) {
	work := filepath.Join(core.Home(), "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return "", "", nil, err
	}
	var b [6]byte
	rand.Read(b[:])
	dir = filepath.Join(work, "repo-"+hex.EncodeToString(b[:]))
	done = func() { os.RemoveAll(dir) }
	if sha, err = c.Source.Export(ctx, repoDir, base, dir); err != nil {
		done()
		return "", "", nil, fmt.Errorf("Could not read %s of %s: %w", base, remote, err)
	}
	return dir, sha, done, nil
}

func (c Checker) check(ctx context.Context, repoDir string, o Options) (*Report, error) {
	say := func(s string) {
		if c.Progress != nil {
			c.Progress(s)
		}
	}
	remote, base, err := c.GitHub.Remote(ctx, repoDir)
	if err != nil {
		return nil, fmt.Errorf("%s (%w)", core.NotARepo(), err)
	}
	say("Reading " + base + " from GitHub.")
	dir, sha, done, err := c.export(ctx, repoDir, remote, base)
	if err != nil {
		return nil, err
	}
	defer done()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := root.FS()
	set := settings(files, remote, base)
	set.Profile.Repo = remote // its boxes get the hosts a person allowed for it
	r := &Report{Repo: remote, Base: base, SHA: sha, Settings: set.source, File: set.file}
	if set.ignored != "" {
		r.Notes = append(r.Notes, base+" has "+core.ProfileFile+", so the settings in "+set.ignored+" are ignored.")
	}

	// Beside the rest, and with no job slot: it needs no container.
	if o.NoScorecard {
		c.Scorecard = nil
		r.Notes = append(r.Notes, "Scorecard not run: --no-scorecard")
	}
	scorecard, stopScorecard := c.startScorecard(ctx, remote, say)
	defer stopScorecard()

	// What needs no container first, so it is there however long the rest takes.
	say("Reading CI, the review rule and the lockfiles.")
	r.add(testCommand(set, base))
	prs, prErr := c.GitHub.MergedChecks(ctx, remote, base, merged)
	r.add(ciFinding(files, base, set.Test, prs, prErr))
	r.add(reviewFinding(ctx, c.GitHub, remote, base))
	r.add(browserFinding(files, set, base))
	r.add(lockfileFinding(files))

	slot, noSlot := c.slot(ctx)
	if slot != nil {
		defer slot()
	}
	if set.Test != "" {
		tctx := ctx
		if end, ok := ctx.Deadline(); ok {
			var cancel context.CancelFunc
			tctx, cancel = context.WithDeadline(ctx, end.Add(-agentTime))
			defer cancel()
		}
		limit := min(check.MaxRun, time.Duration(core.ReadSettings().Box.TimeoutMinutes)*time.Minute)
		if !o.Quick && c.Tests != nil && noSlot == "" {
			say("Running the tests in a container. This can take a few minutes.")
		}
		r.add(c.tests(tctx, dir, sha, set, base, limit, noSlot, o)...)
	}

	scorecard(r)

	if noSlot != "" {
		r.Notes = append(r.Notes, "No agent added to this: "+noSlot+".")
	} else {
		say("An agent is reading the repo to explain what was found.")
		actx, cancel := context.WithTimeout(ctx, agentTime)
		defer cancel()
		if note := c.explain(actx, dir, files, r); note != "" {
			r.Notes = append(r.Notes, note)
		}
	}
	r.rank()
	return r, nil
}

func (r *Report) add(fs ...Finding) {
	for _, f := range fs {
		if f.ID == "" {
			continue
		}
		switch {
		case f.Source != "":
		case strings.HasPrefix(f.ID, IDExtra):
			f.Source = SourceAgent // it follows no standard
		case f.ID == IDScorecard:
			f.Source, f.Standard = SourceScorecard, "OpenSSF Scorecard"
		default:
			f.Source, f.Standard = SourceHexaship, standards[f.ID]
		}
		f.Fact, f.Why, f.Fix = plain(f.Fact), plain(f.Why), plain(f.Fix)
		if f.Evidence == nil {
			f.Evidence = []string{}
		}
		for i := range f.Evidence {
			f.Evidence[i] = plain(f.Evidence[i])
		}
		r.Findings = append(r.Findings, f)
	}
}

// rank puts what needs doing first and what is fine last, each in the fixed order, and numbers them.
func (r *Report) rank() {
	place := func(f Finding) int {
		p := slices.Index(order, f.ID)
		if p < 0 {
			p = len(order)
		}
		if f.Status == OK {
			p += len(order) + 1
		}
		return p
	}
	slices.SortStableFunc(r.Findings, func(a, b Finding) int { return place(a) - place(b) })
	for i := range r.Findings {
		r.Findings[i].Rank = i + 1
	}
}

// plain is text on one line with no control characters, and nothing that looks like a secret.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r >= 0x7f && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, s)
	s, _ = scrub(s)
	return strings.Join(strings.Fields(s), " ")
}
