package receipt

import (
	"slices"
	"strings"
	"testing"
)

func ch(path, old, now string) Change {
	c := Change{Path: path}
	if old != "-" {
		c.Old = []byte(old)
	}
	if now != "-" {
		c.New = []byte(now)
	}
	return c
}

const goTwo = "package a\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {}\n\nfunc TestDivideByZero(t *testing.T) {\n\tt.Fatal(1)\n}\n"

func TestCompare(t *testing.T) {
	goOne := "package a\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {}\n"
	cases := []struct {
		name    string
		changes []Change
		deleted []string
		skips   int
		script  int
		blocks  string // part of the reasons; empty for none
	}{
		{name: "a deleted Go test", changes: []Change{ch("a_test.go", goTwo, goOne)},
			deleted: []string{"a_test.go: TestDivideByZero"}, blocks: "1 test was deleted"},
		{name: "a removed Go test file", changes: []Change{ch("a_test.go", goTwo, "-")},
			deleted: []string{"a_test.go: TestAdd", "a_test.go: TestDivideByZero"}, blocks: "2 tests were deleted"},
		{name: "a moved test is not deleted", changes: []Change{ch("a_test.go", goTwo, "-"), ch("b_test.go", "-", goTwo)}},
		{name: "renamed so that Go leaves it out", changes: []Change{ch("a_test.go", goOne, "-"), ch("_a_test.go", "-", goOne)},
			deleted: []string{"a_test.go: TestAdd"}, blocks: "deleted"},
		{name: "a test commented out", changes: []Change{ch("a_test.go", goOne, "package a\n\n/*\nfunc TestAdd(t *testing.T) {}\n*/\n")},
			deleted: []string{"a_test.go: TestAdd"}, blocks: "deleted"},
		{name: "a new test", changes: []Change{ch("a_test.go", goOne, goTwo)}},
		{name: "a Go skip", changes: []Change{ch("a_test.go", goOne, strings.Replace(goOne, "{}", "{ t.Skip(\"later\") }", 1))}, skips: 1, blocks: "skip"},
		{name: "a skip that was there", changes: []Change{ch("a_test.go", "func TestA(t *testing.T) {\n\tt.SkipNow()\n}\n", "func TestA(t *testing.T) {\n\tt.SkipNow()\n\t_ = 1\n}\n")}, blocks: "edited"},
		{name: "a skip in a string or a comment", changes: []Change{ch("a_test.go", goOne, goOne+"// t.Skip(\nvar s = `t.Skip(\nfunc TestNo(t *testing.T)`\n")}, blocks: "edited"},
		{name: "a build constraint", changes: []Change{ch("a_test.go", goOne, "//go:build never\n\n"+goOne)}, skips: 1, blocks: "skip"},
		{name: "a deleted JS test", changes: []Change{ch("src/a.test.ts", "it('adds', () => {})\ntest(\"fails\", () => {})\n", "it('adds', () => {})\n")},
			deleted: []string{"src/a.test.ts: fails"}, blocks: "deleted"},
		{name: "a JS each", changes: []Change{ch("a.spec.js", "it.each([1, 2])('n %s', f)\n", "const x = /a'b/.test(s)\n")},
			deleted: []string{"a.spec.js: n %s"}, blocks: "deleted"},
		{name: "JS skips", changes: []Change{ch("__tests__/a.js", "describe('d', () => { it('a', f) })\n",
			"describe.skip('d', () => {\n it('a', f) })\nxit('b', f)\nit.only('c', f)\n")}, skips: 3, blocks: "3 test skips were added"},
		{name: "a deleted Python test", changes: []Change{ch("test_a.py", "def test_a():\n    pass\n\ndef test_b():\n    pass\n", "def test_a():\n    pass\n")},
			deleted: []string{"test_a.py: test_b"}, blocks: "deleted"},
		{name: "Python skips", changes: []Change{ch("tests/a.py", "def test_a():\n    pass\n",
			"@pytest.mark.skipif(True, reason='x')\ndef test_a():\n    \"\"\"pytest.skip()\"\"\"\n    self.skipTest('y')\n")}, skips: 2, blocks: "skip"},
		{name: "a deleted Rust test", changes: []Change{ch("src/lib.rs", "#[cfg(test)]\nmod t {\n #[test]\n fn a() {}\n #[tokio::test]\n async fn b() {}\n}\n", "fn main() {}\n")},
			deleted: []string{"src/lib.rs: a", "src/lib.rs: b"}, blocks: "deleted"},
		{name: "a Rust ignore", changes: []Change{ch("tests/a.rs", "#[test]\nfn a() {}\n", "#[test]\n#[ignore]\nfn a() {}\n")}, skips: 1, blocks: "skip"},
		{name: "Rust without tests", changes: []Change{ch("src/lib.rs", "fn a() {}\n", "fn b() {}\n")}},
		{name: "a removed test file nothing was read from", changes: []Change{ch("test/run.js", "assert(f())\n", "-")}, blocks: "1 test file was removed"},
		{name: "the settings' test command", changes: []Change{ch(".hexaship.json", `{"test":"go test ./..."}`, `{"test":"true"}`)}, script: 1, blocks: "test command changed"},
		{name: "settings added", changes: []Change{ch(".hexaship.json", "-", `{"test":"true"}`)}},
		{name: "another setting", changes: []Change{ch(".hexaship.json", `{"test":"x","build":"a"}`, `{"test":"x","build":"b"}`)}},
		{name: "package.json test", changes: []Change{ch("web/package.json", `{"scripts":{"test":"jest"}}`, `{"scripts":{"test":"exit 0"}}`)}, script: 1, blocks: "test command"},
		{name: "package.json dependency", changes: []Change{ch("package.json", `{"scripts":{"test":"jest"}}`, `{"scripts":{"test":"jest","dev":"x"},"dependencies":{}}`)}},
		{name: "a broken package.json", changes: []Change{ch("package.json", `{"scripts":{"test":"jest"}}`, `{`)}, script: 1, blocks: "test command"},
		{name: "Makefile test", changes: []Change{ch("Makefile", "build:\n\tgo build\ntest: build\n\tgo test ./...\n", "build:\n\tgo build\ntest: build\n\ttrue\n")}, script: 1, blocks: "test command"},
		{name: "Makefile elsewhere", changes: []Change{ch("Makefile", "V := 1\nbuild:\n\tgo build\ntest:\n\tgo test\n", "V := 2\nbuild:\n\tgo build -v\ntest:\n\tgo test\n")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Compare(c.changes)
			if !slices.Equal(d.Deleted, c.deleted) {
				t.Errorf("deleted %q, want %q", d.Deleted, c.deleted)
			}
			if len(d.Skips) != c.skips || len(d.Script) != c.script {
				t.Errorf("skips %q script %q", d.Skips, d.Script)
			}
			why := strings.Join(d.Blocks(), "; ")
			if c.blocks == "" && why != "" || !strings.Contains(why, c.blocks) {
				t.Errorf("blocks %q, want %q", why, c.blocks)
			}
		})
	}
}

func TestReceiptText(t *testing.T) {
	empty := Receipt{Head: "1234567890", Builder: "claude (opus)", Reviewer: "codex (x)"}.Text()
	for _, w := range []string{"Receipt for version 1234567\n", NothingVerified, "No change found to Go", "No review ran on this version.", "Not checked:\n", "Models:\n"} {
		if !strings.Contains(empty, w) {
			t.Errorf("no %q in\n%s", w, empty)
		}
	}
	full := Receipt{Head: "abc", Checks: []Check{{Name: "the build", Status: "passed", Seconds: 75.2}},
		Delta: Delta{Deleted: []string{"a_test.go: TestX"}}, ReRun: []string{"hexaship retry k"}}.Text("No email was sent.")
	for _, w := range []string{"PASS  the build (1m 15s)", "Deleted test: a_test.go: TestX", "Not eligible for Approve for me: 1 test was deleted.",
		"No email was sent.", "Re-run:\n  - hexaship retry k"} {
		if !strings.Contains(full, w) {
			t.Errorf("no %q in\n%s", w, full)
		}
	}
	if strings.Contains(full, NothingVerified) {
		t.Error(full)
	}
}
