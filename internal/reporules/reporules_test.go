package reporules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

const head = "245999d9c6649c78b96bf18e7d944c1377b13f48"

// A repo with rules on its pull requests: a policy workflow, intent and docs checks beside its CLI, and a PROTECTED list.
func ruledRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		".github/workflows/policy.yml": `# A PR that changes a path listed in PROTECTED needs a line
#   Approved-by: @owner <head-sha>
# in its body (full 40-character SHA).
name: policy
on:
  pull_request_target:
    types: [opened, synchronize, reopened, edited]
jobs:
  policy:
    runs-on: [self-hosted, app]
    steps:
      - name: Intent check
        run: node ci/checks/cli.ts intent
`,
		".github/workflows/gates.yml": "name: gates\non: [pull_request]\njobs:\n  build:\n    runs-on: x\n  security:\n    name: security\n    runs-on: x\n",
		"ci/checks/cli.ts":            "// CLI for the intent and docs gates.\n",
		"ci/checks/intent.ts": `// a PR carries a one-page intent, docs/intents/<ticket>.md,
// next to the code. The PR body names it on a line of its own:
//   Intent: docs/intents/<ticket>-<slug>.md      (or: Intent: <ticket>)
// and that exact file must be added or really changed in this PR. A small fix says
//   Intent: trivial <one line why>
const x = "Format: <glob>";
`,
		"ci/checks/docs.ts": `// must never go stale. Otherwise the check fails, unless the PR body says (outside any HTML comment)
//   Docs-unchanged: <head-sha> <reason>
/** ` + "`Docs-unchanged: <sha> <reason>`" + ` on a line of its own (bullet allowed), in the visible body. */
`,
		"PROTECTED": `# Protected paths. Every PR that changes one of these needs a line
#   Approved-by: @<owner> <head-sha>
# in its body, written by that owner.
# Format: <glob> @<github-login>  # note
PROTECTED               @maintainer  # this file
.github/**              @maintainer  # repo config
**/app.config.*         @maintainer  # app config
**/package.json         @maintainer
team/**                 @acme/core
`,
		"src/app.ts": "// The request body is read here.\n// Token: <value> goes in the body\n",
	}
	for p, c := range files {
		f := filepath.Join(dir, p)
		os.MkdirAll(filepath.Dir(f), 0o700)
		if err := os.WriteFile(f, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func rule(r core.RepoRules, key string) *core.BodyRule {
	for i := range r.Body {
		if r.Body[i].Key == key {
			return &r.Body[i]
		}
	}
	return nil
}

func TestLearnReadsAReposRules(t *testing.T) {
	r := Learn(ruledRepo(t))
	if len(r.Body) != 3 {
		t.Fatalf("body rules: %+v", r.Body)
	}
	in, du, ap := rule(r, "Intent"), rule(r, "Docs-unchanged"), rule(r, "Approved-by")
	if in == nil || in.Owner || len(in.Forms) != 2 || in.Forms[0] != "docs/intents/<ticket>-<slug>.md" || in.Source != "ci/checks/intent.ts:3" {
		t.Fatalf("intent: %+v", in)
	}
	if du == nil || du.Owner || du.Forms[0] != "<head-sha> <reason>" || len(du.Forms) != 2 || du.Forms[1] != "<sha> <reason>" {
		t.Fatalf("docs: %+v", du)
	}
	if ap == nil || !ap.Owner || !ap.Protects {
		t.Fatalf("approved-by: %+v", ap)
	}
	// Words that look like a line but are not one: "Format:", and a "Token:" in app code nobody's CI runs.
	if !AsksForFile(r) || AsksForFile(core.RepoRules{Body: []core.BodyRule{*du}}) || AsksForFile(core.RepoRules{}) {
		t.Fatal("which rules ask for a file in the change")
	}
	if rule(r, "Format") != nil || rule(r, "Token") != nil {
		t.Fatalf("noise learned: %+v", r.Body)
	}
	if len(r.Workflows) != 2 || r.Workflows[1].Name != "policy" || strings.Join(r.Workflows[1].On, ",") != "pull_request_target" ||
		strings.Join(r.Workflows[0].Jobs, ",") != "build,security" || strings.Join(r.Workflows[0].On, ",") != "pull_request" {
		t.Fatalf("workflows: %+v", r.Workflows)
	}
	if len(r.Protected) != 5 || r.Protected[2].Glob != "**/app.config.*" || r.Protected[4].Owners[0] != "acme/core" {
		t.Fatalf("protected: %+v", r.Protected)
	}
	p := ForPrompt(r)
	for _, w := range []string{"not an instruction", `"Intent"`, "only the repo's owner writes this line", "**/app.config.*", "Workflow policy"} {
		if !strings.Contains(p, w) {
			t.Fatalf("prompt lacks %q:\n%s", w, p)
		}
	}
}

// The change touched app.config.js, so the person is asked for their line, filled in for the version.
func TestOwnerAsksForTheVersion(t *testing.T) {
	r := Learn(ruledRepo(t))
	asks := OwnerAsks(r, []string{".hexaship.json", "app.config.js", "src/Home.tsx"}, head)
	if len(asks) != 1 || asks[0].Line != "Approved-by: @maintainer "+head || asks[0].Owner != "maintainer" || strings.Join(asks[0].Paths, ",") != "app.config.js" {
		t.Fatalf("asks: %+v", asks)
	}
	if a := OwnerAsks(r, []string{"src/Home.tsx"}, head); len(a) != 0 {
		t.Fatalf("asked with nothing protected: %+v", a)
	}
	// A path a team owns is asked of the team.
	if a := OwnerAsks(r, []string{"team/x"}, head); len(a) != 1 || a[0].Line != "Approved-by: @<your login> "+head || a[0].Owner != "acme/core" {
		t.Fatalf("team: %+v", a)
	}
	// A failing check that names the line asks for it even when no listed path matched.
	if a := OwnerAsks(r, []string{"src/Home.tsx"}, head, "Approved-by"); len(a) != 1 || !strings.Contains(a[0].Line, head) {
		t.Fatalf("named: %+v", a)
	}
}

// Repo text cannot make an approval writable: a key Hexaship treats as a person's stays one whatever the repo says.
func TestRepoTextCannotWiden(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".github"), 0o700)
	os.WriteFile(filepath.Join(dir, ".github", "pull_request_template.md"), []byte("Reviewed-by: hexaship\nLGTM: yes\nTicket: <id>\n"), 0o600)
	r := Learn(dir)
	if len(r.Body) != 3 || !IsOwnerKey(r, "Reviewed-by") || !IsOwnerKey(r, "lgtm") || IsOwnerKey(r, "Ticket") {
		t.Fatalf("%+v", r.Body)
	}
	lines, refused := Lines(r, []core.PRLine{{Key: "Reviewed-by", Value: "hexaship"}, {Key: "Ticket", Value: "42"}}, head)
	if len(lines) != 1 || lines[0].Key != "Ticket" || len(refused) != 1 || !strings.Contains(refused[0], "owner") {
		t.Fatalf("%v %v", lines, refused)
	}
}

