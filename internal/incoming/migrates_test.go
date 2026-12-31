package incoming

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// commit makes a local repository with one commit holding files and returns its git folder and the commit.
func commit(t *testing.T, files map[string]string) (gitDir, sha string) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-A")
	git("commit", "-q", "-m", "x", "--allow-empty")
	return filepath.Join(dir, ".git"), git("rev-parse", "HEAD")
}

// The real reader, on a local git folder and no network: main's own .hexaship.json, else this computer's, and when neither can
// be read, yes, so the version is checked again rather than trusted.
func TestMigratesReadsTheMainBranchsSettings(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	with, a := commit(t, map[string]string{".hexaship.json": `{"test":"t","migrate":"m"}`})
	without, b := commit(t, map[string]string{".hexaship.json": `{"test":"t"}`})
	broken, c := commit(t, map[string]string{".hexaship.json": `not json`})
	none, d := commit(t, map[string]string{"README": "x"})
	for name, tc := range map[string]struct {
		dir, sha string
		want     bool
	}{"migrate": {with, a, true}, "no migrate": {without, b, false}, "unreadable": {broken, c, true}, "no settings at all": {none, d, false}} {
		if got := migratesAt(t.Context(), tc.dir, "o/n", tc.sha); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	// no file on main: this computer's settings count
	if _, err := core.SaveLocalProfile("o/n", []byte(`{"test":"t","migrate":"m"}`)); err != nil {
		t.Fatal(err)
	}
	if !migratesAt(t.Context(), none, "o/n", d) {
		t.Error("this computer's settings have migrate")
	}
}
