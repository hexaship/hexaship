package cli

// `hexaship try`, and the same offered once by setup and init: one build, test run and start of the app on the default
// branch in a box. The work is package repocheck's; this asks, and prints what it found. Nothing here writes to GitHub.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/hexaship/hexaship/internal/repocheck"
)

func init() {
	register("try", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) { return a.try(ctx, jsonOut) }
	}})
}

const tryLater = "To try it any time: hexaship try"

// errDriveStopped is Ctrl-C during the test drive that init offers; setup says its own words for it.
var errDriveStopped = errors.New("Stopped. Your check settings are saved. To try the build and tests later, run: hexaship try")

func (a *App) try(ctx context.Context, jsonOut bool) (int, error) {
	if len(a.pos) > 0 {
		return 2, usageError("Run it as: hexaship try [--json]")
	}
	remote, base, err := a.Eng.GitHub.Remote(ctx, a.Cwd)
	if err != nil {
		return 1, err
	}
	d, err := a.testDrive(ctx, jsonOut, remote, base)
	if err != nil {
		return 1, err
	}
	if jsonOut {
		a.printJSON(d)
	} else {
		a.printDrive(d)
	}
	if !d.Passed {
		return 1, nil
	}
	return 0, nil
}

// testDrive runs one test drive of base, saying what it is doing as it goes unless the answer is JSON.
func (a *App) testDrive(ctx context.Context, jsonOut bool, remote, base string) (*repocheck.Drive, error) {
	src, ok := a.Eng.Work.(repocheck.Source)
	if !ok || a.RepoDrive == nil {
		return nil, errors.New("This build cannot try a repo.")
	}
	c := repocheck.Checker{Source: src, Drive: a.RepoDrive, Jobs: a.Eng.Store}
	if !jsonOut {
		c.Progress = func(s string) { fmt.Fprintln(a.Err, s) }
		fmt.Fprintf(a.Err, "Building and testing %s's %s in a box. This can take a few minutes.\n", remote, base)
	}
	return c.TestDrive(ctx, a.Cwd, remote, base)
}

// offerDrive asks, once a repository's check settings are saved, whether to try them now. Only a person at a terminal is
// asked, and only a typed yes runs it. A drive that fails or cannot run does not fail setup or init.
func (a *App) offerDrive(ctx context.Context, remote, base string) error {
	if a.RepoDrive == nil || remote == "" || !a.atTerminal() || a.agentInside() || a.getenv("HEXASHIP_NO_PROMPT") == "1" {
		return nil
	}
	a.blank()
	line, err := a.ask(ctx, fmt.Sprintf("Try it now? Hexaship builds and tests %s's %s once in a box, the way it will check "+
		"changes. Nothing is sent to GitHub. It takes a few minutes (longer the first time). Type yes to run it: ", remote, base))
	if ctx.Err() != nil {
		return errDriveStopped
	}
	if answer := strings.ToLower(line); err != nil || answer != "yes" && answer != "y" {
		a.noteLine("Not run. "+tryLater, "Not run. "+tryLater)
		return nil
	}
	d, err := a.testDrive(ctx, false, remote, base)
	switch {
	case ctx.Err() != nil:
		return errDriveStopped
	case err != nil:
		a.marked(amber, "The test drive did not run: "+err.Error())
		a.noteLine(tryLater, tryLater)
	default:
		a.printDrive(d)
	}
	return nil
}

var stepLabels = map[string]string{repocheck.StepBuild: "Build", repocheck.StepTests: "Tests", repocheck.StepStart: "App start"}

var stepWords = map[string]string{repocheck.DrivePassed: "passed", repocheck.DriveFailed: "failed", repocheck.DriveNotChecked: "not checked"}

// printDrive is all the text of a test drive: a line a step, then what nothing looked at, then what it comes to.
func (a *App) printDrive(d *repocheck.Drive) {
	from := ".hexaship.json on " + d.Base
	if d.File != "" {
		from = d.File + " on this computer"
	}
	a.blank()
	a.noteLine(fmt.Sprintf("Test drive: %s, %s at %s. Check settings: %s.", d.Repo, d.Base, short(d.SHA), from),
		fmt.Sprintf("Test drive: %s, %s at %s, with %s", d.Repo, d.Base, short(d.SHA), from))
	if d.NotRun != "" {
		a.row(amber, "Not run", d.NotRun)
		a.noteLine("Nothing was checked, so nothing counts as passed. "+tryLater, "Nothing was checked. "+tryLater)
		return
	}
	indent := strings.Repeat(" ", labelWidth+4) // under what the row says
	failures := false
	for _, s := range d.Steps {
		m, detail := amber, stepWords[s.Status]
		switch {
		case s.Status == repocheck.DriveFailed:
			m, failures = failed, true
		case s.Status == repocheck.DrivePassed && s.Why == "":
			m = passed
		}
		if s.Why != "" {
			detail += ": " + s.Why
		}
		a.row(m, stepLabels[s.Name], detail)
		if s.Output != "" {
			what := "The end of what it printed: "
			if s.Name == repocheck.StepStart {
				what = "What the run kept: "
			}
			a.noteLine(indent+what+s.Output, what+s.Output)
		}
	}
	for _, n := range d.NotChecked {
		a.noteLine("Not checked: "+n, "Not checked: "+n)
	}
	end := "Everything that is set up passed."
	switch {
	case failures:
		end = "It failed on " + d.Base + " itself, with no change of yours. Fix that or the check settings, then run: hexaship try"
	case !d.Passed:
		end = "Nothing failed, but not everything was checked, and what was not checked does not count as passed."
	}
	a.noteLine(end+" Nothing was sent to GitHub.", end+" Nothing was sent to GitHub.")
}
