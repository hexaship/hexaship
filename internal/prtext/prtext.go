// Package prtext writes the description of the pull request a person opens: short, plain, with pictures.
// Everything that came from an agent or from the request is untrusted: it is escaped, cut short, and cannot
// notify anyone, link anywhere or show an image of its own.
package prtext

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/scrub"
)

const (
	MaxPictures  = 4
	MaxPictureKB = 1024
	maxChecks    = 30
	maxFindings  = 5
	zwsp         = "\u200b"
)

// Picture is one screenshot already stored by core.GitHub.Pictures. Name is the check's name.
type Picture struct{ Name, URL string }

var urlRe = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+/raw/[A-Za-z0-9]+/[A-Za-z0-9._/-]+\.png$`)

// scrubJob removes credentials from every untrusted text that Body can publish.
func scrubJob(j core.Job, r check.Result, pics []Picture) (core.Job, check.Result, []Picture, bool) {
	hit := false
	sc := func(s string) string {
		out, h := Scrub(s)
		hit = hit || h
		return out
	}
	scs := func(in []string) []string {
		var out []string
		for _, s := range in {
			out = append(out, sc(s))
		}
		return out
	}
	j.Request = sc(j.Request)
	j.Plan.Summary, j.Plan.Title = sc(j.Plan.Summary), sc(j.Plan.Title)
	j.Plan.Steps, j.Plan.Touches = scs(j.Plan.Steps), scs(j.Plan.Touches)
	j.Findings = append([]core.Finding(nil), j.Findings...)
	for i := range j.Findings {
		j.Findings[i].Text, j.Findings[i].File = sc(j.Findings[i].Text), sc(j.Findings[i].File)
	}
	r.Scenarios = append(r.Scenarios[:0:0], r.Scenarios...)
	for i := range r.Scenarios {
		r.Scenarios[i].Name = sc(r.Scenarios[i].Name)
	}
	pics = append([]Picture(nil), pics...)
	for i := range pics {
		pics[i].Name = sc(pics[i].Name)
	}
	return j, r, pics, hit
}

// What a pull request says about its .hexaship.json: fixed words, nothing from an agent.
const (
	SettingsAdded  = "Adds .hexaship.json: Hexaship's check settings from this computer, so the checks also apply on GitHub. Review it with the change."
	SettingsDiffer = "The .hexaship.json here is not the same as the check settings it was checked with or the ones now in use. Read the file before merging."
)

// WithSettings puts those notes on top of a description.
func WithSettings(body string, notes ...string) string {
	if len(notes) == 0 {
		return body
	}
	return "## Check settings\n\n- " + strings.Join(notes, "\n- ") + "\n\n" + body
}

// WithReceipt adds what the receipt says beyond the checks: what happened to the tests, who built and reviewed the change,
// how long the checks took and how to run them again. It goes above the risk. File and test names come from the change, so
// they are escaped like anything else from an agent.
func WithReceipt(body string, r receipt.Receipt) string {
	var b strings.Builder
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		b.WriteString("## " + title + "\n\n")
		for _, l := range lines {
			l, _ = Scrub(l)
			b.WriteString("- " + inline(l, 250) + "\n")
		}
		b.WriteString("\n")
	}
	if l := r.SentBackLine(); l != "" {
		section("Sent back", []string{l})
	}
	var took []string
	for i, c := range r.Checks {
		if i == maxChecks {
			took = append(took, fmt.Sprintf("and %d more", len(r.Checks)-maxChecks))
			break
		}
		took = append(took, c.Line())
	}
	if len(took) == 0 {
		took = []string{receipt.NothingVerified}
	}
	section("Check times", took)
	delta := r.Delta.Lines()
	if why := r.Delta.Blocks(); len(why) > 0 {
		delta = append(delta, "Not eligible for Approve for me: "+strings.Join(why, "; ")+".")
	}
	section("Test delta", delta)
	section("Models", r.ModelLines())
	if len(r.ReRun) > 0 {
		b.WriteString("## Re-run\n\n")
		for _, l := range r.ReRun {
			l, _ = Scrub(l)
			cmd, note := rerunParts(l)
			if note != "" {
				b.WriteString("- " + inline(note, 250) + "\n\n")
			} else {
				b.WriteString("- Run:\n\n")
			}
			b.WriteString(codeBlock(cmd, 1000))
		}
		b.WriteString("\n")
	}
	return strings.Replace(body, "## Risk\n", b.String()+"## Risk\n", 1)
}

// rerunParts splits a re-run line into the command and what is said about it. The command is shown as code so a person can
// copy it as it is: as plain text the commit id would carry the invisible space that stops GitHub's links, and fail in git.
func rerunParts(l string) (cmd, note string) {
	if i := strings.Index(l, "git checkout "); i > 0 {
		return l[i:], strings.TrimSuffix(strings.TrimSpace(l[:i]), ":")
	}
	if c, n, ok := strings.Cut(l, "  ("); ok {
		return strings.TrimSpace(c), "(" + n
	}
	return l, ""
}

// noHTML shows angle brackets as themselves: nothing anybody wrote can open a tag or a comment in a description.
var noHTML = strings.NewReplacer("<", "&lt;", ">", "&gt;")

// tagRe is what opens a tag or a comment. A redirect ("< file") does not.
var tagRe = regexp.MustCompile(`<[!/?A-Za-z]`)

// codeBlock is s as an indented fenced block under a list item, on one line, with a fence no backtick run in s can close. s is
// cleaned first: the block is pasted into a shell, so no bidi override or invisible character may make it read as other than
// it runs. A command over max is not cut (a cut command still looks runnable): it says where to find it instead. So does one
// holding what would open a tag or a comment, since escaping it would change what runs.
func codeBlock(s string, max int) string {
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", "\u2028", " ", "\u2029", " ").Replace(clean(s)) // spaces inside the command are kept as they are
	if len([]rune(s)) > max {
		return "  The command is too long to show here; run `hexaship show` on this job, or use the build and test commands in `.hexaship.json`.\n\n"
	}
	if tagRe.MatchString(s) {
		return "  The command reads as HTML and is not shown here; run `hexaship show` on this job.\n\n"
	}
	fence := "```"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	return "  " + fence + "sh\n  " + s + "\n  " + fence + "\n\n"
}

