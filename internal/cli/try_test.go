//go:build linux

package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/repocheck"
)

const profileAll = `{"build":"npm run build","test":"npm test","start":"npm start"}`

var allPassed = repocheck.TestRun{Build: "passed", Tests: "passed", Start: "passed", Log: "Tests: 3 passed, 3 total\n"}

// driven makes every test drive answer run, and counts them.
func driven(r *rig, run repocheck.TestRun) *int {
	n := new(int)
	r.app.RepoDrive = func(context.Context, string, string, string, core.Profile) repocheck.TestRun {
		*n++
		return run
	}
	return n
}

func tryRig(t *testing.T, profile string, run repocheck.TestRun) (*rig, *repoHub, *int) {
	r, h := repoRig(t)
	r.h.Work.Profile = profile
	return r, h, driven(r, run)
}

// noWrites fails when anything on GitHub was made or changed.
func noWrites(t *testing.T, r *rig, h *repoHub) {
	t.Helper()
	g := r.h.GH
	if h != nil && h.writes != 0 || len(g.Approved)+len(g.Merged)+len(g.Closed)+len(g.Deleted)+len(g.Titles) != 0 ||
		g.SetPRCalls != 0 || len(r.h.Work.Branches)+len(r.h.Work.Puts) != 0 {
		t.Fatal("wrote to GitHub or to a job's copy")
	}
}

func wants(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in:\n%s", w, got)
		}
	}
}

func TestTryAllPassed(t *testing.T) {
	r, h, n := tryRig(t, profileAll, allPassed)
	r.code(0, "try")
	out := r.out.String()
	wants(t, out, "Test drive: acme/app, main at base1. Check settings: .hexaship.json on main.",
		"✓ Build           passed", "✓ Tests           passed", "✓ App start       passed",
		"Not checked: The app's pages and what they do: only that it starts.",
		"Everything that is set up passed. Nothing was sent to GitHub.")
	if strings.Contains(out, "printed:") || *n != 1 {
		t.Fatal(*n, out)
	}
	noWrites(t, r, h)
}

func TestTryFailureSaysWhereTheOutputIs(t *testing.T) {
	r, h, _ := tryRig(t, profileAll, repocheck.TestRun{Build: "passed", Tests: "failed", Start: "failed",
		Reason: "tests failed: 1 failing", StartWhy: "the app never answered", Log: "1 failing\n"})
	r.code(1, "try")
	keep := filepath.Join(core.Home(), "try", "acme", "app")
	wants(t, r.out.String(), "✓ Build           passed", "x Tests           failed: tests failed: 1 failing",
		"The end of what it printed: "+filepath.Join(keep, "tests.log"), "x App start       failed: the app never answered",
		"What the run kept: "+keep, "It failed on main itself, with no change of yours.", "Nothing was sent to GitHub.")
	noWrites(t, r, h)
}

// A failed build leaves the tests and the app unchecked, never passed.
func TestTryBuildFailed(t *testing.T) {
	r, _, _ := tryRig(t, profileAll, repocheck.TestRun{Build: "failed", Tests: "none", Reason: "build failed: no such script"})
	r.code(1, "try")
	out := r.out.String()
	wants(t, out, "x Build           failed: build failed: no such script", "build.log",
		"! Tests           not checked: the build failed", "! App start       not checked: the build failed")
	if strings.Contains(out, "passed\n") {
		t.Fatal(out)
	}
}

