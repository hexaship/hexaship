package repocheck

// A test drive is one build, one test run and one start of the app on the default branch, in a check box: what a job's
// change will be checked with, tried before there is a change. It reads GitHub only and is held like a repo check.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/risk"
)

// What became of one step of a test drive.
const (
	DrivePassed     = "passed"
	DriveFailed     = "failed"
	DriveNotChecked = "not_checked"
)

// The steps of a test drive, in the order they run.
const (
	StepBuild = "build"
	StepTests = "tests"
	StepStart = "app_start"
)

// DriveRunner builds, tests and starts p on the plain files in src, which are commit sha. What the run wrote stays in keep.
type DriveRunner func(ctx context.Context, keep, src, sha string, p core.Profile) TestRun

// DriveInBox is InBox with the app started too, as for a job's change.
func DriveInBox(self string) DriveRunner {
	return func(ctx context.Context, keep, src, sha string, p core.Profile) TestRun {
		return inBox(ctx, self, keep, src, sha, p)
	}
}

// Step is one step of a test drive.
type Step struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Why    string `json:"why,omitempty"`
	Output string `json:"output,omitempty"` // where what it printed is, when it did not pass
}

// Drive is what one test drive found.
type Drive struct {
	Repo     string `json:"repo"`
	Base     string `json:"base"`
	SHA      string `json:"version"`
	Settings string `json:"settings"`                // "main" or "local"
	File     string `json:"settings_file,omitempty"` // the file on this computer, for "local"
	// Passed says the tests passed and everything else that is set up did too. What is not set up or was not tested is
	// never counted as passed.
	Passed     bool     `json:"passed"`
	Steps      []Step   `json:"steps,omitempty"`
	NotChecked []string `json:"not_checked,omitempty"` // what no step looks at
	NotRun     string   `json:"not_run,omitempty"`     // why nothing was run at all
}

