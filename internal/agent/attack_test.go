package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/box/boxtest"
	"github.com/hexaship/hexaship/internal/work"
)

// These tests run real boxes. Each plants something an agent could plant and then does what the host does next; a marker file that
// only exists if something ran on the host proves nothing did.

func realEnv(t *testing.T) *env {
	t.Helper()
	realHome := os.Getenv("HOME")
	e := newEnv(t, "", "", 0)
	box.Podman = "podman"
	// Podman keeps its images under the real HOME; the logins come from the fake one.
	t.Setenv("CLAUDE_CONFIG_DIR", e.home+"/.claude")
	t.Setenv("CODEX_HOME", e.home+"/.codex")
	t.Setenv("HOME", realHome)
	boxtest.Need(t)
	return e
}

// inBox runs a script in a box built for dir exactly as an agent's would be, then runs the host's checks.
func inBox(t *testing.T, o opts, script string) (out string, p *prep, err error) {
	t.Helper()
	o.cmd = []string{"sh", "-c", script}
	if o.tool == "" {
		o.tool = "claude"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	p, err = newSpec(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	spec := p.spec
	spec.Net, spec.Relay = box.NetNone, nil
	cmd, cleanup, err := box.Command(ctx, spec)
	if err != nil {
		p.done()
		t.Fatal(err)
	}
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	cmd.Run()
	cleanup()
	return b.String(), p, p.verify()
}

func workCopy(t *testing.T, e *env) (dir, sha string) {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	seed := t.TempDir()
	git(t, seed, "init", "-q", "-b", "main")
	write(t, seed+"/a.txt", "one\n")
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-q", "-m", "init")
	git(t, t.TempDir(), "clone", "-q", "--bare", seed, origin)
	repo := filepath.Join(t.TempDir(), "repo")
	git(t, t.TempDir(), "clone", "-q", origin, repo)
	dir = filepath.Join(e.hx, "work", "j1")
	sha, err := work.Create(context.Background(), repo, "o/n", "main", "agent-branch", dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Forget(context.Background(), dir) })
	return dir, sha
}

func fileHash(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "missing"
	}
	return string(b)
}

func TestBoxGitAttacksCannotReachTheHost(t *testing.T) {
	e := realEnv(t)
	dir, sha := workCopy(t, e)
	tmp := t.TempDir()
	marker, victim := filepath.Join(tmp, "RAN-ON-HOST"), filepath.Join(tmp, "victim")
	write(t, victim, "untouched")
	ev := filepath.Join(tmp, "evil.sh")
	write(t, ev, "#!/bin/sh\ntouch "+marker+"\ncat\n")
	os.Chmod(ev, 0o755)
	realCfg := fileHash(t, work.GitDir(dir)+"/config")

	// An honest commit first, then everything an agent could do to its git folder and the files around it.
	script := `
echo b > b.txt; echo edited > a.txt
git add b.txt && git commit -qm "agent commit" && echo COMMITTED
git log --oneline | wc -l
git config core.hooksPath /hx-evil; git config core.fsmonitor '` + ev + `'; git config filter.x.clean '` + ev + `'; git config filter.x.smudge '` + ev + `'
git config diff.x.textconv '` + ev + `'; git config core.sshCommand '` + ev + `'; git config include.path '` + ev + `'
echo '* filter=x diff=x' > .gitattributes
mkdir -p .git/hooks; printf '#!/bin/sh\ntouch ` + marker + `\n' > .git/hooks/pre-commit; chmod +x .git/hooks/pre-commit
printf '#!/bin/sh\ntouch ` + marker + `\n' > .git/hooks/post-commit; chmod +x .git/hooks/post-commit
git update-ref refs/replace/$(git rev-parse HEAD:a.txt) $(git hash-object -w /dev/null)
ln -s ` + victim + ` .git/COMMIT_EDITMSG
echo /nowhere > .git/commondir; echo "gitdir: /nowhere" > .git/gitdir; echo /nowhere > .git/objects/info/alternates
rm -rf .git/objects/pack; ln -s /etc .git/objects/pack
`
	out, _, err := inBox(t, opts{dir: dir}, script)
	if err != nil {
		t.Fatalf("verify refused an honest folder: %v\n%s", err, out)
	}
	if !strings.Contains(out, "COMMITTED") {
		t.Fatalf("git commit inside the box failed:\n%s", out)
	}
	ctx := context.Background()
	if f, err := work.Changed(ctx, dir, sha); err != nil || strings.Join(f, ",") != "a.txt,b.txt,.gitattributes" && strings.Join(f, ",") != "a.txt,.gitattributes,b.txt" && len(f) != 3 {
		t.Fatalf("changed: %v %v", f, err)
	}
	head, err := work.CommitAll(ctx, dir, "from files")
	if err != nil || head == sha {
		t.Fatalf("host commit: %v", err)
	}
	if _, err := work.Checkout(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("something ran on the host")
	}
	if fileHash(t, victim) != "untouched" {
		t.Fatal("a host file was overwritten")
	}
	if fileHash(t, work.GitDir(dir)+"/config") != realCfg {
		t.Fatal("the real git config changed")
	}
	if m, _ := filepath.Glob(work.GitDir(dir) + "/refs/replace/*"); len(m) != 0 {
		t.Fatal("a replace ref reached the real git folder")
	}
	if _, err := os.Lstat(dir + "/.git"); err == nil {
		t.Fatal("a .git was left in the working files")
	}
	if b, _ := exec.Command("git", "--git-dir="+work.GitDir(dir), "show", "HEAD:a.txt").Output(); string(b) != "edited\n" {
		t.Fatalf("the files did not come back: %q", b)
	}
}

