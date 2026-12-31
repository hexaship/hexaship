//go:build linux

package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/cli"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
)

func (s *setupRig) json(args ...string) map[string]any {
	s.t.Helper()
	s.run(args...)
	var m map[string]any
	if err := json.Unmarshal(s.out.Bytes(), &m); err != nil {
		s.t.Fatalf("%v: %s %s", err, s.out, s.errb)
	}
	return m
}

func TestInitKeepsTheSettingsOnThisComputerWhileMainHasNone(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	path, _ := core.LocalProfilePath("acme/app")

	m := s.json("init", "--json")
	if m["profile_source"] != "local" || m["profile_path"] != path || m["profile_written"] != true || m["next"] != `hexaship build "what you want"` {
		t.Fatalf("%v", m)
	}
	first, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(first), "make test") {
		t.Fatalf("%q %v", first, err)
	}
	// Run again: the file is the person's now and stays.
	os.WriteFile(path, []byte(`{"test":"mine"}`), 0o600)
	if m = s.json("init", "--json"); m["profile_written"] != false {
		t.Fatalf("%v", m)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"test":"mine"}` || len(s.h.Plan.ProfileBase) != 1 {
		t.Fatalf("%s %v", b, s.h.Plan.ProfileBase)
	}

	if m = s.json("doctor", "--json"); m["profile"] != "local: "+path || m["profile_note"] != nil {
		t.Fatalf("%v", m)
	}
	// status only says a file is saved here, and asks neither GitHub nor the remote.
	work := s.app.Eng.Work
	s.app.Eng.Work = brokenBase{work}
	if m = s.json("status", "--json"); m["local_profile"] != path || m["profile"] != nil {
		t.Fatalf("%v", m)
	}
	s.code(0, "status")
	if !strings.Contains(s.out.String(), "Check settings for acme/app are saved on this computer: "+path) {
		t.Fatal(s.out)
	}
	s.app.Eng.Work = work

	// Main has it now: it wins, and both commands say the file here is ignored.
	s.h.Work.Profile = `{"test":"make test"}`
	const note = "main has .hexaship.json, so the settings in "
	if m = s.json("doctor", "--json"); m["profile"] != "main" || !strings.HasPrefix(m["profile_note"].(string), note) {
		t.Fatalf("%v", m)
	}
	s.code(1, "doctor")
	if got := s.out.String(); !strings.Contains(got, "✓ Check settings  main, for acme/app\n! "+note+path+" are ignored.") {
		t.Fatal(got)
	}
}

const draftSettings = `{"test":"true"}`

func withDraft(t *testing.T) (s *setupRig, file, path string) {
	t.Helper()
	s = newSetupRig(t)
	s.h.Work.Profile = ""
	file = filepath.Join(s.repo, ".hexaship.json")
	if err := os.WriteFile(file, []byte(draftSettings), 0o644); err != nil {
		t.Fatal(err)
	}
	path, _ = core.LocalProfilePath("acme/app")
	return s, file, path
}

// A file left in the folder is never taken silently: the proposal comes from main, and only a person's yes at a terminal
// takes the file instead.
func TestAFileInTheFolderNeedsAYes(t *testing.T) {
	proposed := func(t *testing.T, s *setupRig, path, says string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil || string(b) == draftSettings || !strings.Contains(string(b), "make test") || strings.Join(s.h.Plan.ProfileBase, ",") != "main" {
			t.Fatalf("%s %v %v", b, err, s.h.Plan.ProfileBase)
		}
		if got := s.out.String(); !strings.Contains(got, "A .hexaship.json in this folder was not used; "+says) {
			t.Fatal(got)
		}
	}
	for name, c := range map[string]struct {
		args  []string
		in    string
		tty   bool
		env   []string
		asked bool
		imnot bool
	}{
		"no terminal":   {args: []string{"init"}, in: "yes\n"},
		"json":          {args: []string{"init", "--json"}, in: "yes\n", tty: true},
		"in an agent":   {args: []string{"init"}, in: "yes\n", tty: true, env: []string{"HEXASHIP_AGENT=1"}},
		"a no":          {args: []string{"init"}, in: "no\n", tty: true, asked: true},
		"not an answer": {args: []string{"init"}, in: "yes please\n", tty: true, asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, path := withDraft(t)
			s.tty, s.envVar, s.app.In = c.tty, c.env, strings.NewReader(c.in)
			s.code(0, c.args...)
			proposed(t, s, path, "to use it, copy it over "+path)
			if asked := strings.Contains(s.errb.String(), "Use the file in this folder"); asked != c.asked {
				t.Fatal("asked", asked, s.errb)
			}
		})
	}

	// A yes, with the file shown first.
	s, _, path := withDraft(t)
	s.tty, s.app.In = true, strings.NewReader("yes\n")
	s.code(0, "init")
	if b, _ := os.ReadFile(path); string(b) != draftSettings || !strings.Contains(s.out.String(), "which is in no commit:\n"+draftSettings) {
		t.Fatalf("%s\n%s", b, s.out)
	}

	// git ignores it: whatever wrote it there, it is not offered.
	s, _, path = withDraft(t)
	os.WriteFile(filepath.Join(s.repo, ".gitignore"), []byte(".hexaship.json\n"), 0o644)
	s.tty, s.app.In = true, strings.NewReader("yes\n")
	s.code(0, "init")
	proposed(t, s, path, "git ignores it.")

	// Committed on the checked-out branch but not on main: it may be part of the change to be checked.
	s, _, path = withDraft(t)
	s.git("-C", s.repo, "add", "-A")
	s.git("-C", s.repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "theirs")
	s.tty, s.app.In = true, strings.NewReader("yes\n")
	s.code(0, "init")
	proposed(t, s, path, "it is committed here and is not on main.")

	// With settings already saved the file is only mentioned, by init and by setup.
	s, _, path = withDraft(t)
	s.tty = false
	s.code(0, "init")
	before, _ := os.ReadFile(path)
	s.login, s.saved, s.imageReady, s.tty, s.app.In = "own", "x", true, true, strings.NewReader("y\n")
	s.code(0, "setup")
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || !strings.Contains(s.out.String(), "A .hexaship.json in this folder was not used; to use it, copy it over") {
		t.Fatalf("%s\n%s", after, s.out)
	}
}

// A saved file that is broken is said, in JSON too, and never an empty answer that looks like success.
func TestInitWithABrokenSavedFile(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	path, err := core.SaveLocalProfile("acme/app", []byte(`{broken`))
	if err != nil {
		t.Fatal(err)
	}
	m := s.json("init", "--json")
	if msg, _ := m["error"].(string); !strings.Contains(msg, path) || !strings.Contains(msg, "cannot be used") {
		t.Fatalf("%v", m)
	}
	s.code(1, "init", "--json")
}

// init and doctor show the memory of the build and test box and where it comes from, from the main branch.
func TestDoctorAndInitShowTheMemoryOfTheCheckBox(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.ExportFn = func(dir string) error { return os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x"), 0o600) }
	for _, cmd := range []string{"init", "doctor"} {
		if got, _ := s.json(cmd, "--json")["check_memory"].(string); !strings.Contains(got, ": Go, 1 file") {
			t.Errorf("%s: %q", cmd, got)
		}
	}
	core.SaveSettings(map[string]int{"check.memory_mb": 12288}, nil)
	s.run("doctor")
	if got := s.out.String(); !strings.Contains(strings.Join(strings.Fields(got), " "), "Check memory 12 GB: set by you, check.memory_mb") {
		t.Error(got)
	}
}

// doctor reads main beside its other checks, and a read that hangs is given up on without holding them.
func TestDoctorReadsMainBesideItsOtherChecks(t *testing.T) {
	s := newSetupRig(t)
	reading, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	work := s.app.Eng.Work
	s.app.Eng.Work = hungBase{work, reading, release}
	restore := cli.LimitChecks(time.Second)
	defer restore()
	s.app.Doctor = func() []cli.Tool {
		select {
		case <-reading: // the read of main is under way while the checks run
			return []cli.Tool{{Name: "git", OK: true}}
		case <-time.After(10 * time.Second):
			return []cli.Tool{{Name: "git"}}
		}
	}
	m := s.json("doctor", "--json")
	if m["ok"] != true || m["profile"] != nil || !strings.Contains(fmt.Sprint(m["profile_note"]), "not read in time") {
		t.Fatalf("%v", m)
	}
}

type hungBase struct {
	engine.Workspace
	reading, release chan struct{}
}

func (h hungBase) ReadBase(context.Context, string, string, string) ([]byte, error) {
	close(h.reading)
	<-h.release // heeds no context
	return nil, core.ErrNotFound
}

// When GitHub cannot say whether main has the file, init writes nothing and says to run it again.
func TestInitThatCannotReadMainWritesNothing(t *testing.T) {
	s := newSetupRig(t)
	s.app.Eng.Work = brokenBase{s.app.Eng.Work}
	s.code(1, "init")
	path, _ := core.LocalProfilePath("acme/app")
	if _, err := os.Stat(path); err == nil || !strings.Contains(s.errb.String(), "no check settings were written") {
		t.Fatal(err, s.errb)
	}
	if _, err := os.Stat(filepath.Join(s.repo, ".hexaship.json")); err == nil {
		t.Fatal("written into the checkout")
	}
	if m := s.json("doctor", "--json"); m["profile"] != nil {
		t.Fatalf("%v", m)
	}
}

type brokenBase struct{ engine.Workspace }

func (brokenBase) ReadBase(context.Context, string, string, string) ([]byte, error) {
	return nil, errors.New("git ls-remote: could not resolve host")
}

// init says which file each command came from, and which packages of a monorepo are covered.
func TestInitSaysWhereTheCommandsCameFrom(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.h.Plan.Sources = map[string]string{"build": ".github/workflows/ci.yml", "test": "package.json"}
	s.h.Plan.Packages = []core.Package{{Name: "@acme/api", Dir: "apps/api"}, {Name: "@acme/web", Dir: "apps/web"}}
	m := s.json("init", "--json")
	got, _ := json.Marshal([]any{m["sources"], m["packages"]})
	if want := `[{"build":".github/workflows/ci.yml","test":"package.json"},[{"dir":"apps/api","name":"@acme/api"},{"dir":"apps/web","name":"@acme/web"}]]`; string(got) != want {
		t.Fatalf("%s", got)
	}
	path, _ := core.LocalProfilePath("acme/app")
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "apps/api") || strings.Contains(string(b), "ci.yml") {
		t.Fatalf("the sources are shown, not saved: %s", b)
	}
	// What is saved was not proposed now: nothing to say.
	if m = s.json("init", "--json"); m["sources"] != nil || m["packages"] != nil {
		t.Fatalf("%v", m)
	}
	os.Remove(path)
	s.code(0, "init")
	for _, want := range []string{"build   from .github/workflows/ci.yml", "tests   from package.json", "each to be built and tested: apps/api, apps/web"} {
		if !strings.Contains(s.out.String(), want) {
			t.Errorf("no %q in:\n%s", want, s.out)
		}
	}
}

// With no tests, the line says so: it is not a file a command came from.
func TestInitSaysThereAreNoTests(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.h.Plan.Sources = map[string]string{"test": "no tests found: CI's install and build (.github/workflows/ci.yml) are not run"}
	s.code(0, "init")
	if got := s.out.String(); !strings.Contains(got, "tests   no tests found: CI's install and build (.github/workflows/ci.yml) are not run") {
		t.Fatal(got)
	}
}
