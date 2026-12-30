package prtext

// A description is shared with the people who work on the pull request. Hexaship rewrites only its own part of it, marked
// with two HTML comments, and leaves every other line as it is.

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	// SectionStart and SectionEnd mark Hexaship's part of a description.
	SectionStart = "<!-- hexaship: description. Hexaship rewrites the text down to the closing mark. Write your own lines above this one or below the closing one. -->"
	sectionOpen  = "<!-- hexaship: description"
	SectionEnd   = "<!-- /hexaship description -->"
	// Signature is the last line Hexaship writes, and the whole of the first description.
	Signature = "Checked by Hexaship"
)

// noMarks keeps text quoted inside the section from being read as one of the marks.
var noMarks = strings.NewReplacer("<!-- hexaship", "<!-- \u200bhexaship", "<!-- /hexaship", "<!-- \u200b/hexaship")

// Section is desc, a text of Hexaship's, between its marks.
func Section(desc string) string {
	return SectionStart + "\n" + strings.TrimRight(noMarks.Replace(desc), "\n") + "\n" + SectionEnd + "\n"
}

// Outside is body without Hexaship's marked part: what other people wrote.
func Outside(body string) string {
	lines := strings.Split(body, "\n")
	if i, k := section(lines); i >= 0 && k >= 0 {
		lines = slices.Delete(lines, i, k+1)
	}
	return strings.Join(lines, "\n")
}

// section finds the marks, each on a line of its own: -1 for one that is not there.
func section(lines []string) (start, end int) {
	start, end = -1, -1
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if start < 0 && strings.HasPrefix(t, sectionOpen) {
			start = i
		} else if start >= 0 && t == SectionEnd {
			return start, i
		}
	}
	return start, end
}

// Keep puts desc, Hexaship's new text, into old, the description as it is on GitHub now. ticket is the job's issue, or 0.
// theirs says that a line found inside the part being replaced is one only a person writes; it is kept below the part.
//
// In a description with the marks, only what is between them changes. One from before the marks loses only the lines that
// Hexaship's own template is known to have written; every other line stays, above or below the new part as it was.
func Keep(old, desc string, ticket int, theirs func(line string) bool) string {
	mine := strings.Split(strings.TrimSuffix(Section(desc), "\n"), "\n")
	lines := strings.Split(old, "\n")
	start, end := section(lines)
	if start >= 0 && end >= 0 {
		out := append(slices.Clone(lines[:start]), mine...)
		written := map[string]bool{}
		for _, l := range strings.Split(desc, "\n") {
			written[strings.TrimSpace(l)] = true
		}
		// A line quoted in a code block is not a line of the description. Hexaship closes every block it writes, so one
		// still open at the end of the part was not its own, and the lines in it are kept too.
		var open string
		var quoted []string
		for _, l := range lines[start+1 : end] {
			was := open
			open = openFence(open, l)
			switch {
			case was != "" && open == "":
				quoted = nil
			case theirs == nil || !theirs(l) || written[strings.TrimSpace(l)]:
			case open != "":
				quoted = append(quoted, l)
			default:
				out = append(out, l)
			}
		}
		out = append(out, quoted...)
		out = append(out, lines[end+1:]...)
		return endLine(strings.Join(out, "\n"))
	}
	if start >= 0 { // the closing mark was edited away: only the opening one goes, and the rest is read as unmarked
		lines = slices.Delete(lines, start, start+1)
	}
	before, after := unmarked(lines, desc, ticket)
	parts := append(before, strings.Join(mine, "\n"))
	return strings.Join(append(parts, after...), "\n\n") + "\n"
}

// fenceRe is a line that can open or close a code block: at most three spaces, three or more of one mark, then the rest.
var fenceRe = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")

// openFence is the marks of the code block open after line, when open were those before it, as CommonMark reads them: a block
// closes only on its own mark, at least as long, with nothing else on the line.
func openFence(open, line string) string {
	m := fenceRe.FindStringSubmatch(strings.TrimRight(line, "\r"))
	switch {
	case m == nil:
	case open == "":
		if m[1][0] == '~' || !strings.Contains(m[2], "`") {
			return m[1]
		}
	case strings.HasPrefix(m[1], open) && strings.TrimSpace(m[2]) == "":
		return ""
	}
	return open
}

func endLine(s string) string {
	if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return s
}

// The headings Hexaship's template writes. A description of its begins with one of the first three, or with the line
// about the checked version.
const checkedHead = "## Checked on version"

var (
	openingHeads = []string{"## Check settings", "## What you get", "## What it looks like"}
	checkedRe    = regexp.MustCompile(`^## Checked on version ([0-9a-f]{7}|unknown)$`)
	otherHeads   = []string{"## Sent back", "## Check times", "## Test delta", "## Models", "## Re-run", "## Not checked / worth knowing", "## Risk"}
	imageRe      = regexp.MustCompile(`^!\[[^\]]*\]\(https://github\.com/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+/raw/[0-9a-f]{40}/[A-Za-z0-9._-]+/[0-9a-f]{7}/[0-9]{2}\.png\)$`)
	nameRe       = regexp.MustCompile(`^\*\*.+\*\*$`)
)

