//go:build linux

package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
)

// #87: init goes by doctor's line about the coding tools and does not ask them a second time.
func TestInitGoesByDoctorsCodingTools(t *testing.T) {
	r := newRig(t)
	r.app.Cwd = t.TempDir()
	r.h.Agents.Tools = nil // a second, slower answer: nothing
	r.app.Doctor = func() []cli.Tool { return []cli.Tool{{Name: "coding tools", OK: true, Detail: "claude, codex"}} }
	r.code(0, "init")
	if out := r.out.String(); !strings.Contains(out, "written to") {
		t.Fatal(out)
	}

	r.app.Cwd = t.TempDir()
	r.h.Agents.Tools = []string{"claude"}
	r.app.Doctor = func() []cli.Tool { return []cli.Tool{{Name: "coding tools", TimedOut: true}} }
	r.code(1, "init")
	if msg := r.errb.String(); !strings.Contains(msg, "did not answer in time") || strings.Contains(msg, "No coding tool") {
		t.Fatal(msg)
	}
}

// With the image there, setup runs the checks once before it goes on; after a build it runs them again.
func TestSetupRunsTheChecksAgainOnlyAfterABuild(t *testing.T) {
	for built, want := range map[bool]int{true: 1, false: 2} {
		s := newSetupRig(t)
		s.login, s.saved, s.imageReady = "own", "x", built
		if err := os.WriteFile(filepath.Join(s.repo, ".hexaship.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		runs := 0
		s.app.Doctor = func() []cli.Tool { runs++; return []cli.Tool{{Name: "containers", OK: s.imageReady}} }
		s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, func(context.Context) bool, bool) error {
			s.imageReady = true
			return nil
		}
		s.app.In = strings.NewReader("y\n")
		s.code(0, "setup")
		if runs != want {
			t.Fatalf("image there %v: %d runs, want %d", built, runs, want)
		}
	}
}
