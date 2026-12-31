package gittest_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/gittest"
)

// git runs git with the process environment, as the fixtures in the other
// test packages do.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// makeRepo is "the repository the tests are run from": one commit, one branch.
func makeRepo(t *testing.T) string {
	t.Helper()
	a := filepath.Join(t.TempDir(), "a")
	if err := os.MkdirAll(a, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, a, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(a, "f.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, a, "add", "-A")
	git(t, a, "commit", "-q", "-m", "init")
	return a
}

// snapshot is every file that makes up a repository's identity: config, HEAD,
// index and all refs (loose and packed).
func snapshot(t *testing.T, a string) map[string]string {
	t.Helper()
	g := filepath.Join(a, ".git")
	snap := map[string]string{}
	for _, name := range []string{"config", "HEAD", "index", "packed-refs"} {
		if b, err := os.ReadFile(filepath.Join(g, name)); err == nil {
			snap[name] = string(b)
		}
	}
	err := filepath.WalkDir(filepath.Join(g, "refs"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(g, p)
		snap[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func sameSnapshot(t *testing.T, before, after map[string]string) {
	t.Helper()
	var keys []string
	for k := range before {
		keys = append(keys, k)
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if before[k] != after[k] {
			t.Errorf("repository A changed: %s\nbefore: %q\nafter:  %q", k, before[k], after[k])
		}
	}
}

// incident does what the fixture in the incident did: make a repository B,
// mark it bare, and write objects and refs into it.
func incident(t *testing.T, env []string) (b string) {
	t.Helper()
	b = filepath.Join(t.TempDir(), "b")
	if err := os.MkdirAll(b, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(stdin string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = b
		cmd.Env = append(env, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("", "init", "-q", "-b", "main")
	run("", "config", "core.bare", "true")
	blob := run("one\n", "hash-object", "-w", "--stdin")
	tree := run("100644 blob "+blob+"\tf.txt\n", "mktree")
	c := run("init\n", "commit-tree", tree)
	run("", "update-ref", "refs/heads/main", c)
	run("", "update-ref", "refs/heads/other", c)
	run("", "update-ref", "refs/tags/v1", c)
	return b
}

func pointAt(t *testing.T, a string) []string {
	t.Helper()
	g := filepath.Join(a, ".git")
	vars := []string{"GIT_DIR=" + g, "GIT_WORK_TREE=" + a, "GIT_INDEX_FILE=" + filepath.Join(g, "index")}
	return vars
}

func setenvAll(t *testing.T, kvs []string) {
	t.Helper()
	for _, kv := range kvs {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
}

// The fixture really does reach A when nothing isolates it, so the proof below
// is not passing for lack of trying.
func TestIncidentFixtureReachesTheRepoWithoutIsolation(t *testing.T) {
	a := makeRepo(t)
	before := snapshot(t, a)
	incident(t, append(os.Environ(), pointAt(t, a)...))
	if after := snapshot(t, a); after["config"] == before["config"] {
		t.Fatal("control: the fixture did not touch A with GIT_DIR set, so the proof would prove nothing")
	}
}

func TestIsolateKeepsFixturesOffTheRepoTheyRunFrom(t *testing.T) {
	a := makeRepo(t)
	before := snapshot(t, a)

	setenvAll(t, pointAt(t, a))
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.bare=true'")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.bare")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	t.Setenv("GIT_CONFIG_GLOBAL", "/nonexistent")
	gittest.Isolate()

	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0"} {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s still set to %q", k, v)
		}
	}
	if got := os.Getenv("GIT_CONFIG_GLOBAL"); got != "/dev/null" {
		t.Errorf("GIT_CONFIG_GLOBAL = %q, want /dev/null", got)
	}

	b := incident(t, os.Environ())
	if got := git(t, b, "config", "--local", "core.bare"); got != "true" {
		t.Fatalf("fixture did not run in B: core.bare = %q", got)
	}
	if got := git(t, b, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main\nrefs/heads/other\nrefs/tags/v1" {
		t.Fatalf("B refs = %q", got)
	}
	sameSnapshot(t, before, snapshot(t, a))
}

func TestEnvDropsRepoVarsAndKeepsTheRest(t *testing.T) {
	t.Setenv("GIT_DIR", "/x")
	t.Setenv("GIT_CONFIG_KEY_3", "k")
	t.Setenv("GIT_CONFIG_GLOBAL", "/home/me/.gitconfig")
	t.Setenv("HEXASHIP_KEEP", "1")
	env := gittest.Env("GIT_AUTHOR_NAME=t")
	has := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		has[k] = v
	}
	if _, ok := has["GIT_DIR"]; ok {
		t.Error("GIT_DIR kept")
	}
	if _, ok := has["GIT_CONFIG_KEY_3"]; ok {
		t.Error("GIT_CONFIG_KEY_3 kept")
	}
	if has["GIT_CONFIG_GLOBAL"] != "/dev/null" || has["HEXASHIP_KEEP"] != "1" || has["GIT_AUTHOR_NAME"] != "t" {
		t.Errorf("unexpected env: %v", has)
	}
	if os.Getenv("GIT_DIR") != "/x" {
		t.Error("Env must not change the process environment")
	}
}

// End to end: run a real git-heavy package's tests as git runs them under
// `git rebase -x`, with the repository variables pointed at A.
func TestPackageTestsLeaveTheRepoTheyRunFromAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test as a subprocess")
	}
	a := makeRepo(t)
	before := snapshot(t, a)

	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go on PATH")
	}
	cmd := exec.Command(gobin, "test", "-count=1", "-p", "1", "-run", "^(TestCreateChangedCommitCheckoutRemove|TestCreateUsesFreshRemoteBase)$", "./internal/work/")
	cmd.Dir = moduleRoot(t)
	cmd.Env = append(os.Environ(), pointAt(t, a)...)
	out, runErr := cmd.CombinedOutput()
	// Report both: whether A changed matters more than whether the inner run passed.
	after := snapshot(t, a)
	if runErr != nil {
		t.Errorf("go test: %v\n%s", runErr, out)
	}
	sameSnapshot(t, before, after)
}
