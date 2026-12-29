package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// #111: a release build's version is set by the flag scripts/release.sh uses, and `hexaship version` prints it.
func TestVersionIsStampedAtBuild(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "hexaship")
	for stamp, want := range map[string]string{"-X github.com/hexaship/hexaship/internal/cli.Version=0.1.0": "hexaship 0.1.0", "": "hexaship dev"} {
		if out, err := exec.Command("go", "build", "-buildvcs=false", "-ldflags", stamp, "-o", bin, ".").CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
		out, err := exec.Command(bin, "version").Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("stamp %q: %q (%v), want %q", stamp, got, err, want)
		}
	}
}
