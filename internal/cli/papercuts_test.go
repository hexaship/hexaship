//go:build linux

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
)

const (
	commitNext = "Commit .hexaship.json"
	buildNext  = "Next: hexaship build"
)

// #62: init asks for a commit only when there is a file to commit.
func TestInitNextFollowsWhereTheSettingsAre(t *testing.T) {
	t.Run("main has them", func(t *testing.T) {
		s := newSetupRig(t)
		s.imageReady, s.saved = true, "x" // with a failed check, or no claude token, init names that first (#117), not the next step
		s.h.Work.Profile = `{"test":"make test"}`
		file := filepath.Join(s.repo, ".hexaship.json")
		if err := os.WriteFile(file, []byte(s.h.Work.Profile+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s.git("-C", s.repo, "add", ".hexaship.json")
		s.git("-C", s.repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "settings")
		s.code(0, "init")
		if got := s.out.String(); strings.Contains(got, commitNext) || !strings.Contains(got, buildNext) {
			t.Fatal(got)
		}
		if m := s.json("init", "--json"); !strings.HasPrefix(m["next"].(string), "hexaship build") {
			t.Fatalf("%v", m)
		}
		// A copy here that differs from HEAD is still something to commit.
		if err := os.WriteFile(file, []byte(`{"test":"changed"}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s.code(0, "init")
		if got := s.out.String(); !strings.Contains(got, commitNext) {
			t.Fatal(got)
		}
	})
	t.Run("kept on this computer", func(t *testing.T) {
		s := newSetupRig(t)
		s.imageReady, s.saved = true, "x" // with a failed check, or no claude token, init names that first (#117), not the next step
		s.h.Work.Profile = ""
		s.code(0, "init")
		if got := s.out.String(); strings.Contains(got, commitNext) || !strings.Contains(got, buildNext) {
			t.Fatal(got)
		}
	})
	t.Run("a file in a checkout with no GitHub remote", func(t *testing.T) {
		s := newSetupRig(t)
		s.imageReady, s.saved = true, "x" // with a failed check, or no claude token, init names that first (#117), not the next step
		dir := t.TempDir()
		s.git("init", "-q", dir)
		s.app.Cwd = dir
		s.code(0, "init") // a new file: there is something to commit
		if got := s.out.String(); !strings.Contains(got, commitNext) {
			t.Fatal(got)
		}
		s.git("-C", dir, "add", ".hexaship.json")
		s.git("-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "settings")
		s.code(0, "init") // committed and unchanged
		if got := s.out.String(); strings.Contains(got, commitNext) || !strings.Contains(got, buildNext) {
			t.Fatal(got)
		}
		if m := s.json("init", "--json"); !strings.HasPrefix(m["next"].(string), "hexaship build") {
			t.Fatalf("%v", m)
		}
		if err := os.WriteFile(filepath.Join(dir, ".hexaship.json"), []byte(`{"test":"changed"}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s.code(0, "init") // differs from HEAD
		if got := s.out.String(); !strings.Contains(got, commitNext) {
			t.Fatal(got)
		}
	})
}

// #61: nothing about codex's login when codex is not installed.
func TestDoctorSaysNothingOfCodexWhenItIsNotThere(t *testing.T) {
	for name, c := range map[string]struct {
		detail string
		note   bool
	}{"claude only": {"claude", false}, "both": {"claude, codex", true}} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.app.Doctor = func() []cli.Tool { return []cli.Tool{{Name: "coding tools", OK: true, Detail: c.detail}} }
			r.code(0, "doctor", "--json") // the text says it only with --verbose: TestDoctorVerboseSignIns
			if got := strings.Contains(r.out.String(), "codex_login"); got != c.note {
				t.Fatalf("json note %v: %s", got, r.out)
			}
		})
	}
}