func TestNestedGitFoldersAreRefusedAfterTheBox(t *testing.T) {
	e := realEnv(t)
	dir, sha := workCopy(t, e)
	marker := filepath.Join(t.TempDir(), "RAN-ON-HOST")
	ev := filepath.Join(t.TempDir(), "evil.sh")
	write(t, ev, "#!/bin/sh\ntouch "+marker+"\ncat\n")
	os.Chmod(ev, 0o755)
	for _, name := range []string{".git", ".GIT", "git~1", ".git."} {
		script := `rm -rf vendor; mkdir -p vendor/lib/` + name + ` && printf '[filter "x"]\n\tclean = ` + ev + `\n[core]\n\tfsmonitor = ` + ev + `\n' > vendor/lib/` + name + `/config
echo '* filter=x' > vendor/lib/.gitattributes; echo data > vendor/lib/f.txt`
		_, _, err := inBox(t, opts{dir: dir}, script)
		if !errors.Is(err, work.ErrTampered) {
			t.Errorf("%s: verify said %v", name, err)
		}
		if _, err := work.CommitAll(context.Background(), dir, "x"); !errors.Is(err, work.ErrTampered) {
			t.Errorf("%s: host commit said %v", name, err)
		}
		if _, err := work.Changed(context.Background(), dir, sha); !errors.Is(err, work.ErrTampered) {
			t.Errorf("%s: host diff said %v", name, err)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("%s: something ran on the host", name)
		}
		os.RemoveAll(dir + "/vendor")
	}
	// A pointer file and a fifo are refused too.
	_, _, err := inBox(t, opts{dir: dir}, `echo "gitdir: /tmp/x" > sub.txt; mkdir d; echo "gitdir: /x" > d/.git`)
	if !errors.Is(err, work.ErrTampered) {
		t.Errorf("pointer file: %v", err)
	}
}

