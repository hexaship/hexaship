package prtext

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/receipt"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name+".golden")
	if *update {
		os.WriteFile(p, []byte(got), 0o644)
	}
	want, err := os.ReadFile(p)
	if err != nil || string(want) != got {
		t.Fatalf("%s differs from golden (run with -update to refresh)\n--- got\n%s", name, got)
	}
}

func bodyP(j core.Job, r check.Result, pics []Picture) string {
	b, _ := Body(j, r, pics, true)
	return b
}

const head = "e5ca15227f644d08909eeddffbea455674762bc3"
const u = "https://github.com/acme/app/raw/0123456789abcdef0123456789abcdef01234567/j1/e5ca152/"

func TestBodyFull(t *testing.T) {
	j := core.Job{Request: "Add a search box.\nKeep it simple.", Ticket: 12, Passed: head,
		Plan:     core.Plan{Summary: "The notes page gets a search box. Typing a word shows only matching notes.", Risk: "low"},
		Findings: []core.Finding{{Text: "Very long lists are not paged in the export.", File: "export.go"}}}
	r := check.Result{Build: "passed", Tests: "passed", Head: head, Scenarios: []check.Scenario{
		{Name: "Search filters notes", Status: "passed"}, {Name: "No matches message", Status: "passed"}}}
	golden(t, "full", bodyP(j, r, []Picture{{"Search filters notes", u + "01.png"}, {"No matches message", u + "02.png"}}))
}

func TestBodyMinimalHigh(t *testing.T) {
	j := core.Job{Request: "Fix login", Passed: head, Plan: core.Plan{Summary: "Sign-in works again.", Risk: "high", Touches: []string{"sign-in"}}}
	r := check.Result{Build: "none", Tests: "none", Head: head}
	golden(t, "minimal-high", bodyP(j, r, nil))
}

func TestBodyHostile(t *testing.T) {
	evil := "Hi @octocat and @org/team <img src=x onerror=alert(1)> [click](https://evil.example) ![p](http://x/y.png) www.evil.com #123 `code` </details> <!-- x -->\u200b"
	j := core.Job{Request: "```\n</details>\n@all ```` x", Ticket: 3, Passed: head,
		Plan:     core.Plan{Summary: evil, Risk: "low", Touches: []string{"@bob <b>"}},
		Findings: []core.Finding{{Text: evil, File: "@a.go"}, {Text: "2"}, {Text: "3"}, {Text: "4"}, {Text: "5"}, {Text: "6"}, {Text: "7"}}}
	r := check.Result{Build: "passed", Tests: "passed", Head: head, Scenarios: []check.Scenario{{Name: evil, Status: "passed"}, {Name: "bad", Status: "failed"}}}
	pics := []Picture{{evil, u + "01.png"}, {"x", "https://evil.example/a.png"}, {"y", "https://github.com/a/b/raw/c/d.png)![z](http://e"}}
	b := bodyP(j, r, pics)
	golden(t, "hostile", b)
	if strings.Contains(b, "@octocat") || strings.Contains(b, "<img") || strings.Contains(b, "<script") || strings.Contains(b, "](https://evil") || strings.Contains(b, "evil.example") && strings.Contains(b, "://evil") {
		t.Fatal(b)
	}
	if strings.Contains(b, "Generated") {
		t.Fatal("credit line")
	}
}

func TestBodyLimits(t *testing.T) {
	r := check.Result{Head: head, Build: "passed"}
	for i := 0; i < 50; i++ {
		r.Scenarios = append(r.Scenarios, check.Scenario{Name: "c", Status: "passed"})
	}
	b := bodyP(core.Job{Request: strings.Repeat("x", 9000), Plan: core.Plan{Summary: strings.Repeat("word ", 500)}}, r, nil)
	if len(b) > 6000 || !strings.Contains(b, "and 20 more checks passed") {
		t.Fatalf("%d bytes\n%s", len(b), b)
	}
}

