// Package learn reads what a repo's own committed files say about building and testing it: its GitHub Actions workflows,
// lockfiles and workspace settings. It runs nothing and writes nothing.
package learn

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Workflow is what a line-by-line reading of one GitHub Actions file tells. It is not a YAML parser: what it cannot
// follow (a workflow called from another file) makes the answer unknown, not "no".
type Workflow struct {
	Name   string // the file's path
	OnPR   bool   // on pull_request. pull_request_target is not counted: it runs what the base branch has, not the change.
	OnPush bool
	// TagsOnly says the push that starts it is of a tag only.
	TagsOnly bool
	// The branches and branches-ignore filters of pull_request: the branches a pull request must be into.
	Branches, Ignore []string
	Reuses           bool // a job is another workflow file
	Runs             []RunLine
}

// RunLine is one line of a step's run.
type RunLine struct {
	Line int
	Text string
	Job  string // the job's key
	Step string // the step's name, when it has one
	Dir  string // the step's, the job's or the workflow's working-directory, when one is set
	step int    // which step of the file, so that lines of one script are read together
}

var (
	onKey     = regexp.MustCompile(`^(?:on|"on"|'on')\s*:\s*(.*)$`)
	prWord    = regexp.MustCompile(`(^|[^A-Za-z_])pull_request([^A-Za-z_]|$)`)
	prKey     = regexp.MustCompile(`^(-\s*)?["']?pull_request["']?\s*(:|$)`)
	runKey    = regexp.MustCompile(`^(\s*(?:-\s+)?)run\s*:\s*(.*)$`)
	reuseKey  = regexp.MustCompile(`^\s*uses\s*:\s*["']?[^"'#\s]+\.ya?ml(@|["'\s]|$)`)
	blockMark = regexp.MustCompile(`^[|>][0-9+-]*\s*(#.*)?$`)
	pushWord  = regexp.MustCompile(`(^|[^A-Za-z_])push([^A-Za-z_]|$)`)
	pushKey   = regexp.MustCompile(`^(-\s*)?["']?push["']?\s*(:|$)`)
	stepName  = regexp.MustCompile(`^\s*(?:-\s+)?name\s*:\s*(.*)$`)
	workDir   = regexp.MustCompile(`^\s*(?:-\s+)?working-directory\s*:\s*(.*)$`)
	filterKey = regexp.MustCompile(`^(branches|branches-ignore)\s*:\s*(.*)$`)
	tagsWord  = regexp.MustCompile(`(^|[{,\s])tags(-ignore)?\s*:`)
	headsWord = regexp.MustCompile(`(^|[{,\s])branches(-ignore)?\s*:`)
)

// ReadWorkflow reads the text of the workflow file called name.
func ReadWorkflow(name, text string) Workflow {
	w := Workflow{Name: name}
	var at places
	indent := func(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	inOn, onIndent, block := false, 0, -1
	inPR, inPush := false, false
	tags, heads := false, false // what push is filtered by
	var filter *[]string        // the list being read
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
				w.Runs = append(w.Runs, at.line(i+1, t))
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
					w.OnPR = w.OnPR || inPR
					inPush = pushKey.MatchString(key)
					w.OnPush = w.OnPush || inPush
					if inPush { // push: {tags: [v*]}
						tags, heads = tags || tagsWord.MatchString(key), heads || headsWord.MatchString(key)
					}
					break
				}
				if inPush {
					tags, heads = tags || tagsWord.MatchString(key), heads || headsWord.MatchString(key)
				}
				if !inPR {
					break
				}
				if m := filterKey.FindStringSubmatch(key); m != nil {
					filter = &w.Branches
					if m[1] == "branches-ignore" {
						filter = &w.Ignore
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
			} else {
				w.OnPR = w.OnPR || prWord.MatchString(v)
				w.OnPush = w.OnPush || pushWord.MatchString(v)
			}
			continue
		}
		at.see(l, t, indent(l), w.Runs)
		if reuseKey.MatchString(l) {
			w.Reuses = true
		}
		if m := runKey.FindStringSubmatch(l); m != nil {
			if v := strings.TrimSpace(m[2]); blockMark.MatchString(v) {
				block = len(m[1])
			} else {
				w.Runs = append(w.Runs, at.line(i+1, strings.Trim(v, `"'`)))
			}
		}
	}
	w.TagsOnly = tags && !heads
	return w
}

// places follows where in a workflow the reading is: the job, the step, and the folder its commands run in.
type places struct {
	inJobs, inSteps           bool
	jobsIndent, stepIndent    int
	job, name, dir, jobDir    string
	allDir                    string // defaults: for every job
	step, first, stepsAtStart int    // first is the step's first run line, stepsAtStart the indent of "steps:"
}

