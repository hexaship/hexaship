// Package receipt is what a person reads about a checked version: what was checked and for how long, what happened to the
// tests, what was not checked, who built and reviewed it, and how to run it again. Everything here is worked out on the
// host from git and the check results, never taken from an agent or a box. It only reads bytes: no git, no files.
package receipt

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Change is one file that differs between the main branch and the checked version. Old is nil for a new file, New for a
// removed one (an empty file is not nil).
type Change struct {
	Path     string
	Old, New []byte
}

// Delta is what a change did to the repo's tests.
type Delta struct {
	Added   []string `json:"added,omitempty"`   // new test files
	Changed []string `json:"changed,omitempty"` // test files that differ
	Removed []string `json:"removed,omitempty"` // test files that are gone
	Deleted []string `json:"deleted,omitempty"` // tests that are gone, "file: name"
	// Hidden are tests that are still there but now where their runner does not find them by default: a file for another
	// system, behind a build constraint, or one the runner does not collect. "file: name".
	Hidden []string `json:"hidden,omitempty"`
	Skips  []string `json:"skips,omitempty"`  // added skips, "file: line"
	Script []string `json:"script,omitempty"` // the test command changed, one sentence each
	// Weakened are folders whose changed test files hold fewer assertions than before, one sentence each.
	Weakened []string `json:"weakened,omitempty"`
	// Edited are test files, and helpers the tests use, whose existing code changed: more than tests added. A count of
	// assertions cannot tell a test that still checks from one emptied by an early return, so a person reads these.
	Edited []string `json:"edited,omitempty"`
	// Opaque are removed test files in which no test was recognised, so what went with them cannot be told.
	Opaque []string `json:"opaque,omitempty"`
	// Unread are changed test files in a language Hexaship does not read, so what changed in them cannot be told.
	Unread []string `json:"unread,omitempty"`
	// Unknown says why the tests could not be compared at all.
	Unknown string `json:"unknown,omitempty"`
	// Watched says what of the way the tests run was compared, so that "no change" never says more than that.
	Watched string `json:"watched,omitempty"`
}

