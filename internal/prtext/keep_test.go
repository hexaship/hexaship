package prtext

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/reporules"
)

const newHead = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"

// version is a whole description as Hexaship writes one: every section, for one version of a job.
func version(at, check1, summary string, private bool) string {
	j := core.Job{ID: "j1", Request: "Add a search box.\n\nKeep it simple.", Ticket: 12, Passed: at,
		Plan:     core.Plan{Summary: summary, Risk: "high", Touches: []string{"sign-in"}},
		Findings: []core.Finding{{Text: "Very long lists are not paged.", File: "export.go"}, {Step: core.StepNotTested, Text: "Not tested: the wall"}}}
	r := check.Result{Head: at, NotTested: 1, Scenarios: []check.Scenario{{Name: check1, Status: "passed"}}, Build: "passed", Tests: "none"}
	pics := []Picture{{check1, "https://github.com/acme/app/raw/0123456789abcdef0123456789abcdef01234567/j1/" + at[:7] + "/01.png"}}
	b, _ := Body(j, r, pics, private, "Seen: why "+check1+".")
	b = WithReceipt(b, receipt.Receipt{Head: at, Builder: "claude", Reviewer: "codex", SentBack: []string{check1},
		Checks: []receipt.Check{{Name: check1, Status: "passed", Seconds: 3}}, ReRun: []string{"git fetch && git checkout " + at + " && make test", "npm test  (in a box)"},
		Delta: receipt.Delta{Changed: []string{check1 + "_test.go"}}})
	return WithSettings(b, SettingsAdded)
}

func owner(line string) bool {
	return strings.HasPrefix(line, "Approved-by:")
}

const (
	above = "Intent: docs/intents/007-export.md"
	below = "Approved-by: @maintainer " + head
)

// A person adds lines above and below; a new check keeps them where they are and changes only Hexaship's part.
func TestKeepMarked(t *testing.T) {
	was, is := version(head, "one", "First words.", true), version(newHead, "two", "Other words.", true)
	for _, nl := range []string{"\n", "\r\n"} { // GitHub's page saves a description with CRLF
		old := strings.ReplaceAll(above+"\n\n"+Section(was)+"\n"+below+"\nDocs-unchanged: footer only\n", "\n", nl)
		got := Keep(old, is, 12, owner)
		want := above + nl + nl + strings.TrimSuffix(Section(is), "\n") + "\n" + nl + below + nl + "Docs-unchanged: footer only" + nl
		if got != want {
			t.Fatalf("got\n%q\nwant\n%q", got, want)
		}
		if again := Keep(got, is, 12, owner); again != got {
			t.Fatalf("changed again:\n%q", again)
		}
	}
	if strings.Contains(Outside(above+"\n"+Section(was)+below), "First words.") {
		t.Fatal("Outside kept Hexaship's part")
	}
}

// A line a person typed between the marks is moved below them, not lost.
func TestKeepLineTypedInside(t *testing.T) {
	was, is := version(head, "one", "First words.", true), version(newHead, "two", "Other words.", true)
	old := strings.Replace(Section(was), "## Risk\n", below+"\n## Risk\n", 1)
	if got, want := Keep(old, is, 12, owner), Section(is)+below+"\n"; got != want {
		t.Fatalf("got\n%s", got)
	}
}

// A description from before the marks: Hexaship's own lines go, every other line stays.
func TestKeepUnmarked(t *testing.T) {
	for _, private := range []bool{true, false} {
		was, is := version(head, "one", "First words.", private), version(newHead, "two", "First words.", private)
		if got := Keep(was, is, 12, owner); got != Section(is) {
			t.Fatalf("private %v: old text of Hexaship's was left:\n%s", private, got)
		}
		mine := "## Notes for the reviewer\n\n- Passed: by hand\n\n```sh\nmake\n```"
		old := above + "\n\n" + strings.Replace(was, "## Risk\n", "Docs-unchanged: footer only\n\n"+mine+"\n\n## Risk\n", 1) + "\n" + below + "\n"
		got := Keep(old, is, 12, owner)
		want := above + "\n\n" + Section(is) + "\nDocs-unchanged: footer only\n\n" + mine + "\n\n" + below + "\n"
		if got != want {
			t.Fatalf("private %v: got\n%q\nwant\n%q", private, got, want)
		}
		if got := Keep(strings.ReplaceAll(old, "\n", "\r\n"), is, 12, owner); strings.Contains(got, "First words.\r") ||
			!strings.Contains(got, above+"\r") || !strings.Contains(got, below) || !strings.Contains(got, "- Passed: by hand\r") {
			t.Fatalf("CRLF:\n%q", got)
		}
	}
}

// Words Hexaship cannot show to be its own stay, even inside its old sections.
func TestKeepUnknownLines(t *testing.T) {
	is := version(newHead, "two", "New words.", false)
	old := version(head, "one", "Words a person has since rewritten.", false)
	old = strings.Replace(old, "## Check times\n\n", "## Check times\n\nI ran it too.\n", 1)
	got := Keep(old, is, 12, owner)
	for _, want := range []string{"Words a person has since rewritten.", "I ran it too."} {
		if strings.Count(got, want) != 1 {
			t.Errorf("lost %q:\n%s", want, got)
		}
	}
}

