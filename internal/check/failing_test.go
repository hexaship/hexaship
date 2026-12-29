package check

import (
	"fmt"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// A build or a test command that fails is written down as failed, and nothing that did not run is written down as passed.
func TestAFailedBuildOrTestIsRecordedFailed(t *testing.T) {
	setupBrowser(t)
	for name, c := range map[string]struct {
		prof         core.Profile
		build, tests string
	}{
		"build": {core.Profile{Build: "exit 1", Test: "true", Start: "true"}, "failed", "none"},
		"tests": {core.Profile{Build: "true", Test: "exit 1"}, "passed", "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checks := ""
			if c.prof.Start != "" {
				checks = goodChecks
			}
			code, out, r, _ := inDir(t, t.TempDir(), c.prof, checks)
			if code != 1 || r.Failed != 1 || r.Build != c.build || r.Tests != c.tests {
				t.Fatalf("exit %d %+v\n%s", code, r, out)
			}
			for _, s := range r.Scenarios {
				if s.Status != "not_tested" {
					t.Errorf("%s: %s", s.Name, s.Status)
				}
			}
			if c.prof.Start != "" && (len(r.Scenarios) != 1 || r.Passed != 0) {
				t.Errorf("%+v", r)
			}
		})
	}
}

// pnpm keeps its package cache under $HOME/.cache, and the box's home folder is a 512 MB tmpfs: an Expo project filled it and the
// build died with ENOSPC. XDG_CACHE_HOME must lead to the cache volume, which is as large as the disk.
func TestXDGCacheIsOnTheCacheVolume(t *testing.T) {
	setupBrowser(t)
	big := "dd if=/dev/zero of=%s/big bs=1M count=600 2>&1"
	for name, c := range map[string]struct {
		cmd  string
		code int
	}{
		"xdg cache": {"test \"$XDG_CACHE_HOME\" = /cache/xdg && mkdir -p $XDG_CACHE_HOME/pnpm && " + fmt.Sprintf(big, "$XDG_CACHE_HOME/pnpm"), 0},
		// pnpm 9, pinned by a repo's packageManager, keeps its store under XDG_DATA_HOME (a big monorepo filled HOME, 28-12)
		// Turborepo 2 drops variables its turbo.json does not name from each task, the box's own settings too
		"turbo loose":  {"test \"$TURBO_ENV_MODE\" = loose", 0},
		"xdg data":     {"test \"$XDG_DATA_HOME\" = /cache/xdg-data && mkdir -p $XDG_DATA_HOME/pnpm/store && " + fmt.Sprintf(big, "$XDG_DATA_HOME/pnpm/store"), 0},
		"home (tmpfs)": {fmt.Sprintf(big, "$HOME"), 1}, // the limit that was hit stays: only the cache moved
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, out, r, _ := inDir(t, t.TempDir(), core.Profile{Build: c.cmd}, "")
			if code != c.code {
				t.Fatalf("exit %d %+v\n%s", code, r, out)
			}
		})
	}
}