// Body is the whole new description. The request is published only when the repo is private. removed is true when something that looked like a
// credential was cut out of the text; the text then says so. notRun is the browser checks that were left out, "name: why." each.
func Body(j core.Job, r check.Result, pics []Picture, private bool, notRun ...string) (body string, removed bool) {
	j, r, pics, removed = scrubJob(j, r, pics)
	var b strings.Builder
	sha := short(r.Head, j.Passed)

	if s := inline(j.Plan.Summary, 700); s != "" {
		fmt.Fprintf(&b, "## What you get\n\n%s\n\n", s)
	}

	var shown []Picture
	for _, p := range pics {
		if urlRe.MatchString(p.URL) && len(shown) < MaxPictures {
			shown = append(shown, p)
		}
	}
	if len(shown) > 0 {
		b.WriteString("## What it looks like\n\n")
		for _, p := range shown {
			name := inline(p.Name, 100)
			if name == "" {
				name = "Check"
			}
			fmt.Fprintf(&b, "**%s**\n\n![%s](%s)\n\n", name, name, p.URL)
		}
	}

	fmt.Fprintf(&b, "## Checked on version %s\n\n", sha)
	n, more := 0, 0
	for _, s := range r.Scenarios {
		if s.Status != "passed" {
			continue
		}
		if n >= maxChecks {
			more++
			continue
		}
		fmt.Fprintf(&b, "- Passed: %s\n", inline(s.Name, 150))
		n++
	}
	if more > 0 {
		fmt.Fprintf(&b, "- and %d more checks passed\n", more)
	}
	if r.Build == "passed" {
		b.WriteString("- Passed: the build\n")
	}
	if r.Tests == "passed" {
		b.WriteString("- Passed: the repo's own tests\n")
	}
	var findings []core.Finding
	for _, f := range j.Findings {
		if f.Step == core.StepSettings { // said on top (WithSettings)
			continue
		}
		if f.Step != core.StepNotTested {
			findings = append(findings, f)
			continue
		}
		fmt.Fprintf(&b, "- **NOT TESTED**: %s\n", inline(strings.TrimPrefix(f.Text, "Not tested: "), 250))
	}
	b.WriteString("\n")

	var notes []string
	for _, n := range notRun {
		n, hit := Scrub(n)
		removed = removed || hit
		notes = append(notes, "Browser check not run: "+inline(n, 250))
	}
	for i, f := range findings {
		if i == maxFindings {
			notes = append(notes, fmt.Sprintf("and %d more", len(findings)-maxFindings))
			break
		}
		line := inline(f.Text, 200)
		if line == "" {
			continue
		}
		if f.File != "" {
			line += " (" + inline(f.File, 80) + ")"
		}
		notes = append(notes, line)
	}
	if r.NotTested > 0 {
		notes = append(notes, fmt.Sprintf("%d check(s) could not be run", r.NotTested))
	}
	if r.Build == "none" {
		notes = append(notes, "No build step is set up for this repo, so nothing was built.")
	}
	if r.Tests == "none" {
		notes = append(notes, "No tests of the repo's own were run.")
	}
	if len(r.Scenarios) == 0 {
		notes = append(notes, "No page was opened in a browser.")
	}
	if removed {
		notes = append(notes, "Something that looked like a password or key was removed from this text.")
	}
	if len(notes) > 0 {
		b.WriteString("## Not checked / worth knowing\n\n")
		for _, l := range notes {
			b.WriteString("- " + l + "\n")
		}
		b.WriteString("\n")
	}

	fmt.Fprintf(&b, "## Risk\n\n%s\n\n", riskLine(j.Plan))

	if req := strings.TrimSpace(j.Request); req != "" && private {
		b.WriteString("<details>\n<summary>Request</summary>\n\n")
		b.WriteString(fence(noHTML.Replace(clip(req, 2000))))
		b.WriteString("\n</details>\n\n")
	}
	if j.Ticket > 0 {
		fmt.Fprintf(&b, "Closes #%d\n\n", j.Ticket)
	}
	b.WriteString(Signature + "\n")
	return b.String(), removed
}

