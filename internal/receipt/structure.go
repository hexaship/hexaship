package receipt

import (
	"regexp"
	"strings"
)

// found is one test in a file: its name, where it is, and whether it is wrapped where its runner may never reach it (under
// an if, in a function nothing is known to call, in a class pytest does not collect).
type found struct {
	name     string
	wrapped  bool
	from, to int // the test's own text, in the source
}

var (
	goTest = regexp.MustCompile(`(?m)^func\s+((?:Test|Fuzz|Example)\w*)\s*[\(\[]`)
	// The name is the first argument after the match. Not after a dot: /x/.test(s) is no test.
	jsTest = regexp.MustCompile(`(?:^|[^.\w$])(?:it|test)(?:\.(?:only|skip|todo|concurrent|sequential|failing|fails|fixme|serial|slow)\b|` +
		`\.(?:each|for|skipIf|runIf)\b\s*(?:\((?:[^()]|\((?:[^()]|\([^()]*\))*\))*\)|` + "`[^`]*`" + `))*\s*\(\s*`)
	pyTest   = regexp.MustCompile(`^(?:async[ \t]+)?def[ \t]+(test\w*)\s*\(`)
	rustTest = regexp.MustCompile(`#\[\s*(?:\w+::)*test\b[^\]]*\]\s*(?:#\[[^\]]*\]\s*)*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?fn\s+(\w+)`)
)

// tests are the tests of a file. TestMain is not a test: it decides whether the others run (see goControl).
func tests(l lang, src string) []found {
	code := mask(src, l) // the same length as src, so places in one are places in the other
	var out []found
	switch l {
	case js:
		ms := jsTest.FindAllStringIndex(code, -1)
		wrapped := jsWrapped(code, ms)
		for i, m := range ms {
			from := m[0]
			if !isWord(code[from]) && code[from] != '$' { // the character before it or test is not the test's
				from++
			}
			open := m[0] + strings.LastIndexByte(code[m[0]:m[1]], '(') // the call's own paren, not a space after it
			out = append(out, found{name: firstArg(src[m[1]:], code[m[1]:]), wrapped: wrapped[i], from: from, to: closing(code, open)})
		}
	case python:
		out = pyTests(code)
	case golang, rust:
		re := map[lang]*regexp.Regexp{golang: goTest, rust: rustTest}[l]
		for _, m := range re.FindAllStringSubmatchIndex(code, -1) {
			name := code[m[2]:m[3]]
			if l == golang && name == "TestMain" {
				continue
			}
			to := len(code)
			if open := strings.IndexByte(code[m[1]:], '{'); open >= 0 {
				to = closing(code, m[1]+open)
			}
			out = append(out, found{name: name, from: m[0], to: to})
		}
	}
	return out
}

func names(l lang, src string) []string {
	var out []string
	for _, f := range tests(l, src) {
		out = append(out, f.name)
	}
	return out
}

