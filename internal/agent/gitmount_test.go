package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/work"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// A box is given the job's git folder through makeGit: its own objects plus read-only mounts of the object stores it
// borrows from. Whatever those mounts hold is what the box can read, so no commit the person never pushed may be in them.
func TestBoxGitMountHoldsNoUnpushedHistory(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HEXASHIP_HOME", home)
	seed, origin, repo := filepath.Join(root, "seed"), filepath.Join(root, "origin.git"), filepath.Join(root, "repo")
	os.MkdirAll(seed, 0o755)
	gitRun(t, seed, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(seed, "a.txt"), []byte("one\n"), 0o644)
	gitRun(t, seed, "add", "-A")
	gitRun(t, seed, "commit", "-q", "-m", "init")
	gitRun(t, root, "clone", "-q", "--bare", seed, origin)
	gitRun(t, root, "clone", "-q", origin, repo)

	// Unpushed history the box must not see: a feature branch (checked out), a stash, and a commit on the person's main.
	gitRun(t, repo, "checkout", "-q", "-b", "feature")
	os.WriteFile(filepath.Join(repo, "secret.txt"), []byte("feature secret 4471\n"), 0o644)
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "feature")
	secrets := []string{gitRun(t, repo, "rev-parse", "HEAD"), gitRun(t, repo, "rev-parse", "HEAD:secret.txt")}
	gitRun(t, repo, "checkout", "-q", "main")
	os.WriteFile(filepath.Join(repo, "local.txt"), []byte("local main secret 3306\n"), 0o644)
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "local only")
	secrets = append(secrets, gitRun(t, repo, "rev-parse", "HEAD"), gitRun(t, repo, "rev-parse", "HEAD:local.txt"))
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("stash secret 9920\n"), 0o644)
	gitRun(t, repo, "stash", "push", "-q")
	secrets = append(secrets, gitRun(t, repo, "rev-parse", "refs/stash"), gitRun(t, repo, "rev-parse", "refs/stash:a.txt"))
	gitRun(t, repo, "checkout", "-q", "feature")

	dir := filepath.Join(home, "work", "m1")
	if _, err := work.Create(context.Background(), repo, "o/n", "main", "hexaship/m", dir); err != nil {
		t.Fatal(err)
	}
	src, err := findGit(dir)
	if err != nil || src == nil {
		t.Fatalf("findGit: %v", err)
	}
	g := filepath.Join(root, "boxgit")
	mounts, err := makeGit(src, g)
	if err != nil {
		t.Fatal(err)
	}
	// Resolve the box's alternates (container paths) to the folders mounted there, as the container does.
	alt, _ := os.ReadFile(filepath.Join(g, "objects", "info", "alternates"))
	host := map[string]string{}
	for _, m := range mounts {
		host[m.Path] = m.Host
	}
	var resolved []string
	for _, l := range strings.Fields(string(alt)) {
		h, ok := host[l]
		if !ok {
			t.Fatalf("alternate %s is not a mount", l)
		}
		resolved = append(resolved, h)
	}
	if len(resolved) == 0 {
		t.Fatal("the box has no object store")
	}
	os.WriteFile(filepath.Join(g, "objects", "info", "alternates"), []byte(strings.Join(resolved, "\n")+"\n"), 0o600)
	for _, h := range resolved {
		if rel, err := filepath.Rel(work.GitDir(dir), h); err != nil || strings.HasPrefix(rel, "..") {
			t.Fatalf("the box mounts %s, which is outside the job's own git folder", h)
		}
	}
	for _, o := range secrets {
		cmd := exec.Command("git", "--git-dir="+g, "cat-file", "-e", o)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if cmd.Run() == nil {
			t.Fatalf("the box can read %s, which was never pushed", o)
		}
	}
	// And what it needs is there.
	base := gitRun(t, repo, "rev-parse", "refs/remotes/origin/main")
	cmd := exec.Command("git", "--git-dir="+g, "cat-file", "-e", base)
	if err := cmd.Run(); err != nil {
		t.Fatalf("the box cannot read the base commit: %v", err)
	}
}
