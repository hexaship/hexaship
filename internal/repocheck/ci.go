package repocheck

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/github"
)

// workflow is what a line-by-line reading of one GitHub Actions file tells. It is not a YAML parser: what it cannot
// follow (a workflow called from another file) makes the answer unknown, not "no".
type workflow struct {
	name string
	onPR bool // on pull_request. pull_request_target is not counted: it runs what the base branch has, not the change.
	// The branches and branches-ignore filters of pull_request: the branches a pull request must be into.
	branches, ignore []string
	reuses           bool // a job is another workflow file
	runs             []runLine
}

type runLine struct {
	line int
	text string
}

var (
	onKey     = regexp.MustCompile(`^(?:on|"on"|'on')\s*:\s*(.*)$`)
	prWord    = regexp.MustCompile(`(^|[^A-Za-z_])pull_request([^A-Za-z_]|$)`)
	prKey     = regexp.MustCompile(`^(-\s*)?["']?pull_request["']?\s*(:|$)`)
	runKey    = regexp.MustCompile(`^(\s*(?:-\s+)?)run\s*:\s*(.*)$`)
	reuseKey  = regexp.MustCompile(`^\s*uses\s*:\s*["']?[^"'#\s]+\.ya?ml(@|["'\s]|$)`)
	blockMark = regexp.MustCompile(`^[|>][0-9+-]*\s*(#.*)?$`)
	filterKey = regexp.MustCompile(`^(branches|branches-ignore)\s*:\s*(.*)$`)
)

func readWorkflow(name, text string) workflow {
	w := workflow{name: name}
	indent := func(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	inOn, onIndent, block := false, 0, -1
	inPR := false
	var filter *[]string // the list being read
	entry := func(s string) {
		if s = strings.Trim(strings.TrimSpace(s), `"'`); s != "" && filter != nil {
			*filter = append(*filter, s)
		}
	}
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if block >= 0 {
			if indent(l) > block {
				w.runs = append(w.runs, runLine{i + 1, t})
				continue
			}
			block = -1
		}
		if inOn {
			switch n := indent(l); {
			case n == 0 && !strings.HasPrefix(t, "-"):
				inOn = false
			default:
				if onIndent == 0 {
					onIndent = n
				}
				key, _, _ := strings.Cut(t, " #")
				key = strings.TrimSpace(key)
				if n == onIndent {
					inPR, filter = prKey.MatchString(key), nil
					w.onPR = w.onPR || inPR
					break
				}
				if !inPR {
					break
				}
				if m := filterKey.FindStringSubmatch(key); m != nil {
					filter = &w.branches
					if m[1] == "branches-ignore" {
						filter = &w.ignore
					}
					if v, ok := strings.CutPrefix(m[2], "["); ok { // [a, b] on the same line
						for _, x := range strings.Split(strings.TrimSuffix(v, "]"), ",") {
							entry(x)
						}
						filter = nil
					} else if m[2] != "" {
						entry(m[2])
						filter = nil
					}
				} else if item, ok := strings.CutPrefix(key, "- "); ok {
					entry(item)
				} else {
					filter = nil
				}
			}
		}
		if m := onKey.FindStringSubmatch(l); m != nil {
			v, _, _ := strings.Cut(m[1], "#")
			if v = strings.TrimSpace(v); v == "" {
				inOn, onIndent = true, 0
			} else if prWord.MatchString(v) {
				w.onPR = true
			}
			continue
		}
		if reuseKey.MatchString(l) {
			w.reuses = true
		}
		if m := runKey.FindStringSubmatch(l); m != nil {
			if v := strings.TrimSpace(m[2]); blockMark.MatchString(v) {
				block = len(m[1])
			} else {
				w.runs = append(w.runs, runLine{i + 1, strings.Trim(v, `"'`)})
			}
		}
	}
	return w
}

func readWorkflows(files fs.FS) []workflow {
	list, _ := fs.ReadDir(files, ".github/workflows")
	var out []workflow
	for _, e := range list {
		if ext := path.Ext(e.Name()); ext != ".yml" && ext != ".yaml" {
			continue
		}
		name := ".github/workflows/" + e.Name()
		if text := readFile(files, name); text != "" {
			out = append(out, readWorkflow(name, text))
		}
	}
	return out
}