// Blocks says why this change needs a person's own yes. Empty means the tests give no reason to.
func (d Delta) Blocks() []string {
	var out []string
	if d.Unknown != "" {
		out = append(out, "the test changes could not be compared ("+d.Unknown+")")
	}
	if n := len(d.Deleted); n > 0 {
		out = append(out, count(n, "test was deleted", "tests were deleted"))
	}
	if n := len(d.Hidden); n > 0 {
		out = append(out, count(n, "test no longer runs by default", "tests no longer run by default"))
	}
	if n := len(d.Opaque); n > 0 {
		out = append(out, count(n, "test file was removed", "test files were removed"))
	}
	if n := len(d.Unread); n > 0 {
		out = append(out, count(n, "test file Hexaship cannot read changed", "test files Hexaship cannot read changed"))
	}
	if n := len(d.Skips); n > 0 {
		out = append(out, count(n, "test skip was added", "test skips were added"))
	}
	if len(d.Weakened) > 0 {
		out = append(out, "tests now hold fewer assertions")
	}
	if n := len(d.Edited); n > 0 {
		out = append(out, count(n, "file of existing tests or test helpers was edited", "files of existing tests or test helpers were edited"))
	}
	if len(d.Script) > 0 {
		out = append(out, "the test command changed")
	}
	return out
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

type lang int

const (
	none lang = iota
	golang
	js
	python
	rust
)

var jsExt = []string{".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts"}

// ignoredDir says whether a runner of the language never looks in this folder for tests (fixtures, vendored code).
func ignoredDir(l lang, dir string) bool {
	switch {
	case dir == "node_modules":
		return true
	case l == golang:
		return dir == "testdata" || dir == "vendor" || strings.HasPrefix(dir, "_") || strings.HasPrefix(dir, ".")
	case l == python:
		return strings.HasPrefix(dir, ".") || strings.HasSuffix(dir, ".egg") ||
			slices.Contains([]string{"build", "dist", "venv", "CVS", "_darcs"}, dir)
	case l == rust:
		return dir == "target"
	}
	return false
}

// langOf is the language of a test file by its name; none means the name does not say it is one. Rust keeps tests beside
// the code, so any .rs file is rust here and testFile looks inside it. A file in a folder its runner never looks in is none.
func langOf(p string) lang {
	base := path.Base(p)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	dirs := strings.Split(path.Dir(p), "/")
	l := none
	switch {
	case ext == ".go":
		// Go leaves out files that start with "_" or ".", so a test renamed to one of those is gone.
		if strings.HasSuffix(stem, "_test") && !strings.HasPrefix(base, "_") && !strings.HasPrefix(base, ".") {
			l = golang
		}
	case slices.Contains(jsExt, ext):
		if strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") || slices.Contains(dirs, "__tests__") ||
			slices.Contains(dirs, "test") || slices.Contains(dirs, "tests") {
			l = js
		}
	case ext == ".py":
		if strings.HasPrefix(base, "test_") || strings.HasSuffix(stem, "_test") || slices.Contains(dirs, "tests") {
			l = python
		}
	case ext == ".rs":
		l = rust
	}
	if l != none && path.Dir(p) != "." && slices.ContainsFunc(dirs, func(d string) bool { return ignoredDir(l, d) }) {
		return none
	}
	return l
}

// goOS and goArch are the names Go reads at the end of a file name (name_GOOS_test.go): such a file runs only there.
var goOS, goArch = strings.Fields("aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos"),
	strings.Fields("386 amd64 amd64p32 arm armbe arm64 arm64be loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm")

// runsByDefault says whether the test runner of l picks this file up with no settings of the repo's own and on any computer.
// A test that moves into a file it does not pick up counts as deleted. mods are the Rust modules the change declares.
func runsByDefault(p string, l lang, content []byte, existed bool, mods map[string]bool) bool {
	base := path.Base(p)
	stem := strings.TrimSuffix(base, path.Ext(base))
	dirs := strings.Split(path.Dir(p), "/")
	switch l {
	case golang:
		parts := strings.Split(strings.TrimSuffix(stem, "_test"), "_")[1:] // Go does not read the first part
		for i, part := range parts {
			if i >= len(parts)-2 && (slices.Contains(goOS, part) || slices.Contains(goArch, part)) {
				return false
			}
		}
		for _, line := range strings.Split(string(content), "\n") { // a build constraint: only with that tag or on that system
			if buildLine.MatchString(line) {
				return false
			}
		}
		return true
	case js: // what Jest and Vitest find by default; mocha's test/ folder needs a look
		return strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") || slices.Contains(dirs, "__tests__")
	case python: // pytest's default python_files
		return strings.HasPrefix(base, "test_") || strings.HasSuffix(stem, "_test")
	case rust:
		if dirs[len(dirs)-1] == "tests" || len(dirs) > 1 && dirs[len(dirs)-2] == "tests" && base == "main.rs" ||
			base == "lib.rs" || base == "main.rs" || existed {
			return true // cargo finds tests/*.rs and the crate roots; a file that was there was already part of the crate
		}
		if base == "mod.rs" {
			stem = dirs[len(dirs)-1]
		}
		return mods[stem] // a new file runs only if a module names it
	}
	return false
}

// otherTest says whether the name is that of a test file in a language Hexaship does not read.
var otherTest = regexp.MustCompile(`(?:^|/)(?:[^/]*(?:Tests?|IT)\.(?:java|kt|kts|groovy)|[^/]*(?:Spec|Suite|Test|Tests)\.scala|` +
	`[^/]*Spec\.(?:groovy|kt)|[^/]*_spec\.rb|test_[^/]*\.rb|[^/]*_tests?\.rb|[^/]*Test\.php|[^/]*Tests?\.cs|[^/]*Tests?\.fs|[^/]*_test\.exs|` +
	`[^/]*Tests?\.swift|[^/]*_test\.dart|[^/]*_(?:test|unittest)\.(?:c|cc|cpp|cxx)|test_[^/]*\.(?:c|cc|cpp|cxx)|` +
	`[^/]*_test\.(?:clj|cljs|cljc)|[^/]*_spec\.lua|[^/]*_test\.lua|[^/]*\.bats|[^/]*Test\.hs|[^/]*Spec\.hs)$`)

var rustTests = regexp.MustCompile(`#\[\s*(?:cfg\s*\(\s*test\b|(?:\w+::)*test\b)`)

func testFile(p string, l lang, content []byte) bool {
	if content == nil || l == none {
		return false
	}
	if l != rust {
		return true
	}
	return slices.Contains(strings.Split(path.Dir(p), "/"), "tests") || rustTests.MatchString(mask(string(content), rust))
}

// Scope is what is compared besides the test files: the way the repo's tests are run, from the test command the checks use.
type Scope struct {
	npm   []string // package.json scripts the command runs, beyond test
	make  bool     // the command runs make, so any Makefile counts
	files []string // files of the repo the command names
}

var (
	cmdSplit   = regexp.MustCompile(`\s*(?:&&|\|\||[;|\n])\s*`)
	scriptLike = regexp.MustCompile(`\.(?:sh|bash|zsh|py|js|mjs|cjs|ts|rb|pl|mk|ps1)$`)
)

// For is the scope of a test command, such as the profile's "npm run unit" or "./scripts/test.sh".
func For(test string) Scope {
	var s Scope
	s.npm = npmScripts(test)
	for _, part := range cmdSplit.Split(test, -1) {
		words := strings.Fields(part)
		for len(words) > 0 && (strings.Contains(words[0], "=") || words[0] == "env" || words[0] == "exec" || words[0] == "time") {
			words = words[1:]
		}
		if len(words) > 0 && (path.Base(words[0]) == "make" || path.Base(words[0]) == "gmake") {
			s.make = true
		}
		for _, w := range strings.Fields(part) {
			w = strings.Trim(w, `"'`)
			if strings.HasPrefix(w, "-") || strings.ContainsAny(w, "$*?{}[]=") || strings.Contains(w, "...") ||
				!strings.Contains(w, "/") && !scriptLike.MatchString(w) {
				continue
			}
			if c := path.Clean(w); !path.IsAbs(c) && c != "." && !strings.HasPrefix(c, "..") && !slices.Contains(s.files, c) {
				s.files = append(s.files, c)
			}
		}
	}
	return s
}

// npmTools run package.json scripts; npmValue are their options that take a value.
var npmTools, npmValue = []string{"npm", "pnpm", "yarn", "bun"}, []string{"--prefix", "-C", "--dir", "--cwd", "--filter", "-F", "-w", "--workspace"}

// npmScripts are the package.json scripts a command runs, each with its pre and post script.
func npmScripts(cmd string) []string {
	var out []string
	for _, part := range cmdSplit.Split(cmd, -1) {
		words := strings.Fields(part)
		for len(words) > 0 && strings.Contains(words[0], "=") {
			words = words[1:]
		}
		if len(words) < 2 || !slices.Contains(npmTools, path.Base(words[0])) {
			continue
		}
		words = words[1:]
		for len(words) > 0 && strings.HasPrefix(words[0], "-") {
			if slices.Contains(npmValue, words[0]) && len(words) > 1 {
				words = words[1:]
			}
			words = words[1:]
		}
		if len(words) > 1 && words[0] == "workspace" { // yarn workspace <name> <script>
			words = words[2:]
		}
		if len(words) > 0 && (words[0] == "run" || words[0] == "run-script") {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		name := strings.Trim(words[0], `"'`)
		switch name {
		case "t", "tst":
			name = "test"
		case "install", "ci", "i", "exec", "x", "dlx", "add", "--":
			continue
		}
		for _, n := range []string{name, "pre" + name, "post" + name} {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// Watched is what of the way the tests run this scope compares, in words.
func (s Scope) Watched() string {
	scripts := []string{"test"}
	for _, n := range s.npm {
		if !strings.HasPrefix(n, "pre") && !strings.HasPrefix(n, "post") && !slices.Contains(scripts, n) {
			scripts = append(scripts, n)
		}
	}
	parts := []string{".hexaship.json", "package.json scripts " + strings.Join(scripts, ", ")}
	if s.make {
		parts = append(parts, "Makefiles")
	} else {
		parts = append(parts, "Makefile test targets")
	}
	parts = append(parts, s.files...)
	return strings.Join(parts, ", ") + " and test runner settings (conftest.py, pytest.ini, pyproject.toml, setup.cfg, tox.ini, " +
		"Cargo.toml tests, Jest, Vitest, Vite, Mocha, Karma and Playwright configs)"
}

// Make says whether the test command runs make; then the Makefiles it reads are watched with WithMakefile.
func (s Scope) Make() bool { return s.make }

var makeInclude = regexp.MustCompile(`(?m)^[ \t]*-?s?include[ \t]+([^#\n]+)`)

// WithMakefile is the scope that also watches the files the Makefile at p includes. Names made from variables or wildcards
// cannot be followed and are left out.
func (s Scope) WithMakefile(p string, content []byte) Scope {
	if !s.make || content == nil {
		return s
	}
	s.files = slices.Clone(s.files)
	for _, m := range makeInclude.FindAllStringSubmatch(string(content), -1) {
		for _, w := range strings.Fields(m[1]) {
			if strings.ContainsAny(w, "$*?[]%(){}") {
				continue
			}
			for _, c := range []string{path.Clean(w), path.Join(path.Dir(p), w)} {
				if !path.IsAbs(c) && !strings.HasPrefix(c, "..") && c != "." && !slices.Contains(s.files, c) {
					s.files = append(s.files, c)
				}
			}
		}
	}
	return s
}

// Files are the files of the repo the scope watches because the test command names or includes them.
func (s Scope) Files() []string { return slices.Clone(s.files) }

// MakefileLike says whether the file is a Makefile by its name.
func MakefileLike(p string) bool { return isMakefile(p) }

func isMakefile(p string) bool {
	b := strings.ToLower(path.Base(p))
	return b == "makefile" || b == "gnumakefile" || strings.HasSuffix(b, ".mk")
}

// Relevant says whether a changed file has to be read to compare the tests.
func (s Scope) Relevant(p string) bool {
	return langOf(p) != none || otherTest.MatchString(p) || p == ".hexaship.json" || path.Base(p) == "package.json" ||
		isMakefile(p) || runnerConfig(p) != nil || slices.Contains(s.files, p)
}

// Relevant and Compare with no test command of the profile's own.
func Relevant(p string) bool         { return Scope{}.Relevant(p) }
func Compare(changes []Change) Delta { return Scope{}.Compare(changes) }

// Compare works out what the changes did to the tests. A test that moved to another file in the same folder, where its runner
// still finds it, is not a deleted one.
func (s Scope) Compare(changes []Change) Delta {
	d := Delta{Watched: s.Watched()}
	type key struct {
		l         lang
		dir, name string
	}
	type tally struct {
		before, after [2]int    // [runs by default, only sometimes]
		asserts       [2]int    // the assertions in it, before and after
		text          [2]string // its code without spaces, before and after, wherever it lives
		file          string
	}
	all := map[key]*tally{}
	at := func(k key) *tally {
		if all[k] == nil {
			all[k] = &tally{}
		}
		return all[k]
	}
	type place struct {
		l   lang
		dir string
	}
	helpers := map[place]*[2]int{} // assertions outside any test, before and after
	mods := map[string]bool{}
	for _, c := range changes {
		if path.Ext(c.Path) == ".rs" && c.New != nil {
			for _, m := range rustMod.FindAllStringSubmatch(mask(string(c.New), rust), -1) {
				mods[m[1]] = true
			}
		}
	}
	for _, c := range changes {
		d.Script = append(d.Script, s.script(c)...)
		l := langOf(c.Path)
		was, is := testFile(c.Path, l, c.Old), testFile(c.Path, l, c.New)
		switch {
		case was && is:
			d.Changed = append(d.Changed, c.Path)
		case is:
			d.Added = append(d.Added, c.Path)
		case was:
			d.Removed = append(d.Removed, c.Path)
		case l == none && otherTest.MatchString(c.Path):
			switch {
			case c.Old != nil && c.New != nil:
				if why := unreadWeakened(c.Old, c.New); why != "" {
					d.Unread = append(d.Unread, c.Path+" ("+why+")")
				} else {
					d.Changed = append(d.Changed, c.Path)
				}
			case c.Old != nil:
				d.Removed = append(d.Removed, c.Path)
				d.Opaque = append(d.Opaque, c.Path)
			default:
				d.Added = append(d.Added, c.Path)
			}
			continue
		default:
			if c.Old != nil && c.New != nil && testHelper(c.Path, c.Old) && squeeze(string(c.Old)) != squeeze(string(c.New)) {
				d.Edited = append(d.Edited, c.Path)
			}
			continue
		}
		if l == js && is {
			had, has := jsOwnRunners(string(c.Old)), jsOwnRunners(string(c.New))
			var lines []string
			for line, n := range has {
				if n > had[line] {
					lines = append(lines, line)
				}
			}
			sort.Strings(lines)
			for _, line := range lines {
				d.Script = append(d.Script, c.Path+": defines its own test function ("+line+"); it decides what runs and what passes")
			}
		}
		if l == golang {
			if now := goControl(string(c.New)); now != "" && now != goControl(string(c.Old)) {
				d.Script = append(d.Script, c.Path+": TestMain, an init function or an exit call changed; it decides whether the tests run")
			}
		}
		dir := path.Dir(c.Path)
		pl := place{l, dir}
		if helpers[pl] == nil {
			helpers[pl] = &[2]int{}
		}
		read := func(i int, content []byte, existed bool) []found {
			src := string(content)
			found := tests(l, src)
			masked := mask(src, l)
			code := live(l, masked)
			inTests := 0
			side := 0
			if !runsByDefault(c.Path, l, content, existed, mods) {
				side = 1
			}
			for _, f := range found {
				t := at(key{l, dir, f.name})
				n := assertionsIn(l, code, f.from, f.to)
				t.asserts[i] += n
				t.text[i] += squeeze(src[f.from:codeEnd(masked, f.from, f.to)])
				inTests += n
				where := side
				if f.wrapped {
					where = 1
				}
				if i == 0 {
					t.before[where]++
					if t.file == "" || where == 0 {
						t.file = c.Path
					}
				} else {
					t.after[where]++
				}
			}
			helpers[pl][i] += max(0, assertionsIn(l, code, 0, len(code))-inTests)
			return found
		}
		var old []found
		var oldSkips, newSkips []string
		if was {
			old, oldSkips = read(0, c.Old, true), skips(l, string(c.Old))
		}
		if is {
			now := read(1, c.New, c.Old != nil)
			newSkips = skips(l, string(c.New))
			if was && onlyAdded(l, string(c.Old), string(c.New), old, now) != "" {
				d.Edited = append(d.Edited, c.Path)
			}
		}
		if was && !is && len(old) == 0 {
			d.Opaque = append(d.Opaque, c.Path)
		}
		have := map[string]int{}
		for _, s := range oldSkips {
			have[s]++
		}
		for _, s := range newSkips {
			if have[s] > 0 {
				have[s]--
				continue
			}
			d.Skips = append(d.Skips, c.Path+": "+s)
		}
		if l == rust && was {
			for _, m := range droppedMods(string(c.Old), string(c.New)) {
				d.Skips = append(d.Skips, c.Path+": mod "+m+"; was removed, so the tests in it no longer build")
			}
		}
	}
	lostIn := map[place]bool{}
	for k, t := range all {
		// A test that ran by default must still; one that ran only sometimes may also have moved to where it always runs.
		lostDefault := max(0, t.before[0]-t.after[0])
		spare := max(0, t.after[0]-t.before[0])
		lost := lostDefault + max(0, t.before[1]-t.after[1]-spare)
		hidden := min(lostDefault, max(0, t.after[1]-t.before[1])) // there, but not where it runs by default
		for i := 0; i < lost; i++ {
			if i < hidden {
				d.Hidden = append(d.Hidden, t.file+": "+k.name)
			} else {
				d.Deleted = append(d.Deleted, t.file+": "+k.name)
			}
		}
		if lost > 0 {
			lostIn[place{k.l, k.dir}] = true
		} else if t.asserts[1] < t.asserts[0] { // each test keeps its own assertions, whatever was added elsewhere
			d.Weakened = append(d.Weakened, fmt.Sprintf("%s: %s: %d assertions before, %d now", t.file, k.name, t.asserts[0], t.asserts[1]))
		}
		// A test that was there and still is, in this file or moved to another, must read as it did.
		if t.before[0]+t.before[1] > 0 && t.after[0]+t.after[1] > 0 && t.text[0] != t.text[1] {
			d.Edited = append(d.Edited, t.file+": "+k.name)
		}
	}
	for pl, n := range helpers {
		if n[1] < n[0] && !lostIn[pl] { // a deleted test already says why
			d.Weakened = append(d.Weakened, fmt.Sprintf("%s: %d assertions outside the tests before, %d now", pl.dir, n[0], n[1]))
		}
	}
	sort.Strings(d.Deleted)
	sort.Strings(d.Hidden)
	sort.Strings(d.Weakened)
	sort.Strings(d.Edited)
	return d
}

// squeeze is code without its spaces, so that a change of layout alone is no edit.
func squeeze(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// onlyAdded is empty when the new file is the old one with whole tests added, and otherwise says that existing code changed.
func onlyAdded(l lang, oldSrc, newSrc string, old, now []found) string {
	masked := mask(newSrc, l)
	had := map[string]bool{}
	for _, f := range old {
		had[f.name] = true
	}
	var b strings.Builder
	at := 0
	for _, f := range now {
		if had[f.name] || f.wrapped || f.from < at || f.to > len(newSrc) || !whole(l, newSrc, masked, f) {
			continue
		}
		from, to := ownLines(l, newSrc, masked, f.from, codeEnd(masked, f.from, f.to), f.to)
		if from < 0 || from < at {
			continue // shares a line with other code: not a whole test added
		}
		b.WriteString(newSrc[at:from])
		at = to
	}
	b.WriteString(newSrc[at:])
	if squeeze(b.String()) == squeeze(oldSrc) {
		return ""
	}
	return "existing code changed"
}

// whole says a new test's span is one the reading of the file can vouch for: it closes before the end of the file, and a
// Python test's lines after its first are indented under it. A span the masking misread (a string or comment it took for
// another) fails one of these, and the test then counts as an edit for a person to read.
func whole(l lang, src, masked string, f found) bool {
	end := codeEnd(masked, f.from, f.to)
	if l != python {
		return f.to < len(src) || end > f.from && strings.IndexByte("})]", masked[end-1]) >= 0 && balanced(masked[f.from:end])
	}
	lines := strings.SplitAfter(src[f.from:end], "\n")
	head := len(lines[0]) - len(strings.TrimLeft(lines[0], " \t"))
	depth, triple, joined := 0, false, false
	for i, m := range strings.SplitAfter(masked[f.from:end], "\n") {
		cont := depth > 0 || triple || joined // a line that goes on from the one before may sit anywhere
		depth, triple, joined = pyCarry(m, depth, triple)
		if i == 0 || cont || i >= len(lines) {
			continue
		}
		body := strings.TrimLeft(lines[i], " \t")
		if strings.TrimSpace(body) != "" && !strings.HasPrefix(body, "#") && len(lines[i])-len(body) <= head {
			return false
		}
	}
	return !(depth > 0 || triple || joined)
}

// balanced says every bracket opened in code is closed in it.
func balanced(code string) bool {
	n := 0
	for i := 0; i < len(code); i++ {
		switch code[i] {
		case '{', '(', '[':
			n++
		case '}', ')', ']':
			n--
		}
	}
	return n == 0
}

// aboveTest is a line, comments blanked, that belongs to the test below it: nothing (a comment or a blank line), a decorator
// or a Rust attribute.
var aboveTest = regexp.MustCompile(`^[ \t]*(?:@|#\[|$)`)

// codeEnd is where a test's own code ends: a Python test otherwise runs on over the comments and blank lines after it.
func codeEnd(masked string, from, to int) int {
	to = min(to, len(masked))
	return from + len(strings.TrimRight(masked[from:to], " \t\r\n"))
}

// ownLines widens a test's text to the whole lines it stands on, with the comment, decorator and attribute lines directly
// above it (read with comments and strings blanked, so code dressed as a comment is not taken). from is -1 when other code
// shares its first or last line.
func ownLines(l lang, src, masked string, from, to, limit int) (int, int) {
	start := strings.LastIndexByte(src[:from], '\n') + 1
	if strings.TrimSpace(src[start:from]) != "" {
		return -1, to
	}
	end := len(src)
	if i := strings.IndexByte(src[to:], '\n'); i >= 0 {
		end = to + i + 1
	}
	if rest := strings.TrimSpace(src[to:end]); rest != "" && rest != ";" {
		return -1, to
	}
	for end < min(limit, len(src)) { // comments and blank lines the test's span ran over are its own
		next := len(src)
		if i := strings.IndexByte(src[end:], '\n'); i >= 0 {
			next = end + i + 1
		}
		if next > limit || strings.TrimSpace(masked[end:next]) != "" {
			break
		}
		end = next
	}
	if end < len(src) && end >= limit { // comments that lead into the next statement, at its depth, stay with it
		next := indentOf(src[end:])
		for end > to {
			prev := strings.LastIndexByte(src[:end-1], '\n') + 1
			if prev <= to || strings.TrimSpace(src[prev:end]) == "" || indentOf(src[prev:end]) > next {
				break
			}
			end = prev
		}
	}
	for start > 0 {
		prev := strings.LastIndexByte(src[:start-1], '\n') + 1
		if !aboveTest.MatchString(masked[prev : start-1]) {
			if at := pyDecorator(masked, prev, start); l == python && at >= 0 {
				start = at
				continue
			}
			break
		}
		start = prev
	}
	return start, end
}

// indentOf is how far a text's first line is indented.
func indentOf(s string) int {
	return len(s) - len(strings.TrimLeft(s, " \t"))
}

// pyDecorator is where a decorator that runs over several lines starts (@pytest.mark.parametrize( ... )), when the lines from
// it to start are all inside its brackets; -1 otherwise.
func pyDecorator(masked string, prev, start int) int {
	head := indentOf(masked[start:])
	for at, n := prev, 0; at > 0 && n < 200; n++ {
		at = strings.LastIndexByte(masked[:at-1], '\n') + 1
		line := masked[at : strings.IndexByte(masked[at:], '\n')+at]
		body := strings.TrimSpace(line)
		if body == "" || indentOf(line) > head || body[0] == ')' || body[0] == ']' {
			continue
		}
		if !strings.HasPrefix(body, "@") || indentOf(line) != head {
			return -1
		}
		depth, triple, joined := 0, false, false
		for _, l := range strings.SplitAfter(masked[at:start], "\n") {
			depth, triple, joined = pyCarry(l, depth, triple)
		}
		if depth > 0 || triple || joined {
			return -1
		}
		return at
	}
	return -1
}

var (
	goImportsTesting = regexp.MustCompile(`(?m)^\s*(?:import\s+)?(?:[\w.]+\s+)?"testing"\s*$`)
	helperDir        = regexp.MustCompile(`(?i)(?:^|/)(?:test|tests|testing|testutils?|testhelpers?|__tests__|spec|specs|fixtures|conftest\.py$)(?:/|$)`)
	helperName       = regexp.MustCompile(`(?i)(?:^|[-_.])(?:test|testing)[-_]?(?:utils?|helpers?|support|setup)(?:[-_.]|$)|^setupTests\.|\.setup\.`)
)

// testHelper is a file the tests lean on that is not itself a test file: Go that imports "testing", or code under a folder
// named for tests. Editing one can empty every test that calls it.
func testHelper(p string, old []byte) bool {
	if langOfExt(p) == none {
		return false
	}
	if path.Ext(p) == ".go" && goImportsTesting.Match(old) {
		return true
	}
	return helperDir.MatchString(p) || helperName.MatchString(path.Base(p))
}

// langOfExt is the language a file is written in, by its extension alone.
func langOfExt(p string) lang {
	switch ext := path.Ext(p); {
	case slices.Contains(jsExt, ext):
		return js
	case ext == ".py":
		return python
	case ext == ".rs":
		return rust
	case ext == ".go":
		return golang
	}
	return none
}

var (
	rustMod    = regexp.MustCompile(`(?m)^[ \t]*(?:pub(?:\([^)]*\))?[ \t]+)?mod[ \t]+(\w+)[ \t]*;`)
	cfgTestEnd = regexp.MustCompile(`#\[\s*cfg\s*\(\s*test\s*\)\s*\]$`)
)

// droppedMods are module declarations that held tests and are gone: a #[cfg(test)] one, or one named for tests.
func droppedMods(old, now string) []string {
	testMods := func(src string) map[string]bool {
		code := mask(src, rust)
		out := map[string]bool{}
		for _, m := range rustMod.FindAllStringSubmatchIndex(code, -1) {
			name := code[m[2]:m[3]]
			before := strings.TrimSpace(code[max(0, m[0]-200):m[0]])
			if strings.Contains(name, "test") || cfgTestEnd.MatchString(before) {
				out[name] = true
			}
		}
		return out
	}
	was, is := testMods(old), testMods(now)
	var out []string
	for m := range was {
		if !is[m] {
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return out
}

var assertMarks = map[lang]*regexp.Regexp{
	// t.Error(err) is an assertion, err.Error() is not.
	golang: regexp.MustCompile(`\.(?:Errorf?|Fatalf?)\s*\(\s*[^\s)]|\.(?:Fail|FailNow)\s*\(\s*\)|\b(?:assert|require)\.\w+\s*\(|\bif\s+diff\s*:?=\s*cmp\.Diff\b`),
	js:     regexp.MustCompile(`\bexpect\s*[.(]|\bassert\s*[.(]|\.should\b|\bt\.(?:is|deepEqual|true|false|throws|equal|ok)\s*\(`),
	python: regexp.MustCompile(`(?m)^[ \t]*assert\b|\bself\.assert\w*\s*\(|\bself\.fail\s*\(|\bpytest\.(?:raises|fail)\b`),
	rust:   regexp.MustCompile(`\b(?:assert|assert_eq|assert_ne|debug_assert|debug_assert_eq|debug_assert_ne|assert_matches)!\s*[(\[{]|\bpanic!\s*\(`),
}

var (
	skipMarks = map[lang]*regexp.Regexp{
		golang: regexp.MustCompile(`\.Skip(?:f|Now)?\s*\(`), // on any receiver: tt.Skip() too
		js: regexp.MustCompile(`(?:^|[^.\w$])(?:(?:it|test|describe|suite|context)(?:\.\w+)*\.(?:skip|skipIf|todo|fixme|only)\b|` +
			`(?:xit|xtest|xdescribe|fit|fdescribe)\s*\()|\bthis\.skip\s*\(`),
		python: regexp.MustCompile(`\bpytest\.(?:mark\.(?:skip|skipif|xfail)\b|skip\b|xfail\b|importorskip\b)|` +
			`\bunittest\.(?:skip\w*|expectedFailure|SkipTest)\b|\bself\.skipTest\s*\(|^\s*@(?:skip\w*|expectedFailure)\b|\b__test__\s*=\s*False`),
		rust: regexp.MustCompile(`#\[\s*ignore\b|#\[\s*cfg_attr\s*\([^\]]*\bignore\b`),
	}
	buildLine = regexp.MustCompile(`^(?://go:build|// \+build)\s`)
	// A cfg on Rust code other than cfg(test) can switch a test module off: cfg(any()) is never true.
	rustCfg = regexp.MustCompile(`#!?\[\s*cfg\s*\(([^\]]*)\)\s*\]`)
)

// firstArg is a test's name as written: a string without its quotes, or the expression up to the comma.
func firstArg(src, code string) string {
	if code != "" && strings.IndexByte("\"'`", code[0]) >= 0 {
		if end := strings.IndexByte(code[1:], code[0]); end >= 0 {
			return src[1 : 1+end]
		}
	}
	end := strings.IndexAny(code, ",)\n")
	if end < 0 {
		end = len(code)
	}
	return strings.TrimSpace(src[:end])
}

// skips are the lines that switch a test off (or, with .only, all the others).
func skips(l lang, src string) []string {
	var out []string
	code := strings.Split(mask(src, l), "\n")
	for i, raw := range strings.Split(src, "\n") {
		if skipMarks[l].MatchString(code[i]) || l == golang && buildLine.MatchString(raw) || l == rust && cfgOff(code[i]) {
			out = append(out, strings.TrimSpace(raw))
		}
	}
	return out
}

// cfgOff says whether a Rust line puts a cfg other than cfg(test) on what follows.
func cfgOff(line string) bool {
	for _, m := range rustCfg.FindAllStringSubmatch(line, -1) {
		if strings.TrimSpace(m[1]) != "test" {
			return true
		}
	}
	return false
}

// mask blanks comments and what is inside strings, keeping the length and the line ends, so that code in a comment or a
// test fixture is not read as code.
func mask(src string, l lang) string {
	b := []byte(src)
	blank := func(from, to int) {
		for i := from; i < to && i < len(b); i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	// closing is where the string that opened before from ends; a plain one also ends with its line.
	closing := func(from int, q string, multi, escapes bool) int {
		for i := from; i < len(src); i++ {
			switch {
			case escapes && src[i] == '\\':
				i++
			case strings.HasPrefix(src[i:], q):
				return i
			case !multi && src[i] == '\n':
				return i
			}
		}
		return len(src)
	}
	last := byte(0) // the last character of code that is not a space: tells a JavaScript pattern from a division
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case l != python && strings.HasPrefix(src[i:], "//") || l == python && c == '#':
			end := closing(i, "\n", true, false)
			blank(i, end)
			i = end - 1
			continue
		case l != python && strings.HasPrefix(src[i:], "/*"):
			end := closing(i+2, "*/", true, false) + 2
			if l == rust { // Rust comments nest: /* /* */ */ is one
				end = rustCommentEnd(src, i)
			}
			blank(i, end)
			i = end - 1
			continue
		case l == python && (strings.HasPrefix(src[i:], `"""`) || strings.HasPrefix(src[i:], "'''")):
			end := closing(i+3, src[i:i+3], true, true)
			blank(i+3, end)
			i = end + 2
		case l == rust && c == '\'':
			// A char literal ('"', '\'') is blanked so its quote opens nothing; a lifetime ('a) has no closing quote.
			if m := rustChar.FindString(src[i:]); m != "" {
				blank(i+1, i+len(m)-1)
				i += len(m) - 1
			}
		case l == rust && rustRaw.MatchString(src[i:]):
			hashes := rustRaw.FindStringSubmatch(src[i:])[1]
			open := i + len(rustRaw.FindString(src[i:]))
			end := strings.Index(src[open:], "\""+hashes)
			if end < 0 {
				end = len(src) - open
			}
			blank(open, open+end)
			i = open + end + len(hashes)
		case c == '"' || c == '\'' && l != rust || c == '`' && (l == golang || l == js):
			end := closing(i+1, string(c), c == '`' || l == rust, !(c == '`' && l == golang))
			blank(i+1, end)
			i = end
		case l == js && c == '/' && strings.IndexByte("(,=:[!&|?{};+-*%<>~^\x00", last) >= 0:
			end := closing(i+1, "/", false, true)
			blank(i+1, end)
			i = end
		}
		if c != ' ' && c != '\t' && c != '\r' {
			last = c
		}
		if c == '\n' {
			last = 0
		}
	}
	return string(b)
}

// rustCommentEnd is just past the */ that closes the block comment opened at i, counting nested ones, or the end.
func rustCommentEnd(src string, i int) int {
	depth := 0
	for j := i; j < len(src)-1; j++ {
		switch src[j : j+2] {
		case "/*":
			depth++
			j++
		case "*/":
			depth--
			j++
			if depth == 0 {
				return j + 1
			}
		}
	}
	return len(src)
}

var (
	rustChar = regexp.MustCompile(`^'(?:\\(?:x[0-9a-fA-F]{2}|u\{[0-9a-fA-F]{1,6}\}|.)|[^'\\\n])'`)
	rustRaw  = regexp.MustCompile(`^b?r(#*)"`)
)

// script says how a change to this file changes the way the repo's tests run.
func (s Scope) script(c Change) []string {
	var what string
	var read func([]byte) (string, bool)
	whole := func(b []byte) (string, bool) { return string(b), true }
	switch {
	case c.Path == ".hexaship.json":
		// With none on the main branch the checks did not run from this file, so a new one changes nothing about them.
		if c.Old == nil {
			return nil
		}
		what, read = ".hexaship.json test command", hexashipTest
	case slices.Contains(s.files, c.Path):
		what, read = c.Path+", which the test command runs,", whole
	case path.Base(c.Path) == "package.json":
		return s.packageTest(c)
	case isMakefile(c.Path) && s.make:
		what, read = c.Path+" (the test command runs make)", whole
	case isMakefile(c.Path):
		what, read = c.Path+" test target", func(b []byte) (string, bool) { return makeTest(string(b)), true }
	case runnerConfig(c.Path) != nil:
		what, read = c.Path+" test runner settings", runnerConfig(c.Path)
	default:
		return nil
	}
	one := func(b []byte) (string, bool) {
		if b == nil {
			return "", true
		}
		return read(b)
	}
	old, ok1 := one(c.Old)
	now, ok2 := one(c.New)
	return said(what, old, now, ok1 && ok2)
}

func said(what, old, now string, ok bool) []string {
	switch {
	case !ok:
		return []string{what + " could not be read"}
	case old == now:
		return nil
	case now == "":
		return []string{what + " was removed"}
	case old == "":
		return []string{what + " was added"}
	}
	return []string{what + " changed"}
}

func hexashipTest(b []byte) (string, bool) {
	var v struct {
		Test string `json:"test"`
	}
	err := json.Unmarshal(b, &v)
	return v.Test, err == nil
}

type pkg struct {
	Scripts map[string]string `json:"scripts"`
	// Test runners that read their settings from package.json.
	Jest  json.RawMessage `json:"jest"`
	Mocha json.RawMessage `json:"mocha"`
	Ava   json.RawMessage `json:"ava"`
}

// packageTest compares the scripts that run the tests: test and its pre, post and test: scripts, those the test command
// names, and one level of the scripts those run with npm run (or yarn, pnpm, bun), with the runners' settings kept there.
func (s Scope) packageTest(c Change) []string {
	what := c.Path + " test scripts"
	read := func(b []byte) (pkg, bool) {
		var v pkg
		if b == nil {
			return v, true
		}
		return v, json.Unmarshal(b, &v) == nil
	}
	old, ok1 := read(c.Old)
	now, ok2 := read(c.New)
	if !ok1 || !ok2 {
		return []string{what + " could not be read"}
	}
	names := append([]string{"test", "pretest", "posttest"}, s.npm...)
	for _, v := range []pkg{old, now} {
		for k := range v.Scripts {
			if strings.HasPrefix(k, "test:") {
				names = append(names, k)
			}
		}
	}
	for _, n := range slices.Clone(names) { // one level down
		for _, v := range []pkg{old, now} {
			names = append(names, npmScripts(v.Scripts[n])...)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	text := func(v pkg) string {
		var out []string
		for _, n := range names {
			if sc, ok := v.Scripts[n]; ok {
				out = append(out, n+"="+sc)
			}
		}
		for _, r := range []json.RawMessage{v.Jest, v.Mocha, v.Ava} {
			out = append(out, string(r))
		}
		return strings.TrimSpace(strings.Join(out, "\n"))
	}
	return said(what, text(old), text(now), true)
}

// runnerConfig is how to read the part of a test runner's settings file that decides what runs; nil when it is none.
func runnerConfig(p string) func([]byte) (string, bool) {
	base := path.Base(p)
	whole := func(b []byte) (string, bool) { return string(b), true }
	stem, _, _ := strings.Cut(base, ".")
	switch {
	case base == "conftest.py" || base == "pytest.ini" || base == "tox.ini" || strings.HasPrefix(base, ".mocharc"):
		return whole
	case strings.Contains(base, ".") && slices.Contains([]string{"jest", "vitest", "vite", "karma", "playwright"}, stem) &&
		(strings.Contains(base, ".config.") || strings.Contains(base, ".conf.") || strings.HasPrefix(base, "vitest.workspace.")):
		return whole
	case strings.HasPrefix(base, "vitest.workspace."):
		return whole
	case base == "setup.cfg":
		return func(b []byte) (string, bool) {
			return sections(string(b), func(h string) bool { return h == "[tool:pytest]" }), true
		}
	case base == "pyproject.toml":
		return func(b []byte) (string, bool) {
			return sections(string(b), func(h string) bool { return strings.HasPrefix(h, "[tool.pytest") }), true
		}
	case base == "Cargo.toml":
		return func(b []byte) (string, bool) { return cargoTests(string(b)), true }
	}
	return nil
}

var header = regexp.MustCompile(`^\s*\[\[?[^\]]*\]\]?\s*$`)

// sections is the text of the ini or TOML sections whose header matches.
func sections(src string, want func(header string) bool) string {
	var out []string
	in := false
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if header.MatchString(line) {
			in = want(strings.TrimSpace(line))
		}
		if in && line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

var cargoKey = regexp.MustCompile(`^\s*(?:autotests|test|harness|doctest)\s*=`)

// cargoTests is what of a Cargo.toml decides which tests run: the [[test]] targets and the switches that turn tests off.
func cargoTests(src string) string {
	var out []string
	in := false
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if header.MatchString(line) {
			in = strings.TrimSpace(line) == "[[test]]"
		}
		if in && line != "" || cargoKey.MatchString(line) {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

var makeRule = regexp.MustCompile(`^([^\s:=#][^:=#]*)::?($|[^=])`)

// makeTest is the rules of a Makefile whose targets are test or test-something.
func makeTest(src string) string {
	var out []string
	in := false
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if strings.HasPrefix(line, "\t") {
			if in {
				out = append(out, line)
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		in = false
		if m := makeRule.FindStringSubmatch(line); m != nil {
			in = slices.ContainsFunc(strings.Fields(m[1]), func(t string) bool {
				return t == "test" || strings.HasPrefix(t, "test-") || strings.HasPrefix(t, "test_")
			})
			if in {
				out = append(out, line)
			}
		}
	}
	return strings.Join(out, "\n")
}
