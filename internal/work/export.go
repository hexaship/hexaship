package work

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/scrub"
)

// fetchBase asks the remote for the tip of base and fetches its objects into the person's repo without naming a remote or
// writing FETCH_HEAD: no ref, config or checkout changes, only new unreachable objects. It returns the tip.
func fetchBase(ctx context.Context, repoDir, base string) (string, error) {
	url, err := originURL(ctx, repoDir)
	if err != nil {
		return "", err
	}
	out, err := personTrim(ctx, "", "ls-remote", url, "refs/heads/"+base)
	if err != nil {
		return "", err
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return "", core.ErrNotFound
	}
	if _, err := person(ctx, repoDir, "fetch", "-q", "--no-tags", "--no-write-fetch-head", url, "refs/heads/"+base); err != nil {
		return "", err
	}
	return f[0], nil
}

// objectDir is the git folder that holds the objects of the person's repo, whether it is a normal clone or a linked worktree.
func objectDir(ctx context.Context, repoDir string) (string, error) {
	g, err := personTrim(ctx, repoDir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return g, nil
}

// newExportDir checks that dir is a new folder directly or deeper inside <Home>/work and returns it made absolute.
func newExportDir(dir string) (string, error) {
	root, err := filepath.Abs(filepath.Join(core.Home(), "work"))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	abs = filepath.Join(parent, filepath.Base(abs))
	if rel, err := filepath.Rel(root, abs); err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("refusing to export into %s: not inside %s", dir, root)
	}
	if _, err := os.Lstat(abs); err == nil {
		return "", fmt.Errorf("%s already exists", abs)
	}
	return abs, nil
}

// Export fetches base like ReadBase does (no change to the person's refs) and writes the files of that commit into dir, a
// new folder inside <Home>/work, with no checkout, filters, hooks or attributes. It returns the commit.
func Export(ctx context.Context, repoDir, base, dir string) (sha string, err error) {
	abs, err := newExportDir(dir)
	if err != nil {
		return "", err
	}
	if sha, err = fetchBase(ctx, repoDir, base); err != nil {
		return "", err
	}
	g, err := objectDir(ctx, repoDir)
	if err != nil {
		return "", err
	}
	if err := ExportCommit(ctx, g, sha, abs); err != nil {
		os.RemoveAll(abs)
		return "", err
	}
	return sha, nil
}

// ExportHead writes the committed files of the current checkout's HEAD into dir, a new folder inside <Home>/work: files that
// are ignored, untracked or only changed in the working folder are not there. It returns the commit.
func ExportHead(ctx context.Context, repoDir, dir string) (sha string, err error) {
	abs, err := newExportDir(dir)
	if err != nil {
		return "", err
	}
	if sha, err = personTrim(ctx, repoDir, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return "", err
	}
	g, err := objectDir(ctx, repoDir)
	if err != nil {
		return "", err
	}
	if err := ExportCommit(ctx, g, sha, abs); err != nil {
		os.RemoveAll(abs)
		return "", err
	}
	return sha, nil
}

// ErrNotPushed says a commit is on no remote branch this checkout knows of.
var ErrNotPushed = errors.New("your latest commit is not on the remote, so it was not read: push it first, or run this in a checkout whose origin is the GitHub repo, where the main branch is read instead")

// Pushed returns ErrNotPushed unless commit is in one of the checkout's remote branches, as of its last fetch or push.
func Pushed(ctx context.Context, repoDir, commit string) error {
	refs, err := personTrim(ctx, repoDir, "for-each-ref", "--count=1", "--contains="+commit, "refs/remotes")
	if err == nil && refs == "" {
		err = ErrNotPushed
	}
	return err
}

// exportGit runs git against one git folder only: no hooks, no filters from config, no replace refs, no system or user config.
func exportGit(ctx context.Context, gitDir string, stdin io.Reader, args ...string) *exec.Cmd {
	full := append([]string{"--no-replace-objects", "--git-dir=" + gitDir}, hardening...)
	c := exec.CommandContext(ctx, "git", append(full, args...)...)
	c.Env = safeEnv()
	c.Stdin = stdin
	return c
}

type exportEntry struct{ mode, sha, path string }

