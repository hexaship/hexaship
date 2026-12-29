package work

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/scrub"
)

// This file reads somebody else's commits. They go into a bare repository only the host makes and writes, which is never
// mounted into a box; files leave it through ExportCommit.

// OriginURL is where the person's checkout fetches from.
func OriginURL(ctx context.Context, repoDir string) (string, error) { return originURL(ctx, repoDir) }

// FetchCommits brings the named commits (full ids) from url into gitDir, making it when missing, with the person's own login.
func FetchCommits(ctx context.Context, gitDir, url string, shas ...string) error {
	if _, err := os.Lstat(gitDir); errors.Is(err, os.ErrNotExist) {
		c := exec.CommandContext(ctx, "git", append(append([]string{}, hardening...), "init", "-q", "--bare", "--template=", gitDir)...)
		c.Env = safeEnv()
		if _, err := runGit(c, []string{"init"}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	args := append([]string{"--git-dir=" + gitDir}, hardening...)
	args = append(args, "-c", "transfer.fsckObjects=true", "fetch", "-q", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", url)
	for _, s := range shas {
		if len(s) < 40 || strings.Trim(s, "0123456789abcdef") != "" {
			return fmt.Errorf("fetch: %q is not a full commit id", s)
		}
		args = append(args, s)
	}
	c := exec.CommandContext(ctx, "git", args...)
	c.Dir, c.Env = gitDir, personEnv()
	_, err := runGit(c, []string{"fetch"})
	return err
}

// IsAncestor says whether every commit of a is in b.
func IsAncestor(ctx context.Context, gitDir, a, b string) (bool, error) {
	var errb bytes.Buffer
	c := exportGit(ctx, gitDir, nil, "merge-base", "--is-ancestor", a, b)
	c.Stderr = &errb
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	if err != nil { // what git said, not only its exit status
		return false, fmt.Errorf("git merge-base: %w: %s", err, scrub.String(strings.TrimSpace(errb.String())))
	}
	return true, nil
}

func exportOut(ctx context.Context, gitDir string, args ...string) ([]byte, error) {
	var out, errb bytes.Buffer
	c := exportGit(ctx, gitDir, nil, args...)
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, scrub.String(strings.TrimSpace(errb.String())))
	}
	return out.Bytes(), nil
}

// MergeBase is the newest commit that a and b both contain: where a branch started.
func MergeBase(ctx context.Context, gitDir, a, b string) (string, error) {
	out, err := exportOut(ctx, gitDir, "merge-base", a, b)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// DiffFiles lists every file that differs between two commits; a rename counts as one removed and one added. unreadable are
// those a reviewer cannot read as text: binary files, links and submodules.
func DiffFiles(ctx context.Context, gitDir, base, head string) (files, unreadable []string, err error) {
	raw, err := exportOut(ctx, gitDir, "diff-tree", "-r", "-z", "--no-renames", "--no-commit-id", base, head)
	if err != nil {
		return nil, nil, err
	}
	odd := map[string]bool{}
	f := strings.Split(string(raw), "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		modes := strings.Fields(strings.TrimPrefix(f[i], ":"))
		if len(modes) < 5 {
			return nil, nil, errors.New("unreadable diff")
		}
		files = append(files, f[i+1])
		for _, m := range modes[:2] {
			if m == "120000" || m == "160000" {
				odd[f[i+1]] = true
			}
		}
	}
	num, err := exportOut(ctx, gitDir, "diff-tree", "-r", "-z", "--no-renames", "--no-commit-id", "--numstat", "--no-textconv", "--no-ext-diff", base, head)
	if err != nil {
		return nil, nil, err
	}
	for _, rec := range strings.Split(string(num), "\x00") {
		if p, ok := strings.CutPrefix(rec, "-\t-\t"); ok {
			odd[p] = true
		}
	}
	for _, p := range files {
		if odd[p] {
			unreadable = append(unreadable, p)
		}
	}
	return files, unreadable, nil
}

// Patch is the text difference between two commits, at most max bytes; whole is false when some was left out.
func Patch(ctx context.Context, gitDir, base, head string, max int) (patch []byte, whole bool, err error) {
	c := exportGit(ctx, gitDir, nil, "diff-tree", "-r", "-p", "--no-renames", "--no-commit-id", "--no-textconv", "--no-ext-diff", base, head)
	out, err := c.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := c.Start(); err != nil {
		return nil, false, err
	}
	patch, err = io.ReadAll(io.LimitReader(out, int64(max)+1))
	if err != nil || len(patch) > max {
		c.Process.Kill()
		c.Wait()
		return patch[:min(max, len(patch))], false, err
	}
	return patch, true, c.Wait()
}

// ErrNotPlain is what ReadAt answers for a link or a folder.
var ErrNotPlain = errors.New("not a plain file")

// ReadAt returns a plain file as it is in commit, core.ErrNotFound when there is none. A link or folder is an error.
func ReadAt(ctx context.Context, gitDir, commit, path string) ([]byte, error) {
	out, err := exportOut(ctx, gitDir, "ls-tree", "-z", "--full-tree", commit, "--", path)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, core.ErrNotFound
	}
	meta, _, _ := strings.Cut(string(out), "\t")
	f := strings.Fields(meta)
	if len(f) != 3 || (f[0] != "100644" && f[0] != "100755") {
		return nil, fmt.Errorf("%s is %w", path, ErrNotPlain)
	}
	return exportOut(ctx, gitDir, "cat-file", "blob", f[2])
}