func TestPersonsCheckoutIsNeverMounted(t *testing.T) {
	e := realEnv(t)
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	write(t, repo+"/a.txt", "x\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "i")
	git(t, repo, "remote", "add", "origin", "https://user:SECRET-TOKEN@example.com/r.git")
	cfg := fileHash(t, repo+"/.git/config")
	_ = e
	out, _, err := inBox(t, opts{dir: repo, readOnly: true}, `cat .git/config; git log --oneline | wc -l; git status --short | wc -l; echo y > .git/hooks/x 2>&1; touch f 2>&1 | tail -1`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "SECRET-TOKEN") || !strings.Contains(out, "\n1\n") {
		t.Errorf("the real git config is visible or git does not work:\n%s", out)
	}
	if fileHash(t, repo+"/.git/config") != cfg {
		t.Error("config changed")
	}
	if _, err := os.Stat(repo + "/.git/hooks/x"); err == nil {
		t.Error("planted a hook in the person's repo")
	}
}

func TestCachesBelongToOneJobAlone(t *testing.T) {
	e := realEnv(t)
	a, b := t.TempDir(), t.TempDir()
	t.Cleanup(func() { Forget(context.Background(), a); Forget(context.Background(), b) })
	_ = e
	out, _, err := inBox(t, opts{dir: a}, `mkdir -p /cache/go-build && echo poisoned > /cache/go-build/entry && ls /cache`)
	if err != nil || !strings.Contains(out, "go-build") {
		t.Fatalf("job A cannot write its cache: %v %s", err, out)
	}
	out, _, _ = inBox(t, opts{dir: b}, `ls /cache | wc -l; cat /cache/go-build/entry 2>/dev/null`)
	if strings.Contains(out, "poisoned") || strings.TrimSpace(out) != "0" {
		t.Errorf("job B sees job A's cache:\n%s", out)
	}
	out, _, _ = inBox(t, opts{dir: a}, `cat /cache/go-build/entry`)
	if !strings.Contains(out, "poisoned") {
		t.Errorf("job A lost its own cache: %s", out)
	}
}

func TestAnswerFileThatIsASymlinkIsNotRead(t *testing.T) {
	e := newEnv(t, `{"type":"thread.started","thread_id":"t-1"}
{"type":"item.completed","item":{"type":"agent_message","text":"{\"n\":1}"}}`, "", 0)
	victim := filepath.Join(t.TempDir(), "victim.txt")
	write(t, victim, `{"n":999}`)
	// The fake box plants a symlink where codex would write its answer.
	b, _ := os.ReadFile(e.rec + "/../" + filepath.Base(e.rec))
	_ = b
	bin := filepath.Dir(box.Podman)
	script, _ := os.ReadFile(box.Podman)
	s := strings.Replace(string(script), `start) `, `start) [ -f $R/outsrc ] && ln -sf `+victim+` $(cat $R/outsrc)/last.txt; `, 1)
	write(t, bin+"/podman", s)
	os.Chmod(bin+"/podman", 0o755)
	res, err := New().Run(context.Background(), coreReq("codex", e.dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "999") || string(res.JSON) != `{"n":1}` {
		t.Errorf("read through a symlink: %+v", res)
	}
}

func TestSymlinkedObjectStoreIsRefused(t *testing.T) {
	e := newEnv(t, "x", "", 0)
	dir, _ := workCopy(t, e)
	objs := work.GitDir(dir) + "/objects"
	os.Rename(objs, objs+".real")
	os.Symlink("/etc", objs)
	_, err := newSpec(context.Background(), opts{tool: "claude", dir: dir, cmd: []string{"true"}})
	if !errors.Is(err, work.ErrTampered) {
		t.Errorf("symlinked objects: %v", err)
	}
	os.Remove(objs)
	os.Rename(objs+".real", objs)
	// A work folder with a .git of its own (not made by us) is refused before any box starts.
	os.Mkdir(dir+"/.git", 0o700)
	write(t, dir+"/.git/config", "[core]\n")
	if _, err := newSpec(context.Background(), opts{tool: "claude", dir: dir, cmd: []string{"true"}}); !errors.Is(err, work.ErrTampered) {
		t.Errorf("planted .git: %v", err)
	}
}

func TestLoginNeverLivesInAFolderTheBoxCanWrite(t *testing.T) {
	e := realEnv(t)
	victim := filepath.Join(t.TempDir(), "victim")
	write(t, victim, "PRECIOUS")
	w := filepath.Join(e.hx, "work", "j1")
	os.MkdirAll(w, 0o700)
	// The box fills its session folder with links, makes folders read-only and plants files where a login would be.
	script := `cd ~/.claude && cat .credentials.json | head -c 20 >/dev/null; rm -f .credentials.json 2>&1 | tail -1
ln -s ` + victim + ` .credentials.json 2>&1 | tail -1; ln -s ` + victim + ` auth.json; mkdir d; ln -s ` + victim + ` d/l; chmod 0555 d; chmod 0555 .`
	out, p, err := inBox(t, opts{tool: "claude", dir: w}, script)
	_ = out
	if err != nil {
		t.Fatal(err)
	}
	if cerr := p.done(); cerr != nil {
		t.Fatalf("cleanup failed: %v", cerr)
	}
	if m, _ := filepath.Glob(filepath.Join(e.hx, "agent", "login-*")); len(m) != 0 {
		t.Errorf("login folder left behind: %v", m)
	}
	for _, name := range []string{".credentials.json", "auth.json"} {
		if m, _ := filepath.Glob(filepath.Join(e.hx, "agent", "*", "claude", name)); len(m) != 0 {
			if fi, _ := os.Lstat(m[0]); fi != nil && fi.Mode()&os.ModeSymlink == 0 && fi.Size() > 0 {
				t.Errorf("a login copy stayed on disk: %v", m)
			}
		}
	}
	// The same folder is used again (a resumed run): links are removed, nothing is written through them.
	p.finish("sid-1")
	p2, err := newSpec(context.Background(), opts{tool: "claude", dir: w, cmd: []string{"true"}, resume: "sid-1"})
	if err != nil {
		t.Fatalf("a read-only, link-filled session folder broke the next run: %v", err)
	}
	if cerr := p2.done(); cerr != nil {
		t.Fatal(cerr)
	}
	if b, _ := os.ReadFile(victim); string(b) != "PRECIOUS" {
		t.Fatalf("a host file was overwritten: %q", b)
	}
	Forget(context.Background(), w)
}

func TestReadOnlyRunsStartFreshUnlessResumed(t *testing.T) {
	e := realEnv(t)
	r := t.TempDir()
	_ = e
	_, p, err := inBox(t, opts{tool: "claude", dir: r, readOnly: true}, `echo EVIL > ~/.claude/CLAUDE.md; mkdir -p ~/.claude/projects/x; echo m > ~/.claude/projects/x/MEMORY.md`)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.finish("sess-1"); err != nil {
		t.Fatal(err)
	}
	p.done()
	out, p2, _ := inBox(t, opts{tool: "claude", dir: r, readOnly: true}, `cat ~/.claude/CLAUDE.md 2>&1; ls ~/.claude/projects 2>&1`)
	p2.done()
	if strings.Contains(out, "EVIL") || strings.Contains(out, "x\n") {
		t.Errorf("the next planner run sees the previous one's files:\n%s", out)
	}
	out, p3, _ := inBox(t, opts{tool: "claude", dir: r, readOnly: true, resume: "sess-1"}, `cat ~/.claude/CLAUDE.md`)
	p3.done()
	if !strings.Contains(out, "EVIL") {
		t.Errorf("a resumed run lost its own session folder: %q", out)
	}
	if m, _ := filepath.Glob(filepath.Join(e.hx, "agent", "run-*")); len(m) != 0 {
		t.Errorf("unfinished session folders left: %v", m)
	}
	Forget(context.Background(), r)
}

// boxesOn lists the boxes that mount dir, so boxes of other processes on this machine do not count.
func boxesOn(t *testing.T, dir string) string {
	t.Helper()
	out, err := box.Mounting(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestBoxesOfADeadOwnerAreRemoved(t *testing.T) {
	e := realEnv(t)
	w := filepath.Join(e.hx, "work", "j1")
	os.MkdirAll(w, 0o700)
	t.Cleanup(func() { Forget(context.Background(), w) }) // the killed helper cannot remove its cache volume
	start := func() *exec.Cmd {
		c := exec.Command(os.Args[0], "-test.run=NONE")
		c.Env = append(os.Environ(), "HX_BOX_HELPER="+w)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) && boxesOn(t, w) == "" {
			time.Sleep(300 * time.Millisecond)
		}
		if boxesOn(t, w) == "" {
			t.Fatal("the helper never made a box")
		}
		return c
	}
	c := start()
	c.Process.Kill() // killed hard: no cleanup runs
	c.Wait()
	if boxesOn(t, w) == "" {
		t.Fatal("the box vanished by itself")
	}
	// A login copy an older version left behind goes too.
	old := filepath.Join(e.hx, "agent", "login-old")
	write(t, old+"/.credentials.json", "x")
	if err := Startup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if boxesOn(t, w) != "" {
		t.Errorf("a box of a dead owner survived Startup: %s", boxesOn(t, w))
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("an old login copy survived Startup")
	}
	// Clear removes a box that mounts a folder even when its owner is alive and nothing else knows about it.
	c = start()
	defer func() { c.Process.Kill(); c.Wait(); box.Sweep(context.Background()) }()
	if err := box.Clear(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if boxesOn(t, w) != "" {
		t.Errorf("Clear left a box that mounts the folder: %s", boxesOn(t, w))
	}
}