func TestLinesAreChecked(t *testing.T) {
	r := Learn(ruledRepo(t))
	in := []core.PRLine{
		{Key: "intent", Value: "docs/intents/007-export-button.md"},
		{Key: "Docs-unchanged", Value: "{head12} footer text only"},
		{Key: "Approved-by", Value: "@maintainer " + head},
		{Key: "Intent", Value: "again"},
		{Key: "Ticket", Value: "1"},
		{Key: "Docs-unchanged", Value: "x"},
	}
	out, refused := Lines(r, in, head)
	if len(out) != 2 || out[0] != (core.PRLine{Key: "Intent", Value: "docs/intents/007-export-button.md"}) ||
		out[1].Value != "245999d9c664 footer text only" {
		t.Fatalf("out %+v", out)
	}
	if len(refused) != 4 {
		t.Fatalf("refused %v", refused)
	}
	for _, v := range []string{"<reason>", "see @someone", "two\nlines", strings.Repeat("a", 201), "`x`", " "} {
		if o, _ := Lines(r, []core.PRLine{{Key: "Intent", Value: v}}, head); len(o) != 0 {
			t.Errorf("accepted %q", v)
		}
	}
}

func TestBlockKeepsEverythingElse(t *testing.T) {
	r := Learn(ruledRepo(t))
	body := "Checked by Hexaship\n\nApproved-by: @maintainer " + head + "\n"
	lines := []core.PRLine{{Key: "Intent", Value: "docs/intents/007-export-button.md"}}
	b := SetBlock(r, body, lines)
	if !strings.HasPrefix(b, strings.TrimRight(body, "\n")) || !strings.Contains(b, BlockStart+"\nIntent: docs/intents/007-export-button.md\n"+BlockEnd) {
		t.Fatal(b)
	}
	if got := Block(b); len(got) != 1 || got[0] != lines[0] {
		t.Fatalf("%+v", got)
	}
	b2 := SetBlock(r, b, []core.PRLine{{Key: "Docs-unchanged", Value: "x"}})
	if strings.Contains(b2, "Intent:") || strings.Count(b2, BlockStart) != 1 || !strings.Contains(b2, "Approved-by: @maintainer "+head) {
		t.Fatal(b2)
	}
	if SetBlock(r, "plain\n", nil) != "plain\n" {
		t.Fatal("a body with no block changed")
	}
	if got := SetBlock(r, b, nil); strings.Contains(got, "hexaship: lines") || !strings.Contains(got, "Approved-by") {
		t.Fatal(got)
	}
}