func shot(t *testing.T, dir, name string, size int) {
	b := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, size)...)
	b[len(b)-1] = byte(size)
	os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700)
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPick(t *testing.T) {
	d := t.TempDir()
	shot(t, d, "shots/1.png", 3000)
	shot(t, d, "shots/2.png", 9000)
	shot(t, d, "shots/3.png", 9000)  // same size, different last byte? no: identical bytes -> a copy
	shot(t, d, "shots/4.png", 100)   // blank page
	shot(t, d, "shots/5.png", 2<<20) // too big
	os.WriteFile(filepath.Join(d, "shots/6.png"), append([]byte("GIF89a"), make([]byte, 5000)...), 0o600)
	outside := t.TempDir()
	shot(t, outside, "x.png", 5000)
	os.Symlink(filepath.Join(outside, "x.png"), filepath.Join(d, "shots/7.png"))
	r := check.Result{Scenarios: []check.Scenario{
		sc("a", "passed", "shots/1.png"), sc("b", "passed", "shots/2.png"), sc("c", "passed", "shots/3.png"),
		sc("d", "passed", "shots/4.png"), sc("e", "passed", "shots/5.png"), sc("f", "passed", "shots/6.png"),
		sc("g", "passed", "shots/7.png"), sc("h", "failed", "shots/1.png"), sc("i", "passed", "/etc/passwd"),
		sc("j", "passed", "../x.png")}}
	got := Pick(d, r)
	if len(got) != 2 || got[0].Name != "a" || got[1].Name != "b" {
		t.Fatalf("%+v", got)
	}
}

func TestPickMax4(t *testing.T) {
	d := t.TempDir()
	var r check.Result
	for i := 0; i < 7; i++ {
		n := string(rune('a'+i)) + ".png"
		shot(t, d, n, 3000+i*10)
		r.Scenarios = append(r.Scenarios, check.Scenario{Name: n, Status: "passed", Screenshot: n})
	}
	if got := Pick(d, r); len(got) != 4 || got[0].Name != "d.png" {
		t.Fatalf("%+v", got)
	}
}

func sc(name, status, shot string) check.Scenario {
	return check.Scenario{Name: name, Status: status, Screenshot: shot}
}

func TestPublicRepoLeavesRequestOut(t *testing.T) {
	j := core.Job{Request: "secret plan: acquire the competitor", Passed: head, Plan: core.Plan{Summary: "Done.", Risk: "low"}}
	r := check.Result{Head: head}
	pub, _ := Body(j, r, nil, false)
	if strings.Contains(pub, "acquire") || strings.Contains(pub, "Request") {
		t.Fatal(pub)
	}
	priv, _ := Body(j, r, nil, true)
	if !strings.Contains(priv, "acquire") {
		t.Fatal(priv)
	}
}

func TestReferencesAreBroken(t *testing.T) {
	in := "GH-12 and #12 and \\#3 see deadbeef1 or e5ca15227f644d08909eeddffbea455674762bc3 and acme/app#1 by @octocat gh-7"
	j := core.Job{Passed: head, Plan: core.Plan{Summary: in, Risk: "low"}}
	b, _ := Body(j, check.Result{Head: head}, nil, true)
	line := ""
	for _, l := range strings.Split(b, "\n") {
		if strings.Contains(l, "and") && strings.Contains(l, "octo") {
			line = l
		}
	}
	for _, bad := range []string{"GH-12", "gh-7", "deadbeef1", "e5ca15227f", "@octocat"} {
		if strings.Contains(line, bad) {
			t.Fatalf("%q survives: %s", bad, line)
		}
	}
	if !strings.Contains(line, "\\#12") || !strings.Contains(line, "acme/app\\#1") {
		t.Fatalf("# not escaped: %s", line)
	}
}