// ExportCommit writes the files of commit, read from the object store in gitDir, into dir (made new, 0700). Nothing is
// checked out, so no filter, hook or attribute applies and nothing an agent wrote in a worktree is read. Submodules are
// skipped. Names that could escape dir or touch .git, duplicate names and names that are both a file and a folder are
// refused; where dir sits on a disk that ignores case (macOS and Windows by default), names that differ only in case count
// as the same name, because the disk would make one overwrite the other. Everything is written through os.Root, symlinks last, and a symlink that points outside
// the tree is refused.
func ExportCommit(ctx context.Context, gitDir, commit, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	list, err := exportGit(ctx, gitDir, nil, "ls-tree", "-r", "-z", "--full-tree", commit).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("git ls-tree: %w: %s", err, scrub.String(strings.TrimSpace(string(ee.Stderr))))
		}
		return err
	}
	var entries []exportEntry
	fold, err := foldsCase(dir)
	if err != nil {
		return err
	}
	names := newNameSet(fold)
	for _, rec := range bytes.Split(list, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, p, ok := strings.Cut(string(rec), "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return errors.New("unreadable tree")
		}
		if f[1] != "blob" { // submodule commits are not exported
			continue
		}
		if !safePath(p) {
			return errors.New("unsafe path in tree")
		}
		if err := names.add(p); err != nil {
			return err
		}
		entries = append(entries, exportEntry{f[0], f[2], p})
	}
	var in bytes.Buffer
	for _, e := range entries {
		in.WriteString(e.sha + "\n")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	cat := exportGit(ctx, gitDir, &in, "cat-file", "--batch")
	out, err := cat.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cat.Start(); err != nil {
		return err
	}
	fail := func(err error) error { cat.Process.Kill(); cat.Wait(); return err }
	br := bufio.NewReader(out)
	type link struct{ name, target string }
	var links []link
	for _, e := range entries {
		head, err := br.ReadString('\n')
		if err != nil {
			return fail(err)
		}
		f := strings.Fields(head)
		if len(f) != 3 || f[1] != "blob" {
			return fail(errors.New("unreadable object"))
		}
		size, convErr := strconv.Atoi(f[2])
		if convErr != nil || size < 0 {
			return fail(errors.New("unreadable object"))
		}
		data := make([]byte, size+1) // content plus the newline git adds
		if _, err := io.ReadFull(br, data); err != nil {
			return fail(err)
		}
		data = data[:size]
		if e.mode == "120000" {
			if err := safeLink(e.path, string(data)); err != nil {
				return fail(err)
			}
			links = append(links, link{e.path, string(data)})
			continue
		}
		if d := path.Dir(e.path); d != "." {
			if err := root.MkdirAll(d, 0o755); err != nil {
				return fail(err)
			}
		}
		perm := os.FileMode(0o644)
		if e.mode == "100755" {
			perm = 0o755
		}
		w, err := root.OpenFile(e.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err != nil {
			return fail(err)
		}
		if _, err := w.Write(data); err != nil {
			w.Close()
			return fail(err)
		}
		if err := w.Close(); err != nil {
			return fail(err)
		}
	}
	if err := cat.Wait(); err != nil {
		return err
	}
	for _, l := range links {
		if d := path.Dir(l.name); d != "." {
			if err := root.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
		if err := root.Symlink(l.target, l.name); err != nil {
			return err
		}
	}
	return nil
}

// foldsCase says whether dir's disk treats names that differ only in case as one. A failed probe counts as yes, the safe side.
// It is a variable so tests can force either answer.
var foldsCase = probeFoldsCase

func probeFoldsCase(dir string) (bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	const probe = ".hexaship-case-probe"
	f, err := root.OpenFile(probe, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return true, nil
	}
	f.Close()
	defer root.Remove(probe)
	_, err = root.Lstat(strings.ToUpper(probe))
	return !errors.Is(err, fs.ErrNotExist), nil // only "not there" proves the disk tells the two apart
}

// nameSet tracks the file and folder names of a tree as they are added, and refuses a name that is taken, or is both a file
// and a folder. With fold set, names equal but for case count as one.
type nameSet struct {
	fold  bool
	files map[string]string // key -> the file's path
	dirs  map[string]string // key -> the folder's path
}

func newNameSet(fold bool) *nameSet {
	return &nameSet{fold: fold, files: map[string]string{}, dirs: map[string]string{}}
}

func (n *nameSet) key(p string) string {
	if n.fold {
		return strings.ToLower(p)
	}
	return p
}

// clash words a refusal; a and b are the two paths, which may differ only in case.
func clash(a, b, what string) error {
	a, b = scrub.String(a), scrub.String(b)
	if a == b {
		return fmt.Errorf("the tree has %q %s", a, what)
	}
	return fmt.Errorf("the tree has %q and %q which differ only in case; this computer's disk cannot hold both", a, b)
}

func (n *nameSet) add(p string) error {
	k := n.key(p)
	if other, ok := n.files[k]; ok {
		return clash(other, p, "twice")
	}
	if d, ok := n.dirs[k]; ok {
		if d == p {
			return fmt.Errorf("the tree has %q as both a file and a folder", scrub.String(p))
		}
		return clash(p, d, "")
	}
	n.files[k] = p
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		dk := n.key(d)
		if file, ok := n.files[dk]; ok {
			if file == d {
				return fmt.Errorf("the tree has %q as both a file and a folder", scrub.String(d))
			}
			return clash(file, d, "")
		}
		if _, ok := n.dirs[dk]; !ok {
			n.dirs[dk] = d
		}
	}
	return nil
}

// safeLink refuses a symlink whose target could lead outside the tree: absolute, empty, or with ".." anywhere but at the start
// (so a path through another link cannot climb out) or climbing higher than the tree's top from where the link lies.
func safeLink(name, target string) error {
	bad := errors.New("a link in the tree points outside it")
	if target == "" || strings.HasPrefix(target, "/") || strings.ContainsRune(target, 0) {
		return bad
	}
	up := true
	n := 0
	for _, part := range strings.Split(target, "/") {
		switch {
		case part == "..":
			if !up {
				return bad
			}
			n++
		case part == "" || part == ".":
		default:
			up = false
		}
	}
	if n > strings.Count(name, "/") {
		return bad
	}
	return nil
}

func safePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || gitName.MatchString(part) {
			return false
		}
	}
	return true
}