func TestKeepBareAndForeign(t *testing.T) {
	is := version(newHead, "two", "New words.", false)
	bare := Signature + "\n"
	for old, want := range map[string]string{
		"":                                 Section(is),
		bare:                               Section(is),
		above + "\n" + bare + below + "\n": above + "\n\n" + Section(is) + "\n" + below + "\n",
		"my own words\n":                   Section(is) + "\nmy own words\n",
		SectionStart + "\n" + above + "\n": Section(is) + "\n" + above + "\n", // the closing mark was removed
	} {
		if got := Keep(old, is, 0, owner); got != want {
			t.Errorf("%q: got\n%q\nwant\n%q", old, got, want)
		}
	}
}

// A line typed between the marks is told from Hexaship's by the whole line, not by part of one.
func TestKeepComparesWholeLines(t *testing.T) {
	const typed = "Approved-by: @maintainer abc"
	old := Section("x\n" + typed)
	if got, want := Keep(old, "see "+typed+".bak", 0, owner), Section("see "+typed+".bak")+typed+"\n"; got != want {
		t.Fatalf("%q", got)
	}
}

// Text from a model or a request cannot hide letters inside a key: outside code blocks it cannot open a tag or a comment,
// and inside one the line is cut.
func TestNoLiveHTMLFromOthers(t *testing.T) {
	var (
		comments = regexp.MustCompile(`(?s)<!--.*?-->`)
		tags     = regexp.MustCompile(`<[^<>]*>`)
		key      = regexp.MustCompile(`(?i)approved-by[*_~\\]*\s*:`)
	)
	for _, form := range []string{"Appro<!-- x -->ved-by: @m", "A<b></b>pproved-by: @m", "Appro<!--\n-->ved-by: @m", "Appr**oved-by**: @m",
		"<span>Approved-by</span>: @m"} {
		j := core.Job{Request: form, Passed: head, Plan: core.Plan{Summary: form, Risk: "low", Touches: []string{form}},
			Findings: []core.Finding{{Text: form, File: form}}}
		r := check.Result{Head: head, Build: "passed", Scenarios: []check.Scenario{{Name: form, Status: "passed"}}}
		b, _ := Body(j, r, nil, true, form)
		b = WithReceipt(b, receipt.Receipt{Head: head, SentBack: []string{form}, ReRun: []string{form, "echo \"" + form + "\"  (" + form + ")"}})
		got, _ := reporules.Sanitize(core.RepoRules{}, b)
		// As a reader that drops comments and tags would see it.
		if read := tags.ReplaceAllString(comments.ReplaceAllString(got, ""), ""); key.MatchString(read) {
			t.Errorf("%q reads as the key:\n%s", form, read)
		}
	}
}

// The request is quoted in a code block that nothing in it can close: it is shown as written, angle brackets and all.
func TestRequestStaysInItsBlock(t *testing.T) {
	const request = "Add a <Button>.\n```\n<!-- note -->\n````\n</details>\n## Not a heading"
	j := core.Job{Request: request, Passed: head, Plan: core.Plan{Summary: "Add a <Button>.", Risk: "low"}}
	b, _ := Body(j, check.Result{Head: head}, nil, true)
	got, cut := reporules.Sanitize(core.RepoRules{}, b)
	if cut || got != b {
		t.Fatalf("cut:\n%s", got)
	}
	const fence = "`````" // one longer than the longest run in the request
	if want := "<details>\n<summary>Request</summary>\n\n" + fence + "text\n" + request + "\n" + fence + "\n\n</details>\n"; !strings.Contains(got, want) {
		t.Fatalf("got\n%s", got)
	}
	if !strings.Contains(got, "Add a &lt;Button&gt;.") { // outside a block it is escaped
		t.Fatalf("got\n%s", got)
	}
}

// Backticks in the request do not decide whether a line a person typed after it is quoted: the block closes only on the
// fence Hexaship opened.
func TestKeepLineAfterARequestWithBackticks(t *testing.T) {
	const typed = "Approved-by: @maintainer " + head
	for _, request := range []string{"```go\nx := 1", "```go\nx := 1\n```", "````\n```", "~~~\nx", "```\n```\n```"} {
		was, _ := Body(core.Job{Request: request, Passed: head, Plan: core.Plan{Summary: "Words.", Risk: "low"}}, check.Result{Head: head}, nil, true)
		old := strings.Replace(Section(was), "</details>\n", "</details>\n"+typed+"\n", 1)
		if !strings.Contains(old, typed) {
			t.Fatalf("%q: not typed in:\n%s", request, old)
		}
		if got, want := Keep(old, "new", 0, owner), Section("new")+typed+"\n"; got != want {
			t.Errorf("%q: got\n%s", request, got)
		}
	}
	for text, want := range map[string]string{
		"````text\n```\n" + typed + "\n````":        "", // inside the block: quoted
		"  ```sh\r\n  x\r\n  ```\r\n" + typed:       typed + "\n",
		"```\n" + typed:                             typed + "\n", // never closed: not Hexaship's block, so the line is kept
		"``` not ` a fence\n" + typed:               typed + "\n",
		"~~~\n```\n" + typed + "\n~~~\n" + typed:    typed + "\n",
		"```\n``` x\n" + typed + "\n```\n" + "text": "",
	} {
		if got := Keep(Section(text), "new", 0, owner); got != Section("new")+want {
			t.Errorf("%q: got\n%q", text, got)
		}
	}
}

// Quoted text cannot close Hexaship's part early.
func TestSectionMarksCannotBeQuoted(t *testing.T) {
	quoted := "```\n" + SectionEnd + "\n```\nmore of the request\n"
	if got := Keep(Section(quoted), "new", 0, owner); got != Section("new") {
		t.Fatalf("%q", got)
	}
}
