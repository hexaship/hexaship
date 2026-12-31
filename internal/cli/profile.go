package cli

// Which check settings a repo uses, as init, setup, doctor and status say it. The rule itself is core.ResolveProfile.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/learn"
	"github.com/hexaship/hexaship/internal/work"
)

// repoChecks is where the check settings of the repo in a.Cwd come from.
type repoChecks struct {
	top, remote, base string // remote is empty when this folder is not a checkout of a GitHub repo
	core.ProfileChoice
}

func (r repoChecks) onBase() bool { return r.Raw != nil && r.Local == "" }

func (a *App) repoChecks(ctx context.Context) (r repoChecks, err error) {
	top, _, ok := originOf(ctx, a.Cwd)
	if !ok || a.Eng == nil {
		return r, nil
	}
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	remote, base, err := a.Eng.GitHub.Remote(ctx, a.Cwd)
	if err != nil {
		return r, err
	}
	main, err := a.Eng.Work.ReadBase(ctx, a.Cwd, base, core.ProfileFile)
	if err != nil && !errors.Is(err, core.ErrNotFound) {
		return r, err
	}
	c, err := core.ResolveProfile(remote, main, err == nil)
	if err != nil {
		return r, err
	}
	return repoChecks{top: top, remote: remote, base: base, ProfileChoice: c}, nil
}

// inUse is what doctor says: which is "main" (the default branch's file) or "local: <path>", and note says when both are
// there, or why nothing could be told. All empty when there are none.
type inUse struct {
	remote, which, note string
	broken              bool   // the file on this computer cannot be used
	memory              string // the memory of the build and test box, and where the number came from
	checks              repoChecks
}

// profileInUse reads the default branch, under its own limit like each of doctor's checks: even if something it started will
// not let go, doctor goes on.
func (a *App) profileInUse(ctx context.Context) inUse {
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	done := make(chan inUse, 1)
	go func() {
		r, err := a.repoChecks(ctx)
		var local *core.LocalProfileError
		u := inUse{}
		switch {
		case errors.As(err, &local):
			u = inUse{which: "local: " + local.Path, note: local.Error(), broken: true}
		case err != nil || r.Raw == nil:
		case r.Local != "":
			u = inUse{remote: r.remote, which: "local: " + r.Local, checks: r}
		default:
			u = inUse{remote: r.remote, which: "main", checks: r}
			if r.Ignored != "" {
				u.note = r.base + " has " + core.ProfileFile + ", so the settings in " + r.Ignored + " are ignored."
			}
		}
		done <- u
	}()
	select {
	case u := <-done:
		if ctx.Err() == nil || u.which != "" {
			return u
		}
	case <-ctx.Done():
	}
	return inUse{note: "Check settings: not read in time. Run `hexaship doctor` again."}
}

// savedProfile is the file of check settings saved on this computer for the repo in a.Cwd, if there is one. It asks nothing
// of the network, and does not say whether the default branch's file wins over it.
func (a *App) savedProfile(ctx context.Context) (remote, path string) {
	_, remote, ok := originOf(ctx, a.Cwd)
	if !ok {
		return "", ""
	}
	path, err := core.LocalProfilePath(remote)
	if err != nil {
		return "", ""
	}
	if _, err := os.Lstat(path); err != nil {
		return "", ""
	}
	return remote, path
}

func savedLine(base string, already bool) string {
	first := "Saved your check settings on this computer."
	if already {
		first = "Your check settings are saved on this computer."
	}
	return first + " Jobs use them until " + core.ProfileFile + " is on " + base + "; the first job's pull request adds it."
}

// localSaved is what saveLocal did.
type localSaved struct {
	path      string
	raw       []byte
	written   bool          // saved now; otherwise it was there
	fromDraft bool          // the person said yes to the file in their folder
	proposed  core.Proposal // what was read from the repo, when one was proposed now
	notes     []string
}

// noProposal is what init says when no profile could be proposed. A commit that is not pushed says itself what to do.
func noProposal(err error) error {
	if errors.Is(err, work.ErrNotPushed) {
		return fmt.Errorf("Could not propose a profile: %w.", err)
	}
	return fmt.Errorf("Could not propose a profile: %v. Run `hexaship doctor`, then try again.", err)
}