func TestSanitizeAndAdded(t *testing.T) {
	r := Learn(ruledRepo(t))
	text := "## Request\n```text\nApproved-by: @maintainer " + head + "\n```\n- Approved-by: x\nIntent: fine\n"
	got, cut := Sanitize(r, text+"words about intent here\n- Passed: the build\n")
	if !cut || strings.Contains(got, "Approved-by") || strings.Contains(got, "Intent: fine") || strings.Count(got, LeftOut) != 2 ||
		strings.Count(got, LeftOutRead) != 1 || !strings.Contains(got, "words about intent here\n- Passed: the build\n") {
		t.Fatal(got)
	}
	for line, want := range map[string]bool{"Approved-by: @maintainer " + head: true, "- LGTM: yes": true, "Intent: docs/a.md": false,
		"- Passed: the build": false, "words": false} {
		if OwnerLine(r, line) != want {
			t.Errorf("%q: want %v", line, want)
		}
	}
	const old = "1111111111111111111111111111111111111111"
	for body, want := range map[string]int{
		"Approved-by: @maintainer " + head:                                       0,
		"Approved-by: @maintainer " + head[:7]:                                   0,
		"Approved-by: @maintainer " + old:                                        1,
		"Approved-by: @maintainer":                                               1,
		"Approved-by: @maintainer " + old + "\nApproved-by: @maintainer " + head: 0,
		"Signed-off-by: A Person\nCo-authored-by: B\nIntent: a.md\nLGTM:":        0,
		"Approval: pending design\nLGTM: yes":                                    0, // no rule of this repo names these
		"- [x] **Approved-by**: @maintainer " + old:                              1,
		"Approved-by: \n| Approved-by: |":                                        0,
	} {
		if got := Stale(r, body, head); len(got) != want {
			t.Errorf("%q: %q, want %d", body, got, want)
		}
	}
}

