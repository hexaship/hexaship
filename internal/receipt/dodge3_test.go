package receipt

import (
	"strings"
	"testing"
)

// The third review's dodges, which must block Approve for me; and the controls, which must not.
func TestShadowedAndRedefinedTestsBlockApproveForMe(t *testing.T) {
	pyA := "def test_a():\n    assert f() == 2\n"
	jsA := "import { it, expect } from 'vitest'\n\nit('adds', () => { expect(f()).toBe(2) })\n"
	cases := []struct {
		name    string
		changes []Change
		blocks  string // part of the reasons; empty: must not block
	}{
		// Must-fix 1: a later def, a rebind or a del of the same name drops the test that fails.
		{"a later def of the same name", []Change{ch("test_a.py", pyA, pyA+"\ndef test_a():\n    pass\n")}, "fewer assertions"},
		{"the name bound to None", []Change{ch("test_a.py", pyA, pyA+"\ntest_a = None\n")}, "no longer runs by default"},
		{"the name bound with a type", []Change{ch("test_a.py", pyA, pyA+"\ntest_a: object = None\n")}, "no longer runs by default"},
		{"the name deleted", []Change{ch("test_a.py", pyA, pyA+"\ndel test_a\n")}, "no longer runs by default"},
		{"a later method of the same name in a test class", []Change{ch("test_a.py", "class TestA:\n    def test_a(self):\n        assert f() == 2\n",
			"class TestA:\n    def test_a(self):\n        assert f() == 2\n\n    def test_a(self):\n        pass\n")}, "fewer assertions"},
		{"a local variable of the same name", []Change{ch("test_a.py", pyA, pyA+"\ndef test_b():\n    test_a = 1\n    assert test_a\n")}, ""},
		{"a comparison is no rebind", []Change{ch("test_a.py", pyA, pyA+"\nassert test_a == test_a\n")}, "edited"}, // an existing test file changed: a person reads it

		// Should-fix 2: a test file that defines its own it, test or describe.
		{"it replaced by a function that does nothing", []Change{ch("a.test.ts", jsA, strings.Replace(jsA, "import { it, expect } from 'vitest'",
			"import { expect } from 'vitest'\nconst it = (..._: unknown[]) => {}", 1))}, "test command changed"},
		{"test replaced by a function declaration", []Change{ch("a.test.js", jsA, "function test() {}\n"+jsA)}, "test command changed"},
		{"describe imported under its name from elsewhere", []Change{ch("a.test.js", jsA, "import { noop as describe } from './x'\n"+jsA)}, "test command changed"},
		{"it set on the global object", []Change{ch("a.test.js", jsA, "globalThis.it = () => {}\n"+jsA)}, "test command changed"},
		{"it destructured from the runner", []Change{ch("a.test.js", jsA, "const { it } = require('vitest')\n"+strings.Replace(jsA, "it, ", "", 1))}, "edited"}, // an existing test file changed: a person reads it
		{"an own it that was there already", []Change{ch("a.test.js", "const it = require('./it')\n"+jsA, "const it = require('./it')\n"+jsA+"it('more', () => { expect(1).toBe(1) })\n")}, ""},
		{"a name that only contains it", []Change{ch("a.test.js", jsA, "const items = [1]\n"+jsA)}, "edited"}, // an existing test file changed: a person reads it
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			why := strings.Join(Compare(c.changes).Blocks(), "; ")
			if c.blocks == "" && why != "" || !strings.Contains(why, c.blocks) {
				t.Errorf("blocks %q, want %q", why, c.blocks)
			}
		})
	}
}

// Should-fix 3: in a test file Hexaship cannot read, only real skip marks block, and JUnit assumptions are skips.
func TestUnreadSkipMarks(t *testing.T) {
	java := "class ParserTest {\n  @Test void parses() { assertTrue(p.parse()); }\n}\n"
	add := func(line string) string { return strings.Replace(java, "  @Test", line+"\n  @Test", 1) }
	cases := []struct {
		line   string
		blocks bool
	}{
		{"  void helper() { p.skipWhitespace(); }", false},
		{"  int skipped = 0;", false},
		{"  @Disabled", true},
		{"  @Skip", true},
		{"  @skip", true},
		{"  void a() { skip(\"later\"); }", true},
		{"  void a() { Assumptions.assumeTrue(false); }", true},
		{"  void a() { assumeTrue(false); }", true},
		{"  void a() { Assume.assumeTrue(false); }", true},
		{"  [Fact(Skip = \"later\")]", true},
	}
	for _, c := range cases {
		d := Compare([]Change{ch("src/test/java/ParserTest.java", java, add(c.line))})
		if blocks := len(d.Blocks()) > 0; blocks != c.blocks {
			t.Errorf("%q: blocks %q, want %v", c.line, d.Blocks(), c.blocks)
		}
	}
}