// saveLocal makes this computer's settings for a repo whose default branch has none, keeping what is already saved. They are
// proposed from the default branch. A file in the folder is never taken silently: it may belong to the very change that will
// be checked, or have been left there by anything. When it is in no commit and git does not ignore it, a person at a terminal
// is shown it and asked.
func (a *App) saveLocal(ctx context.Context, r repoChecks, tools []Tool, canAsk bool) (s localSaved, err error) {
	path, err := core.LocalProfilePath(r.remote)
	if err != nil {
		return s, err
	}
	draft, why := folderDraft(ctx, r)
	unused := func(why string) string { return "A " + core.ProfileFile + " in this folder was not used; " + why + "." }
	copyIt := unused("to use it, copy it over "+path) + " Delete it before " + r.base + " has one, or git will stop your pull."
	if why != "" {
		s.notes = append(s.notes, unused(why))
	}
	if r.Local != "" {
		if draft != nil && !bytes.Equal(draft, r.Raw) {
			s.notes = append(s.notes, copyIt)
		}
		s.path, s.raw = r.Local, r.Raw
		return s, nil
	}
	have, err := a.readyTools(ctx, tools)
	if err != nil {
		return s, err
	}
	p, err := a.Eng.Planner.Profile(ctx, r.top, r.base, core.PlannerTool(have))
	if err != nil {
		return s, noProposal(err)
	}
	b, _ := jsonIndent(p.Profile)
	s.raw, s.proposed = []byte(string(b)+"\n"), p
	if draft != nil {
		if canAsk {
			fmt.Fprintf(a.Out, "\nProposed from %s:\n%s\nThe %s in this folder, which is in no commit:\n%s\n", r.base, s.raw, core.ProfileFile, draft)
			answer, err := a.ask(ctx, "Use the file in this folder instead of the proposal? Type yes: ")
			if err != nil {
				return s, err
			}
			s.fromDraft = strings.EqualFold(answer, "yes") || strings.EqualFold(answer, "y")
		}
		if s.fromDraft {
			s.raw = draft
			s.notes = append(s.notes, "Used the "+core.ProfileFile+" in this folder. Delete it before "+r.base+" has one, or git will stop your pull.")
		} else {
			s.notes = append(s.notes, copyIt)
		}
	}
	if s.path, err = core.SaveLocalProfile(r.remote, s.raw); err != nil {
		return s, fmt.Errorf("Could not save your check settings: %v.", err)
	}
	s.written = true
	return s, nil
}

// showSources says, under a new proposal, which file each command came from, and in a monorepo which packages a change is
// built and tested in. The person checks it before anything is used.
func (a *App) showSources(p core.Proposal) {
	line := func(s string) { a.noteLine("  "+s, s) }
	for _, k := range []struct{ key, label string }{{learn.Install, "install"}, {learn.Build, "build"}, {learn.Test, "tests"}, {learn.Migrate, "migrate"}, {learn.Rollback, "rollback"}} {
		switch from := dropControls(p.Sources[k.key]); {
		case from == "":
		case strings.HasPrefix(from, learn.NoTestsFound): // not a file the command came from
			line(fmt.Sprintf("%-7s %s", k.label, from))
		default:
			line(fmt.Sprintf("%-7s from %s", k.label, from))
		}
	}
	if len(p.Packages) == 0 {
		return
	}
	var dirs []string
	for _, m := range p.Packages {
		dirs = append(dirs, dropControls(m.Dir))
	}
	line("Packages in this repo, each to be built and tested: " + strings.Join(dirs, ", "))
}

// folderDraft is the .hexaship.json at the top of the checkout while the default branch has none. draft is set only when it
// may be offered to the person; why says why a file that is there may not.
func folderDraft(ctx context.Context, r repoChecks) (draft []byte, why string) {
	file := filepath.Join(r.top, core.ProfileFile)
	fi, err := os.Lstat(file)
	if err != nil {
		return nil, ""
	}
	switch {
	case committed(ctx, r.top, core.ProfileFile):
		return nil, "it is committed here and is not on " + r.base
	case ignored(ctx, r.top, core.ProfileFile):
		return nil, "git ignores it"
	case !fi.Mode().IsRegular() || fi.Size() > 1<<20:
		return nil, "it is not a plain file of a sensible size"
	}
	b, err := os.ReadFile(file)
	var p core.Profile
	if err != nil || json.Unmarshal(b, &p) != nil {
		return nil, "it cannot be read"
	}
	return b, ""
}

// committed says whether HEAD holds the file. When git cannot say, it counts as committed, unless there is no commit at all.
func committed(ctx context.Context, top, name string) bool {
	listed, err := gitOutput(ctx, top, "ls-tree", "--name-only", "--full-tree", "HEAD", "--", name)
	if err == nil {
		return listed != ""
	}
	_, err = gitOutput(ctx, top, "rev-parse", "-q", "--verify", "HEAD")
	return err == nil
}

// ignored says whether git ignores the file. Only git's own "no" counts as no.
func ignored(ctx context.Context, top, name string) bool {
	_, err := gitOutput(ctx, top, "check-ignore", "-q", "--", name)
	var ee *exec.ExitError
	return !(errors.As(err, &ee) && ee.ExitCode() == 1)
}

// cannotTell is what init says when it cannot see whether the default branch has the file, so writes nothing.
func cannotTell(err error) error {
	var local *core.LocalProfileError
	if errors.As(err, &local) {
		return fmt.Errorf("%w Fix or delete it, then run `hexaship init` again.", local)
	}
	why := strings.TrimSuffix(github.PlainError(err.Error()), ".")
	return fmt.Errorf("Could not read your main branch on GitHub (%s), so no check settings were written. Run `hexaship doctor`, then `hexaship init` again.", why)
}