// shapes are the lines of each section that differ from one version to the next, as the template words them.
var shapes = map[string]*regexp.Regexp{
	checkedHead:      regexp.MustCompile(`^- (Passed: |\*\*NOT TESTED\*\*: |and \d+ more checks passed$)`),
	"## Sent back":   regexp.MustCompile(`^- Sent back (once|twice|\d+ times) before it passed: `),
	"## Check times": regexp.MustCompile(`^- (Passed: |Failed: |and \d+ more$|Nothing was verified\.$)`),
	"## Test delta": regexp.MustCompile(`^- ((Deleted test|Test no longer runs by default|Added skip|Fewer assertions|Existing tests or helpers edited|` +
		`Removed test file|Changed test file Hexaship cannot read|Changed test file|New test file|Test script): |` +
		`Could not compare the tests: |No change found to |Not eligible for Approve for me: )`),
	"## Models": regexp.MustCompile(`^- (Builder|Reviewer): `),
	"## Re-run": regexp.MustCompile(`^- Run:$`),
	"## Not checked / worth knowing": regexp.MustCompile(`^- (Browser check not run: |and \d+ more$|\d+ check\(s\) could not be run$|` +
		`No build step is set up for this repo, so nothing was built\.$|No tests of the repo's own were run\.$|` +
		`No page was opened in a browser\.$|Something that looked like a password or key was removed from this text\.$)`),
	"## Risk": regexp.MustCompile(`^(Low|Medium|High) risk(\.$|: touches )`),
}

func trimLine(l string) string { return strings.TrimRight(l, " \t\r") }

// unmarked splits a description with no marks into what is not Hexaship's: the blocks above its text and those below. With
// nothing of Hexaship's in it, all of it goes below.
func unmarked(lines []string, desc string, ticket int) (before, after []string) {
	first, sign := -1, -1
	for i, l := range lines {
		t := trimLine(l)
		if first < 0 && (slices.Contains(openingHeads, t) || checkedRe.MatchString(t)) {
			first = i
		}
		if t == Signature {
			sign = i
		}
	}
	if first < 0 {
		first = sign // the first, bare description
	}
	if first < 0 {
		return nil, block(lines)
	}
	last := len(lines) - 1
	if sign >= first {
		last = sign
	}
	ours := make([]bool, len(lines))
	mine(lines[first:last+1], ours[first:last+1], desc, ticket)

	var run []string
	seen := false
	flush := func() {
		if seen {
			after = append(after, block(run)...)
		} else {
			before = append(before, block(run)...)
		}
		run = nil
	}
	for i, l := range lines {
		if ours[i] {
			flush()
			seen = true
			continue
		}
		run = append(run, l)
	}
	flush()
	return before, after
}

// block is run as one block with no blank lines at its ends, or nothing when it holds only blank ones.
func block(run []string) []string {
	for len(run) > 0 && strings.TrimSpace(run[0]) == "" {
		run = run[1:]
	}
	for len(run) > 0 && strings.TrimSpace(run[len(run)-1]) == "" {
		run = run[:len(run)-1]
	}
	if len(run) == 0 {
		return nil
	}
	return []string{strings.Join(run, "\n")}
}

// mine marks in ours the lines, from Hexaship's first to its last, that are provably its own.
func mine(lines []string, ours []bool, desc string, ticket int) {
	// The lines of the new text, each good for one old line. Fences and HTML are matched only as part of their block.
	same := map[string]int{}
	for _, l := range strings.Split(desc, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "```") && !strings.HasPrefix(t, "<") {
			same[trimLine(l)]++
		}
	}
	requestBlock(lines, ours, desc)
	head := ""
	for i := 0; i < len(lines); i++ {
		if ours[i] {
			continue
		}
		t := trimLine(lines[i])
		switch {
		case checkedRe.MatchString(t):
			head, ours[i] = checkedHead, true
		case slices.Contains(openingHeads, t) || slices.Contains(otherHeads, t):
			head, ours[i] = t, true
		case strings.HasPrefix(t, "#"):
			head = "theirs" // a section a person added: all of it stays
		case t == Signature:
			ours[i] = true
		case head == "theirs" || t == "":
		case head == "## Check settings":
			ours[i] = t == "- "+SettingsAdded || t == "- "+SettingsDiffer
		case same[t] > 0:
			same[t]--
			ours[i] = true
		case head == "## What it looks like":
			k := i + 1
			for k < len(lines) && trimLine(lines[k]) == "" {
				k++
			}
			ours[i] = imageRe.MatchString(t) || nameRe.MatchString(t) && k < len(lines) && imageRe.MatchString(trimLine(lines[k]))
		case head == "## Re-run" && t == "  ```sh" && i+2 < len(lines) && trimLine(lines[i+2]) == "  ```":
			ours[i], ours[i+1], ours[i+2] = true, true, true
			i += 2
		case head == "## Risk" && ticket > 0 && t == "Closes #"+strconv.Itoa(ticket):
			ours[i] = true
		default:
			ours[i] = shapes[head] != nil && shapes[head].MatchString(t)
		}
	}
	// The blank lines inside Hexaship's text go with it.
	for i := 0; i < len(lines); {
		if ours[i] || strings.TrimSpace(lines[i]) != "" {
			i++
			continue
		}
		k := i
		for k < len(lines) && !ours[k] && strings.TrimSpace(lines[k]) == "" {
			k++
		}
		if i > 0 && ours[i-1] && (k == len(lines) || ours[k]) {
			for ; i < k; i++ {
				ours[i] = true
			}
		}
		i = k
	}
}

// requestBlock marks the folded request when it reads exactly as Hexaship writes it now.
func requestBlock(lines []string, ours []bool, desc string) {
	from, to := strings.Index(desc, "<details>\n<summary>Request</summary>"), strings.LastIndex(desc, "</details>")
	if from < 0 || to < from {
		return
	}
	want := strings.Split(desc[from:to+len("</details>")], "\n")
	for i := 0; i+len(want) <= len(lines); i++ {
		if slices.EqualFunc(lines[i:i+len(want)], want, func(a, b string) bool { return trimLine(a) == trimLine(b) }) {
			for k := range want {
				ours[i+k] = true
			}
			return
		}
	}
}
