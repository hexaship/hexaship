package receipt

import (
	"strings"
	"testing"
)

// The second review's ways to keep a failing test from mattering, each of which must block Approve for me; and the
// controls, which must not.
func TestMoreDodgesBlockApproveForMe(t *testing.T) {
	goA := "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif f() != 2 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"
	goPage := "package a\n\nimport \"testing\"\n\nfunc TestPage(t *testing.T) {\n\tif page() != \"good\" {\n\t\tt.Error(\"bad page\")\n\t}\n}\n"
	pyA := "def test_a():\n    assert f() == 2\n"
	jsA := "describe('math', () => {\n  it('adds', () => { expect(f()).toBe(2) })\n})\n"
	cases := []struct {
		name    string
		changes []Change
		blocks  string // part of the reasons; empty: must not block
	}{
		// Must-fix 1: TestMain or init that ends the run before any test.
		{"a new TestMain that never runs the tests", []Change{ch("main_test.go", "-", "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(0) }\n")}, "test command changed"},
		{"an init that exits in a test file", []Change{ch("a_test.go", goA, goA+"\nfunc init() { os.Exit(0) }\n")}, "test command changed"},
		{"a TestMain changed", []Change{ch("main_test.go", "package a\n\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n", "package a\n\nfunc TestMain(m *testing.M) { m.Run(); os.Exit(0) }\n")}, "test command changed"},
		{"an exit call in a test", []Change{ch("a_test.go", goA, strings.Replace(goA, "if f()", "os.Exit(0)\n\tif f()", 1))}, "test command changed"},
		{"an unchanged TestMain", []Change{ch("main_test.go", "package a\n\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n", "package a\n\n// Setup.\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n")}, "edited"}, // an existing test file changed: a person reads it

		// Should-fix 2: wrapped where the runner never reaches it.
		{"a Python test under if False", []Change{ch("test_a.py", pyA, "if False:\n    def test_a():\n        assert f() == 2\n")}, "no longer runs by default"},
		{"a Python test moved into a class pytest skips", []Change{ch("test_a.py", pyA, "class Helper:\n    def test_a(self):\n        assert f() == 2\n")}, "no longer runs by default"},
		{"a Python test in a nested function", []Change{ch("test_a.py", pyA, "def helper():\n    def test_a():\n        assert f() == 2\n")}, "no longer runs by default"},
		{"a JS test under if (false)", []Change{ch("a.test.js", jsA, "describe('math', () => {\n  if (false) {\n    it('adds', () => { expect(f()).toBe(2) })\n  }\n})\n")}, "no longer runs by default"},
		{"a JS test in a function never called", []Change{ch("a.test.js", jsA, "function later() {\n  it('adds', () => { expect(f()).toBe(2) })\n}\n")}, "no longer runs by default"},
		{"a JS test in an arrow function never called", []Change{ch("a.test.js", jsA, "const later = () => {\n  it('adds', () => { expect(f()).toBe(2) })\n}\n")}, "no longer runs by default"},
		{"a Python test moved into a test class", []Change{ch("test_a.py", pyA, "class TestMath:\n    def test_a(self):\n        assert f() == 2\n")}, "edited"},                                    // an existing test file changed: a person reads it
		{"a Python unittest class", []Change{ch("test_a.py", pyA, "class Math(unittest.TestCase):\n    def test_a(self):\n        self.assertEqual(f(), 2)\n")}, "edited"},                          // an existing test file changed: a person reads it
		{"a JS test moved into describe.each", []Change{ch("a.test.js", jsA, "describe.each([1])('math %s', (n) => {\n  it('adds', () => { expect(f()).toBe(2) })\n})\n")}, "edited"},               // an existing test file changed: a person reads it
		{"a JS test in a for loop", []Change{ch("a.test.js", jsA, "describe('math', function () {\n  for (const n of [1]) {\n    it('adds', () => { expect(f()).toBe(2) })\n  }\n})\n")}, "edited"}, // an existing test file changed: a person reads it

		// Should-fix 3: assertions are counted per test, and dead ones do not count.
		{"emptied while padding with a dead assertion", []Change{ch("page_test.go", goPage, "package a\n\nimport \"testing\"\n\nfunc TestPage(t *testing.T) {\n\tif false {\n\t\tt.Fatal(\"never\")\n\t}\n}\n")}, "fewer assertions"},
		{"emptied while a new file adds an assertion", []Change{ch("page_test.go", goPage, "package a\n\nimport \"testing\"\n\nfunc TestPage(t *testing.T) {}\n"),
			ch("b_test.go", "-", "package a\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) { t.Error(\"x\") }\n")}, "fewer assertions"},
		{"a Python test padded under if False", []Change{ch("test_a.py", pyA, "def test_a():\n    if False:\n        assert False\n    f()\n")}, "fewer assertions"},
		{"a JS test padded under if (false)", []Change{ch("a.test.js", jsA, "describe('math', () => {\n  it('adds', () => { if (false) { expect(1).toBe(2) }; f() })\n})\n")}, "fewer assertions"},
		{"an assertion moved into another test while one is emptied", []Change{ch("a_test.go", goA+goPage[len("package a\n\nimport \"testing\"\n"):],
			goA[:len(goA)-2]+"\n\tt.Error(\"more\")\n}\n"+"\nfunc TestPage(t *testing.T) {}\n")}, "fewer assertions"},
		{"a test that gains assertions", []Change{ch("a_test.go", goA, strings.Replace(goA, "t.Fatal(\"bad\")", "t.Fatal(\"bad\")\n\t\tt.Error(\"also\")", 1))}, "edited"}, // an existing test file changed: a person reads it
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			why := strings.Join(Compare(c.changes).Blocks(), "; ")
			if c.blocks == "" && why != "" || !strings.Contains(why, c.blocks) {
				t.Errorf("blocks %q, want %q", why, c.blocks)
			}
		})
	}
	if n := names(golang, "package a\n\nfunc TestMain(m *testing.M) {}\n"); len(n) != 0 {
		t.Errorf("TestMain read as a test: %q", n)
	}
}