func TestSecretsAreRemoved(t *testing.T) {
	pem := "-----BEGIN RSA PRIVATE KEY-----\nMIIEabc\n-----END RSA PRIVATE KEY-----"
	text := []string{"sk-ant-api03-abcdefghij", "ghp_abcdefghijklmnop1234", "gho_abcdefghijklmnop1234", "ghs_abcdefghijklmnop1234",
		"github_pat_11ABCDEFG_abcdefghij", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.abcDEF123", "AKIAIOSFODNN7EXAMPLE", pem}
	for _, sec := range text {
		j := core.Job{Request: "use " + sec, Passed: head, Plan: core.Plan{Summary: "key " + sec, Risk: "low"},
			Findings: []core.Finding{{Text: sec}}}
		b, removed := Body(j, check.Result{Head: head}, nil, true)
		if !removed || !strings.Contains(b, "[removed]") || strings.Contains(b, sec[:12]) || strings.Contains(b, "MIIEabc") {
			t.Fatalf("%q: removed=%v\n%s", sec, removed, b)
		}
	}
	if _, removed := Body(core.Job{Passed: head, Plan: core.Plan{Summary: "plain"}}, check.Result{Head: head}, nil, true); removed {
		t.Fatal("false alarm")
	}
}

func TestTitle(t *testing.T) {
	cases := map[string]string{
		"Add login page":                       "Add login page",
		"Add login [skip ci]\nmore":            "Add login",
		"Fixes #12 and closes acme/app#3":      "and",
		"Closes: GH-9 Add search":              "Add search",
		"Deploy skip-checks: true now":         "Deploy now",
		"ping @octocat at deadbeef1 [ci skip]": "ping octocat at",
		"":                                     "Change by Hexaship",
		strings.Repeat("a", 90):                strings.Repeat("a", 72),
		"***NO_CI*** Update docs":              "Update docs",
	}
	for in, want := range cases {
		if got := Title(in); got != want {
			t.Errorf("Title(%q) = %q, want %q", in, got, want)
		}
	}
}

// A person copies the re-run commands from the pull request: the commit id is whole there, with no invisible space, and a
// command that holds backticks cannot close its block early.
func TestReRunCommandsCopyAsTheyAre(t *testing.T) {
	head := "05f8c6ac9e60a084c916d2fc774a36f3f7144e45"
	r := receipt.Receipt{ReRun: []string{
		"hexaship retry 88nx  (checks it again, in boxes)",
		"By hand, in a fresh clone (this runs the change's code on your computer, outside a box): git checkout " + head + " && go test ./... && echo ```x```",
	}}
	body := WithReceipt("## Risk\n\nLow risk.\n", r)
	for _, want := range []string{
		"- \\(checks it again, in boxes\\)\n\n  ```sh\n  hexaship retry 88nx\n  ```\n",
		"outside a box\\)\n\n  ````sh\n  git checkout " + head + " && go test ./... && echo ```x```\n  ````\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in\n%s", want, body)
		}
	}
	if strings.Contains(body, "\u200b") {
		t.Errorf("an invisible space in\n%s", body)
	}
}

// What is pasted into a shell is what it shows: no bidi override, invisible or control character, and one line. A command
// too long to show is not cut into something that looks runnable, and a line with nothing said about it is still a list item.
func TestReRunCommandsAreCleanAndWhole(t *testing.T) {
	body := WithReceipt("## Risk\n", receipt.Receipt{ReRun: []string{
		"go test\t./...\u202e && rm -rf x\u2066\r\nmake\x1b[31m\u2028done",
		"By hand: git checkout abc1234 && " + strings.Repeat("x", 1200),
	}})
	if !strings.Contains(body, "- Run:\n\n  ```sh\n  go test ./... && rm -rf x make[31m done\n  ```\n") {
		t.Errorf("not cleaned:\n%q", body)
	}
	if strings.Contains(body, "xxxx") || !strings.Contains(body, "The command is too long to show here") {
		t.Errorf("a long command shown cut:\n%s", body)
	}
}

// A passed migrations step is listed; a run that saw no migrate command says migrations were not checked, with what to do; one
// that ended before it could say anything (no result for them) says nothing it does not know.
func TestBodySaysWhatHappenedToTheMigrations(t *testing.T) {
	j := core.Job{Request: "Add a column.", Passed: head, Plan: core.Plan{Summary: "Adds a column.", Risk: "low"}}
	passed := check.Result{Build: "passed", Tests: "passed", Head: head, Migrate: "passed",
		Migrations: []check.Migration{{Name: "migrations, rollback (make down)", Status: "passed"}}}
	none := check.Result{Build: "passed", Tests: "passed", Head: head, Migrate: "none"}
	unknown := check.Result{Build: "passed", Tests: "passed", Head: head}
	if b := bodyP(j, passed, nil); !strings.Contains(b, `- Passed: migrations, rollback \(make down\)`) || strings.Contains(b, "were not checked") {
		t.Errorf("%s", b)
	}
	if b := bodyP(j, none, nil); !strings.Contains(b, "Database migrations were not checked: the check settings name no migrate command. Add `migrate` to .hexaship.json to check them.") {
		t.Errorf("%s", b)
	}
	if b := bodyP(j, unknown, nil); strings.Contains(b, "igrations") {
		t.Errorf("%s", b)
	}
}