// branchPattern is a GitHub branch filter as a regular expression: * stops at a slash, ** does not.
func branchPattern(p string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '*' && i+1 < len(p) && p[i+1] == '*':
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case strings.IndexByte("?+[]", c) >= 0: // mean the same in both
			b.WriteByte(c)
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return regexp.Compile(b.String() + "$")
}

// covers says whether the workflow runs for a pull request into base. A filter that cannot be read does not rule it out.
func (w workflow) covers(base string) bool {
	matches := func(p string) bool {
		re, err := branchPattern(p)
		return err != nil || re.MatchString(base)
	}
	if !w.onPR || slices.ContainsFunc(w.ignore, matches) {
		return false
	}
	if len(w.branches) == 0 {
		return true
	}
	in := false
	for _, p := range w.branches { // in order: a later "!pattern" takes away
		if no, ok := strings.CutPrefix(p, "!"); ok {
			in = in && !matches(no)
		} else {
			in = in || matches(p)
		}
	}
	return in
}

// runners are test commands that mean the same tests whatever follows them; one group per row.
var runners = [][]string{
	{"go test"}, {"npm test", "npm run test", "yarn test", "yarn run test", "pnpm test", "pnpm run test"}, {"pytest"},
	{"cargo test"}, {"make test"}, {"make check"}, {"rspec"}, {"rake test"}, {"phpunit"}, {"jest"}, {"vitest"}, {"mocha"},
	{"mvn test", "mvn verify", "mvnw test", "mvnw verify"}, {"gradle test", "gradlew test", "gradlew check"}, {"dotnet test"},
	{"mix test"}, {"deno test"}, {"bun test"}, {"node --test"},
}

var (
	betweenCommands = regexp.MustCompile(`&&|\|\||[;|&]`)
	assignment      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	// words that only start the command after them
	wrappers = []string{"then", "do", "else", "if", "!", "time", "sudo", "exec", "env", "npx", "bunx", "xvfb-run", "poetry run",
		"uv run", "pipenv run", "bundle exec", "pnpm exec", "yarn exec", "python -m", "python3 -m", "coverage run -m"}
)

// commands splits one line of shell into its commands, each as words, without what only wraps a command.
func commands(line string) [][]string {
	line, _, _ = strings.Cut(line, " #")
	var out [][]string
	for _, part := range betweenCommands.Split(line, -1) {
		words := strings.Fields(strings.Trim(part, "() \t"))
	unwrap:
		for len(words) > 0 {
			if assignment.MatchString(words[0]) {
				words = words[1:]
				continue
			}
			for _, w := range wrappers {
				if by := strings.Fields(w); startsWith(words, by) {
					words = words[len(by):]
					continue unwrap
				}
			}
			break
		}
		if len(words) == 0 || words[0] == "cd" {
			continue
		}
		words[0] = strings.TrimPrefix(words[0], "./")
		if w := words[0]; w == "mvn" || w == "mvnw" || w == "gradle" || w == "gradlew" { // their flags come before the goal
			words = slices.DeleteFunc(words, func(x string) bool { return strings.HasPrefix(x, "-") })
		}
		out = append(out, words)
	}
	return out
}

func startsWith(words, want []string) bool {
	return len(words) >= len(want) && slices.Equal(words[:len(want)], want)
}

// runsTests finds where one of the workflows runs the test command: the same test runner when the command names one, else
// every command in it. Whole commands are compared, word for word: "echo go test" and "make test-lint" run no tests.
func runsTests(ws []workflow, command string) (where string, ok bool) {
	test := commands(command)
	var alike [][]string
	for _, seg := range test {
		for _, group := range runners {
			if slices.ContainsFunc(group, func(r string) bool { return startsWith(seg, strings.Fields(r)) }) {
				for _, r := range group {
					alike = append(alike, strings.Fields(r))
				}
			}
		}
	}
	find := func(wanted [][]string) (string, bool) {
		for _, w := range ws {
			for _, l := range w.runs {
				for _, got := range commands(l.text) {
					if slices.ContainsFunc(wanted, func(x []string) bool { return startsWith(got, x) }) {
						return fmt.Sprintf("%s:%d", w.name, l.line), true
					}
				}
			}
		}
		return "", false
	}
	if len(alike) > 0 {
		return find(alike)
	}
	for _, seg := range test {
		if where, ok = find([][]string{seg}); !ok {
			return "", false
		}
	}
	return where, ok
}