func riskLine(p core.Plan) string {
	level := strings.ToLower(strings.TrimSpace(p.Risk))
	switch level {
	case "low", "medium", "high":
	default:
		level = "high"
	}
	var touches []string
	for _, t := range p.Touches {
		if t = inline(t, 40); t != "" {
			touches = append(touches, t)
		}
	}
	if len(touches) > 5 {
		touches = touches[:5]
	}
	what := strings.Join(touches, ", ")
	l := strings.ToUpper(level[:1]) + level[1:]
	switch {
	case what == "":
		return l + " risk."
	case level == "high":
		return l + " risk: touches " + what + ", so it needs your own yes."
	default:
		return l + " risk: touches " + what + "."
	}
}

func short(head, fallback string) string {
	for _, s := range []string{head, fallback} {
		if len(s) >= 7 && regexp.MustCompile(`^[0-9a-f]+$`).MatchString(s) {
			return s[:7]
		}
	}
	return "unknown"
}

// clean drops control characters but keeps newlines and tabs.
func clean(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1 // also removes our own look-alike zero-width characters
		}
		return r
	}, s)
}

func clip(s string, max int) string {
	s = clean(s)
	if r := []rune(s); len(r) > max {
		return strings.TrimSpace(string(r[:max])) + "…"
	}
	return s
}

// inline makes one safe line of text for markdown and HTML.
func inline(s string, max int) string {
	s = strings.Join(strings.Fields(clean(s)), " ")
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max])) + "…"
	}
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '\\', '`', '*', '_', '[', ']', '(', ')', '#', '!', '|', '~', '{', '}':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '@':
			b.WriteString("@" + zwsp)
		default:
			b.WriteRune(r)
		}
	}
	out := strings.ReplaceAll(b.String(), "://", ":"+zwsp+"//")
	out = wwwRe.ReplaceAllString(out, "${1}"+zwsp+".")
	// GitHub turns GH-12 and any 7 to 40 hex characters (a commit) into links; # was escaped above.
	out = ghRefRe.ReplaceAllString(out, "${1}"+zwsp+"-${2}")
	return shaRe.ReplaceAllStringFunc(out, func(m string) string { return m[:3] + zwsp + m[3:] })
}

