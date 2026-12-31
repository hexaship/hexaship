// Package work gives each job its own copy of the repo. Agents run in containers and must not see or touch the person's
// checkout, so the copy shares nothing with it (no worktree, no alternates).
//
// The working files live in <Home>/work/<id>; the real git folder lives NEXT TO it, in <Home>/work/<id>.git, and is never
// mounted into any box. Every host git command names both folders (--git-dir, --work-tree) and runs with no global or system
// config, hooks, fsmonitor, replace objects or outside attributes, so nothing an agent writes in the working files can make
// git run something on the host. After an agent has worked, Walk refuses any ".git" entry anywhere in the files.
package work

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/scrub"
)

// ErrBranchExists means the branch name is already on the GitHub remote; pick another.
var ErrBranchExists = errors.New("branch already exists")

// ErrTampered means the working files hold something only an agent could have put there (a git folder, a special file), so
// no git command is run on them.
var ErrTampered = errors.New("the working copy was tampered with; refusing to run git on it")

const markerMagic = "hexaship-work 2"

// GitDir is where the real git folder of a working copy lives: next to it, never inside.
func GitDir(dir string) string { return filepath.Clean(dir) + ".git" }

func markerPath(dir string) string { return filepath.Clean(dir) + ".hexaship" }

func cleanPath(dir string) string { return filepath.Clean(dir) + ".clean" }

// personEnv is the person's own environment without anything that could redirect git; it keeps their global config, so
// credential helpers work for the network commands. That includes a GIT_CONFIG_GLOBAL they set to say where it is.
func personEnv() []string {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") || strings.HasPrefix(e, "GIT_CONFIG_GLOBAL=") {
			env = append(env, e)
		}
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true")
}

// safeEnv is for git on a working copy: no global or system config, no replace objects, no outside attributes.
func safeEnv() []string {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			env = append(env, e)
		}
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_REPLACE_OBJECTS=1", "GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true", "GIT_OPTIONAL_LOCKS=0")
}

var hardening = []string{noAttrs, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.attributesFile=/dev/null",
	"-c", "core.excludesFile=/dev/null", "-c", "core.untrackedCache=false", "-c", "protocol.ext.allow=never"}

// noAttrs makes git ignore every .gitattributes: the files come from the change being judged, and must not decide how git
// shows, merges or converts them (hide a diff, take one side of a clash, lengthen the clash markers). The id is git's built-in
// empty tree of a sha1 repository, which GitHub's are. Needs git 2.41 (see GitUsable).
const noAttrs = "--attr-source=4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// GitUsable says, in plain words, why the installed git cannot be used.
func GitUsable(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "git", "--version").Output()
	if err != nil {
		return errors.New("git was not found")
	}
	return gitNewEnough(string(out))
}

func gitNewEnough(version string) error {
	var major, minor int
	if _, err := fmt.Sscanf(strings.TrimSpace(version), "git version %d.%d", &major, &minor); err != nil || major < 2 || major == 2 && minor < 41 {
		return fmt.Errorf("git 2.41 or newer is needed (found %q)", strings.TrimSpace(version))
	}
	return nil
}

func runGit(cmd *exec.Cmd, args []string) (string, error) {
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, scrub.String(strings.TrimSpace(errb.String())))
	}
	return out.String(), nil
}

// person runs git in a repo that is the person's own (never an agent's), with their global config.
func person(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append(append([]string{}, hardening...), args...)...)
	cmd.Dir, cmd.Env = dir, personEnv()
	return runGit(cmd, args)
}

func personTrim(ctx context.Context, dir string, args ...string) (string, error) {
	s, err := person(ctx, dir, args...)
	return strings.TrimSpace(s), err
}

// git runs git on a working copy: its git folder is the one next to it, whatever the files say.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	full := append([]string{"--git-dir=" + GitDir(dir), "--work-tree=" + dir}, hardening...)
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Dir, cmd.Env = dir, safeEnv()
	return runGit(cmd, args)
}

func gitTrim(ctx context.Context, dir string, args ...string) (string, error) {
	s, err := git(ctx, dir, args...)
	return strings.TrimSpace(s), err
}

