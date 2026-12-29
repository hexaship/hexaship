package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A change can hold HEAD, objects, refs and config at its top, which makes the export look like a repository to git.
// Host git must not read it.
func TestCheckHeadIgnoresARepositoryMadeOfTheChangesFiles(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
	}
	run("init", "-q", "--bare", dir)
	run("--git-dir="+dir, "symbolic-ref", "HEAD", "refs/heads/main")
	tree := filepath.Join(t.TempDir(), "w")
	run("clone", "-q", dir, tree)
	run("-C", tree, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "--allow-empty", "-m", "x")
	run("-C", tree, "push", "-q", "origin", "HEAD:refs/heads/main")

	t.Setenv("HEXASHIP_CHECK_HEAD", "")
	if h := checkHead(dir); h != "" {
		t.Fatalf("git read the change's files as a repository: head %q", h)
	}
	if h := checkHead(tree); h == "" {
		t.Fatal("a real checkout has a head")
	}
	t.Setenv("HEXASHIP_CHECK_HEAD", "abc")
	if h := checkHead(tree); h != "abc" {
		t.Fatalf("the named commit wins, got %q", h)
	}
}
