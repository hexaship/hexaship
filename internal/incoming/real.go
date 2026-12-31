package incoming

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	jobreceipt "github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/risk"
	"github.com/hexaship/hexaship/internal/work"
)

const maxPatch = 300 << 10

// Git reads versions into the host's own bare repository under Home/incoming, which no box can mount.
type Git struct{}

func (Git) dir(remote string) string {
	return filepath.Join(core.Home(), "incoming", safeName(remote)+".git")
}

func (g Git) Change(ctx context.Context, repoDir, remote, base, head string) (Change, error) {
	var c Change
	dir, err := g.fetch(ctx, repoDir, remote, base, head)
	if err != nil {
		return c, err
	}
	if c.UpToDate, err = work.IsAncestor(ctx, dir, base, head); err != nil {
		return c, err
	}
	// What the version changes is measured from where it started. Against the newest main, every later commit of main would read
	// as this version undoing it.
	from := base
	if !c.UpToDate {
		if from, err = work.MergeBase(ctx, dir, base, head); err != nil {
			return c, err
		}
	}
	if c.Files, c.Unreadable, err = work.DiffFiles(ctx, dir, from, head); err != nil {
		return c, err
	}
	if c.Patch, c.Whole, err = work.Patch(ctx, dir, from, head, maxPatch); err != nil {
		return c, err
	}
	if c.Subjects, err = work.Subjects(ctx, dir, base, head); err != nil {
		return c, err
	}
	// Settings and rules come from the base commit only, never from the change.
	for _, f := range []struct {
		name string
		into *[]byte
	}{{".hexaship.json", &c.Profile}, {risk.RulesFile, &c.Rules}} {
		b, err := work.ReadAt(ctx, dir, base, f.name)
		switch {
		case errors.Is(err, core.ErrNotFound):
		case err != nil:
			return c, fmt.Errorf("%s on the main branch: %w", f.name, err)
		default:
			*f.into = append([]byte{}, b...)
		}
	}
	return c, nil
}

// fetch brings the commits into the bare repository of remote, from the checkout's origin, and returns its folder.
func (g Git) fetch(ctx context.Context, repoDir, remote string, shas ...string) (string, error) {
	url, err := work.OriginURL(ctx, repoDir)
	if err != nil {
		return "", err
	}
	if r, ok := github.ParseRemote(url); !ok || !strings.EqualFold(r, remote) {
		return "", errors.New("this folder's origin is not " + remote)
	}
	dir := g.dir(remote)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	}
	return dir, work.FetchCommits(ctx, dir, url, shas...)
}

// Since reads what reached the branch tip is on since a time, and the rules and settings it had before.
func (g Git) Since(ctx context.Context, repoDir, remote, tip string, since time.Time, merged map[string]bool) (Span, error) {
	dir, err := g.fetch(ctx, repoDir, remote, tip)
	if err != nil {
		return Span{}, err
	}
	return readSpan(ctx, dir, tip, since, merged)
}

// Migrates says whether the settings of the main branch at tip name a migrate command: its .hexaship.json, else this computer's
// (core.ResolveProfile, the one rule). When that cannot be told it says yes, so the version is checked again rather than trusted.
func (g Git) Migrates(ctx context.Context, repoDir, remote, tip string) bool {
	dir, err := g.fetch(ctx, repoDir, remote, tip)
	if err != nil {
		return true
	}
	return migratesAt(ctx, dir, remote, tip)
}

// migratesAt is Migrates on commits already in the git folder dir.
func migratesAt(ctx context.Context, dir, remote, tip string) bool {
	raw, err := work.ReadAt(ctx, dir, tip, core.ProfileFile)
	if err != nil && !errors.Is(err, core.ErrNotFound) {
		return true
	}
	chosen, err := core.ResolveProfile(remote, raw, err == nil)
	var p core.Profile
	if err != nil || (chosen.Raw != nil && json.Unmarshal(chosen.Raw, &p) != nil) {
		return true
	}
	return p.Migrate != ""
}

// Unchanged says whether every one of files is the same at tip as at base, in what Since fetched.
func (g Git) Unchanged(ctx context.Context, remote, base, tip string, files []string) (bool, error) {
	return unchanged(ctx, g.dir(remote), base, tip, files)
}