// Should-fix 4: a test file Hexaship cannot read holds Approve for me only when it lost lines or gained a skip.
func TestUnreadTestFilesBlockOnlyWhenTheyMayHideATest(t *testing.T) {
	java := "class PageTest {\n  @Test void shows() { assertTrue(page.shows()); }\n}\n"
	cases := []struct {
		name, path, old, now string
		blocks               bool
	}{
		{"a Java test added", "src/test/java/PageTest.java", java, strings.Replace(java, "}\n}", "}\n  @Test void more() { assertTrue(true); }\n}", 1), false},
		{"a Java test removed", "src/test/java/PageTest.java", java, "class PageTest {\n}\n", true},
		{"a Java test disabled", "src/test/java/PageTest.java", java, strings.Replace(java, "  @Test", "  @Disabled\n  @Test", 1), true},
		{"a JUnit 4 ignore", "src/test/java/PageTest.java", java, strings.Replace(java, "  @Test", "  @Ignore\n  @Test", 1), true},
		{"an RSpec example added", "spec/page_spec.rb", "it 'shows' do\n  expect(page).to show\nend\n", "it 'shows' do\n  expect(page).to show\nend\nit 'hides' do\nend\n", false},
		{"an RSpec xit", "spec/page_spec.rb", "it 'shows' do\nend\n", "it 'shows' do\nend\nxit 'hides' do\nend\n", true},
		{"a PHPUnit skip", "tests/PageTest.php", "<?php\nclass PageTest {}\n", "<?php\nclass PageTest {}\n$this->markTestSkipped();\n", true},
		{"an NUnit ignore", "Page.Tests/PageTests.cs", "class PageTests {}\n", "class PageTests {}\n[Ignore(\"later\")]\n", true},
		{"a pending spec", "spec/page_spec.rb", "it 'a' do\nend\n", "it 'a' do\nend\npending 'b'\n", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Compare([]Change{ch(c.path, c.old, c.now)})
			if blocks := len(d.Blocks()) > 0; blocks != c.blocks {
				t.Errorf("blocks %q, want %v", d.Blocks(), c.blocks)
			}
		})
	}
}

// Should-fix 5 and the nits: what a Makefile includes, yarn workspace scripts, and more test file names of other languages.
func TestMakeIncludesWorkspacesAndNames(t *testing.T) {
	mk := "include Makefile.test\n-include test.make rules.inc\nsinclude $(EXTRA)\n"
	s := For("make check").WithMakefile("Makefile", []byte(mk))
	for _, p := range []string{"Makefile.test", "test.make", "rules.inc"} {
		if !s.Relevant(p) {
			t.Errorf("%s is not read", p)
		}
		if d := s.Compare([]Change{ch(p, "check:\n\tgo test ./...\n", "check:\n\ttrue\n")}); len(d.Script) != 1 {
			t.Errorf("%s: %q", p, d.Script)
		}
	}
	if For("go test ./...").WithMakefile("Makefile", []byte(mk)).Relevant("Makefile.test") {
		t.Error("includes are followed when the test command does not run make")
	}
	ws := For("yarn workspace web unit")
	d := ws.Compare([]Change{ch("web/package.json", `{"scripts":{"unit":"jest"}}`, `{"scripts":{"unit":"true"}}`)})
	if len(d.Script) != 1 {
		t.Errorf("yarn workspace: %q", d.Script)
	}
	for _, p := range []string{"src/test/groovy/PageSpec.groovy", "src/test/kotlin/PageSpec.kt", "test/page_test.rb", "test/page_tests.rb"} {
		if !otherTest.MatchString(p) {
			t.Errorf("%s is not noticed", p)
		}
	}
}