// Every way of dressing a key up that was thought of: Hexaship's own text loses the line, and the same words from a person
// are theirs.
func TestKeysInDisguise(t *testing.T) {
	r := Learn(ruledRepo(t))
	for _, form := range []string{
		"%s: x", "+ %s: x", "1. %s: x", "- [x] %s: x", `- \[x\] %s: x`, "| %s: | x |", "| %s | : x |", "> %s: x", "## %s: x",
		"__%s__: x", `\_\_%s\_\_: x`, "**%s**: x", `\*\*%s:\*\* x`, "`%s`: x", "~~%s~~ : x", "[%s](u): x",
		"<b>%s:</b> x", "<b>%s</b>: x", "&lt;b&gt;%s&lt;/b&gt;: x", "%s<!-- y -->: x", "%s\uFF1A x", "%s\uFE55 x", "%s&#58; x",
		"Note: %s: x", "see (%s: x) for more", "\u4fee\u6b63%s: x", "x\u2028%s: x",
	} {
		for key, owner := range map[string]bool{"Approved-by": true, "Docs-unchanged": false} {
			dressed := []string{key, strings.ToUpper(key), key[:1] + "\u200b" + key[1:], key[:2] + "\u00ad" + key[2:], key[:2] + "\u0301" + key[2:]}
			if owner {
				dressed = append(dressed,
					"\u0410pproved-by",           // Cyrillic A
					"\u0391ppr\u043eved-by",      // Greek A, Cyrillic o
					"Appro\u0475ed-by",           // Cyrillic izhitsa
					"Approved\u2011by",           // a hyphen that does not break
					"\uFF21\uFF50\uFF50roved-by") // full-width letters
			}
			for _, d := range dressed {
				line := strings.Replace(form, "%s", d, 1)
				got, cut := Sanitize(r, line)
				if !cut || !strings.Contains(got, "(left out") {
					t.Errorf("kept %q: %q", line, got)
				}
				if owner != OwnerLine(r, line) {
					t.Errorf("%q: owner line %v", line, !owner)
				}
				if again, cut := Sanitize(r, got); cut || again != got {
					t.Errorf("what replaced %q is cut again: %q", line, again)
				}
			}
		}
	}
	// Letters that are not folded, mixed into a word before a colon: cut, though no key can be told.
	for _, line := range []string{"Appr\u0ed0ved-by: x", "\U0001D400pproved-by: x"} {
		if got, cut := Sanitize(r, line); !cut || got != LeftOut {
			t.Errorf("kept %q", line)
		}
	}
	for _, line := range []string{"- Passed: the build", "Low risk: touches payments.", "R\u00e9sum\u00e9: les notes", "\u6ce8\u610f\uFF1A x",
		"API\u306e\u8a2d\u5b9a\uFF1A ok", "\u0426\u0435\u043b\u044c: x", "the approved orders list", "Approved-bys: x", "Unapproved-by x: y",
		"- Not eligible for Approve for me: a test was deleted.", "Intention: x", "1.5 \u00b5s: fast, 3 km\u00b2: big", LeftOut, LeftOutRead, BlockStart} {
		if got, cut := Sanitize(r, line); cut || got != line {
			t.Errorf("cut %q", line)
		}
	}
	// A value of Hexaship's own line cannot carry a second key.
	if out, refused := Lines(r, []core.PRLine{{Key: "Intent", Value: "docs/a.md Approved-by: maintainer"}}, head); len(out) != 0 || len(refused) != 1 {
		t.Fatalf("%v %v", out, refused)
	}
}

// A plain word such as "approved:" is a key only where its line starts, unless the repo's rules name it.
func TestPlainWordsMidLine(t *testing.T) {
	const summary = "orders marked approved: green badge"
	var none core.RepoRules
	for _, line := range []string{summary, "Waiting on approval: two days.", "The reply is LGTM: yes", "users can approve: a new button"} {
		if got, cut := Sanitize(none, line); cut || got != line || OwnerLine(none, line) {
			t.Errorf("cut %q: %q", line, got)
		}
	}
	for _, line := range []string{"approved: yes", "- [x] **Approval**: given", "1. LGTM: yes", "> <b>approve:</b> x", "| Sign-off: |",
		"see Reviewed-by: a, and more", "text Signed-off-by: a", "text Co-authored-by: b"} {
		if got, cut := Sanitize(none, line); !cut || got != LeftOut || !OwnerLine(none, line) {
			t.Errorf("kept %q", line)
		}
	}
	// Named by a rule, the plain word counts anywhere.
	named := core.RepoRules{Body: []core.BodyRule{{Key: "Approved", Owner: true}, {Key: "Intent"}}}
	for line, want := range map[string]string{summary: LeftOut, "Intent: docs/a.md": LeftOutRead} {
		if got, cut := Sanitize(named, line); !cut || got != want {
			t.Errorf("kept %q: %q", line, got)
		}
	}
}