func (p *places) line(n int, text string) RunLine {
	dir := p.dir
	if dir == "" {
		dir = p.jobDir
	}
	if dir == "" {
		dir = p.allDir
	}
	return RunLine{Line: n, Text: text, Job: p.job, Step: p.name, Dir: dir, step: p.step}
}

// see takes in one line that is not inside a run block. runs are those read so far: a step's name and working-directory may
// come after its run.
func (p *places) see(l, t string, indent int, runs []RunLine) {
	if indent == 0 {
		p.inJobs, p.inSteps = strings.HasPrefix(t, "jobs:"), false
		p.jobsIndent, p.job, p.name, p.dir, p.jobDir, p.first = 0, "", "", "", "", len(runs)
		p.step++
	} else if p.inJobs {
		if p.jobsIndent == 0 {
			p.jobsIndent = indent
		}
		if indent == p.jobsIndent {
			p.job, p.inSteps = strings.Trim(strings.TrimSuffix(t, ":"), `"'`), false
			p.name, p.dir, p.jobDir, p.first = "", "", "", len(runs)
			p.step++
		}
	}
	if p.inSteps && indent < p.stepsAtStart {
		p.inSteps, p.name, p.dir, p.first = false, "", "", len(runs)
		p.step++
	}
	if strings.HasPrefix(t, "steps:") {
		p.inSteps, p.stepIndent, p.stepsAtStart = true, -1, indent
		return
	}
	if p.inSteps && strings.HasPrefix(t, "-") && (p.stepIndent < 0 || indent == p.stepIndent) {
		p.stepIndent, p.name, p.dir, p.first = indent, "", "", len(runs)
		p.step++
	}
	value := func(m []string) string {
		v, _, _ := strings.Cut(m[1], " #")
		return strings.Trim(strings.TrimSpace(v), `"'`)
	}
	own := p.inSteps && p.stepIndent >= 0 && (indent == p.stepIndent || indent == p.stepIndent+2) // the step's own key
	if m := stepName.FindStringSubmatch(l); m != nil && own {
		p.name = value(m)
		for i := p.first; i < len(runs); i++ {
			runs[i].Step = p.name
		}
	}
	if m := workDir.FindStringSubmatch(l); m != nil {
		switch v := value(m); {
		case own:
			p.dir = v
			for i := p.first; i < len(runs); i++ {
				runs[i].Dir = v
			}
		case p.job != "":
			p.jobDir = v
		default:
			p.allDir = v
		}
	}
}

// ReadWorkflows reads every workflow file of the repo.
func ReadWorkflows(files fs.FS) []Workflow {
	list, _ := fs.ReadDir(files, ".github/workflows")
	var out []Workflow
	for _, e := range list {
		if ext := path.Ext(e.Name()); ext != ".yml" && ext != ".yaml" {
			continue
		}
		name := ".github/workflows/" + e.Name()
		if text := ReadFile(files, name); text != "" {
			out = append(out, ReadWorkflow(name, text))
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

// Covers says whether the workflow runs for a pull request into base. A filter that cannot be read does not rule it out.
func (w Workflow) Covers(base string) bool {
	matches := func(p string) bool {
		re, err := branchPattern(p)
		return err != nil || re.MatchString(base)
	}
	if !w.OnPR || slices.ContainsFunc(w.Ignore, matches) {
		return false
	}
	if len(w.Branches) == 0 {
		return true
	}
	in := false
	for _, p := range w.Branches { // in order: a later "!pattern" takes away
		if no, ok := strings.CutPrefix(p, "!"); ok {
			in = in && !matches(no)
		} else {
			in = in || matches(p)
		}
	}
	return in
}

// Runners are test commands that mean the same tests whatever follows them; one group per row.
var Runners = [][]string{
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

// Commands splits one line of shell into its commands, each as words, without what only wraps a command.
func Commands(line string) [][]string {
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
				if by := strings.Fields(w); StartsWith(words, by) {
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

// StartsWith says words begins with want, word for word.
func StartsWith(words, want []string) bool {
	return len(words) >= len(want) && slices.Equal(words[:len(want)], want)
}

// ReadFile reads one plain file of the export; what is not there or too big is empty.
func ReadFile(files fs.FS, name string) string {
	fi, err := fs.Stat(files, name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<20 {
		return ""
	}
	b, err := fs.ReadFile(files, name)
	if err != nil {
		return ""
	}
	return string(b)
}
