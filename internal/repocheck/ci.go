package repocheck

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/learn"
)

// runsTests finds where one of the workflows runs the test command: the same test runner when the command names one, else
// every command in it. Whole commands are compared, word for word: "echo go test" and "make test-lint" run no tests.
func runsTests(ws []learn.Workflow, command string) (where string, ok bool) {
	test := learn.Commands(command)
	var alike [][]string
	for _, seg := range test {
		for _, group := range learn.Runners {
			if slices.ContainsFunc(group, func(r string) bool { return learn.StartsWith(seg, strings.Fields(r)) }) {
				for _, r := range group {
					alike = append(alike, strings.Fields(r))
				}
			}
		}
	}
	find := func(wanted [][]string) (string, bool) {
		for _, w := range ws {
			for _, l := range w.Runs {
				for _, got := range learn.Commands(l.Text) {
					if slices.ContainsFunc(wanted, func(x []string) bool { return learn.StartsWith(got, x) }) {
						return fmt.Sprintf("%s:%d", w.Name, l.Line), true
					}
				}
			}
		}
		return "", false
	}
	if len(alike) > 0 {
		return find(alike)
	}
	for _, seg := range test {
		if where, ok = find([][]string{seg}); !ok {
			return "", false
		}
	}
	return where, ok
}

// ciFinding says whether checks run on pull requests and whether they run the tests. prErr means the merged pull requests
// could not be read.
func ciFinding(files fs.FS, base, test string, prs []github.MergedPR, prErr error) Finding {
	f := Finding{ID: IDCI, Why: "Tests that do not run on a pull request do not stop a broken change."}
	add := "Add a GitHub Actions workflow that runs on pull_request"
	if test != "" {
		add += " and runs `" + test + "`"
	}
	add += "."
	all := learn.ReadWorkflows(files)
	var onPR []learn.Workflow
	var names, seenNames, unchecked, failing []string
	for _, w := range all {
		if w.Covers(base) {
			onPR, names = append(onPR, w), append(names, w.Name)
		}
	}
	for _, p := range prs {
		n := fmt.Sprintf("#%d", p.Number)
		if len(p.Checks) == 0 {
			unchecked = append(unchecked, n)
		}
		if len(p.Failed) > 0 {
			failing = append(failing, n)
		}
		seenNames = append(seenNames, p.Checks...)
	}
	slices.Sort(seenNames)
	seenNames = slices.Compact(seenNames)
	f.Evidence = names
	if len(onPR) == 0 {
		why := "there is no workflow on the main branch"
		if len(all) > 0 {
			why = "no workflow runs on pull requests into " + base
			for _, w := range all {
				f.Evidence = append(f.Evidence, w.Name)
			}
		}
		switch {
		case prErr != nil:
			f.Status, f.Fact, f.Fix = Unknown, why+", and GitHub would not show the checks on merged pull requests", "Run `hexaship doctor`, then run this again."
		case len(seenNames) > 0:
			f.Status, f.Fact = Unknown, why+"; merged pull requests show "+few(seenNames)+", and whether that runs the tests cannot be told"
			f.Fix = add
		default:
			f.Status, f.Fact, f.Fix = Fail, "no check runs on pull requests: "+why, add
		}
		return f
	}
	var where string
	found := test == ""
	if test != "" {
		where, found = runsTests(onPR, test)
	}
	reuses := slices.ContainsFunc(onPR, func(w learn.Workflow) bool { return w.Reuses })
	switch {
	case !found && reuses:
		f.Status, f.Fact = Unknown, "pull requests run a workflow called from another file, so whether it runs the tests cannot be told"
		f.Fix = "Check that it runs `" + test + "`."
	case !found:
		f.Status, f.Fact = Warn, "the pull request workflows do not run `"+test+"` or its test runner by name"
		f.Fix = "Add a step that runs `" + test + "` on pull_request."
	case len(unchecked) > 0:
		f.Status, f.Fact = Warn, fmt.Sprintf("%d of the last %d merged pull requests had no check (%s)", len(unchecked), len(prs), few(unchecked))
		f.Fix, f.Admin = "A repo admin makes the check required: Settings > Rules > Rulesets, require status checks to pass.", true
	case len(failing) > 0:
		f.Status, f.Fact = Warn, fmt.Sprintf("%d of the last %d merged pull requests were merged with a failing check (%s)", len(failing), len(prs), few(failing))
		f.Fix, f.Admin = "A repo admin makes the check required: Settings > Rules > Rulesets, require status checks to pass.", true
	default:
		f.Status, f.Fact, f.Why = OK, "pull requests run checks", ""
		if where != "" {
			f.Fact, f.Evidence = "pull requests run the tests ("+where+")", []string{where}
		}
		if prErr != nil {
			f.Fact += "; the checks on merged pull requests could not be read"
		}
	}
	return f
}