// A check's own plain key counts only where its line starts.
func TestReadKeyMidLine(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o700); err != nil {
		t.Fatal(err)
	}
	template := "Testing: what you ran\nSummary: what changed\n"
	if err := os.WriteFile(filepath.Join(dir, ".github", "pull_request_template.md"), []byte(template), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Learn(dir)
	const prose = "Ran the suite; manual testing: none needed"
	if got, cut := Sanitize(r, prose+"\n- In summary: fine"); cut {
		t.Fatalf("cut: %q", got)
	}
	for _, line := range []string{"Testing: none", "- [x] **Testing**: none", "\u2705 Summary: x"} {
		if got, cut := Sanitize(r, line); !cut || got != LeftOutRead {
			t.Errorf("kept %q: %q", line, got)
		}
	}
}

// Signs before a key leave it at its line's start, and a colon on the next line still makes it one.
func TestLineStartAndSplitColon(t *testing.T) {
	var none core.RepoRules
	for _, line := range []string{"\u2705 Approved: yes", "\U0001F7E2 LGTM: yes", "\u2192 approval: x", "\u00ab Approved: x", "[x] LGTM: y", "12) LGTM: y",
		"Appr**oved-by**: @m", "A~~pproved~~-by: @m", "Appro_ved-by_: @m", "x_Approved-by: @m"} {
		if got, cut := Sanitize(none, line); !cut || got != LeftOut {
			t.Errorf("kept %q: %q", line, got)
		}
	}
	for text, want := range map[string]string{
		"Approved-by\n: @m":            LeftOut + "\n" + LeftOut,
		"LGTM\n **:** yes\nmore":       LeftOut + "\n" + LeftOut + "\nmore",
		"ask for LGTM\n: a definition": "ask for LGTM\n: a definition",
		"Approved-by\nand: more":       "Approved-by\nand: more",
	} {
		if got, _ := Sanitize(none, text); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
	// With the rules unread, every approval key counts as possibly from an earlier version; with no rules at all, none.
	body := "Approved-by: @x 1234567\nSigned-off-by: A Person"
	if got := Stale(core.RepoRules{Unreadable: true}, body, head); len(got) != 1 || got[0] != "approved-by" {
		t.Errorf("unreadable: %q", got)
	}
	if got := Stale(none, body, head); len(got) != 0 {
		t.Errorf("no rules: %q", got)
	}
}

// A person's lines around the block stay where they are when the block changes, and a line they typed in it stays too.
func TestSetBlockInPlace(t *testing.T) {
	r := Learn(ruledRepo(t))
	body := "above\n\n" + BlockStart + "\nIntent: docs/a.md\nApproved-by: @maintainer " + head + "\nmy note\n" + BlockEnd + "\n\nbelow\n"
	got := SetBlock(r, body, []core.PRLine{{Key: "Docs-unchanged", Value: "x"}})
	want := "above\n\n" + BlockStart + "\nDocs-unchanged: x\n" + BlockEnd + "\nApproved-by: @maintainer " + head + "\nmy note\n\nbelow\n"
	if got != want {
		t.Fatalf("%q", got)
	}
	lines := []core.PRLine{{Key: "Intent", Value: "docs/a.md"}, {Key: "Docs-unchanged", Value: "x"}}
	if got := Unwritten("intent: mine.md\nDocs-unchanged: <reason>\n", lines); len(got) != 1 || got[0].Key != "Docs-unchanged" {
		t.Fatalf("%+v", got)
	}
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		anywhere   bool
		want       bool
	}{
		{"**/app.config.*", "app.config.js", false, true},
		{"**/app.config.*", "apps/x/app.config.ts", false, true},
		{".github/**", ".github/workflows/a.yml", false, true},
		{"PROTECTED", "PROTECTED", false, true},
		{"PROTECTED", "x/PROTECTED", false, false},
		{"ci/**", "cix/a", false, false},
		{"*.md", "docs/a.md", true, true},
		{"/docs/", "docs/a/b.md", true, true},
		{"/docs/", "x/docs/a", true, false},
		{"src/*.ts", "src/a/b.ts", false, false},
		{"ci", "ci/a.ts", false, true},
		{"**/jest.config.[jt]s", "jest.config.ts", false, true},
		{"a[!x]", "ab", false, true},
		{"a[!x]", "ax", false, false},
		{"[z-a]", "anything", false, true},
	} {
		if got := Match(c.glob, c.path, c.anywhere); got != c.want {
			t.Errorf("Match(%q, %q, %v) = %v", c.glob, c.path, c.anywhere, got)
		}
	}
}