func TestTryNotChecked(t *testing.T) {
	for name, c := range map[string]struct {
		profile string
		run     repocheck.TestRun
		want    []string
	}{
		"no test command": {`{"build":"make","start":""}`, repocheck.TestRun{Build: "passed", Tests: "none"},
			[]string{"! Tests           not checked: no test command is set", "! App start       not checked: no start command is set, so the app was not opened",
				"not everything was checked"}},
		"no tests found": {`{"test":"npm test"}`, repocheck.TestRun{Build: "none", Tests: "passed", Log: "No tests found\n"},
			[]string{"! Build           not checked: no build command is set", "! Tests           not checked: the test command found 0 tests",
				"not everything was checked"}},
		"out of time": {`{"test":"npm test"}`, repocheck.TestRun{Build: "none", Tests: "not_tested", Reason: "ran out of time"},
			[]string{"! Tests           not checked: ran out of time", "not everything was checked"}},
		"app not tried": {`{"test":"npm test","start":"npm start"}`, repocheck.TestRun{Build: "none", Tests: "passed", Log: "3 passing",
			Start: "not_tested", StartWhy: "the app stopped right after starting"},
			[]string{"! App start       not checked: the app stopped right after starting", "not everything was checked"}},
		"no box": {`{"test":"npm test"}`, repocheck.TestRun{Build: "none", Tests: "none", Reason: "podman is not installed"},
			[]string{"! Not run         podman is not installed", "Nothing was checked, so nothing counts as passed."}},
	} {
		t.Run(name, func(t *testing.T) {
			r, h, _ := tryRig(t, c.profile, c.run)
			r.code(1, "try")
			wants(t, r.out.String(), c.want...)
			if strings.Contains(r.out.String(), "Everything that is set up passed") {
				t.Fatal(r.out)
			}
			noWrites(t, r, h)
		})
	}
}

// A command that succeeds without showing that any test ran is not a pass: `true` succeeds too.
func TestTryPassedWithoutACount(t *testing.T) {
	r, _, _ := tryRig(t, `{"test":"true"}`, repocheck.TestRun{Build: "none", Tests: "passed"})
	r.code(1, "try")
	out := r.out.String()
	wants(t, out, "! Tests           not checked: the command succeeded, but what it printed does not show that any test ran",
		"The end of what it printed: "+filepath.Join(core.Home(), "try", "acme", "app", "tests.log"), "not everything was checked")
	if strings.Contains(out, "Everything that is set up passed") {
		t.Fatal(out)
	}
}

// The tests the repo says a box cannot run are listed as not checked.
func TestTryListsWhatABoxCannotRun(t *testing.T) {
	r, _, _ := tryRig(t, `{"test":"npm test"}`, repocheck.TestRun{Build: "none", Tests: "passed", Log: "3 passing"})
	export := r.h.Work.ExportFn
	r.h.Work.ExportFn = func(dir string) error {
		if err := os.WriteFile(filepath.Join(dir, ".hexaship.rules.json"), []byte(`{"not_tested":{"device tests":["/ios"]}}`), 0o600); err != nil {
			return err
		}
		return export(dir)
	}
	r.code(0, "try")
	wants(t, r.out.String(), "Not checked: device tests: .hexaship.rules.json says a check box cannot run it.")
}

func TestTryJSONAndSettings(t *testing.T) {
	r, h, _ := tryRig(t, "", allPassed)
	r.code(1, "try")
	wants(t, r.errb.String(), "There are no check settings for acme/app yet. Run `hexaship init`, then try again.")
	path, err := core.SaveLocalProfile("acme/app", []byte(profileAll))
	if err != nil {
		t.Fatal(err)
	}
	r.code(0, "try", "--json")
	var d repocheck.Drive
	if err := json.Unmarshal(r.out.Bytes(), &d); err != nil {
		t.Fatal(err, r.out)
	}
	if !d.Passed || d.Settings != "local" || d.File != path || d.SHA != "base1" || len(d.Steps) != 3 || r.errb.Len() != 0 {
		t.Fatalf("%+v %q", d, r.errb)
	}
	r.code(2, "try", "now")
	noWrites(t, r, h)
}

func TestTryWhileStopped(t *testing.T) {
	r, _, n := tryRig(t, profileAll, allPassed)
	r.code(0, "stop", "--all")
	r.code(1, "try")
	if *n != 0 {
		t.Fatal("ran while everything is stopped")
	}
}

// offerRig is a checkout whose setup is done, so init and setup only have the offer left to make.
func offerRig(t *testing.T) (*setupRig, *int) {
	s := newSetupRig(t)
	s.saved, s.login, s.imageReady = "x", "own", true
	s.h.Work.Profile = profileAll
	s.h.Work.ExportFn = func(dir string) error { // an export holds the main branch's file, when it has one
		if p := s.h.Work.Profile; p != "" {
			return os.WriteFile(filepath.Join(dir, ".hexaship.json"), []byte(p), 0o600)
		}
		return nil
	}
	return s, driven(s.rig, allPassed)
}

const offerQuestion = "Try it now? Hexaship builds and tests acme/app's main once in a box, the way it will check changes. " +
	"Nothing is sent to GitHub. It takes a few minutes (longer the first time). Type yes to run it: "