// ciFinding says whether checks run on pull requests and whether they run the tests. prErr means the merged pull requests
// could not be read.
func ciFinding(files fs.FS, base, test string, prs []github.MergedPR, prErr error) Finding {
	f := Finding{ID: IDCI, Why: "Tests that do not run on a pull request do not stop a broken change."}
	add := "Add a GitHub Actions workflow that runs on pull_request"
	if test != "" {
		add += " and runs `" + test + "`"
	}
	add += "."
	all := readWorkflows(files)
	var onPR []workflow
	var names, seenNames, unchecked, failing []string
	for _, w := range all {
		if w.covers(base) {
			onPR, names = append(onPR, w), append(names, w.name)
		}
	}
	for _, p := range prs {
		n := fmt.Sprintf("#%d", p.Number)
		if len(p.Checks) == 0 {
			unchecked = append(unchecked, n)
		}
		if len(p.Failed) > 0 {
			failing = append(failing, n)
		}
		seenNames = append(seenNames, p.Checks...)
	}
	slices.Sort(seenNames)
	seenNames = slices.Compact(seenNames)
	f.Evidence = names
	if len(onPR) == 0 {
		why := "there is no workflow on the main branch"
		if len(all) > 0 {
			why = "no workflow runs on pull requests into " + base
			for _, w := range all {
				f.Evidence = append(f.Evidence, w.name)
			}
		}
		switch {
		case prErr != nil:
			f.Status, f.Fact, f.Fix = Unknown, why+", and GitHub would not show the checks on merged pull requests", "Run `hexaship doctor`, then run this again."
		case len(seenNames) > 0:
			f.Status, f.Fact = Unknown, why+"; merged pull requests show "+few(seenNames)+", and whether that runs the tests cannot be told"
			f.Fix = add
		default:
			f.Status, f.Fact, f.Fix = Fail, "no check runs on pull requests: "+why, add
		}
		return f
	}
	var where string
	found := test == ""
	if test != "" {
		where, found = runsTests(onPR, test)
	}
	reuses := slices.ContainsFunc(onPR, func(w workflow) bool { return w.reuses })
	switch {
	case !found && reuses:
		f.Status, f.Fact = Unknown, "pull requests run a workflow called from another file, so whether it runs the tests cannot be told"
		f.Fix = "Check that it runs `" + test + "`."
	case !found:
		f.Status, f.Fact = Warn, "the pull request workflows do not run `"+test+"` or its test runner by name"
		f.Fix = "Add a step that runs `" + test + "` on pull_request."
	case len(unchecked) > 0:
		f.Status, f.Fact = Warn, fmt.Sprintf("%d of the last %d merged pull requests had no check (%s)", len(unchecked), len(prs), few(unchecked))
		f.Fix, f.Admin = "A repo admin makes the check required: Settings > Rules > Rulesets, require status checks to pass.", true
	case len(failing) > 0:
		f.Status, f.Fact = Warn, fmt.Sprintf("%d of the last %d merged pull requests were merged with a failing check (%s)", len(failing), len(prs), few(failing))
		f.Fix, f.Admin = "A repo admin makes the check required: Settings > Rules > Rulesets, require status checks to pass.", true
	default:
		f.Status, f.Fact, f.Why = OK, "pull requests run checks", ""
		if where != "" {
			f.Fact, f.Evidence = "pull requests run the tests ("+where+")", []string{where}
		}
		if prErr != nil {
			f.Fact += "; the checks on merged pull requests could not be read"
		}
	}
	return f
}
