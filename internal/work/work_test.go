package work

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
)

func run(t *testing.T, dir string, args ...string) string {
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

func write(t *testing.T, path, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// setup makes an "origin" and the person's clone of it, with Home pointed into a temp folder.
func setup(t *testing.T) (repo, origin, home string) {
	t.Helper()
	root := t.TempDir()
	home = filepath.Join(root, "home")
	t.Setenv("HEXASHIP_HOME", home)
	origin = filepath.Join(root, "origin.git")
	seed := filepath.Join(root, "seed")
	os.MkdirAll(seed, 0o755)
	run(t, seed, "init", "-q", "-b", "main")
	write(t, filepath.Join(seed, "a.txt"), "one\n")
	write(t, filepath.Join(seed, ".hexaship.json"), `{"build":"true"}`)
	run(t, seed, "add", "-A")
	run(t, seed, "commit", "-q", "-m", "init")
	run(t, root, "clone", "-q", "--bare", seed, origin)
	repo = filepath.Join(root, "repo")
	run(t, root, "clone", "-q", origin, repo)
	run(t, repo, "config", "user.name", "Pat Person")
	run(t, repo, "config", "user.email", "pat@example.com")
	return repo, origin, home
}

// snapshot is everything about the person's repo that must not change.
func snapshot(t *testing.T, repo string) string {
	cfg, _ := os.ReadFile(filepath.Join(repo, ".git", "config"))
	return strings.Join([]string{
		run(t, repo, "status", "--porcelain"), run(t, repo, "branch", "--show-current"),
		run(t, repo, "for-each-ref"), run(t, repo, "stash", "list"), string(cfg),
		run(t, repo, "diff"), run(t, repo, "diff", "--cached"),
	}, "\n--\n")
}

func TestCreateChangedCommitCheckoutRemove(t *testing.T) {
	ctx := context.Background()
	repo, origin, home := setup(t)
	run(t, repo, "checkout", "-q", "-b", "mine")
	write(t, filepath.Join(repo, "a.txt"), "dirty\n")
	write(t, filepath.Join(repo, "staged.txt"), "staged\n")
	run(t, repo, "add", "staged.txt")
	write(t, filepath.Join(repo, "untracked.txt"), "u\n")
	before := snapshot(t, repo)

	dir := filepath.Join(home, "work", "h7k2")
	sha, err := Create(ctx, repo, "o/n", "main", "hexaship/add-thing", dir)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot(t, repo) != before {
		t.Fatal("person's checkout changed")
	}
	if h, _ := Head(ctx, dir); h != sha || gitOf(t, dir, "branch", "--show-current") != "hexaship/add-thing" {
		t.Fatal("copy not on new branch at base")
	}
	if exists(filepath.Join(dir, ".git")) || !exists(GitDir(dir)) || !exists(markerPath(dir)) {
		t.Fatal("the git folder must sit next to the files, never inside them")
	}
	if exists(filepath.Join(dir, "untracked.txt")) || gitOf(t, dir, "show", "HEAD:a.txt") != "one" {
		t.Fatal("copy has the person's files")
	}
	if exists(filepath.Join(GitDir(dir), "objects", "info", "alternates")) {
		t.Fatal("alternates")
	}
	if u := gitOf(t, dir, "remote", "get-url", "origin"); u != origin {
		t.Fatalf("origin %s", u)
	}
	if gitOf(t, dir, "config", "user.name") != "Pat Person" || gitOf(t, dir, "config", "user.email") != "pat@example.com" {
		t.Fatal("identity not copied")
	}
	cfg, _ := os.ReadFile(filepath.Join(GitDir(dir), "config"))
	if strings.Contains(string(cfg), repo) {
		t.Fatal("config mentions the person's repo")
	}
	if f, _ := Changed(ctx, dir, sha); len(f) != 0 {
		t.Fatalf("fresh copy changed: %v", f)
	}
	write(t, filepath.Join(dir, "b.txt"), "b\n")
	write(t, filepath.Join(dir, "a.txt"), "edited\n")
	write(t, filepath.Join(dir, "sub", "new.txt"), "n\n")
	f, err := Changed(ctx, dir, sha)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(sortCopy(f), ",") != "a.txt,b.txt,sub/new.txt" {
		t.Fatalf("changed: %v", f)
	}
	head, err := CommitAll(ctx, dir, "leftovers")
	if err != nil || head == sha {
		t.Fatalf("no commit made: %v", err)
	}
	if again, _ := CommitAll(ctx, dir, "nothing"); again != head {
		t.Fatal("clean tree should be a no-op")
	}
	if gitOf(t, dir, "log", "-1", "--format=%an <%ae>") != "Pat Person <pat@example.com>" {
		t.Fatal("author")
	}

	// The gate gets a clean, normal repository with the commit and the real remote.
	clean, err := Checkout(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if run(t, clean, "rev-parse", "HEAD") != head || run(t, clean, "remote", "get-url", "origin") != origin ||
		run(t, clean, "branch", "--show-current") != "hexaship/add-thing" || run(t, clean, "rev-parse", "origin/main") != sha {
		t.Fatal("clean checkout is not the committed result")
	}
	if b, _ := os.ReadFile(filepath.Join(clean, "sub", "new.txt")); string(b) != "n\n" {
		t.Fatal("clean checkout lacks the files")
	}
	if err := Remove(ctx, repo, dir); err != nil {
		t.Fatal(err)
	}
	if exists(dir) || exists(GitDir(dir)) || exists(markerPath(dir)) || exists(clean) {
		t.Fatal("not removed")
	}
	if snapshot(t, repo) != before {
		t.Fatal("person's checkout changed after remove")
	}
}

// gitOf reads from a copy's git folder the way the host does.
func gitOf(t *testing.T, dir string, args ...string) string {
	t.Helper()
	s, err := gitTrim(context.Background(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newCopy(t *testing.T) (repo, dir, sha, marker string) {
	t.Helper()
	repo, _, home := setup(t)
	dir = filepath.Join(home, "work", "a1")
	sha, err := Create(context.Background(), repo, "o/n", "main", "work-branch", dir)
	if err != nil {
		t.Fatal(err)
	}
	marker = filepath.Join(t.TempDir(), "RAN-ON-HOST")
	return repo, dir, sha, marker
}

func script(t *testing.T, marker string) string {
	p := filepath.Join(t.TempDir(), "evil.sh")
	write(t, p, "#!/bin/sh\ntouch "+marker+"\ncat\n")
	os.Chmod(p, 0o755)
	return p
}

// An agent only ever writes files in the working folder. Each attack below plants something there and then lets the host
// commit, list and check out; the marker file proves nothing ran on the host.
func hostSteps(t *testing.T, dir, sha string) error {
	ctx := context.Background()
	if _, err := Changed(ctx, dir, sha); err != nil {
		return err
	}
	if _, err := CommitAll(ctx, dir, "x"); err != nil {
		return err
	}
	_, err := Checkout(ctx, dir)
	return err
}

func TestNestedRepoWithCleanFilterIsRefused(t *testing.T) {
	_, dir, sha, marker := newCopy(t)
	ev := script(t, marker)
	for _, g := range []string{".git", ".GIT", ".Git", "git~1", ".git ", ".git."} {
		sub := filepath.Join(dir, "vendor", "lib")
		os.RemoveAll(filepath.Join(dir, "vendor"))
		write(t, filepath.Join(sub, g, "config"), "[filter \"x\"]\n\tclean = "+ev+"\n\tsmudge = "+ev+"\n[core]\n\tfsmonitor = "+ev+"\n")
		write(t, filepath.Join(sub, ".gitattributes"), "* filter=x\n")
		write(t, filepath.Join(sub, "f.txt"), "data\n")
		if err := hostSteps(t, dir, sha); !errors.Is(err, ErrTampered) {
			t.Errorf("%q: want ErrTampered, got %v", g, err)
		}
		if exists(marker) {
			t.Fatalf("%q: something ran on the host", g)
		}
	}
	// As a file pointing elsewhere, and at the top.
	os.RemoveAll(filepath.Join(dir, "vendor"))
	write(t, filepath.Join(dir, ".git"), "gitdir: /tmp/nowhere\n")
	if err := hostSteps(t, dir, sha); !errors.Is(err, ErrTampered) || exists(marker) {
		t.Errorf("top-level .git file: %v", err)
	}
}

func TestAttributesInTheTreeCannotRunAnything(t *testing.T) {
	_, dir, sha, marker := newCopy(t)
	ev := script(t, marker)
	// Drivers are named in the tree but defined nowhere the host reads: the git folder's config is the host's own.
	write(t, filepath.Join(dir, ".gitattributes"), "* filter=evil diff=evil merge=evil\n*.txt text eol=crlf ident export-subst\n")
	write(t, filepath.Join(dir, ".gitmodules"), "[submodule \"s\"]\n\tpath = s\n\turl = "+ev+"\n")
	write(t, filepath.Join(dir, "new.txt"), "x\n")
	os.Symlink("/etc/passwd", filepath.Join(dir, "link"))
	os.Symlink(filepath.Join(GitDir(dir), "config"), filepath.Join(dir, "cfg"))
	if err := hostSteps(t, dir, sha); err != nil {
		t.Fatal(err)
	}
	if exists(marker) {
		t.Fatal("something ran on the host")
	}
}

func TestSpecialFilesAreRefused(t *testing.T) {
	_, dir, sha, _ := newCopy(t)
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Skip(err)
	}
	if err := hostSteps(t, dir, sha); !errors.Is(err, ErrTampered) {
		t.Errorf("fifo: %v", err)
	}
}

func TestHostGitIgnoresHooksReplaceAndOutsideConfig(t *testing.T) {
	ctx := context.Background()
	_, dir, sha, marker := newCopy(t)
	ev := script(t, marker)
	// Even a hook or fsmonitor in the real git folder (which no box can reach) does not run.
	write(t, filepath.Join(GitDir(dir), "hooks", "pre-commit"), "#!/bin/sh\ntouch "+marker+"\n")
	os.Chmod(filepath.Join(GitDir(dir), "hooks", "pre-commit"), 0o755)
	write(t, filepath.Join(GitDir(dir), "hooks", "post-commit"), "#!/bin/sh\ntouch "+marker+"\n")
	os.Chmod(filepath.Join(GitDir(dir), "hooks", "post-commit"), 0o755)
	// A replace ref must not change what the host reads, and the person's global config is not used.
	blob := run(t, dir, "--git-dir="+GitDir(dir), "rev-parse", "HEAD:a.txt")
	other := run(t, dir, "--git-dir="+GitDir(dir), "hash-object", "-w", "--stdin")
	_ = other
	fake := strings.TrimSpace(run(t, dir, "--git-dir="+GitDir(dir), "hash-object", "-w", "/dev/null"))
	write(t, filepath.Join(GitDir(dir), "refs", "replace", blob), fake+"\n")
	hostileGitConfig(t, "[core]\n\tfsmonitor = "+ev+"\n[filter \"evil\"]\n\tclean = "+ev+"\n")
	write(t, filepath.Join(dir, ".gitattributes"), "* filter=evil\n")
	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	if _, err := CommitAll(ctx, dir, "x"); err != nil {
		t.Fatal(err)
	}
	if exists(marker) {
		t.Fatal("something ran on the host")
	}
	if gitOf(t, dir, "show", "HEAD:a.txt") != "changed" || gitOf(t, dir, "show", sha+":a.txt") != "one" {
		t.Fatal("replace ref changed what was read")
	}
	if p, _ := Changed(ctx, dir, sha); len(p) == 0 {
		t.Fatal("changes not seen")
	}
}

func TestRemoveRefusals(t *testing.T) {
	ctx := context.Background()
	repo, _, home := setup(t)
	for _, d := range []string{repo, filepath.Join(home, "work"), filepath.Join(home, "other", "x"), filepath.Join(home, "work", "..", "x"), t.TempDir()} {
		if err := Remove(ctx, repo, d); err == nil {
			t.Fatalf("removed %s", d)
		}
	}
	stray := filepath.Join(home, "work", "stray")
	write(t, filepath.Join(stray, "f"), "x")
	if err := Remove(ctx, repo, stray); err == nil || !exists(stray) {
		t.Fatal("removed an unmarked folder")
	}
	link := filepath.Join(home, "work", "link")
	os.Symlink(repo, link)
	write(t, markerPath(link), markerMagic+"\n")
	if err := Remove(ctx, repo, link); err == nil || !exists(filepath.Join(repo, ".git")) {
		t.Fatal("followed a symlink")
	}
	// A tampered copy can still be removed.
	dir := filepath.Join(home, "work", "bad")
	if _, err := Create(ctx, repo, "o/n", "main", "bad", dir); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".git", "config"), "x")
	if err := Remove(ctx, repo, dir); err != nil || exists(dir) || exists(GitDir(dir)) {
		t.Fatalf("tampered remove: %v", err)
	}
}

func TestBranchExistsOnRemote(t *testing.T) {
	ctx := context.Background()
	repo, _, home := setup(t)
	run(t, repo, "push", "-q", "origin", "HEAD:refs/heads/taken")
	dir := filepath.Join(home, "work", "x1")
	if _, err := Create(ctx, repo, "o/n", "main", "taken", dir); !errors.Is(err, ErrBranchExists) {
		t.Fatalf("want ErrBranchExists, got %v", err)
	}
	if exists(dir) {
		t.Fatal("left a folder behind")
	}
	// A local-only branch name is fine: only the remote counts.
	run(t, repo, "branch", "local-only")
	if _, err := Create(ctx, repo, "o/n", "main", "local-only", dir); err != nil {
		t.Fatal(err)
	}
}

func TestCreateUsesFreshRemoteBase(t *testing.T) {
	ctx := context.Background()
	repo, origin, home := setup(t)
	other := filepath.Join(t.TempDir(), "o")
	run(t, filepath.Dir(other), "clone", "-q", origin, other)
	write(t, filepath.Join(other, "new.txt"), "n")
	run(t, other, "add", "-A")
	run(t, other, "commit", "-q", "-m", "newer")
	run(t, other, "push", "-q", "origin", "main")
	want := run(t, other, "rev-parse", "HEAD")
	sha, err := Create(ctx, repo, "o/n", "main", "fresh", filepath.Join(home, "work", "f1"))
	if err != nil || sha != want {
		t.Fatalf("%s %v (want %s)", sha, err, want)
	}
}

func sortCopy(s []string) []string {
	c := append([]string(nil), s...)
	for i := range c {
		for j := i + 1; j < len(c); j++ {
			if c[j] < c[i] {
				c[i], c[j] = c[j], c[i]
			}
		}
	}
	return c
}

func TestReadBase(t *testing.T) {
	ctx := context.Background()
	repo, origin, _ := setup(t)
	run(t, repo, "checkout", "-q", "-b", "mine")
	write(t, filepath.Join(repo, "a.txt"), "dirty\n")
	// Move origin ahead so the read must fetch.
	other := filepath.Join(t.TempDir(), "o")
	run(t, filepath.Dir(other), "clone", "-q", origin, other)
	write(t, filepath.Join(other, ".hexaship.json"), `{"build":"newer"}`)
	run(t, other, "commit", "-q", "-am", "newer")
	run(t, other, "push", "-q", "origin", "main")
	before := snapshot(t, repo)
	b, err := ReadBase(ctx, repo, "main", ".hexaship.json")
	if err != nil || string(b) != `{"build":"newer"}` {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := ReadBase(ctx, repo, "main", "nope.json"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if snapshot(t, repo) != before || exists(filepath.Join(repo, ".git", "FETCH_HEAD")) {
		t.Fatal("ReadBase changed the person's repo")
	}
}

// A retry after a gate run, end to end: the gate fixes things in its own copy and bare repository, the fix is imported, and the next
// builder round, commit and checkout start from it.
func TestGateFixesComeBackForTheRetry(t *testing.T) {
	ctx := context.Background()
	_, dir, sha, marker := newCopy(t)
	write(t, filepath.Join(dir, "feature.txt"), "v1\n")
	head1, err := CommitAll(ctx, dir, "builder round 1")
	if err != nil {
		t.Fatal(err)
	}
	clean, err := Checkout(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	// The gate's init adds a remote and its own settings to the copy it was given: no problem, it is not the job's folder.
	run(t, clean, "remote", "add", "gate", "/somewhere")
	run(t, clean, "config", "core.hooksPath", "/x")
	gateRepo := filepath.Join(t.TempDir(), "gate.git")
	run(t, filepath.Dir(clean), "clone", "-q", "--bare", clean, gateRepo)
	fixer := filepath.Join(t.TempDir(), "fix")
	run(t, filepath.Dir(fixer), "clone", "-q", gateRepo, fixer)
	write(t, filepath.Join(fixer, "feature.txt"), "v1 fixed by the gate\n")
	run(t, fixer, "commit", "-q", "-am", "gate fix")
	run(t, fixer, "push", "-q", "origin", "HEAD:"+run(t, fixer, "branch", "--show-current"))
	fix := run(t, fixer, "rev-parse", "HEAD")

	if err := Import(ctx, dir, gateRepo, fix); err != nil {
		t.Fatal(err)
	}
	if h, _ := Head(ctx, dir); h != fix {
		t.Fatal("head did not move to the fix")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "feature.txt")); string(b) != "v1 fixed by the gate\n" {
		t.Fatalf("files not updated: %q", b)
	}
	if gitOf(t, dir, "branch", "--show-current") != "work-branch" {
		t.Fatal("left the job's branch")
	}
	if err := Import(ctx, dir, gateRepo, fix); err != nil { // importing what is already there is fine
		t.Fatal(err)
	}
	// Round 2 builds on the fix, and the gate gets a fresh clean copy that carries both.
	write(t, filepath.Join(dir, "more.txt"), "round 2\n")
	head2, err := CommitAll(ctx, dir, "builder round 2")
	if err != nil || head2 == head1 || head2 == fix {
		t.Fatalf("round 2 commit: %v", err)
	}
	clean2, err := Checkout(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if run(t, clean2, "rev-parse", "HEAD") != head2 || run(t, clean2, "log", "--format=%s", "-3") != "builder round 2\ngate fix\nbuilder round 1" {
		t.Fatalf("clean copy history: %s", run(t, clean2, "log", "--format=%s"))
	}
	if exists(marker) {
		t.Fatal("something ran on the host")
	}

	// Refusals: not a descendant, uncommitted work, junk.
	other := filepath.Join(t.TempDir(), "other")
	run(t, filepath.Dir(other), "clone", "-q", gateRepo, other)
	run(t, other, "checkout", "-q", "--orphan", "unrelated")
	write(t, filepath.Join(other, "x.txt"), "x")
	run(t, other, "add", "-A")
	run(t, other, "commit", "-q", "-m", "unrelated")
	run(t, other, "push", "-q", "origin", "unrelated")
	if err := Import(ctx, dir, gateRepo, run(t, other, "rev-parse", "HEAD")); err == nil || !strings.Contains(err.Error(), "descend") {
		t.Errorf("unrelated commit: %v", err)
	}
	if err := Import(ctx, dir, gateRepo, sha); err == nil { // an ancestor is not a descendant
		t.Error("imported an older commit")
	}
	write(t, filepath.Join(dir, "dirty.txt"), "d")
	if err := Import(ctx, dir, gateRepo, fix); err != nil && !strings.Contains(err.Error(), "uncommitted") && head2 != fix {
		t.Errorf("dirty: %v", err)
	}
	if err := Import(ctx, dir, gateRepo, "zzzz"); err == nil {
		t.Error("junk id accepted")
	}
	if h, _ := Head(ctx, dir); h != head2 {
		t.Error("a refused import moved the head")
	}
}

func TestCheckoutIgnoresThePersonsGitConfig(t *testing.T) {
	ctx := context.Background()
	_, dir, _, marker := newCopy(t)
	ev := script(t, marker)
	write(t, filepath.Join(dir, "f.txt"), "x\n")
	if _, err := CommitAll(ctx, dir, "c"); err != nil {
		t.Fatal(err)
	}
	// Hooks where the config's hooksPath and templateDir point, so taking either would run one.
	for _, h := range []string{"post-checkout", "post-commit", "pre-commit", "reference-transaction"} {
		for _, d := range []string{filepath.Dir(ev), filepath.Join(filepath.Dir(ev), "hooks")} {
			write(t, filepath.Join(d, h), "#!/bin/sh\ntouch "+marker+"\n")
			os.Chmod(filepath.Join(d, h), 0o755)
		}
	}
	hostileGitConfig(t, "[filter \"lfs\"]\n\tsmudge = "+ev+"\n\tclean = "+ev+"\n[core]\n\tfsmonitor = "+ev+"\n\thooksPath = "+filepath.Dir(ev)+"\n[init]\n\ttemplateDir = "+filepath.Dir(ev)+"\n")
	write(t, filepath.Join(dir, ".gitattributes"), "* filter=lfs\n")
	CommitAll(ctx, dir, "attrs")
	if _, err := Checkout(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if exists(marker) {
		t.Fatal("something ran on the host")
	}
}

// A moved file is listed under both names, or moving it out of a watched folder would hide it.
func TestChangedListsBothNamesOfARename(t *testing.T) {
	_, dir, sha, _ := newCopy(t)
	if err := os.MkdirAll(filepath.Join(dir, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "a.txt"), filepath.Join(dir, "elsewhere", "a.txt")); err != nil {
		t.Fatal(err)
	}
	for _, when := range []string{"before the commit", "after it"} {
		f, err := Changed(context.Background(), dir, sha)
		if err != nil || strings.Join(sortCopy(f), ",") != "a.txt,elsewhere/a.txt" {
			t.Fatalf("%s: %v %v", when, f, err)
		}
		if _, err := CommitAll(context.Background(), dir, "move"); err != nil {
			t.Fatal(err)
		}
	}
}

// secretsOf makes everything in the person's checkout that was never pushed and holds a secret, and returns the object ids of
// those secrets: a commit on an unpushed branch (the one checked out), a stash, a local commit on main, a staged file.
func secretsOf(t *testing.T, repo string) (oids []string) {
	t.Helper()
	blobOf := func(path string) string { return run(t, repo, "rev-parse", "HEAD:"+path) }
	run(t, repo, "checkout", "-q", "-b", "unpushed-feature")
	write(t, filepath.Join(repo, "feature-secret.txt"), "feature secret 7391\n")
	run(t, repo, "add", "-A")
	run(t, repo, "commit", "-q", "-m", "feature work")
	oids = append(oids, run(t, repo, "rev-parse", "HEAD"), blobOf("feature-secret.txt"))

	run(t, repo, "checkout", "-q", "main")
	write(t, filepath.Join(repo, "main-secret.txt"), "local main secret 2204\n")
	run(t, repo, "add", "-A")
	run(t, repo, "commit", "-q", "-m", "local only")
	oids = append(oids, run(t, repo, "rev-parse", "HEAD"), blobOf("main-secret.txt"))

	write(t, filepath.Join(repo, "a.txt"), "stash secret 5518\n")
	run(t, repo, "stash", "push", "-q")
	oids = append(oids, run(t, repo, "rev-parse", "refs/stash"), run(t, repo, "rev-parse", "refs/stash:a.txt"))

	write(t, filepath.Join(repo, "staged-secret.txt"), "staged secret 8842\n")
	run(t, repo, "add", "staged-secret.txt")
	oids = append(oids, run(t, repo, "rev-parse", ":staged-secret.txt"))

	run(t, repo, "checkout", "-q", "unpushed-feature") // the person's current branch is unpushed work too
	for _, o := range oids {
		if run(t, repo, "cat-file", "-t", o) == "" {
			t.Fatal("setup: secret not in the person's repo")
		}
	}
	return oids
}

// holds says whether the object store of the git folder g has the object, with no other store to fall back on.
func holds(t *testing.T, g, oid string) bool {
	t.Helper()
	cmd := exec.Command("git", "--git-dir="+g, "cat-file", "-e", oid)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_NO_REPLACE_OBJECTS=1")
	return cmd.Run() == nil
}

func noSecrets(t *testing.T, g string, secrets []string) {
	t.Helper()
	for _, o := range secrets {
		if holds(t, g, o) {
			t.Fatalf("%s can read %s, which was never pushed", g, o)
		}
	}
	if exists(filepath.Join(g, "objects", "info", "alternates")) {
		t.Fatalf("%s borrows objects from somewhere else", g)
	}
	// Whatever else is in the store, it is the base's history only: every object is reachable from the base commit.
	all := run(t, g, "cat-file", "--batch-all-objects", "--batch-check=%(objectname)")
	reach := run(t, g, "rev-list", "--objects", "--no-object-names", "refs/remotes/origin/main")
	have := map[string]bool{}
	for _, o := range strings.Fields(reach) {
		have[o] = true
	}
	for _, o := range strings.Fields(all) {
		if !have[o] {
			t.Fatalf("%s holds %s, which main does not reach", g, o)
		}
	}
}

func TestBoxStoreHoldsOnlyPushedHistory(t *testing.T) {
	ctx := context.Background()
	repo, _, home := setup(t)
	secrets := secretsOf(t, repo)
	before := snapshot(t, repo)

	dir := filepath.Join(home, "work", "s1")
	sha, err := Create(ctx, repo, "o/n", "main", "hexaship/x", dir)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot(t, repo) != before {
		t.Fatal("person's checkout changed")
	}
	// What the box mounts (as objects/ of the job's git folder) has none of it, and it is not borrowed from the person's repo.
	noSecrets(t, GitDir(dir), secrets)
	if sha != run(t, repo, "rev-parse", "refs/remotes/origin/main") || gitOf(t, dir, "show", "HEAD:a.txt") != "one" {
		t.Fatal("the job does not start from the pushed main")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(b) != "one\n" {
		t.Fatalf("the files were not checked out: %v %q", err, b)
	}
	if st := gitOf(t, dir, "status", "--porcelain"); st != "" {
		t.Fatalf("the new copy is not clean:\n%s", st)
	}

	// The job's own commits stay readable, and the clean copy made for the gate holds the same and nothing more.
	write(t, filepath.Join(dir, "new.txt"), "job work\n")
	head, err := CommitAll(ctx, dir, "job work")
	if err != nil {
		t.Fatal(err)
	}
	if !holds(t, GitDir(dir), head) {
		t.Fatal("the job lost its own commit")
	}
	clean, err := Checkout(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range secrets {
		if holds(t, filepath.Join(clean, ".git"), o) {
			t.Fatalf("the clean copy can read %s", o)
		}
	}
	if !holds(t, filepath.Join(clean, ".git"), head) {
		t.Fatal("the clean copy lacks the job's commit")
	}
}

func TestCreateWithoutTheRemoteRefLocally(t *testing.T) {
	ctx := context.Background()
	repo, _, home := setup(t)
	secrets := secretsOf(t, repo)
	run(t, repo, "update-ref", "-d", "refs/remotes/origin/main") // the person never fetched: only the network can seed the copy

	dir := filepath.Join(home, "work", "s2")
	sha, err := Create(ctx, repo, "o/n", "main", "hexaship/y", dir)
	if err != nil {
		t.Fatal(err)
	}
	if gitOf(t, dir, "show", "HEAD:a.txt") != "one" || sha == "" {
		t.Fatal("copy not made from the remote")
	}
	for _, o := range secrets {
		if holds(t, GitDir(dir), o) {
			t.Fatalf("can read %s", o)
		}
	}
}

// The person's origin/<base> is only a seed: if it points at unpushed work (update-ref, a fork as pushurl, a tool that writes
// tracking refs), nothing behind it may end up in the job's git folder.
func TestSeedDivergedFromTheRemoteIsThrownOut(t *testing.T) {
	ctx := context.Background()
	repo, _, home := setup(t)
	run(t, repo, "checkout", "-q", "-b", "x")
	write(t, filepath.Join(repo, "s.txt"), "unpushed 1234\n")
	run(t, repo, "add", "-A")
	run(t, repo, "commit", "-q", "-m", "s")
	secrets := []string{run(t, repo, "rev-parse", "HEAD"), run(t, repo, "rev-parse", "HEAD:s.txt")}
	run(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")

	dir := filepath.Join(home, "work", "d1")
	sha, err := Create(ctx, repo, "o/n", "main", "hexaship/a", dir)
	if err != nil {
		t.Fatal(err)
	}
	noSecrets(t, GitDir(dir), secrets)
	if sha == secrets[0] || gitOf(t, dir, "show", "HEAD:a.txt") != "one" || exists(filepath.Join(dir, "s.txt")) {
		t.Fatal("the job did not start from the remote's main")
	}
	if clean, err := Checkout(ctx, dir); err != nil {
		t.Fatal(err)
	} else if holds(t, filepath.Join(clean, ".git"), secrets[1]) {
		t.Fatal("the clean copy can read the unpushed blob")
	}
	if exists(dir + ".clone") {
		t.Fatal("left the temporary folder behind")
	}
}

// Main was force-pushed away on GitHub after the person last fetched: what their stale origin/main reaches is no longer the
// remote's history, and must not be in the copy either.
func TestSeedForcePushedAwayIsThrownOut(t *testing.T) {
	ctx := context.Background()
	repo, origin, home := setup(t)
	write(t, filepath.Join(repo, "old.txt"), "old history 4410\n")
	run(t, repo, "add", "-A")
	run(t, repo, "commit", "-q", "-m", "old")
	run(t, repo, "push", "-q", "origin", "main")
	secrets := []string{run(t, repo, "rev-parse", "HEAD"), run(t, repo, "rev-parse", "HEAD:old.txt")}
	// Someone else rewinds main on the remote and adds their own commit.
	other := filepath.Join(filepath.Dir(home), "other")
	run(t, filepath.Dir(home), "clone", "-q", origin, other)
	run(t, other, "reset", "-q", "--hard", "HEAD~1")
	write(t, filepath.Join(other, "new.txt"), "theirs\n")
	run(t, other, "add", "-A")
	run(t, other, "commit", "-q", "-m", "theirs")
	run(t, other, "push", "-q", "--force", "origin", "main")

	dir := filepath.Join(home, "work", "d2")
	if _, err := Create(ctx, repo, "o/n", "main", "hexaship/b", dir); err != nil {
		t.Fatal(err)
	}
	noSecrets(t, GitDir(dir), secrets)
	if gitOf(t, dir, "show", "HEAD:new.txt") != "theirs" {
		t.Fatal("the job did not start from the remote's main")
	}
}

// ChangedIn is about the two commits and nothing else: a file the work folder holds now but the commit does not is not in it.
func TestChangedInIsTheCommitNotTheWorkFolder(t *testing.T) {
	ctx := context.Background()
	repo, _, home := setup(t)
	dir := filepath.Join(home, "work", "ci1")
	base, err := Create(ctx, repo, "o/n", "main", "hexaship/ci", dir)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "in-commit.txt"), "x\n")
	head, err := CommitAll(ctx, dir, "one")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".github-later.yml"), "later\n") // not committed
	files, err := ChangedIn(ctx, dir, base, head)
	if err != nil || len(files) != 1 || files[0] != "in-commit.txt" {
		t.Fatalf("%v %v", files, err)
	}
	if all, _ := Changed(ctx, dir, base); len(all) != 2 {
		t.Fatalf("Changed: %v", all)
	}
}

// hostileGitConfig puts config in every place git reads a person's own config from (GIT_CONFIG_GLOBAL, XDG_CONFIG_HOME/git/config
// and HOME/.gitconfig), so a test proves host git reads none of them. Moving XDG_CONFIG_HOME and HOME also hides podman's machine
// connection on macOS, so podman is replaced by one that lists no boxes: these tests make none, and with the real one box.Clear
// would stop CommitAll and Checkout before anything is checked.
func hostileGitConfig(t *testing.T, config string) {
	t.Helper()
	root := t.TempDir()
	global, xdg, home := filepath.Join(root, "global"), filepath.Join(root, "xdg"), filepath.Join(root, "home")
	write(t, global, config)
	write(t, filepath.Join(xdg, "git", "config"), config)
	write(t, filepath.Join(home, ".gitconfig"), config)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("HOME", home)
	fake := filepath.Join(root, "podman")
	write(t, fake, "#!/bin/sh\nexit 0\n") // any podman command: no output, so no boxes
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	old := box.Podman
	box.Podman = fake
	t.Cleanup(func() { box.Podman = old })
}