func unchanged(ctx context.Context, dir, base, tip string, files []string) (bool, error) {
	changed, _, err := work.DiffFiles(ctx, dir, base, tip)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(files, func(f string) bool { return slices.Contains(changed, f) }), nil
}

func readSpan(ctx context.Context, dir, tip string, since time.Time, merged map[string]bool) (s Span, err error) {
	if s.Base, s.Commits, err = work.History(ctx, dir, tip, since, merged); err != nil || s.Base == "" {
		return s, err
	}
	read := func(commit, name string) ([]byte, error) {
		b, err := work.ReadAt(ctx, dir, commit, name)
		if errors.Is(err, core.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s on the main branch: %w", name, err)
		}
		return append([]byte{}, b...), nil
	}
	if s.Rules, err = read(s.Base, risk.RulesFile); err != nil {
		return s, err
	}
	before, err := read(s.Base, ".hexaship.json")
	if err != nil {
		return s, err
	}
	after, err := read(tip, ".hexaship.json")
	if err != nil {
		return s, err
	}
	s.ProfileChanged = !bytes.Equal(before, after) || (before == nil) != (after == nil)
	s.NoProfileBefore = before == nil && after != nil
	return s, nil
}

var (
	_ History      = Git{}
	_ MergedLister = (*github.Client)(nil)
)

// TestDelta reads the tests from the version's own fetched commits. Like Change it measures from where the version started,
// and reads the test command's Makefiles from there.
func (g Git) TestDelta(ctx context.Context, remote, base, head, testCommand string) jobreceipt.Delta {
	dir := g.dir(remote)
	from := base
	if up, err := work.IsAncestor(ctx, dir, base, head); err != nil {
		return jobreceipt.Delta{Unknown: "git could not read the change: " + gitSaid(err)}
	} else if !up {
		if from, err = work.MergeBase(ctx, dir, base, head); err != nil {
			return jobreceipt.Delta{Unknown: "git could not read the change: " + gitSaid(err)}
		}
	}
	// The test command is the main branch's tip's, but its Makefiles are read at `from`: the files the version itself was built on.
	var why error
	d := jobreceipt.CompareVersion(testCommand, jobreceipt.Reader{
		Failed: func(err error) { why = err },
		Base:   func(name string) ([]byte, error) { return work.ReadAt(ctx, dir, from, name) },
		Changes: func(want func(string) bool) ([]jobreceipt.Change, error) {
			return work.ChangesIn(ctx, dir, from, head, want)
		},
	})
	if why != nil { // keep what git said, for the person
		d.Unknown += ": " + gitSaid(why)
	}
	return d
}

// gitSaid is git's reason as a receipt may show it: the receipt can be posted on a pull request, so this computer's home
// folder (where the fetched copies live) is written as ~.
func gitSaid(err error) string {
	msg := err.Error()
	if home, herr := os.UserHomeDir(); herr == nil && len(home) > 1 {
		msg = strings.ReplaceAll(msg, home, "~")
	}
	return msg
}

func (g Git) Export(ctx context.Context, remote, commit, dir string) error {
	return work.ExportCommit(ctx, g.dir(remote), commit, dir)
}

// Checks tests with package check, exactly as a job's own change is checked.
type Checks struct{ Self string }

func (c Checks) Test(ctx context.Context, name, src, head, main string, p core.Profile, needs core.Needs) ([]string, bool, bool) {
	dir := filepath.Join(core.Home(), "checks", name)
	if err := os.RemoveAll(dir); err != nil {
		return []string{"NOT TESTED  " + err.Error()}, false, false
	}
	if _, err := check.Prepare(dir, p, nil, c.Self, needs); err != nil {
		return []string{"NOT TESTED  " + err.Error()}, false, false
	}
	var out bytes.Buffer
	res, code := check.RunExport(ctx, dir, src, head, main, &out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	passed := code == 0 && res.Failed == 0 && res.NotTested == 0 && res.Passed > 0 && res.Head == head
	if passed && res.Tests != "passed" { // a build alone does not use the change
		lines = append(lines, "NOT TESTED  the repo's own tests: .hexaship.json names none")
		passed = false
	}
	return lines, passed, code != 2 && ctx.Err() == nil
}