func TestInitOffersATestDrive(t *testing.T) {
	s, n := offerRig(t)
	s.app.In = strings.NewReader("yes\n")
	s.code(0, "init")
	out := s.out.String()
	wants(t, s.errb.String(), offerQuestion)
	wants(t, out, "Test drive: acme/app, main at base1.", "Everything that is set up passed.")
	if *n != 1 || strings.Index(out, "Test drive:") > strings.Index(out, "Ready. Next:") {
		t.Fatal(*n, out)
	}
	noWrites(t, s.rig, nil)
}

// No is the default: only a typed yes runs it, and nobody is asked who is not a person at a terminal.
func TestInitRunsNoTestDriveUnasked(t *testing.T) {
	for _, c := range []struct {
		name, typed string
		tty         bool
		env         []string
		args        []string
		asked       bool
	}{
		{name: "enter", typed: "\n", tty: true, asked: true},
		{name: "no", typed: "n\n", tty: true, asked: true},
		{name: "something else", typed: "sure\n", tty: true, asked: true},
		{name: "terminal gone", typed: "", tty: true, asked: true},
		{name: "no terminal", typed: "yes\n"},
		{name: "json", typed: "yes\n", tty: true, args: []string{"--json"}},
		{name: "coding agent's shell", typed: "yes\n", tty: true, env: []string{"CLAUDECODE=1"}},
		{name: "inside a Hexaship agent", typed: "yes\n", tty: true, env: []string{"HEXASHIP_AGENT=1"}},
		{name: "no prompts asked for", typed: "yes\n", tty: true, env: []string{"HEXASHIP_NO_PROMPT=1"}},
		{name: "login only", typed: "yes\n", tty: true, args: []string{"--github", "own", "--login-only"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, n := offerRig(t)
			s.app.In, s.tty, s.envVar = strings.NewReader(c.typed), c.tty, c.env
			s.code(0, append([]string{"init"}, c.args...)...)
			if *n != 0 {
				t.Fatal("ran it")
			}
			if asked := strings.Contains(s.errb.String(), "Try it now?"); asked != c.asked {
				t.Fatalf("asked %v: %s", asked, s.errb)
			}
			if c.asked {
				wants(t, s.out.String(), "Not run. To try it any time: hexaship try")
			}
		})
	}
}

// With containers not working there is nothing to try yet.
func TestInitOffersNothingWithoutContainers(t *testing.T) {
	s, n := offerRig(t)
	s.imageReady = false
	s.app.In = strings.NewReader("yes\n")
	s.code(0, "init")
	if *n != 0 || strings.Contains(s.errb.String(), "Try it now?") {
		t.Fatal(*n, s.errb)
	}
}

func TestSetupOffersATestDrive(t *testing.T) {
	s, n := offerRig(t)
	s.h.Work.Profile = "" // main has no file, so the drive uses what setup just saved on this computer
	s.app.In = strings.NewReader("y\nyes\n")
	s.code(0, "setup")
	out := s.out.String()
	path, _ := core.LocalProfilePath("acme/app")
	wants(t, s.errb.String(), offerQuestion)
	wants(t, out, "Check settings: "+path+" on this computer.", "Ready. Next:")
	if *n != 1 || strings.Index(out, "Test drive:") > strings.Index(out, "Ready. Next:") {
		t.Fatal(*n, out)
	}
	noWrites(t, s.rig, nil)

	s.app.In = strings.NewReader("y\n\n")
	s.code(0, "setup")
	if *n != 1 {
		t.Fatal("ran on a bare Enter")
	}
	wants(t, s.out.String(), "Not run. To try it any time: hexaship try", "Ready. Next:")
}

// A drive that cannot run is said, and setup still ends as it would.
func TestSetupGoesOnWhenTheDriveCannotRun(t *testing.T) {
	s, n := offerRig(t)
	export := s.h.Work.ExportFn
	s.h.Work.ExportFn = func(dir string) error {
		if err := export(dir); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, ".hexaship.json"), []byte("{"), 0o600)
	}
	s.app.In = strings.NewReader("y\nyes\n")
	s.code(0, "setup")
	wants(t, s.out.String(), "The test drive did not run: The check settings could not be read", "To try it any time: hexaship try", "Ready. Next:")
	if *n != 0 {
		t.Fatal(*n)
	}
}
