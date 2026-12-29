package work

// What the gate does to its clean copy (see Checkout): bring it up to date with the base branch and push one exact commit.
// The clean copy's git folder is made by the host and never mounted into a box, so git may run on it, hardened like everything
// here. A clash is solved without any worktree: git builds the clashing tree as an object, an agent gets its files as plain files
// (ExportCommit), and the host reads back only the clashing ones.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hexaship/hexaship/internal/scrub"
)

var (
	// ErrPushRejected means GitHub did not take the push: the branch holds something that is not part of what is pushed, or a
	// rule on the repo refused it. Nothing is forced.
	ErrPushRejected = errors.New("the push was refused")
	// ErrUnsolved means a clash is still there after the agent worked on it.
	ErrUnsolved = errors.New("the clash is not solved")
)

// Clash is a base branch that cannot be merged without someone deciding.
type Clash struct {
	Tree  string   // the merge as far as git got: clashing files hold both sides between markers
	Files []string // the files that clash
	base  string
	sides map[string][]side
}

type side struct{ mode, oid, stage string }

// cloneCmd is git on the clean copy's own git folder, with no global or system config.
func cloneCmd(ctx context.Context, clean string, args ...string) *exec.Cmd {
	full := append([]string{"--git-dir=" + filepath.Join(clean, ".git"), "--work-tree=" + clean}, hardening...)
	c := exec.CommandContext(ctx, "git", append(full, args...)...)
	c.Dir, c.Env = clean, safeEnv()
	return c
}

func cloneGit(ctx context.Context, clean string, args ...string) (string, error) {
	s, err := runGit(cloneCmd(ctx, clean, args...), args)
	return strings.TrimSpace(s), err
}

// ownerCmd talks to the remote with one login only: the gh config folder ghDir. The person's git config, credential helpers and
// tokens are not used. The token stays in that folder; it is never on a command line.
func ownerCmd(ctx context.Context, clean, ghDir string, args ...string) *exec.Cmd {
	c := cloneCmd(ctx, clean, append([]string{"-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential"}, args...)...)
	var env []string
	for _, e := range c.Env {
		switch k, _, _ := strings.Cut(e, "="); k {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_CONFIG_DIR":
			continue
		}
		env = append(env, e)
	}
	c.Env = append(env, "GH_CONFIG_DIR="+ghDir, "GH_PROMPT_DISABLED=1")
	return c
}

// CloneHead is the commit the clean copy is at.
func CloneHead(ctx context.Context, clean string) (string, error) {
	return cloneGit(ctx, clean, "rev-parse", "--verify", "HEAD^{commit}")
}

// FetchBase gets the newest base branch from the remote into the clean copy and returns its commit.
func FetchBase(ctx context.Context, clean, base, ghDir string) (string, error) {
	ref := "refs/remotes/origin/" + base
	args := []string{"fetch", "-q", "--no-tags", "origin", "+refs/heads/" + base + ":" + ref}
	if _, err := runGit(ownerCmd(ctx, clean, ghDir, args...), []string{"fetch"}); err != nil {
		return "", err
	}
	return cloneGit(ctx, clean, "rev-parse", "--verify", ref+"^{commit}")
}

