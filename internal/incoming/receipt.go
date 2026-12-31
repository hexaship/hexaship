package incoming

import (
	"fmt"
	"strings"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
)

// Receipt is what `hexaship check` says about one version: what ran, what it found and what nobody checked.
type Receipt struct {
	Repo       string   `json:"repo"`
	Branch     string   `json:"branch,omitempty"`
	PR         int      `json:"pr,omitempty"`
	URL        string   `json:"url,omitempty"`
	Base       string   `json:"base"`
	BaseSHA    string   `json:"base_sha"`
	Head       string   `json:"head"`
	Result     string   `json:"result"`
	Complete   bool     `json:"complete"`    // false: something could not run
	BehindMain bool     `json:"behind_main"` // the version lacks the newest main commits, so no comment is posted
	Passed     bool     `json:"passed"`
	Checks     []string `json:"checks"`
	Problems   []string `json:"problems"`
	Person     []string `json:"for_you"`    // what only a person can judge
	TestDelta  []string `json:"test_delta"` // what the version did to the repo's tests, compared on this computer
	NotChecked []string `json:"not_checked"`
	Review     string   `json:"review,omitempty"`
	Notes      []string `json:"notes,omitempty"`
	Seconds    int      `json:"seconds"`
	// Since and PullRequests are set only for `check --since`: one receipt for everything merged from that date.
	Since        string    `json:"since,omitempty"`
	PullRequests []Covered `json:"pull_requests,omitempty"`
}

// Covered is one pull request whose changes are in a `check --since` receipt.
type Covered struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	URL    string   `json:"url,omitempty"`
	Into   string   `json:"merged_into,omitempty"` // set when it was not merged straight into the main branch
	Risk   []string `json:"risk,omitempty"`        // what in its own files only a person may decide on
	// SaidReverted names what says it reverted this one, when the files do not show it: it stays counted.
	SaidReverted string `json:"said_reverted_by,omitempty"`
}

const notTested = "NOT TESTED  "

// behindMain is the problem line for a version that lacks the newest main commits.
const behindMain = "the main branch has commits this version does not contain; update the pull request"

func receipt(v core.Verdict, base string) Receipt {
	r := Receipt{Repo: v.Remote, PR: v.PR, Base: base, BaseSHA: v.Base, Head: v.Head, Complete: v.Complete, Passed: v.Passed,
		Review: v.Review, Checks: []string{}, Problems: append([]string{}, v.Problems...), Person: []string{}, TestDelta: append([]string{}, v.TestDelta...), NotChecked: []string{}}
	for _, x := range v.Problems {
		if x == behindMain {
			r.BehindMain = true
		}
	}
	ran := map[string]bool{} // the steps that have a line of their own
	failed := map[string]bool{}
	has := map[string]bool{} // the steps that have a line of any kind, a NOT TESTED one too: that line says why
	others := false          // a line for something else: a scenario, so the app did start
	for _, l := range v.Checks {
		status, rest := "", ""
		for _, p := range []string{"PASS  ", "FAIL  ", notTested} {
			if strings.HasPrefix(l, p) {
				status, rest = p, strings.TrimPrefix(l, p)
			}
		}
		step := rest
		if i := strings.Index(step, ":"); i >= 0 {
			step = step[:i]
		}
		if step == "the repo's own tests" {
			step = "tests"
		}
		switch {
		case step == "build", step == "tests", step == "the app starts":
			has[step] = true
			if status != notTested {
				ran[step] = true
				failed[step] = status == "FAIL  "
			}
		case check.MigrationStep(rest): // by its exact name: not a page, and a browser check called "migrations" is not one of these
			has["migrations"] = true
		default:
			if status == "PASS  " || status == "FAIL  " {
				others = true
			}
		}
		switch {
		case strings.HasPrefix(l, notTested):
			r.NotChecked = append(r.NotChecked, strings.TrimPrefix(l, notTested))
		case strings.HasPrefix(l, "PASS  "), strings.HasPrefix(l, "FAIL  "):
			r.Checks = append(r.Checks, l)
		}
	}
	for _, x := range v.Person {
		if !strings.HasPrefix(x, "not tested: ") { // already under not checked
			r.Person = append(r.Person, x)
		}
	}
	if v.TestsNotCompared != "" {
		r.NotChecked = append(r.NotChecked, "what the change did to the tests: could not compare them ("+v.TestsNotCompared+")")
	}
	switch {
	case len(v.Checks) == 0:
		r.NotChecked = append(r.NotChecked, "building, testing and starting it: no check ran")
	default:
		if !has["build"] {
			r.NotChecked = append(r.NotChecked, "a build: the check settings name none")
		}
		why := "the check settings name none"
		if failed["build"] {
			why = "the build failed, so nothing after it ran"
		}
		if !has["tests"] {
			r.NotChecked = append(r.NotChecked, "the repo's own tests: "+why)
		}
		if !has["migrations"] {
			r.NotChecked = append(r.NotChecked, "database migrations: the check settings name no migrate command; add `migrate` to .hexaship.json on the main branch to check them")
		}
		if !has["the app starts"] && !others {
			if failed["build"] {
				r.NotChecked = append(r.NotChecked, "that the app starts: "+why)
			} else {
				r.NotChecked = append(r.NotChecked, "that the app starts: the check settings name no start command")
			}
		}
		if ran["the app starts"] {
			r.NotChecked = append(r.NotChecked, "what the pages do: the app was only started, no page was used for this change")
		} else {
			r.NotChecked = append(r.NotChecked, "any page in a browser: none was opened")
		}
	}
	if !v.Tested {
		r.NotChecked = append(r.NotChecked, "a review of the code: none ran")
	}
	// True of every receipt: no check is written from what the change claims to do.
	r.NotChecked = append(r.NotChecked, "that it does what its title or commits say: no check was written for that")
	switch {
	case !v.Complete:
		r.Result = "could not be checked in full"
	case !v.Passed:
		r.Result = "did not pass"
	case len(r.Person) > 0:
		r.Result = "passed what was checked; part of it only a person can judge"
	default:
		r.Result = "passed what was checked"
	}
	return r
}

