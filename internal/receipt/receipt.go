package receipt

import (
	"fmt"
	"strings"
)

// NothingVerified is said when no build, test or browser check ran.
const NothingVerified = "Nothing was verified."

// Check is one check that ran: "passed" or "failed".
type Check struct {
	Name    string  `json:"name"`
	Status  string  `json:"status"`
	Seconds float64 `json:"seconds,omitempty"`
}

// Receipt is what is kept about one checked version.
type Receipt struct {
	Head       string   `json:"head"`
	Checks     []Check  `json:"checks,omitempty"`
	Delta      Delta    `json:"test_delta"`
	NotChecked []string `json:"not_checked,omitempty"`
	Builder    string   `json:"builder"`
	Reviewer   string   `json:"reviewer"`
	// BuilderProfile and ReviewerProfile name the instructions ("soul") each role ran with; empty on a receipt from before them.
	BuilderProfile  string `json:"builder_profile,omitempty"`
	ReviewerProfile string `json:"reviewer_profile,omitempty"`
	// Review is how the agent review of this version ended: "passed", "failed", or empty when none ran on it.
	Review string `json:"review,omitempty"`
	// SentBack is what failed each time an earlier version went back to the builder, oldest first, in a few words. It is set
	// only on a version that passed.
	SentBack []string `json:"sent_back,omitempty"`
	ReRun    []string `json:"rerun,omitempty"`
}

// SentBackLine says how often the change went back to the builder before it passed, and why; empty when it never did.
func (r Receipt) SentBackLine() string {
	n := len(r.SentBack)
	if n == 0 {
		return ""
	}
	var what []string
	for i := 0; i < n; {
		same := i + 1
		for same < n && r.SentBack[same] == r.SentBack[i] {
			same++
		}
		w := r.SentBack[i]
		if same-i > 1 {
			w += " " + times(same-i)
		}
		what = append(what, w)
		i = same
	}
	return "Sent back " + times(n) + " before it passed: " + strings.Join(what, ", then ") + "."
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

// Line is a check in words, with how long it took when that is known.
func (c Check) Line() string {
	if c.Status == "passed" {
		return "Passed: " + c.named()
	}
	return "Failed: " + c.named()
}

func (c Check) named() string {
	if c.Seconds > 0 {
		return c.Name + " (" + Took(c.Seconds) + ")"
	}
	return c.Name
}

// NotRun starts a line about a check that was set up and did not run.
const NotRun = "NOT TESTED  "

// Took is a duration as a person reads it.
func Took(seconds float64) string {
	switch {
	case seconds < 1:
		return "under 1s"
	case seconds < 60:
		return fmt.Sprintf("%.0fs", seconds)
	}
	n := int(seconds + 0.5)
	return fmt.Sprintf("%dm %ds", n/60, n%60)
}

const maxListed = 20

func listed(label string, in []string) []string {
	var out []string
	for i, s := range in {
		if i == maxListed {
			return append(out, fmt.Sprintf("%s: and %d more", label, len(in)-maxListed))
		}
		out = append(out, label+": "+s)
	}
	return out
}

// Lines is the test delta, one fact each. It never says more than was compared.
func (d Delta) Lines() []string {
	if d.Unknown != "" {
		return []string{"Could not compare the tests: " + d.Unknown}
	}
	var tests []string
	tests = append(tests, listed("Deleted test", d.Deleted)...)
	tests = append(tests, listed("Test no longer runs by default", d.Hidden)...)
	tests = append(tests, listed("Added skip", d.Skips)...)
	tests = append(tests, listed("Fewer assertions", d.Weakened)...)
	tests = append(tests, listed("Existing tests or helpers edited", d.Edited)...)
	tests = append(tests, listed("Removed test file", d.Removed)...)
	tests = append(tests, listed("Changed test file Hexaship cannot read", d.Unread)...)
	tests = append(tests, listed("Changed test file", d.Changed)...)
	tests = append(tests, listed("New test file", d.Added)...)
	if len(tests) == 0 {
		tests = []string{NoTestChange}
	}
	out := append(tests, listed("Test script", d.Script)...)
	if len(d.Script) == 0 {
		watched := d.Watched
		if watched == "" {
			watched = ".hexaship.json, package.json test scripts and Makefile test targets"
		}
		out = append(out, "No change found to how the tests run, from what was compared: "+watched+".")
	}
	return out
}

// NoTestChange is said when no test file Hexaship knows of changed.
const NoTestChange = "No change found to Go, JavaScript, TypeScript, Python or Rust tests. Test files in other languages are noticed by name only."

// ReviewLine says how the agent review of this version ended. A review reads the change; it does not run it.
func (r Receipt) ReviewLine() string {
	switch r.Review {
	case "passed":
		return "PASS  the review (an agent read the change; it ran nothing)"
	case "failed":
		return "FAIL  the review"
	}
	return "No review ran on this version."
}

// Text is the receipt as the command line shows it. notes are further things that were not checked, from the job's history.
func (r Receipt) Text(notes ...string) string {
	var b strings.Builder
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		b.WriteString(title + ":\n")
		for _, l := range lines {
			mark := ""
			for _, m := range []string{"PASS  ", "FAIL  ", NotRun} { // the words every surface uses
				if rest, ok := strings.CutPrefix(l, m); ok {
					mark, l = m, rest
				}
			}
			b.WriteString("  - " + mark + strings.Join(strings.Fields(l), " ") + "\n")
		}
	}
	head := r.Head
	if len(head) > 7 {
		head = head[:7]
	}
	fmt.Fprintf(&b, "Receipt for version %s\n", head)
	var checked []string
	for _, c := range r.Checks {
		word := "FAIL  "
		if c.Status == "passed" {
			word = "PASS  "
		}
		checked = append(checked, word+c.named())
	}
	if len(checked) == 0 {
		checked = []string{NothingVerified}
	}
	checked = append(checked, r.ReviewLine())
	if l := r.SentBackLine(); l != "" {
		checked = append(checked, l)
	}
	section("Checked", checked)
	delta := r.Delta.Lines()
	if why := r.Delta.Blocks(); len(why) > 0 {
		delta = append(delta, "Not eligible for Approve for me: "+strings.Join(why, "; ")+".")
	}
	section("Test delta", delta)
	var not []string
	for _, n := range notes { // first: they are about this request in particular
		if n != "" {
			not = append(not, n)
		}
	}
	not = append(not, r.NotChecked...)
	if len(not) == 0 {
		not = []string{"Nothing was reported as not checked."}
	}
	section("Not checked", not)
	section("Models", r.ModelLines())
	section("Re-run", r.ReRun)
	return b.String()
}

// ModelLines are the receipt's model lines, each with the instructions its role ran with: the same in the terminal and on the
// pull request.
func (r Receipt) ModelLines() []string {
	return []string{"Builder: " + r.Builder + profile(r.BuilderProfile), "Reviewer: " + r.Reviewer + profile(r.ReviewerProfile)}
}

// profile is how the receipt adds a role's instructions to its model line.
func profile(name string) string {
	if name == "" {
		return ""
	}
	return ", profile \"" + name + "\""
}

// Named is a tool with the model it was told to use for a run, as the receipt says it.
func Named(tool, model string) string {
	if model == "" {
		model = "its own default model"
	}
	return tool + " (" + model + ")"
}

// Unreadable is a changed file that could not be read to compare the tests, so the comparison fails safe.
type Unreadable struct {
	Path, Why string
}

func (u *Unreadable) Error() string { return u.Path + " " + u.Why }