// closing is just past the bracket that closes the one at open, or the end.
func closing(code string, open int) int {
	if open < 0 || open >= len(code) {
		return len(code)
	}
	pair := map[byte]byte{'{': '}', '(': ')', '[': ']'}
	want, ok := pair[code[open]]
	if !ok {
		return len(code)
	}
	depth := 0
	for i := open; i < len(code); i++ {
		switch code[i] {
		case code[open]:
			depth++
		case want:
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return len(code)
}

// opening is the bracket that opens the one that closes at end (code[end] is ')' or '}'), or -1.
func opening(code string, end int) int {
	pair := map[byte]byte{'}': '{', ')': '(', ']': '['}
	want := pair[code[end]]
	depth := 0
	for i := end; i >= 0; i-- {
		switch code[i] {
		case code[end]:
			depth++
		case want:
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

var (
	jsTail     = regexp.MustCompile(`([\w$]+(?:\s*\.\s*[\w$]+)*)\s*$`)
	jsDescribe = regexp.MustCompile(`^(?:describe|context|suite|fdescribe|xdescribe|f?context)\b`)
)

// jsWrapped says for each test call whether it sits under an if, or inside a function that is not a describe callback.
func jsWrapped(code string, at [][]int) []bool {
	const (
		plain = iota
		cond
		fn
	)
	out := make([]bool, len(at))
	var stack []int
	next := 0
	for i := 0; i < len(code) && next < len(at); i++ {
		for next < len(at) && at[next][0] <= i {
			for _, k := range stack {
				if k != plain {
					out[next] = true
				}
			}
			next++
		}
		switch code[i] {
		case '{':
			stack = append(stack, jsBlock(code, i))
		case '}':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return out
}

// jsBlock tells what a { opens: 1 the body of an if, while or else; 2 a function that is not a describe callback; 0 else.
func jsBlock(code string, open int) int {
	before := strings.TrimRight(code[:open], " \t\r\n")
	switch {
	case strings.HasSuffix(before, "=>"):
		start := strings.TrimRight(strings.TrimSuffix(before, "=>"), " \t\r\n")
		if strings.HasSuffix(start, ")") {
			if o := opening(start, len(start)-1); o >= 0 {
				start = start[:o]
			}
		} else {
			start = strings.TrimRight(jsTail.ReplaceAllString(start, ""), " \t\r\n")
		}
		start = strings.TrimSuffix(strings.TrimRight(start, " \t\r\n"), "async")
		if describeArg(start) {
			return 0
		}
		return 2
	case strings.HasSuffix(before, ")"):
		o := opening(before, len(before)-1)
		if o < 0 {
			return 0
		}
		head := strings.TrimRight(before[:o], " \t\r\n")
		word := jsTail.FindString(head)
		word = strings.TrimSpace(word)
		switch {
		case word == "if" || word == "while" || strings.HasSuffix(head, "else if"):
			return 1
		case word == "for" || word == "switch" || word == "catch" || word == "with":
			return 0
		}
		fnStart := strings.TrimRight(strings.TrimSuffix(head, word), " \t\r\n")
		if word == "function" {
			fnStart = strings.TrimRight(head[:len(head)-len("function")], " \t\r\n")
		} else if strings.HasSuffix(fnStart, "function") {
			fnStart = strings.TrimRight(strings.TrimSuffix(fnStart, "function"), " \t\r\n")
		}
		fnStart = strings.TrimSuffix(strings.TrimRight(fnStart, " \t\r\n"), "async")
		if describeArg(fnStart) {
			return 0
		}
		return 2 // a function or a method
	case strings.HasSuffix(before, "else") && (len(before) == 4 || !isWord(before[len(before)-5])):
		return 1
	}
	return 0
}

func isWord(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// describeArg says whether a function that starts right after this text is an argument of describe (or each of it).
func describeArg(before string) bool {
	before = strings.TrimRight(before, " \t\r\n")
	if !strings.HasSuffix(before, "(") && !strings.HasSuffix(before, ",") {
		return false
	}
	// The ( of the call it is an argument to.
	depth := 0
	i := len(before) - 1
	for ; i >= 0; i-- {
		c := before[i]
		if c == ')' || c == ']' || c == '}' {
			depth++
		} else if c == '(' || c == '[' || c == '{' {
			if depth == 0 {
				break
			}
			depth--
		}
	}
	if i < 0 || before[i] != '(' {
		return false
	}
	head := strings.TrimRight(before[:i], " \t\r\n")
	for strings.HasSuffix(head, ")") { // describe.each([...])('name', fn)
		o := opening(head, len(head)-1)
		if o < 0 {
			return false
		}
		head = strings.TrimRight(head[:o], " \t\r\n")
	}
	return jsDescribe.MatchString(strings.TrimSpace(jsTail.FindString(head)))
}

var (
	pyBlock = regexp.MustCompile(`^(?:async[ \t]+)?(?:def|class|if|elif|else|for|while|with|try|except|finally|match|case)\b`)
	pyClass = regexp.MustCompile(`^class[ \t]+(\w+)\s*(?:\(([^)]*)\))?`)
)

var (
	pyRebind = regexp.MustCompile(`^(test\w*)\s*(?::[^=\n]*)?=(?:[^=]|$)`)
	pyDel    = regexp.MustCompile(`^del\s+([\w\s,]+)`)
)

// pyTests are the test functions pytest collects: def test_* at the top of the file or in a class it collects (Test*, or a
// unittest.TestCase). Any other is there but wrapped. As in Python, a later def of the same name in the same place replaces
// the earlier one, and a test name bound to something else or deleted there leaves a test that does not run.
func pyTests(code string) []found {
	type frame struct {
		indent, start int
		tests         bool // a class pytest collects
	}
	type named struct {
		scope int
		name  string
	}
	var stack []frame
	var out []found
	dropped := map[int]bool{}
	last := map[named]int{}   // the def that holds a name in a place now
	open, openIndent := -1, 0 // the test whose end is not known yet
	pos := 0
	depth, triple, joined := 0, false, false // inside brackets or a triple-quoted string, or after a backslash
	for _, line := range strings.SplitAfter(code, "\n") {
		start := pos
		pos += len(line)
		body := strings.TrimLeft(line, " \t")
		cont := depth > 0 || triple || joined
		depth, triple, joined = pyCarry(line, depth, triple)
		if strings.TrimSpace(body) == "" || cont {
			continue // a line that goes on from the one before belongs to it, whatever its indent
		}
		indent := len(line) - len(body)
		if open >= 0 && indent <= openIndent {
			out[open].to, open = start, -1
		}
		for len(stack) > 0 && indent <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
		scope := -1
		if len(stack) > 0 {
			scope = stack[len(stack)-1].start
		}
		var rebound []string
		if m := pyRebind.FindStringSubmatch(body); m != nil {
			rebound = []string{m[1]}
		} else if m := pyDel.FindStringSubmatch(body); m != nil {
			for _, n := range strings.Split(m[1], ",") {
				rebound = append(rebound, strings.TrimSpace(n))
			}
		}
		for _, n := range rebound {
			if i, ok := last[named{scope, n}]; ok {
				out[i].wrapped = true // still written there, but the name no longer holds it
			}
		}
		if m := pyTest.FindStringSubmatch(body); m != nil {
			wrapped := false
			for _, f := range stack {
				wrapped = wrapped || !f.tests
			}
			if i, ok := last[named{scope, m[1]}]; ok {
				dropped[i] = true // replaced by this one
			}
			out = append(out, found{name: m[1], wrapped: wrapped, from: start, to: len(code)})
			open, openIndent = len(out)-1, indent
			last[named{scope, m[1]}] = open
		}
		if pyBlock.MatchString(body) {
			f := frame{indent: indent, start: start}
			if m := pyClass.FindStringSubmatch(body); m != nil {
				f.tests = strings.HasPrefix(m[1], "Test") || strings.Contains(m[2], "TestCase")
			}
			stack = append(stack, f)
		}
	}
	var kept []found
	for i, f := range out {
		if !dropped[i] {
			kept = append(kept, f)
		}
	}
	return kept
}

// pyCarry follows, over one masked line, the open brackets and triple-quoted strings that carry on to the next line.
func pyCarry(line string, depth int, triple bool) (int, bool, bool) {
	for i := 0; i < len(line); i++ {
		switch {
		case strings.HasPrefix(line[i:], `"""`) || strings.HasPrefix(line[i:], "'''"):
			triple = !triple
			i += 2
		case triple:
		case strings.IndexByte("([{", line[i]) >= 0:
			depth++
		case strings.IndexByte(")]}", line[i]) >= 0 && depth > 0:
			depth--
		}
	}
	return depth, triple, strings.HasSuffix(strings.TrimRight(line, " \t\r\n"), "\\")
}

var (
	deadBrace = map[lang]*regexp.Regexp{
		golang: regexp.MustCompile(`\bif\s+false\s*\{`),
		rust:   regexp.MustCompile(`\bif\s+false\s*\{`),
		js:     regexp.MustCompile(`\bif\s*\(\s*(?:false|0|null|undefined)\s*\)\s*\{`),
	}
	deadPython = regexp.MustCompile(`^[ \t]*if[ \t]+(?:False|0|None)[ \t]*:`)
)

// live blanks code that can never run (if false { ... }), so that an assertion there does not count.
func live(l lang, code string) string {
	b := []byte(code)
	blank := func(from, to int) {
		for i := from; i < to && i < len(b); i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	if re := deadBrace[l]; re != nil {
		for _, m := range re.FindAllStringIndex(code, -1) {
			blank(m[0], closing(code, m[1]-1))
		}
	}
	if l == python {
		lines := strings.SplitAfter(code, "\n")
		pos, deadIndent := 0, -1
		for _, line := range lines {
			body := strings.TrimLeft(line, " \t")
			indent := len(line) - len(body)
			if strings.TrimSpace(body) != "" {
				if deadIndent >= 0 && indent <= deadIndent {
					deadIndent = -1
				}
				if deadIndent >= 0 {
					blank(pos, pos+len(line))
				} else if deadPython.MatchString(line) {
					deadIndent = indent
				}
			}
			pos += len(line)
		}
	}
	return string(b)
}

// assertionsIn counts the assertions that can run in code[from:to].
func assertionsIn(l lang, code string, from, to int) int {
	return len(assertMarks[l].FindAllStringIndex(code[from:min(to, len(code))], -1))
}

var (
	goControlFunc = regexp.MustCompile(`(?m)^func\s+(?:TestMain|init)\s*\(`)
	goExit        = regexp.MustCompile(`\b(?:os\.Exit|syscall\.Exit|runtime\.Goexit)\s*\(`)
)

// goControl is the part of a Go test file that decides whether its tests run at all: TestMain, init functions and any call
// that ends the test binary. Spaces do not count.
func goControl(src string) string {
	code := mask(src, golang)
	var out []string
	for _, m := range goControlFunc.FindAllStringIndex(code, -1) {
		end := len(code)
		if open := strings.IndexByte(code[m[1]:], '{'); open >= 0 {
			end = closing(code, m[1]+open)
		}
		out = append(out, strings.Join(strings.Fields(src[m[0]:end]), " "))
	}
	lines := strings.Split(src, "\n")
	for i, line := range strings.Split(code, "\n") {
		if goExit.MatchString(line) {
			out = append(out, strings.Join(strings.Fields(lines[i]), " "))
		}
	}
	return strings.Join(out, "\n")
}

// unreadSkip are the marks that switch a test off in the test frameworks of languages Hexaship does not read.
// A word that only starts with skip, such as skipWhitespace(), is no mark. JUnit's assumptions skip a test when they fail.
var unreadSkip = regexp.MustCompile(`@Disabled\b|@Ignored?\b|\[Ignore\b|\bIgnore\s*\(|\bSkip\s*=|\bskip\s*[(:]|\bskip\s+["']|\bskip\s*$|` +
	`@[Ss]kip\b|\bpending\b|\bxit\b|\bxdescribe\b|\bxcontext\b|\bxspecify\b|markTestSkipped|markTestIncomplete|@tag\s+:skip|` +
	`\bTestIgnore\b|\bassume\w*\s*\(|\bAssumptions\s*\.|\bAssume\s*\.`)

// unreadWeakened says why a changed test file in a language Hexaship does not read may hide a failing test: it lost lines,
// or a line it gained switches a test off. Empty when it only gained lines.
func unreadWeakened(old, now []byte) string {
	have := map[string]int{}
	for _, l := range strings.Split(string(now), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			have[l]++
		}
	}
	lost := 0
	for _, l := range strings.Split(string(old), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if have[l] > 0 {
			have[l]--
		} else {
			lost++
		}
	}
	if lost > 0 {
		return count(lost, "line removed or changed", "lines removed or changed")
	}
	for _, l := range strings.Split(string(now), "\n") {
		if l = strings.TrimSpace(l); have[l] > 0 && unreadSkip.MatchString(l) {
			return "a line that may skip a test was added: " + l
		}
	}
	return ""
}

// jsOwnRunner finds a test file defining its own it, test, describe and the like, which then decide what runs and what passes.
var jsOwnRunner = regexp.MustCompile(`(?m)\b(?:const|let|var|function\s*\*?|class)\s+(?:it|test|describe|context|suite|specify)\b|` +
	`^[ \t]*(?:it|test|describe|context|suite|specify)\s*=[^=>]|` +
	`\bas\s+(?:it|test|describe|context|suite|specify)\b|` +
	`\b(?:globalThis|global|window)\s*\.\s*(?:it|test|describe|context|suite|specify)\s*=[^=]`)

// jsOwnRunners are the lines of a JS or TS test file that define a test function of its own, spaces aside.
func jsOwnRunners(src string) map[string]int {
	code := mask(src, js)
	lines := strings.Split(src, "\n")
	out := map[string]int{}
	for i, line := range strings.Split(code, "\n") {
		if jsOwnRunner.MatchString(line) {
			out[strings.Join(strings.Fields(lines[i]), " ")]++
		}
	}
	return out
}