var (
	wwwRe   = regexp.MustCompile(`(?i)(www)\.`)
	ghRefRe = regexp.MustCompile(`(?i)\b(GH)-(\d+)`)
	shaRe   = regexp.MustCompile(`\b[0-9a-fA-F]{7,40}\b`)
)

// Title makes the one line used as pull request title and merge subject, from text an agent may have written:
// one line, no [skip ci] style tokens, no closing keyword with a reference, no references or mentions at all,
// at most 72 characters. GitHub adds " (#n)" to the subject itself.
func Title(s string) string {
	s, _ = Scrub(clean(s))
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s = bracketRe.ReplaceAllString(s, " ")
	s = skipRe.ReplaceAllString(s, " ")
	s = closeRe.ReplaceAllString(s, " ")
	s = refRe.ReplaceAllString(s, " ")
	s = strings.NewReplacer("@", "", "#", "").Replace(s)
	s = rawSHARe.ReplaceAllStringFunc(s, func(m string) string {
		if strings.ContainsAny(m, "0123456789") {
			return " "
		}
		return m
	})
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 72 {
		s = string(r[:72])
	}
	if s = strings.TrimSpace(s); s == "" {
		return "Change by Hexaship"
	}
	return s
}

var (
	bracketRe = regexp.MustCompile(`\[[^\]]*\]|\*{3}[A-Za-z_ ]+\*{3}`)
	skipRe    = regexp.MustCompile(`(?i)\bskip[- ](ci|checks|actions|tests)\b[:\s]*(true)?|\b(ci|actions)[- ]skip\b|\bno[- ]ci\b`)
	closeRe   = regexp.MustCompile(`(?i)\b(close[sd]?|fix(e[sd])?|resolve[sd]?)\b[:\s]*([A-Za-z0-9._-]+/[A-Za-z0-9._-]+)?(#\d+|GH-\d+)`)
	refRe     = regexp.MustCompile(`(?i)([A-Za-z0-9._-]+/[A-Za-z0-9._-]+)?#\d+|\bGH-\d+`)
	rawSHARe  = regexp.MustCompile(`\b[0-9a-fA-F]{7,40}\b`)
)

// Scrub replaces anything that looks like a credential with "[removed]" and says whether it did.
func Scrub(s string) (string, bool) { return scrub.Text(s) }

// fence shows text literally: nothing in it is read as markdown, HTML, a link or a mention.
func fence(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", max(3, longest+1))
	return f + "text\n" + s + "\n" + f + "\n"
}

// Candidate is a screenshot worth showing.
type Candidate struct{ Name, File string }

// IsPNG checks the first bytes, not the name.
func IsPNG(b []byte) bool {
	return len(b) > 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n"
}

// Pick chooses up to MaxPictures screenshots of passed checks from dir (the check folder). It prefers pictures
// with more on them (a bigger file is a page with content), skips copies (same hash) and anything that is not a
// plain PNG file inside dir of at most 1 MB. Files come back in the order of the checks.
func Pick(dir string, r check.Result) []Candidate {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil
	}
	type cand struct {
		Candidate
		order, size int
	}
	var all []cand
	seen := map[string]bool{}
	for i, s := range r.Scenarios {
		if s.Status != "passed" || s.Screenshot == "" || filepath.IsAbs(s.Screenshot) {
			continue
		}
		p, err := filepath.EvalSymlinks(filepath.Join(root, filepath.Clean(s.Screenshot)))
		if err != nil || !strings.HasPrefix(p, root+string(filepath.Separator)) {
			continue
		}
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > MaxPictureKB<<10 || st.Size() < 2048 {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil || !IsPNG(b) {
			continue
		}
		h := sha256.Sum256(b)
		k := hex.EncodeToString(h[:])
		if seen[k] {
			continue
		}
		seen[k] = true
		all = append(all, cand{Candidate{s.Name, p}, i, int(st.Size())})
	}
	sort.SliceStable(all, func(a, b int) bool { return all[a].size > all[b].size })
	if len(all) > MaxPictures {
		all = all[:MaxPictures]
	}
	sort.SliceStable(all, func(a, b int) bool { return all[a].order < all[b].order })
	var out []Candidate
	for _, c := range all {
		out = append(out, c.Candidate)
	}
	return out
}