// Sections are the receipt's lists under their titles, in the order they are shown.
func (r Receipt) Sections() []Section {
	var out []Section
	review := []string{}
	if r.Review != "" {
		review = []string{r.Review}
	}
	person, risks, covered := "For a person to judge", r.Person, []string{}
	if r.Since != "" {
		person = "Risk, for a person to judge"
		// Said only when the review ran: without it, or when it was too big, nobody read the whole change.
		if len(risks) == 0 && r.Review != "" {
			risks = []string{"Hexaship found nothing in the combined change that only a person may decide on."}
		}
		for _, p := range r.PullRequests {
			line := fmt.Sprintf("#%d %s", p.Number, p.Title)
			if p.Into != "" {
				line += " (merged into " + p.Into + ", then reached " + r.Base + ")"
			}
			if p.SaidReverted != "" {
				line += " (said to be reverted by " + p.SaidReverted + ", which its files do not confirm, so it stays counted)"
			}
			if len(p.Risk) > 0 {
				line += ". Risk: " + strings.Join(p.Risk, "; ")
			}
			covered = append(covered, line)
		}
	}
	for _, s := range []Section{{"Pull requests covered", covered}, {"Checks", r.Checks}, {"Why it did not pass", r.Problems}, {"Test delta", r.TestDelta}, {person, risks},
		{"Review", review}, {"Not checked", r.NotChecked}, {"Note", r.Notes}} {
		if len(s.Lines) > 0 {
			out = append(out, s)
		}
	}
	return out
}

type Section struct {
	Title string
	Lines []string
}

// Heading is the receipt's first line.
func (r Receipt) Heading() string {
	if r.Since != "" {
		n := "1 pull request"
		if len(r.PullRequests) != 1 {
			n = fmt.Sprintf("%d pull requests", len(r.PullRequests))
		}
		return fmt.Sprintf("%s %s since %s, %s, at %s against %s: %s", r.Repo, r.Base, r.Since, n, short(r.Head), short(r.BaseSHA), r.Result)
	}
	name := r.Branch
	if r.PR > 0 {
		name = fmt.Sprintf("#%d", r.PR)
	}
	return fmt.Sprintf("%s %s at %s against %s at %s: %s", r.Repo, name, short(r.Head), r.Base, short(r.BaseSHA), r.Result)
}
