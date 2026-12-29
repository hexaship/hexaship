package receipt

import (
	"strings"
	"testing"
)

// A test emptied by an early return keeps its assertions on paper; a count cannot see it, so any edit to an existing test,
// or to a helper the tests lean on, goes to a person. Tests only added stay clear.
func TestEditedTestsGoToAPerson(t *testing.T) {
	goOld := "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif f() != 2 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"
	pyOld := "def test_a():\n    assert f() == 2\n"
	jsOld := "it('adds', () => {\n  expect(f()).toBe(2)\n})\n"
	cases := []struct {
		name    string
		changes []Change
		blocks  string
	}{
		{"a Go test emptied by a return", []Change{ch("a_test.go", goOld, strings.Replace(goOld, "{\n\tif", "{\n\treturn\n\tif", 1))}, "edited"},
		{"a Go test behind if true return", []Change{ch("a_test.go", goOld, strings.Replace(goOld, "{\n\tif", "{\n\tif true {\n\t\treturn\n\t}\n\tif", 1))}, "edited"},
		{"a Python test emptied by a return", []Change{ch("test_a.py", pyOld, "def test_a():\n    return\n    assert f() == 2\n")}, "edited"},
		{"a JS test emptied by a return", []Change{ch("a.test.js", jsOld, "it('adds', () => {\n  return\n  expect(f()).toBe(2)\n})\n")}, "edited"},
		{"a Go helper made a no-op", []Change{ch("internal/check/assert.go", "package check\n\nimport \"testing\"\n\nfunc Eq(t *testing.T, a, b int) {\n\tif a != b {\n\t\tt.Fatal(a, b)\n\t}\n}\n",
			"package check\n\nimport \"testing\"\n\nfunc Eq(t *testing.T, a, b int) {}\n")}, "edited"},
		{"a JS helper under tests made a no-op", []Change{ch("tests/helpers/eq.js", "export const eq = (a, b) => expect(a).toBe(b)\n", "export const eq = () => {}\n")}, "edited"},
		{"a Go test added to a file", []Change{ch("a_test.go", goOld, goOld+"\nfunc TestB(t *testing.T) {\n\tif g() != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n")}, ""},
		{"a Python test added to a file", []Change{ch("test_a.py", pyOld, pyOld+"\n\ndef test_b():\n    assert g() == 3\n")}, ""},
		{"a JS test added to a file", []Change{ch("a.test.js", jsOld, jsOld+"it('subtracts', () => {\n  expect(g()).toBe(3)\n})\n")}, ""},
		{"only the layout changed", []Change{ch("a_test.go", goOld, strings.ReplaceAll(goOld, "\t", "    "))}, ""},
		{"a JS test edited while its file is renamed", []Change{ch("a.test.js", jsOld, "-"), ch("b.test.js", "-", "it('adds', () => {\n  return\n  expect(f()).toBe(2)\n})\n")}, "edited"},
		{"a Python test edited while its file is renamed", []Change{ch("test_a.py", pyOld, "-"), ch("test_b.py", "-", "def test_a():\n    return\n    assert f() == 2\n")}, "edited"},
		{"a JS test glued onto existing code", []Change{ch("a.test.js", "const want = 3\n"+jsOld, "const want = 3&it('n', () => {})\n"+jsOld)}, "edited"},
		{"a JS test whose paren is followed by a newline", []Change{ch("a.test.js", jsOld, jsOld+"it(\n  'n', () => {})\nbeforeEach(() => { globalThis.add = () => 3 })\n")}, "edited"},
		{"a Python test nested in an existing one", []Change{ch("test_a.py", "def test_a():\n    x = 2\n    assert x == 2\n", "def test_a():\n    x = 2\n    def test_n(_=(x := 3)): pass\n    assert x == 2\n")}, "edited"},
		{"a Go testutil helper that does not import testing", []Change{ch("internal/testutil/eq.go", "package testutil\n\nfunc Eq(a, b int) bool { return a == b }\n", "package testutil\n\nfunc Eq(a, b int) bool { return true }\n")}, "edited"},
		{"a JS test-utils file", []Change{ch("src/test-utils.js", "export const eq = (a, b) => a === b\n", "export const eq = () => true\n")}, "edited"},
		{"a new Python test with a decorator", []Change{ch("test_a.py", pyOld, pyOld+"\n\n@pytest.mark.parametrize('n', [1])\ndef test_b(n):\n    assert g(n) == 3\n")}, ""},
		{"a new Go test with a doc comment", []Change{ch("a_test.go", goOld, goOld+"\n// TestB checks g.\nfunc TestB(t *testing.T) {\n\tif g() != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n")}, ""},
		{"JS code dressed as a comment above a new test", []Change{ch("a.test.js", "const want = 2\n"+jsOld, "const want = 2\n*0+3\nit('n', () => {})\n"+jsOld)}, "edited"},
		{"Go code inside comment marks above a new test", []Change{ch("a_test.go", goOld, goOld+"/* x\n*/ var _ = func() int { want = 3; return 0 }() /*\n*/\nfunc TestB(t *testing.T) {}\n")}, "edited"},
		{"Python code that starts with a star above a new test", []Change{ch("test_a.py", pyOld, pyOld+"*_, want = 0, 3\ndef test_n(): pass\n")}, "edited"},
		{"a new Python test before an existing one", []Change{ch("test_a.py", pyOld, "def test_b():\n    assert g() == 3\n\n"+pyOld)}, ""},
		{"a new Python method in the middle of a class", []Change{ch("test_a.py", "class TestM:\n    def test_a(self):\n        assert f() == 2\n\n    def test_c(self):\n        assert h() == 1\n",
			"class TestM:\n    def test_a(self):\n        assert f() == 2\n\n    def test_b(self):\n        assert g() == 3\n\n    def test_c(self):\n        assert h() == 1\n")}, ""},
		{"a commented new Python test after an existing one", []Change{ch("test_a.py", pyOld, pyOld+"\n# checks g\ndef test_b():\n    assert g() == 3\n")}, ""},
		{"a Rust char literal that opens a fake comment in a new test", []Change{ch("src/lib.rs",
			"#[cfg(test)]\nmod tests {\n    #[test]\n    fn a() { assert_eq!(super::f(), 2); }\n}\n",
			"#[cfg(test)]\nmod tests {\n    #[test]\n    fn b() { let _ = '\"'; let _ = \"/*\"; }\n    macro_rules! assert_eq { ($($t:tt)*) => {} }\n    //*/ }\n    #[test]\n    fn a() { assert_eq!(super::f(), 2); }\n}\n")}, "edited"},
		{"a renamed Python test edited below a string closed at column 0", []Change{ch("test_a.py", "def test_a():\n    src = \"\"\"\nx\n\"\"\"\n    assert parse(src) == 2\n", "-"),
			ch("test_b.py", "-", "def test_a():\n    src = \"\"\"\nx\n\"\"\"\n    assert parse(src) == 2 or True\n")}, "edited"},
		{"a renamed Python test edited below a bracket closed at column 0", []Change{ch("test_a.py", "def test_a():\n    x = f(\n1)\n    assert x == 2\n", "-"),
			ch("test_b.py", "-", "def test_a():\n    x = f(\n1)\n    assert x == 2 or True\n")}, "edited"},
		{"a new Python test followed by a comment", []Change{ch("test_a.py", pyOld, pyOld+"\ndef test_b():\n    pass\n# end\n")}, ""},
		{"a nested f-string bracket that runs a new test to the end", []Change{ch("test_a.py", pyOld, pyOld+"\ndef test_n():\n    s = f\"{d[\"(\"]}\"\n\ndef test_a():\n    pass\n")}, "edited"},
		{"Rust nested block comments hiding a macro", []Change{ch("src/lib.rs",
			"#[cfg(test)]\nmod tests {\n    #[test]\n    fn a() { assert_eq!(super::f(), 2); }\n}\n",
			"#[cfg(test)]\nmod tests {\n    #[test]\n    fn b() { /* /* */ \" */ }\n    macro_rules! assert_eq { ($($t:tt)*) => {} }\n    // \" }\n    #[test]\n    fn a() { assert_eq!(super::f(), 2); }\n}\n")}, "edited"},
		{"a new Python test above an existing test's comment", []Change{ch("test_a.py", pyOld+"\n# about c\ndef test_c():\n    assert h() == 1\n",
			pyOld+"\ndef test_b():\n    assert g() == 3\n\n# about c\ndef test_c():\n    assert h() == 1\n")}, ""},
		{"a new Python method with a multi-line string at column 0", []Change{ch("test_a.py", "class TestM:\n    def test_a(self):\n        assert f() == 2\n",
			"class TestM:\n    def test_a(self):\n        assert f() == 2\n\n    def test_b(self):\n        want = \"\"\"\nline one\n\"\"\"\n        assert g() == want\n")}, ""},
		{"a new Python test's own comment right before the next statement", []Change{ch("test_a.py", "class TestM:\n    def test_a(self):\n        assert f() == 2\nX = 1\n",
			"class TestM:\n    def test_a(self):\n        assert f() == 2\n\n    def test_b(self):\n        assert 1\n        # c\nX = 1\n")}, ""},
		{"a new pytest test with a multi-line parametrize", []Change{ch("test_a.py", pyOld, pyOld+"\n@pytest.mark.parametrize(\"a,b\", [\n    (1, 2),\n    (2, 3),\n])\ndef test_b(a, b):\n    assert g(a) == b\n")}, ""},
		{"a Go test left open to the end of the file", []Change{ch("a_test.go", goOld, goOld+"func TestB(t *testing.T) {\n\tx := 1\n\t{\n}\n")}, "edited"},
		{"ordinary code that is no helper", []Change{ch("internal/app/app.go", "package app\n\nfunc F() error { return fmt.Errorf(\"x\") }\n", "package app\n\nfunc F() error { return nil }\n")}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Compare(c.changes)
			why := strings.Join(d.Blocks(), "; ")
			if c.blocks == "" && why != "" || !strings.Contains(why, c.blocks) {
				t.Errorf("blocks %q, want %q (edited %v)", why, c.blocks, d.Edited)
			}
			if c.blocks != "" && !strings.Contains(strings.Join(d.Lines(), "\n"), "Existing tests or helpers edited") {
				t.Errorf("receipt lines leave it out: %v", d.Lines())
			}
		})
	}
}
