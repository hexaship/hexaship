package cli

// `hexaship doctor --repo`: what keeps changes to this repo from being proven. The findings are package repocheck's; a yes
// to the suggested issues goes the way of `plan approve` (plancmd.go), and nothing else here writes anywhere.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/repocheck"
	"github.com/hexaship/hexaship/internal/roadmap"
)

const defaultSuggest, mostSuggest = 3, 20

// suggestFlag is --suggest, --suggest=N, or --suggest followed by N.
type suggestFlag struct {
	on, bad bool
	n       int
}

func (s *suggestFlag) String() string   { return "" }
func (s *suggestFlag) IsBoolFlag() bool { return true }
func (s *suggestFlag) Set(v string) error {
	switch v {
	case "true":
		s.on, s.n, s.bad = true, defaultSuggest, false
		return nil
	case "false":
		s.on, s.n, s.bad = false, 0, false
		return nil
	}
	// A wrong number is said by the command, in its own words, not by the flag package.
	n, err := strconv.Atoi(v)
	s.on, s.n, s.bad = true, n, err != nil || n < 1 || n > mostSuggest
	return nil
}

type repoOptions struct {
	repo, quick, twice, extras *bool
	noScorecard                *bool
	suggest                    suggestFlag
}

func repoFlags(fs *flag.FlagSet) *repoOptions {
	o := &repoOptions{repo: fs.Bool("repo", false, ""), quick: fs.Bool("quick", false, ""), twice: fs.Bool("twice", false, ""),
		extras: fs.Bool("suggest-extras", false, ""), noScorecard: fs.Bool("no-scorecard", false, "")}
	fs.Var(&o.suggest, "suggest", "")
	return o
}

func (o *repoOptions) asked() bool {
	return *o.repo || *o.quick || *o.twice || *o.extras || *o.noScorecard || o.suggest.on
}

func (a *App) doctorRepo(ctx context.Context, jsonOut, install, verbose bool, o *repoOptions) (int, error) {
	const how = "Write: hexaship doctor --repo [--quick] [--twice] [--no-scorecard] [--suggest [N]] [--suggest-extras]"
	if !*o.repo || install || verbose {
		return 2, usageError("--quick, --twice, --no-scorecard and --suggest go with --repo, and --install, --build-image and --verbose do not. " + how)
	}
	if o.suggest.on && len(a.pos) == 1 {
		_ = o.suggest.Set(a.pos[0])
	} else if len(a.pos) > 0 {
		return 2, usageError(how)
	}
	if o.suggest.bad {
		return 2, usageError(fmt.Sprintf("--suggest takes a number from 1 to %d. %s", mostSuggest, how))
	}
	if *o.extras && !o.suggest.on {
		return 2, usageError("--suggest-extras goes with --suggest. " + how)
	}
	gh, ok := a.Eng.GitHub.(repocheck.GitHub)
	src, ok2 := a.Eng.Work.(repocheck.Source)
	if !ok || !ok2 {
		return 1, errors.New("This build cannot check a repo.")
	}
	plans, ok := a.Eng.GitHub.(roadmap.GitHub)
	if o.suggest.on && !ok {
		return 1, errors.New("This build cannot make plans.")
	}
	c := repocheck.Checker{GitHub: gh, Source: src, Agents: a.Eng.Agents, Tests: a.RepoTests, Jobs: a.Eng.Store, Scorecard: a.Scorecard}
	if !jsonOut {
		c.Progress = func(s string) { fmt.Fprintln(a.Err, s) }
	}
	r, err := c.Check(ctx, a.Cwd, repocheck.Options{Quick: *o.quick, Twice: *o.twice, NoScorecard: *o.noScorecard})
	if err != nil {
		return 1, err
	}
	var d *roadmap.Draft
	if o.suggest.on {
		if ms := repocheck.Suggest(r, o.suggest.n, *o.extras); ms != nil {
			private, err := plans.Private(ctx, r.Repo)
			if err != nil {
				return 1, err
			}
			if d, err = roadmap.Keep(roadmap.Draft{Remote: r.Repo, Base: r.Base, SHA: r.SHA, Goal: repocheck.Goal, Private: private, Milestones: ms}); err != nil {
				return 1, err
			}
		}
	}
	const nothing = "Nothing to make an issue of."
	if jsonOut {
		out := map[string]any{"repo": r.Repo, "base": r.Base, "version": r.SHA, "settings": r.Settings, "findings": r.Findings}
		if r.File != "" {
			out["settings_file"] = r.File
		}
		if len(r.Notes) > 0 {
			out["notes"] = r.Notes
		}
		switch {
		case d != nil:
			out["plan"] = a.planJSON(d)
		case o.suggest.on:
			out["plan"], out["message"] = nil, nothing
		}
		a.printJSON(out)
		return 0, nil
	}
	a.printRepoCheck(r)
	switch {
	case d != nil:
		fmt.Fprintln(a.Out)
		a.showPlan(d, false)
		return a.offerPlan(ctx, d, false)
	case o.suggest.on:
		fmt.Fprintln(a.Out, nothing)
	}
	return 0, nil
}

var findingLabels = map[string]string{repocheck.IDTests: "Tests", repocheck.IDNoTests: "Test command", repocheck.IDCI: "CI",
	repocheck.IDReview: "Review rule", repocheck.IDBrowser: "Browser check", repocheck.IDSlow: "Slow tests",
	repocheck.IDFlaky: "Flaky tests", repocheck.IDLockfile: "Lockfile"}

var findingMarks = map[repocheck.Status]mark{repocheck.OK: passed, repocheck.Warn: amber, repocheck.Unknown: amber, repocheck.Fail: failed}

// printRepoCheck is all the text of the repo check, in one place: one line a finding, the rest of what is said under it.
func (a *App) printRepoCheck(r *repocheck.Report) {
	from := map[string]string{"main": ".hexaship.json on " + r.Base, "local": r.File + " on this computer", "none": "none", "unreadable": "could not be read"}
	fmt.Fprintf(a.Out, "Repo check: %s, %s at %s. Check settings: %s.\n", r.Repo, r.Base, short(r.SHA), from[r.Settings])
	indent := strings.Repeat(" ", labelWidth+4) // under what the row says
	for _, f := range r.Findings {
		label := findingLabels[f.ID]
		if f.Source == repocheck.SourceScorecard {
			label = "Scorecard"
		}
		if label == "" {
			label = "Also"
		}
		detail := f.Fact
		if f.Source == repocheck.SourceScorecard {
			detail = strings.TrimPrefix(detail, "Scorecard ") // the row already says it
		}
		why, fix := strings.Split(f.Why, "\n"), strings.Split(f.Fix, "\n")
		if f.Status != repocheck.OK && f.Fix != "" {
			detail += "   Fix: " + fix[0]
		}
		a.row(findingMarks[f.Status], label, detail)
		if f.Status == repocheck.OK {
			continue
		}
		for _, w := range why {
			if w != "" {
				fmt.Fprintln(a.Out, indent+"Why: "+w)
			}
		}
		for _, x := range fix[1:] {
			fmt.Fprintln(a.Out, indent+"Fix: "+x)
		}
		if f.Source == repocheck.SourceScorecard {
			for _, e := range f.Evidence {
				fmt.Fprintln(a.Out, indent+"Seen: "+e)
			}
		}
		if strings.HasPrefix(f.ID, repocheck.IDExtra) {
			fmt.Fprintln(a.Out, indent+"Seen in "+strings.Join(f.Evidence, ", "))
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintln(a.Out, n)
	}
}