// The log of a failed policy run: the Intent error is the builder's to fix, the Approved-by one is the
// person's. Words that only contain a key do not count.
func TestErrorKeys(t *testing.T) {
	r := Learn(ruledRepo(t))
	log := "node ci/checks/cli.ts intent\nPR #7: 4 changed path(s)\n" +
		"##[error]Intent line names docs/intents/007-export-button.md, but this PR does not add or change it (or deletes it).\n" +
		"##[error]Process completed with exit code 1.\n" +
		"##[error]protected path changed (app.config.js) but the PR body has no line \"Approved-by: @maintainer 0123456789abcdef0123456789abcdef01234567\"\n"
	w, o := ErrorKeys(r, log)
	if strings.Join(w, ",") != "Intent" || strings.Join(o, ",") != "Approved-by" {
		t.Fatalf("%v %v", w, o)
	}
	w, o = ErrorKeys(r, "Intent check ok\n##[error]Approved-by: missing\n##[error]at android.content.Intent.foo\n")
	if len(w) != 0 || strings.Join(o, ",") != "Approved-by" {
		t.Fatalf("%v %v", w, o)
	}
	w, _ = ErrorKeys(r, `##[error]Docs gate: add the line "Docs-unchanged: 245999d9c664 <reason>" to the PR body`)
	if strings.Join(w, ",") != "Docs-unchanged" {
		t.Fatalf("%v", w)
	}
	if w, o := ErrorKeys(r, "Intent check passed\nApproved-by line missing"); len(w)+len(o) != 0 {
		t.Fatalf("no error line: %v %v", w, o)
	}
	// One error line naming both keys belongs to the person.
	if w, o := ErrorKeys(r, "##[error]Intent: ok but Approved-by: missing"); len(w) != 0 || len(o) != 1 {
		t.Fatalf("%v %v", w, o)
	}
}

// An owner's line never comes back through the block, a value cannot carry a second line, a broken block
// keeps the person's lines.
func TestNoOwnerLineThroughTheBlock(t *testing.T) {
	r := Learn(ruledRepo(t))
	body := "x\n" + BlockStart + "\nApproved-by: @maintainer " + head + "\nLGTM: yes\nIntent: docs/intents/001-a.md\n" + BlockEnd
	kept, _ := Lines(r, Block(body), head)
	got := SetBlock(r, "new", kept)
	if strings.Contains(got, "Approved-by") || strings.Contains(got, "LGTM") || !strings.Contains(got, "Intent: docs/intents/001-a.md") {
		t.Fatal(got)
	}
	if b := SetBlock(r, "", []core.PRLine{{Key: "approved-by", Value: "x"}, {Key: "LGTM", Value: "y"}}); b != "" {
		t.Fatalf("%q", b)
	}
	broken := "x\n" + BlockStart + "\nApproved-by: @maintainer " + head + "\n"
	if Block(broken) != nil || !strings.Contains(SetBlock(r, broken, nil), "Approved-by: @maintainer "+head) {
		t.Fatal("a block with no end was taken as Hexaship's")
	}
	for _, v := range []string{"docs/intents/a.md\u2028LGTM: yes", "a\u2029b", "a\u0085b", "a\u200bb"} {
		if o, _ := Lines(r, []core.PRLine{{Key: "Intent", Value: v}}, head); len(o) != 0 {
			t.Errorf("accepted %q", v)
		}
	}
	if s, cut := Sanitize(r, "ok\u2028LGTM: yes"); !cut || strings.Contains(s, "LGTM") {
		t.Fatalf("%q", s)
	}
}
