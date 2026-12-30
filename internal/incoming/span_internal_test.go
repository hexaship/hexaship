package incoming

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSpanSinceADate(t *testing.T) {
	ctx, d := context.Background(), t.TempDir()
	run := func(at string, args ...string) string {
		c := exec.Command("git", append([]string{"-C", d, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		c.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+at, "GIT_AUTHOR_DATE="+at, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		b, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", args, b)
		}
		return strings.TrimSpace(string(b))
	}
	commit := func(at, file, content, message string) string {
		if err := os.WriteFile(filepath.Join(d, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		run(at, "add", "-A")
		run(at, "commit", "-qm", message)
		return run(at, "rev-parse", "HEAD")
	}
	run("2026-01-01T00:00:00Z", "init", "-q", "-b", "main")
	commit("2026-01-01T00:00:00Z", ".hexaship.rules.json", `{"person":["a"]}`, "rules")
	before := commit("2026-01-02T00:00:00Z", "a", "1", "before")
	// A branch whose own commit is older than the date, merged after it: the range starts on main's own line, not there.
	run("2026-01-02T00:00:00Z", "checkout", "-qb", "side")
	old := commit("2026-01-03T00:00:00Z", "b", "1", "side work")
	run("2026-01-03T00:00:00Z", "checkout", "-q", "main")
	run("2026-02-02T00:00:00Z", "merge", "-q", "--no-ff", "-m", "Merge side", "side")
	merge := run("2026-02-02T00:00:00Z", "rev-parse", "HEAD")
	tip := commit("2026-02-03T00:00:00Z", ".hexaship.json", `{"test":"x"}`, "settings\n\nwith a body")

	since := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	s, err := readSpan(ctx, filepath.Join(d, ".git"), tip, since)
	if err != nil {
		t.Fatal(err)
	}
	if s.Base != before || len(s.Commits) != 3 || s.Commits[merge] == "" || s.Commits[old] == "" || !strings.Contains(s.Commits[tip], "with a body") {
		t.Fatalf("base %s (want %s), commits %v", s.Base, before, s.Commits)
	}
	if string(s.Rules) != `{"person":["a"]}` || !s.ProfileChanged || !s.NoProfileBefore {
		t.Fatalf("%+v", s)
	}
	// A commit made exactly at the date counts as since it.
	if s, err = readSpan(ctx, filepath.Join(d, ".git"), tip, time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)); err != nil || s.Base != before {
		t.Fatal(s.Base, err)
	}
	// Nothing old enough to compare with.
	if s, err = readSpan(ctx, filepath.Join(d, ".git"), tip, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil || s.Base != "" {
		t.Fatal(s.Base, err)
	}
}
