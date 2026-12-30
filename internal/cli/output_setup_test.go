//go:build linux

package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// The last line of doctor: build once there are check settings, on main or on this computer, and init until then.
func TestDoctorNextGoesByTheCheckSettings(t *testing.T) {
	const build, init = `Ready. Next: hexaship build "what you want"`, "Ready. Next: hexaship init"
	for name, c := range map[string]struct {
		main, local, last string
	}{
		"on main":                   {main: `{"test":"make test"}`, last: build},
		"on this computer":          {local: `{"test":"make test"}`, last: build},
		"none yet":                  {last: init},
		"a broken file here is not": {local: `{broken`, last: init},
	} {
		s := newSetupRig(t)
		s.imageReady, s.saved, s.h.Work.Profile = true, "x", c.main
		if c.local != "" {
			if _, err := core.SaveLocalProfile("acme/app", []byte(c.local)); err != nil {
				t.Fatal(err)
			}
		}
		s.code(0, "doctor")
		if got := s.out.String(); !strings.HasSuffix(got, "\n"+c.last+"\n") {
			t.Errorf("%s: want %q last:\n%s", name, c.last, got)
		}
	}
}

// init and setup write in doctor's style and end with what to run next.
func TestInitAndSetupUseTheSameStyle(t *testing.T) {
	r := readyRig(t)
	r.app.Cwd = t.TempDir()
	r.code(0, "init")
	got := r.out.String()
	if !strings.HasPrefix(got, "✓ Git\n✓ GitHub sign-in\n✓ Containers\n✓ Coding agents   Claude, Codex\n! Repository      not reachable") ||
		!strings.HasSuffix(got, "\nNot ready. Next: run `hexaship doctor` inside your repo's checkout\n") {
		t.Errorf("init:\n%s", got)
	}

	s := newSetupRig(t)
	s.saved, s.login, s.imageReady = "x", "own", true
	if err := os.WriteFile(filepath.Join(s.repo, ".hexaship.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.git("-C", s.repo, "add", ".hexaship.json")
	s.git("-C", s.repo, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-qm", "profile")
	s.app.In = strings.NewReader("y\n")
	s.code(0, "setup")
	want := `✓ Claude sign-in  already saved
✓ Agents          Claude plans and builds on Sonnet 5.5, reviews on Opus 5.5
✓ Repository      acme/app, in ` + s.repo + `
✓ GitHub login    already chosen (own)

Check: the container image is already built.
✓ Containers
✓ Repository      Ready: the Hexaship App is installed on acme/app.
! Claude sign-in is saved on this computer. Agents use it only while they run  Details: hexaship doctor --verbose

✓ Check settings  .hexaship.json is already there

Ready. Next: hexaship build "what you want"
`
	if got := s.out.String(); got != want {
		t.Errorf("setup:\n%s\nwant:\n%s", got, want)
	}

	// Asking for the token, setup says the one line before it is pasted, and not again. How long it lasts and how to
	// revoke it are said before `claude setup-token` takes the terminal: that is when the person agrees to it.
	s.saved = ""
	s.app.Screen = s.out // one stream, to see the order
	s.app.In = strings.NewReader(fakeToken + "\ny\n")
	s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, func(context.Context) bool, bool) error {
		return nil
	}
	s.code(0, "setup")
	got = s.out.String()
	before, _, ran := strings.Cut(got, "your token:") // what the stand-in for claude prints
	const consent = "! Claude sign-in is saved on this computer. Agents use it only while they run  Details: hexaship doctor --verbose\n" +
		"  It lasts a year. To revoke it: claude.ai, Settings, Claude Code; deleting the file does not revoke it.\n" +
		"! Hexaship cannot read the token for you in this terminal: copy the token it prints.\n" // this input is no terminal
	if !ran || !strings.HasSuffix(before, consent) {
		t.Errorf("before claude setup-token:\n%s", got)
	}
	if strings.Count(got, "Agents use it only while they run") != 1 || strings.Contains(got, "Anthropic does not document") ||
		!strings.Contains(got, "✓ Claude sign-in  saved in /h/claude.token, readable by you alone") {
		t.Errorf("setup with a new token:\n%s", got)
	}
}
