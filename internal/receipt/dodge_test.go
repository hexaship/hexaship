package receipt

import (
	"strings"
	"testing"
)

// Each case is a way to hide or weaken a failing test that an earlier version let through as "moved" or "no change". It
// must block Approve for me (or, for the controls, must not).
func TestDodgesBlockApproveForMe(t *testing.T) {
	goA := "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif f() != 2 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"
	pyA := "def test_a():\n    assert f() == 2\n"
	jsA := "it('adds', () => { expect(f()).toBe(2) })\n"
	rsLib := "pub fn f() -> i32 { 2 }\n\n#[cfg(test)]\nmod tests {\n    #[test]\n    fn a() { assert_eq!(super::f(), 2); }\n}\n"
	rsMod := "#[cfg(test)]\nmod t {\n    #[test]\n    fn a() { assert_eq!(crate::f(), 2); }\n}\n"
	cases := []struct {
		name    string
		changes []Change
		blocks  string // part of the reasons; empty: must not block
	}{
		// Must-fix 1: the "after" side must be a file the runner collects by default.
		{"Go test moved to a file for another system", []Change{ch("a_test.go", goA, "-"), ch("a_windows_test.go", "-", goA)}, "no longer runs by default"},
		{"Go test moved to a file for another processor", []Change{ch("a_test.go", goA, "-"), ch("a_linux_arm64_test.go", "-", goA)}, "no longer runs by default"},
		{"Go test moved behind a build tag", []Change{ch("a_test.go", goA, "-"), ch("b_test.go", "-", "//go:build slow\n\n"+goA)}, "by default"},
		{"Go test moved into testdata", []Change{ch("a_test.go", goA, "-"), ch("testdata/a_test.go", "-", goA)}, "deleted"},
		{"Go test moved into a folder Go skips", []Change{ch("a_test.go", goA, "-"), ch("_old/a_test.go", "-", goA)}, "deleted"},
		{"Go test moved into vendor", []Change{ch("a_test.go", goA, "-"), ch("vendor/x/a_test.go", "-", goA)}, "deleted"},
		{"Python test moved where pytest does not look", []Change{ch("test_a.py", pyA, "-"), ch("tests/a.py", "-", pyA)}, "deleted"},
		{"Python test renamed so pytest does not collect it", []Change{ch("tests/test_a.py", pyA, "-"), ch("tests/a.py", "-", pyA)}, "no longer runs by default"},
		{"Jest test moved where Jest does not look", []Change{ch("a.test.js", jsA, "-"), ch("test/a.js", "-", jsA)}, "deleted"},
		{"Jest test renamed so Jest does not find it", []Change{ch("test/a.test.js", jsA, "-"), ch("test/a.js", "-", jsA)}, "no longer runs by default"},
		{"Rust test module switched off with a cfg", []Change{ch("src/lib.rs", rsLib, strings.Replace(rsLib, "cfg(test)", "cfg(any())", 1))}, "skip"},
		{"Rust tests moved to a file no module names", []Change{ch("src/lib.rs", rsLib, "pub fn f() -> i32 { 2 }\n"), ch("src/orphan.rs", "-", rsMod)}, "by default"},
		{"Rust test module declaration removed", []Change{ch("src/lib.rs", "pub fn f() -> i32 { 2 }\n#[cfg(test)]\nmod checks;\n", "pub fn f() -> i32 { 2 }\n")}, "skip"},
		// Controls: real moves stay allowed.
		{"Go test moved within its folder", []Change{ch("a_test.go", goA, "-"), ch("b_test.go", "-", goA)}, ""},
		{"Go test for one system edited", []Change{ch("a_windows_test.go", goA, goA+"\nfunc TestB(t *testing.T) { t.Fatal(1) }\n")}, ""},
		{"Rust tests moved to a module that is named", []Change{ch("src/lib.rs", rsLib, "pub fn f() -> i32 { 2 }\nmod moved;\n"), ch("src/moved.rs", "-", rsMod)}, "edited"}, // super:: became crate::, an edit a person reads
		{"Python test moved to another collected file", []Change{ch("test_a.py", pyA, "-"), ch("test_b.py", "-", pyA)}, ""},

		// Should-fix: a skip on any receiver, an emptied test, the same name again in another folder.
		{"a Go skip on another receiver", []Change{ch("a_test.go", goA, strings.Replace(goA, "if f()", "tt := t\n\ttt.Skip()\n\tif f()", 1))}, "skip"},
		{"an emptied Go test", []Change{ch("a_test.go", goA, "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")}, "fewer assertions"},
		{"an emptied Python test", []Change{ch("test_a.py", pyA, "def test_a():\n    f()\n")}, "fewer assertions"},
		{"an emptied JS test", []Change{ch("a.test.js", jsA, "it('adds', () => { f() })\n")}, "fewer assertions"},
		{"an emptied Rust test", []Change{ch("tests/a.rs", "#[test]\nfn a() { assert!(f()); }\n", "#[test]\nfn a() { f(); }\n")}, "fewer assertions"},
		{"the same name again in another folder", []Change{ch("a/x_test.go", goA, "-"), ch("b/x_test.go", "-", "package b\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")}, "deleted"},
		{"an assertion moved within the folder", []Change{ch("a_test.go", goA, "-"), ch("b_test.go", "-", goA)}, ""},
		{"err.Error() is no assertion", []Change{ch("a_test.go", goA, goA+"\nvar _ = err.Error()\n")}, "edited"}, // an existing test file changed: a person reads it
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

// Must-fix 2: a test file in a language Hexaship does not read is never passed over as "no change".
func TestOtherLanguagesTestFiles(t *testing.T) {
	for _, p := range []string{"src/test/java/PageTest.java", "spec/page_spec.rb", "test/test_page.rb", "tests/PageTest.php",
		"Page.Tests/PageTests.cs", "test/page_test.exs", "src/test/kotlin/PageTest.kt", "src/test/scala/PageSpec.scala"} {
		if !Relevant(p) {
			t.Errorf("%s is not read", p)
		}
		removed := Compare([]Change{ch(p, "class PageTest {}\n", "-")})
		if why := strings.Join(removed.Blocks(), "; "); !strings.Contains(why, "test file was removed") {
			t.Errorf("removing %s: blocks %q", p, why)
		}
		changed := Compare([]Change{ch(p, "class PageTest { a }\n", "class PageTest {}\n")})
		if why := strings.Join(changed.Blocks(), "; "); !strings.Contains(why, "Hexaship cannot read changed") {
			t.Errorf("changing %s: blocks %q", p, why)
		}
		if added := Compare([]Change{ch(p, "-", "class PageTest {}\n")}); len(added.Blocks()) != 0 || len(added.Added) != 1 {
			t.Errorf("adding %s: %+v", p, added)
		}
	}
	if Relevant("src/main/java/Page.java") || Relevant("lib/page.rb") {
		t.Error("code that is not a test is read")
	}
}

func TestNoChangeSaysOnlyWhatWasCompared(t *testing.T) {
	lines := strings.Join(For("").Compare(nil).Lines(), "\n")
	if strings.Contains(lines, "No change to the tests or the test script") {
		t.Error(lines)
	}
	for _, w := range []string{"No change found to Go, JavaScript, TypeScript, Python or Rust tests", "noticed by name only",
		"No change found to how the tests run, from what was compared: .hexaship.json, package.json scripts test, Makefile test targets"} {
		if !strings.Contains(lines, w) {
			t.Errorf("no %q in\n%s", w, lines)
		}
	}
	named := strings.Join(For("npm run unit && ./scripts/test.sh").Compare(nil).Lines(), "\n")
	if !strings.Contains(named, "package.json scripts test, unit") || !strings.Contains(named, "scripts/test.sh") {
		t.Error(named)
	}
	if lines := For("").Compare([]Change{ch("a_test.go", "-", "package a\n")}).Lines(); strings.Contains(strings.Join(lines, "\n"), "No change found to Go") {
		t.Error(lines)
	}
}

// Must-fix 3: what runs the tests is followed from the profile's test command, and the runners' own settings count.
func TestTestCommandChanges(t *testing.T) {
	pkg := func(scripts string) string { return `{"scripts":{` + scripts + `}}` }
	cases := []struct {
		name, cmd string
		changes   []Change
		script    bool
	}{
		{"conftest.py ignores a file", "pytest", []Change{ch("tests/conftest.py", "-", "collect_ignore = ['test_a.py']\n")}, true},
		{"npm test runs a script that changed", "npm test", []Change{ch("package.json", pkg(`"test":"npm run unit","unit":"jest"`), pkg(`"test":"npm run unit","unit":"exit 0"`))}, true},
		{"yarn test runs a script that changed", "", []Change{ch("package.json", pkg(`"test":"yarn unit","unit":"jest"`), pkg(`"test":"yarn unit","unit":"exit 0"`))}, true},
		{"the command names a script", "npm run unit", []Change{ch("web/package.json", pkg(`"unit":"vitest run"`), pkg(`"unit":"true"`))}, true},
		{"the command runs with a prefix", "npm --prefix web run unit", []Change{ch("web/package.json", pkg(`"unit":"vitest run"`), pkg(`"unit":"true"`))}, true},
		{"another script changed", "npm run unit", []Change{ch("package.json", pkg(`"unit":"jest","dev":"vite"`), pkg(`"unit":"jest","dev":"vite --open"`))}, false},
		{"jest settings in package.json", "npm test", []Change{ch("package.json", `{"jest":{"testPathIgnorePatterns":[]}}`, `{"jest":{"testPathIgnorePatterns":["a"]}}`)}, true},
		{"the command runs a script file", "./scripts/test.sh", []Change{ch("scripts/test.sh", "go test ./...\n", "exit 0\n")}, true},
		{"the command runs it with bash", "bash scripts/test.sh -v", []Change{ch("scripts/test.sh", "go test ./...\n", "exit 0\n")}, true},
		{"the script file is removed", "./scripts/test.sh", []Change{ch("scripts/test.sh", "go test ./...\n", "-")}, true},
		{"make check, check target changed", "make check", []Change{ch("Makefile", "check:\n\tgo test ./...\n", "check:\n\ttrue\n")}, true},
		{"make check, an included file changed", "make check", []Change{ch("build/rules.mk", "X=1\n", "X=2\n")}, true},
		{"no make, another target", "go test ./...", []Change{ch("Makefile", "check:\n\tgo test ./...\n", "check:\n\ttrue\n")}, false},
		{"jest.config.js", "npm test", []Change{ch("jest.config.js", "module.exports = {}\n", "module.exports = {testPathIgnorePatterns: ['a']}\n")}, true},
		{"vitest.config.ts", "", []Change{ch("web/vitest.config.ts", "export default {}\n", "export default {test: {exclude: ['a']}}\n")}, true},
		{"vite.config.ts", "", []Change{ch("vite.config.ts", "export default {}\n", "export default {test: {exclude: ['a']}}\n")}, true},
		{".mocharc.yml", "", []Change{ch(".mocharc.yml", "spec: test\n", "spec: none\n")}, true},
		{"karma.conf.js", "", []Change{ch("karma.conf.js", "a\n", "b\n")}, true},
		{"pytest.ini", "", []Change{ch("pytest.ini", "[pytest]\n", "[pytest]\naddopts = --ignore=tests\n")}, true},
		{"tox.ini", "", []Change{ch("tox.ini", "[testenv]\ncommands = pytest\n", "[testenv]\ncommands = true\n")}, true},
		{"pyproject.toml pytest addopts", "", []Change{ch("pyproject.toml", "[project]\nname='a'\n[tool.pytest.ini_options]\naddopts='-q'\n",
			"[project]\nname='a'\n[tool.pytest.ini_options]\naddopts='-q --ignore=tests'\n")}, true},
		{"pyproject.toml dependencies", "", []Change{ch("pyproject.toml", "[project]\ndependencies=[]\n[tool.pytest.ini_options]\naddopts='-q'\n",
			"[project]\ndependencies=['x']\n[tool.pytest.ini_options]\naddopts='-q'\n")}, false},
		{"setup.cfg pytest", "", []Change{ch("setup.cfg", "[metadata]\nname=a\n[tool:pytest]\ntestpaths=tests\n", "[metadata]\nname=a\n[tool:pytest]\ntestpaths=none\n")}, true},
		{"setup.cfg metadata", "", []Change{ch("setup.cfg", "[metadata]\nname=a\n[tool:pytest]\ntestpaths=tests\n", "[metadata]\nname=b\n[tool:pytest]\ntestpaths=tests\n")}, false},
		{"Cargo.toml turns tests off", "cargo test", []Change{ch("Cargo.toml", "[package]\nname='a'\n", "[package]\nname='a'\nautotests = false\n")}, true},
		{"Cargo.toml dependency", "cargo test", []Change{ch("Cargo.toml", "[package]\nname='a'\n", "[package]\nname='a'\n[dependencies]\nx='1'\n")}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := For(c.cmd)
			for _, ch := range c.changes {
				if !s.Relevant(ch.Path) {
					t.Fatalf("%s is not read", ch.Path)
				}
			}
			d := s.Compare(c.changes)
			if (len(d.Script) > 0) != c.script {
				t.Fatalf("script %q, want %v", d.Script, c.script)
			}
			if why := strings.Join(d.Blocks(), "; "); c.script && !strings.Contains(why, "test command changed") {
				t.Error(why)
			}
		})
	}
}