// TestDrive tries the check settings jobs would use on base, the default branch of remote, the repo of the checkout in
// repoDir. It writes nothing to GitHub.
func (c Checker) TestDrive(ctx context.Context, repoDir, remote, base string) (d *Drive, err error) {
	err = c.held(ctx, "test drive", func(ctx context.Context) error {
		d, err = c.drive(ctx, repoDir, remote, base)
		return err
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (c Checker) drive(ctx context.Context, repoDir, remote, base string) (*Drive, error) {
	keep, err := driveFolder(remote)
	if err != nil {
		return nil, err
	}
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
	switch set.source {
	case "none":
		return nil, fmt.Errorf("There are no check settings for %s yet. Run `hexaship init`, then try again.", remote)
	case "unreadable":
		return nil, fmt.Errorf("The check settings could not be read (%s: %s). Fix them, then try again.", set.name(base), set.why)
	}
	release, noSlot := c.slot(ctx)
	if noSlot != "" {
		return nil, errors.New("Nothing was run: " + noSlot + ". Try again when a job has finished, or raise jobs.max_running.")
	}
	defer release()
	set.Profile.Repo = remote // its boxes get the hosts a person allowed for it, as a job's do
	// Only the last run of each repo is kept.
	if err := os.RemoveAll(keep); err != nil {
		return nil, err
	}
	d := &Drive{Repo: remote, Base: base, SHA: sha, Settings: set.source, File: set.file}
	if p := set.Profile; p.Migrate != "" && p.Build == "" && p.Test == "" && p.Start == "" {
		d.NotRun = migrationsNotDriven // nothing else is set up: no box is made for nothing
		return d, nil
	}
	run := c.Drive(ctx, keep, dir, sha, set.Profile)
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, errors.New("The test drive was stopped before it finished.")
	}
	if run.Build == "none" && run.Tests == "none" && run.Start == "" && run.Reason != "" {
		d.NotRun = plain(run.Reason) // no box, or nothing set up
		return d, nil
	}
	d.judge(set.Profile, run, keep)
	d.NotChecked = notDriven(files, set.Profile, base)
	return d, nil
}

// driveFolder is where the last test drive of remote leaves what it wrote.
func driveFolder(remote string) (string, error) {
	path, err := core.LocalProfilePath(remote) // the one place that checks a repo name is safe in a path
	if err != nil {
		return "", err
	}
	owner := filepath.Base(filepath.Dir(path))
	return filepath.Join(core.Home(), "try", owner, strings.TrimSuffix(filepath.Base(path), ".json")), nil
}

// judge turns what the run did into one step each for the build, the tests and the app.
func (d *Drive) judge(p core.Profile, run TestRun, keep string) {
	broke := run.Build == "failed"
	stage := func(name, command, status, none string) Step {
		s := Step{Name: name, Status: DriveNotChecked}
		switch {
		case command == "":
			s.Why = none
		case broke && name != StepBuild:
			s.Why = "the build failed"
		case status == "passed":
			s.Status = DrivePassed
		default:
			s.Why = plain(run.Reason)
			if status == "failed" {
				s.Status = DriveFailed
			} else if s.Why == "" {
				s.Why = "it was not run"
			}
			if status == "failed" || status == "not_tested" { // it ran, so there is a log
				s.Output = filepath.Join(keep, name+".log")
			}
		}
		return s
	}
	build := stage(StepBuild, p.Build, run.Build, "no build command is set")
	tests := stage(StepTests, p.Test, run.Tests, "no test command is set")
	if seen := testsSeen(run.Log); tests.Status == DrivePassed && seen != seenSome {
		// A command that succeeds proves nothing unless a test is seen to have run: `true` succeeds too.
		why := "the command succeeded, but what it printed does not show that any test ran"
		if seen == seenZero {
			why = "the test command found 0 tests"
		}
		tests = Step{Name: StepTests, Status: DriveNotChecked, Why: why, Output: filepath.Join(keep, "tests.log")}
	}
	start := Step{Name: StepStart, Status: DriveNotChecked}
	switch {
	case p.Start == "":
		start.Why = "no start command is set, so the app was not opened"
	case broke:
		start.Why = "the build failed"
	case run.Start == "passed":
		start.Status = DrivePassed
	default:
		start.Why = plain(run.StartWhy)
		if run.Start == "failed" {
			start.Status = DriveFailed
		} else if start.Why == "" {
			start.Why = "it was not tried"
		}
		start.Output = keep
	}
	d.Steps = []Step{build, tests, start}
	// Migrations are never run here, so with a migrate command in the settings not everything was checked: not a pass.
	d.Passed = tests.Status == DrivePassed && (p.Build == "" || build.Status == DrivePassed) && (p.Start == "" || start.Status == DrivePassed) && p.Migrate == ""
}

// migrationsNotDriven is said of any settings that have a migrate command: the drive runs no database and has no change.
const migrationsNotDriven = "Database migrations: the test drive does not run them; each change's check does."

// notDriven is what a test drive does not look at, whatever its steps say.
func notDriven(files fs.FS, p core.Profile, base string) []string {
	var out []string
	if p.Migrate != "" {
		out = append(out, migrationsNotDriven)
	}
	if p.Start != "" {
		out = append(out, "The app's pages and what they do: only that it starts. Each job writes checks for its own change.")
	}
	// The tests the repo says a check box cannot run.
	b, err := fs.ReadFile(files, risk.RulesFile)
	if errors.Is(err, fs.ErrNotExist) {
		return out
	}
	rules, perr := risk.Parse(b)
	if err != nil || perr != nil {
		return append(out, "Whatever "+risk.RulesFile+" on "+base+" lists as not tested (it cannot be read).")
	}
	var names []string
	for name := range rules.NotTested {
		names = append(names, plain(name))
	}
	slices.Sort(names)
	for _, name := range names {
		out = append(out, name+": "+risk.RulesFile+" says a check box cannot run it.")
	}
	return out
}