// Merge brings the commit base into the clean copy's branch with a merge commit, so what was there before stays part of it and
// nothing ever needs to be forced. A nil Clash means the branch now contains base. Otherwise nothing has changed yet: solve
// the clash and call Solve.
func Merge(ctx context.Context, clean, base string) (*Clash, error) {
	head, err := CloneHead(ctx, clean)
	if err != nil {
		return nil, err
	}
	if _, err := cloneGit(ctx, clean, "merge-base", "--is-ancestor", base, head); err == nil {
		return nil, nil
	}
	cmd := cloneCmd(ctx, clean, "merge-tree", "--write-tree", "-z", head, base)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	runErr := cmd.Run()
	var ee *exec.ExitError
	if runErr != nil && !(errors.As(runErr, &ee) && ee.ExitCode() == 1) {
		return nil, fmt.Errorf("git merge-tree: %w: %s", runErr, scrub.String(strings.TrimSpace(errb.String())))
	}
	parts := strings.Split(out.String(), "\x00")
	tree := strings.TrimSpace(parts[0])
	if tree == "" {
		return nil, errors.New("git merge-tree gave no result")
	}
	if runErr == nil {
		return nil, commitMerge(ctx, clean, tree, head, base)
	}
	c := &Clash{Tree: tree, base: base, sides: map[string][]side{}}
	for _, p := range parts[1:] {
		if p == "" { // the messages follow
			break
		}
		meta, path, ok := strings.Cut(p, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return nil, errors.New("git merge-tree gave a result that could not be read")
		}
		if _, seen := c.sides[path]; !seen {
			c.Files = append(c.Files, path)
		}
		c.sides[path] = append(c.sides[path], side{f[0], f[1], f[2]})
	}
	if len(c.Files) == 0 {
		return nil, fmt.Errorf("%w: git could not merge and named no file", ErrUnsolved)
	}
	for _, p := range c.Files {
		// A file on one side and a folder of the same name on the other: git moves the file aside as name~<commit>.
		if strings.Contains(p, "~"+head) || strings.Contains(p, "~"+base) {
			name, _, _ := strings.Cut(p, "~")
			return nil, fmt.Errorf("%w: %s is a file on one side and a folder on the other", ErrUnsolved, name)
		}
		if err := marked(ctx, clean, c, p); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// marked refuses a file both sides changed for which git did not put both into the clash tree between markers: whoever solved
// it would see only one side, and the other would be dropped without a word.
func marked(ctx context.Context, clean string, c *Clash, p string) error {
	stages, had := map[string]bool{}, map[string]bool{}
	for _, s := range c.sides[p] {
		stages[s.stage] = true
	}
	if !stages["2"] || !stages["3"] { // deleted on one side: keeping or deleting it is the decision
		return nil
	}
	for _, s := range c.sides[p] {
		blob, err := runGit(cloneCmd(ctx, clean, "cat-file", "blob", s.oid), []string{"cat-file"})
		if err != nil {
			return fmt.Errorf("%w: %s is not a plain file on both sides", ErrUnsolved, p)
		}
		for _, l := range markers(blob) {
			had[l] = true
		}
	}
	merged, err := runGit(cloneCmd(ctx, clean, "cat-file", "blob", c.Tree+":"+p), []string{"cat-file"})
	if err == nil {
		for _, l := range markers(merged) {
			if !had[l] {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: git could not mark both sides of %s", ErrUnsolved, p)
}

// clashMode is the mode git gave the file in the clash tree, which keeps an executable bit either side added.
func clashMode(ctx context.Context, clean, tree, p string) string {
	out, err := cloneGit(ctx, clean, "ls-tree", tree, "--", p)
	if f := strings.Fields(out); err == nil && len(f) > 0 && f[0] == "100755" {
		return f[0]
	}
	return "100644"
}

var markerLine = regexp.MustCompile(`^(<<<<<<<|>>>>>>>|\|\|\|\|\|\|\|)( .*)?$|^=======$`)

const maxClashFile = 16 << 20

// Solve finishes a clashing merge with the files in solved, a plain folder an agent worked in. Only the clashing files are
// read, never through a link that leaves the folder; a file that is gone is removed. A file that still holds a clash marker, or
// a clash that is not between two plain text files, is ErrUnsolved and nothing changes.
func Solve(ctx context.Context, clean string, c *Clash, solved string) error {
	head, err := CloneHead(ctx, clean)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(solved)
	if err != nil {
		return err
	}
	defer root.Close()
	index := filepath.Join(clean, ".git", "hexaship-index")
	defer os.Remove(index)
	_ = os.Remove(index)
	staged := func(stdin []byte, args ...string) (string, error) {
		cmd := cloneCmd(ctx, clean, args...)
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		s, err := runGit(cmd, args)
		return strings.TrimSpace(s), err
	}
	if _, err := staged(nil, "read-tree", c.Tree); err != nil {
		return err
	}
	for _, p := range c.Files {
		if !safePath(p) {
			return fmt.Errorf("%w: a clashing file has an unsafe name", ErrUnsolved)
		}
		allowed := map[string]bool{} // marker-like lines the sides already had
		mode := clashMode(ctx, clean, c.Tree, p)
		for _, s := range c.sides[p] {
			if s.mode != "100644" && s.mode != "100755" {
				return fmt.Errorf("%w: %s is a link or a submodule", ErrUnsolved, p)
			}
			blob, err := runGit(cloneCmd(ctx, clean, "cat-file", "blob", s.oid), []string{"cat-file"})
			if err != nil {
				return err
			}
			if strings.ContainsRune(blob, 0) {
				return fmt.Errorf("%w: %s is not a text file", ErrUnsolved, p)
			}
			for _, l := range markers(blob) {
				allowed[l] = true
			}
		}
		fi, err := root.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			if _, err := staged(nil, "update-index", "--force-remove", "--", p); err != nil {
				return err
			}
			continue
		}
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxClashFile {
			return fmt.Errorf("%w: %s is no longer a plain file", ErrUnsolved, p)
		}
		f, err := root.Open(p)
		if err != nil {
			return fmt.Errorf("%w: %s cannot be read", ErrUnsolved, p)
		}
		b, err := io.ReadAll(io.LimitReader(f, maxClashFile))
		f.Close()
		if err != nil {
			return err
		}
		for _, l := range markers(string(b)) {
			if !allowed[l] {
				return fmt.Errorf("%w: %s still has clash markers", ErrUnsolved, p)
			}
		}
		oid, err := staged(b, "hash-object", "-w", "--no-filters", "--stdin")
		if err != nil {
			return err
		}
		if _, err := staged(nil, "update-index", "--add", "--cacheinfo", mode+","+oid+","+p); err != nil {
			return err
		}
	}
	tree, err := staged(nil, "write-tree")
	if err != nil {
		return err
	}
	return commitMerge(ctx, clean, tree, head, c.base)
}

func markers(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSuffix(l, "\r"); markerLine.MatchString(l) {
			out = append(out, l)
		}
	}
	return out
}

// commitMerge records tree as the merge of base into head and moves the branch there.
func commitMerge(ctx context.Context, clean, tree, head, base string) error {
	var id []string
	if n, _ := cloneGit(ctx, clean, "config", "user.name"); n == "" {
		id = []string{"-c", "user.name=Hexaship", "-c", "user.email=hexaship@users.noreply.github.com"}
	}
	sha, err := cloneGit(ctx, clean, append(id, "commit-tree", tree, "-p", head, "-p", base, "-m", "Merge the main branch")...)
	if err != nil {
		return err
	}
	if _, err := cloneGit(ctx, clean, "update-ref", "HEAD", sha, head); err != nil {
		return err
	}
	_, err = cloneGit(ctx, clean, "reset", "-q", "--hard", sha)
	return err
}

// Binary names the files changed between base and head whose lines Diff cannot show.
func Binary(ctx context.Context, clean, base, head string) ([]string, error) {
	args := []string{"diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", base, head, "--"}
	out, err := runGit(cloneCmd(ctx, clean, args...), args)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, rec := range strings.Split(out, "\x00") {
		if p, ok := strings.CutPrefix(rec, "-\t-\t"); ok {
			files = append(files, p)
		}
	}
	return files, nil
}

// Diff is what head changes compared with base.
func Diff(ctx context.Context, clean, base, head string) (string, error) {
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", base, head, "--"}
	return runGit(cloneCmd(ctx, clean, args...), args)
}

// Push sends exactly the commit sha to branch on the remote, with the login in ghDir. It never forces.
func Push(ctx context.Context, clean, sha, branch, ghDir string) error {
	if len(sha) < 40 || strings.Trim(sha, "0123456789abcdef") != "" {
		return fmt.Errorf("push: %q is not a full commit id", sha)
	}
	cmd := ownerCmd(ctx, clean, ghDir, "push", "--porcelain", "--no-verify", "origin", sha+":refs/heads/"+branch)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		for _, l := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(l, "!") { // git's own "refused" line
				// "!<tab>from:to<tab>[rejected] (fetch first)"
				why := l[strings.LastIndexByte(l, '\t')+1:]
				return fmt.Errorf("%w: %s", ErrPushRejected, scrub.String(strings.NewReplacer("[", "", "]", "").Replace(why)))
			}
		}
		return fmt.Errorf("git push: %w: %s", err, scrub.String(strings.TrimSpace(errb.String())))
	}
	return nil
}