// netGit runs a network command (fetch) against the copy's own git folder with the person's global config for credentials.
func netGit(ctx context.Context, dir string, args ...string) (string, error) {
	full := append([]string{"--git-dir=" + GitDir(dir)}, hardening...)
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Dir, cmd.Env = filepath.Dir(dir), personEnv()
	return runGit(cmd, args)
}

var gitName = regexp.MustCompile(`(?i)^(\.git|git~[0-9]+)[ .]*$`)

// Walk refuses a working copy with a ".git" entry (any case, any depth, short-name forms too) or a special file (fifo, socket,
// device) anywhere in it. It never follows symlinks. keepTop allows one regular file named ".git" at the top: a worktree's
// pointer, which the caller checks itself.
func Walk(dir string, keepTop bool) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if gitName.MatchString(d.Name()) {
			if keepTop && rel == ".git" && d.Type().IsRegular() {
				return nil
			}
			return fmt.Errorf("%w: %s", ErrTampered, rel)
		}
		if t := d.Type(); !t.IsRegular() && !t.IsDir() && t&fs.ModeSymlink == 0 {
			return fmt.Errorf("%w: %s is a special file", ErrTampered, rel)
		}
		return nil
	})
}

// guard refuses a copy that is not what Create made, or whose files hold something that could confuse git.
func guard(dir string) error {
	// No box may still be running in a folder host code is about to read.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := box.Clear(ctx, dir); err != nil {
		return err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return ErrTampered
	}
	if fi, err := os.Lstat(GitDir(dir)); err != nil || !fi.IsDir() {
		return ErrTampered
	}
	m, err := os.ReadFile(markerPath(dir))
	if err != nil || strings.TrimSpace(string(m)) != markerMagic {
		return ErrTampered
	}
	return Walk(dir, false)
}

func originURL(ctx context.Context, repoDir string) (string, error) {
	return personTrim(ctx, repoDir, "remote", "get-url", "origin")
}

func branchOnRemote(ctx context.Context, url, branch string) (bool, error) {
	out, err := personTrim(ctx, "", "ls-remote", "--heads", url, "refs/heads/"+branch)
	return out != "", err
}

// Create makes a standalone copy of base at dir on a new branch and returns the SHA the branch starts from. The git folder is
// dir+".git". The person's local repo is only a fast source for the history of its origin/<base> (sent by git, so it brings no
// object that is not reachable from there); it is not changed.
func Create(ctx context.Context, repoDir, remote, base, branch, dir string) (sha string, err error) {
	if _, err := person(ctx, repoDir, "check-ref-format", "--branch", branch); err != nil {
		return "", fmt.Errorf("bad branch name %q", branch)
	}
	url, err := originURL(ctx, repoDir)
	if err != nil {
		return "", err
	}
	if strings.Contains(url, "github.com") && remote != "" {
		url = "https://github.com/" + remote + ".git" // containers cannot use the person's ssh keys
	}
	if exists, err := branchOnRemote(ctx, url, branch); err != nil {
		return "", err
	} else if exists {
		return "", ErrBranchExists
	}
	dir = filepath.Clean(dir)
	for _, p := range []string{dir, GitDir(dir), markerPath(dir)} {
		if _, err := os.Lstat(p); err == nil {
			return "", fmt.Errorf("%s already exists", p)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	}
	tmp := dir + ".clone"
	defer func() {
		os.RemoveAll(tmp)
		if err != nil {
			os.RemoveAll(dir)
			os.RemoveAll(GitDir(dir))
			os.Remove(markerPath(dir))
		}
	}()
	// The person's checkout seeds the copy (fast), but its origin/<base> is only trusted once GitHub's own tip contains it. If
	// it does not (the ref was pointed at unpushed work, a fork or mirror, or main was force-pushed away), the seeded objects
	// are thrown out with the whole git folder and the copy is made again from the network alone.
	for _, seeded := range []bool{true, false} {
		if err := makeFolder(ctx, repoDir, url, base, dir, tmp, seeded); err == nil {
			break
		} else if !seeded || !errors.Is(err, errSeedDiverged) {
			return "", err
		}
		os.RemoveAll(dir)
		os.RemoveAll(GitDir(dir))
		os.RemoveAll(tmp)
	}
	if sha, err = gitTrim(ctx, dir, "rev-parse", "--verify", "refs/remotes/origin/"+base+"^{commit}"); err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, "checkout", "-q", "--no-track", "-b", branch, sha); err != nil {
		return "", err
	}
	for _, k := range []string{"user.name", "user.email"} {
		if v, _ := personTrim(ctx, repoDir, "config", k); v != "" {
			if _, err := git(ctx, dir, "config", "--local", k, v); err != nil {
				return "", err
			}
		}
	}
	if err := os.WriteFile(markerPath(dir), []byte(markerMagic+"\n"), 0o600); err != nil {
		return "", err
	}
	return sha, nil
}

// Changed lists every file that differs from baseSHA: committed, uncommitted and untracked.
func Changed(ctx context.Context, dir, baseSHA string) ([]string, error) {
	if err := guard(dir); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	add := func(out string) {
		for _, f := range strings.Split(out, "\x00") {
			if f != "" && !seen[f] {
				seen[f] = true
				files = append(files, f)
			}
		}
	}
	// Working tree against baseSHA covers committed and uncommitted changes together.
	out, err := git(ctx, dir, "diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all", "-z", baseSHA)
	if err != nil {
		return nil, err
	}
	add(out)
	out, err = git(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	add(out)
	return files, nil
}

// ChangedIn lists the files that differ between baseSHA and the commit head, and nothing in the work folder beyond it.
func ChangedIn(ctx context.Context, dir, baseSHA, head string) ([]string, error) {
	if err := guard(dir); err != nil {
		return nil, err
	}
	out, err := git(ctx, dir, "diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all", "-z", baseSHA, head)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// CommitAll commits whatever is left over. Clean tree: returns HEAD unchanged.
func CommitAll(ctx context.Context, dir, message string) (string, error) {
	if err := guard(dir); err != nil {
		return "", err
	}
	st, err := git(ctx, dir, "status", "--porcelain", "--ignore-submodules=all")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(st) == "" {
		return Head(ctx, dir)
	}
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, append(identity(ctx, dir), "commit", "-q", "--no-verify", "--no-gpg-sign", "-m", message)...); err != nil {
		return "", err
	}
	return Head(ctx, dir)
}

// PutFile writes one file at the top of the working copy, commits it alone and returns the head. Whatever an agent left under
// that name (a link, a folder) is removed, never followed, and no .gitignore keeps the file out. Call it on a copy whose
// other changes are committed or unstaged.
func PutFile(ctx context.Context, dir, name string, data []byte, message string) (string, error) {
	if !safePath(name) || filepath.Base(name) != name {
		return "", fmt.Errorf("put: %q is not a plain file name", name)
	}
	if err := guard(dir); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.RemoveAll(name); err != nil {
		return "", err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, "add", "-f", "--", name); err != nil {
		return "", err
	}
	staged, err := git(ctx, dir, "diff", "--cached", "--name-only", "--no-ext-diff", "--no-textconv")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(staged) == "" {
		return Head(ctx, dir)
	}
	if _, err := git(ctx, dir, append(identity(ctx, dir), "commit", "-q", "--no-verify", "--no-gpg-sign", "-m", message)...); err != nil {
		return "", err
	}
	return Head(ctx, dir)
}

// ReadCommit reads one plain file of a commit in the job's own git folder, which no box can reach.
func ReadCommit(ctx context.Context, dir, commit, name string) ([]byte, error) {
	if err := guard(dir); err != nil {
		return nil, err
	}
	return ReadAt(ctx, GitDir(dir), commit, name)
}

// identity is what a commit needs when the person has none of their own: Create copied theirs when they do.
func identity(ctx context.Context, dir string) []string {
	if n, _ := gitTrim(ctx, dir, "config", "user.name"); n == "" {
		return []string{"-c", "user.name=Hexaship", "-c", "user.email=hexaship@users.noreply.github.com"}
	}
	return nil
}

func Head(ctx context.Context, dir string) (string, error) {
	if err := guard(dir); err != nil {
		return "", err
	}
	return gitTrim(ctx, dir, "rev-parse", "HEAD")
}

// ReadBase reads a file as it is on the remote base branch. It asks the remote for the tip, fetches the objects
// into the person's repo without naming a remote or writing FETCH_HEAD (so no ref, config or checkout changes,
// only new unreachable objects), then reads the file from that commit.
func ReadBase(ctx context.Context, repoDir, base, path string) ([]byte, error) {
	sha, err := fetchBase(ctx, repoDir, base)
	if errors.Is(err, core.ErrNotFound) { // not the same as a branch without the file
		return nil, fmt.Errorf("there is no %s branch on GitHub", base)
	}
	if err != nil {
		return nil, err
	}
	// The tree says whether the file is there. Any other failure is an error: "cannot tell" must never read as "has none".
	listed, err := person(ctx, repoDir, "ls-tree", "-z", "--full-tree", sha, "--", path)
	if err != nil {
		return nil, err
	}
	if listed == "" {
		return nil, core.ErrNotFound
	}
	b, err := person(ctx, repoDir, "show", sha+":"+path)
	if err != nil {
		return nil, err
	}
	return []byte(b), nil
}

// Checkout makes a clean copy of the committed result for the gate, next to the working copy: a normal repository made by the
// host from the real git folder, with the real remote as origin. Nothing an agent wrote outside the commit comes along.
// Pass the returned folder to the gate as the job's work folder.
func Checkout(ctx context.Context, dir string) (string, error) {
	if err := guard(dir); err != nil {
		return "", err
	}
	if _, err := Head(ctx, dir); err != nil {
		return "", err
	}
	url, err := gitTrim(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return "", err
	}
	clean := cleanPath(dir)
	if err := os.RemoveAll(clean); err != nil {
		return "", err
	}
	// A local clone of our own git folder: no global or system config, no filters, no hooks, whatever the person has set up.
	cl := exec.CommandContext(ctx, "git", append(append([]string{}, hardening...), "clone", "-q", "--no-hardlinks", "--no-tags", "--template=", GitDir(dir), clean)...)
	cl.Dir, cl.Env = filepath.Dir(dir), safeEnv()
	if _, err := runGit(cl, []string{"clone"}); err != nil {
		return "", err
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", clean}, hardening...), args...)...)
		cmd.Env = safeEnv()
		_, err := runGit(cmd, args)
		return err
	}
	// The remote branches the gate compares against come across, then origin points at the real remote.
	if err := run("fetch", "-q", "--no-tags", GitDir(dir), "+refs/remotes/origin/*:refs/remotes/origin/*"); err != nil {
		os.RemoveAll(clean)
		return "", err
	}
	if err := run("remote", "set-url", "origin", url); err != nil {
		os.RemoveAll(clean)
		return "", err
	}
	for _, k := range []string{"user.name", "user.email"} {
		if v, _ := gitTrim(ctx, dir, "config", "--local", k); v != "" {
			if err := run("config", "--local", k, v); err != nil {
				os.RemoveAll(clean)
				return "", err
			}
		}
	}
	return clean, nil
}

// Import takes a commit from the gate's own bare repository (host-owned data) into the job's git folder and moves the work folder to
// it, so a retry starts from what the gate fixed. It refuses anything that is not a descendant of the job's current head (or that head
// itself), a work folder with uncommitted changes, and objects that fail the integrity check.
func Import(ctx context.Context, dir, bareRepo, sha string) error {
	if err := guard(dir); err != nil {
		return err
	}
	if len(sha) < 40 || strings.Trim(sha, "0123456789abcdef") != "" {
		return fmt.Errorf("import: %q is not a full commit id", sha)
	}
	if fi, err := os.Lstat(bareRepo); err != nil || !fi.IsDir() {
		return fmt.Errorf("import: %s is not a repository folder", bareRepo)
	}
	head, err := Head(ctx, dir)
	if err != nil {
		return err
	}
	if head == sha {
		return nil
	}
	if st, err := git(ctx, dir, "status", "--porcelain", "--ignore-submodules=all"); err != nil {
		return err
	} else if strings.TrimSpace(st) != "" {
		return errors.New("import: the work folder has uncommitted changes")
	}
	// The objects come in checked, under a private ref that is removed again; nothing else of the bare repo is used.
	const tmpRef = "refs/hexaship/import"
	if _, err := git(ctx, dir, "-c", "transfer.fsckObjects=true", "-c", "protocol.file.allow=always", "fetch", "-q", "--no-tags", "--no-write-fetch-head", bareRepo, "+"+sha+":"+tmpRef); err != nil {
		return fmt.Errorf("import: %w", err)
	}
	defer git(ctx, dir, "update-ref", "-d", tmpRef)
	if got, err := gitTrim(ctx, dir, "rev-parse", "--verify", tmpRef+"^{commit}"); err != nil || got != sha {
		return fmt.Errorf("import: %s is not a commit in %s", sha, bareRepo)
	}
	if _, err := git(ctx, dir, "merge-base", "--is-ancestor", head, sha); err != nil {
		return fmt.Errorf("import: %s does not descend from the job's current head %s", sha[:12], head[:12])
	}
	branch, err := gitTrim(ctx, dir, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		return err
	}
	if _, err := git(ctx, dir, "update-ref", branch, sha, head); err != nil {
		return err
	}
	if _, err := git(ctx, dir, "reset", "-q", "--hard", sha); err != nil {
		return err
	}
	return Walk(dir, false)
}

// Remove deletes the copy, its git folder, its clean copy and its marker. It refuses anything outside Home/work or not made by
// Create. No git runs here, so a tampered copy can still be removed.
func Remove(ctx context.Context, repoDir, dir string) error {
	root, err := filepath.Abs(filepath.Join(core.Home(), "work"))
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	if r, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		abs = filepath.Join(r, filepath.Base(abs))
	}
	if rel, err := filepath.Rel(root, abs); err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Contains(rel, string(filepath.Separator)) {
		return fmt.Errorf("refusing to remove %s: not a job folder inside %s", dir, root)
	}
	if fi, err := os.Lstat(abs); err == nil && !fi.IsDir() { // a symlink here would send RemoveAll elsewhere
		return fmt.Errorf("refusing to remove %s: not a plain folder", dir)
	}
	m, err := os.ReadFile(markerPath(abs))
	if err != nil || strings.TrimSpace(string(m)) != markerMagic {
		return fmt.Errorf("refusing to remove %s: not made by hexaship", dir)
	}
	for _, p := range []string{abs, GitDir(abs), cleanPath(abs)} {
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(p); err != nil {
				return err
			}
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	if err := os.Remove(abs + ".node"); err != nil && !errors.Is(err, fs.ErrNotExist) { // package runtimes' note
		return err
	}
	return os.Remove(markerPath(abs))
}

var errSeedDiverged = errors.New("the person's origin branch is not part of the remote's")

// makeFolder builds dir's git folder with only the remote's history of base. With seeded, the objects behind the person's
// refs/remotes/origin/<base> come first from their checkout, through the pack protocol (a path is fetched by upload-pack, so
// nothing but what is reachable from that one ref is sent); a copy that cannot be seeded is still made, from the network.
// errSeedDiverged means the seed was not an ancestor of the remote's tip: the folder may hold objects the remote never had.
func makeFolder(ctx context.Context, repoDir, url, base, dir, tmp string, seeded bool) error {
	if _, err := person(ctx, filepath.Dir(dir), "init", "-q", "--template=", tmp); err != nil {
		return err
	}
	if _, err := person(ctx, tmp, "remote", "add", "origin", url); err != nil {
		return err
	}
	const seedRef = "refs/hexaship/seed"
	var seedSHA string
	if seeded {
		if _, err := person(ctx, tmp, "fetch", "-q", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", repoDir,
			"+refs/remotes/origin/"+base+":"+seedRef); err == nil {
			seedSHA, _ = personTrim(ctx, tmp, "rev-parse", "--verify", "-q", seedRef+"^{commit}")
		}
	}
	if err := os.Rename(filepath.Join(tmp, ".git"), GitDir(dir)); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	tip := "refs/remotes/origin/" + base
	if _, err := netGit(ctx, dir, "fetch", "-q", "--no-tags", "origin", "+refs/heads/"+base+":"+tip); err != nil {
		return err
	}
	if seedSHA != "" {
		if _, err := git(ctx, dir, "merge-base", "--is-ancestor", seedSHA, tip); err != nil {
			return errSeedDiverged
		}
	}
	_, err := git(ctx, dir, "update-ref", "-d", seedRef) // the person's ref only seeded the objects
	return err
}
