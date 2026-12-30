package learn

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// Command is one command read from the repo's own files.
type Command struct {
	Text string // the command
	Dir  string // the folder it runs in; empty: the top of the repo
	From string // the file it was read from, with the step's name when there is one
	CI   bool   // from a workflow, which is what the repo really runs
}

// Run is the command as it is run from the top of the repo.
func (c Command) Run() string {
	if c.Dir == "" {
		return c.Text
	}
	return "cd " + quote(c.Dir) + " && " + c.Text
}

// Join is the commands as one line of shell, each in its own folder.
func Join(list []Command) string {
	var out []string
	for _, c := range list {
		s := c.Run()
		if c.Dir != "" && len(list) > 1 {
			s = "(" + s + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, " && ")
}

// Learned is what the repo's own files say about installing, building and testing it.
type Learned struct {
	Install, Build, Test []Command
	Packages             []core.Package // of a monorepo: two or more
	repo                 repo
}

type repo struct {
	root    PackageJSON
	members []member
	turbo   map[string]bool
	manager string // npm, pnpm, yarn or bun; empty when there is no package.json
}

const most = 12 // commands of one kind

var (
	notChecks = regexp.MustCompile(`(?i)(deploy|release|publish|docker|nightly)`)
	alsoCheck = regexp.MustCompile(`(?i)(test|check|(^|[^a-z])ci([^a-z]|$))`)
)

// leftOut says a workflow or job of this name ships things rather than checks them.
func leftOut(name string) bool { return notChecks.MatchString(name) && !alsoCheck.MatchString(name) }

// Read learns from a plain export of the default branch, called base (empty when it is not known). A workflow that runs on
// pull requests comes first, then one that runs on push; without either, the package.json scripts, turbo.json and the
// Makefile. The lockfile names the package manager.
func Read(files fs.FS, base string) Learned {
	r := repo{root: packageJSON(files, "package.json"), turbo: turboTasks(ReadFile(files, "turbo.json"))}
	r.members = members(files, r.root)
	if len(r.members) < 2 {
		r.members = nil
	}
	lock := ""
	for _, l := range []struct{ file, manager string }{{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"},
		{"bun.lockb", "bun"}, {"package-lock.json", "npm"}, {"npm-shrinkwrap.json", "npm"}} {
		if _, err := fs.Stat(files, l.file); err == nil {
			lock, r.manager = l.file, l.manager
			break
		}
	}
	if _, err := fs.Stat(files, "package.json"); err != nil {
		lock, r.manager = "", ""
	} else if r.manager == "" {
		r.manager = "npm"
		if name, _, _ := strings.Cut(r.root.PackageManager, "@"); name == "pnpm" || name == "yarn" || name == "bun" {
			r.manager = name
		} else if _, err := fs.Stat(files, "pnpm-workspace.yaml"); err == nil {
			r.manager = "pnpm"
		}
	}
	l := Learned{repo: r}
	for _, m := range r.members {
		l.Packages = append(l.Packages, m.Package)
	}
	tiers := r.ci(ReadWorkflows(files), base)
	for _, verb := range []string{Install, Build, Test} {
		var got []Command
		for _, tier := range tiers {
			if got = r.choose(verb, tier[verb]); len(got) > 0 {
				break
			}
		}
		switch verb {
		case Install:
			isJS := func(c Command) bool {
				return slices.ContainsFunc(understand(part{text: c.Text}), func(x call) bool { return x.family == js })
			}
			if lock != "" && !slices.ContainsFunc(got, isJS) {
				got = append([]Command{{Text: r.frozen(files), From: lock}}, got...)
			}
			l.Install = got
		case Build:
			if len(got) == 0 {
				got = r.declared(files, verb)
			}
			l.Build = got
		case Test:
			if len(got) == 0 {
				got = r.declared(files, verb)
			}
			l.Test = got
		}
	}
	return l
}

// frozen installs exactly what the lockfile says.
func (r repo) frozen(files fs.FS) string {
	switch r.manager {
	case "npm":
		return "npm ci"
	case "yarn":
		if _, err := fs.Stat(files, ".yarnrc.yml"); err == nil || r.root.PackageManager != "" && !strings.HasPrefix(r.root.PackageManager, "yarn@1.") {
			return "yarn install --immutable"
		}
	}
	return r.manager + " install --frozen-lockfile"
}

// found is a command read in a workflow.
type found struct {
	call
	from string
}

// ci reads the commands of the workflows: first those of pull requests, then those of pushes.
func (r repo) ci(all []Workflow, base string) []map[string][]found {
	tiers := []map[string][]found{{}, {}}
	for _, w := range all {
		tier := 1
		if w.OnPR && (base == "" || w.Covers(base)) {
			tier = 0
		} else if !w.OnPush || w.TagsOnly { // a push of a tag builds a release
			continue
		}
		if leftOut(path.Base(w.Name)) {
			continue
		}
		at, dir, text := -1, "", ""
		for i, line := range w.Runs {
			if line.step != at { // a new step starts in its working-directory again
				at, dir = line.step, workingDir(line.Dir)
			}
			if more, ok := strings.CutSuffix(line.Text, `\`); ok && i+1 < len(w.Runs) && w.Runs[i+1].step == at {
				text += more + " "
				continue
			}
			// a cd on its own line holds for the rest of the step's script
			parts, end := split(text+line.Text, dir)
			text, dir = "", end
			if leftOut(line.Job) {
				continue
			}
			from := w.Name
			if line.Step != "" {
				from += `, step "` + line.Step + `"`
			}
			for _, p := range parts {
				for _, c := range understand(p) {
					tiers[tier][c.verb] = append(tiers[tier][c.verb], found{c, from})
				}
			}
		}
	}
	return tiers
}

// expand says whether a command that runs a script of the top package.json is narrowed by what that script runs.
func (r repo) expand(c call, depth int) call {
	if len(c.refs) > 0 || c.dir != "" || c.script == "" || c.tool == "turbo" || c.tool == "nx" || depth > 2 {
		return c
	}
	var refs []string
	parts, _ := split(r.root.script(c.script), "")
	for _, p := range parts {
		for _, in := range understand(p) {
			if in.verb != c.verb {
				continue
			}
			in = r.expand(in, depth+1)
			if len(r.narrowedTo(in)) == 0 {
				// The script runs over everything, or over what changed: then turbo and nx are run without their filter.
				if c.affected = c.affected || in.affected; in.affected && (in.tool == "turbo" || in.tool == "nx") && r.manager != "" {
					c.tool, c.text = in.tool, execute[r.manager]+" "+strings.TrimSpace(wholeRepo(in.text, false))
				}
				return c
			}
			refs = append(refs, r.narrowedTo(in)...)
		}
	}
	c.refs = refs
	return c
}

// narrowedTo is the packages a command is held to, by its filters or the folder it runs in; empty when it is not. A folder
// that is no package's holds it to nothing.
func (r repo) narrowedTo(c call) []string {
	refs := slices.Clone(c.refs)
	if c.dir == unknownDir {
		return append(refs, c.dir)
	}
	for _, m := range r.members {
		if c.dir == m.Dir || strings.HasPrefix(c.dir, m.Dir+"/") {
			return append(refs, m.Dir)
		}
	}
	return refs
}

// partial says a command that names no package may still not reach them all, so it cannot stand in for those that do: a
// script like build:tokens, or a compiler run by hand at the top.
func (r repo) partial(c call) bool {
	switch c.tool {
	case "tsc", "next", "vite":
		return true
	case "npm", "pnpm", "yarn", "bun":
		if !strings.Contains(c.script, ":") {
			return false
		}
		// Unless what it runs reaches them all, like build:all does with `turbo run build`.
		return !slices.ContainsFunc(calls(r.root.script(c.script)), func(in call) bool {
			return in.verb == c.verb && len(r.narrowedTo(in)) == 0 && (in.tool == "turbo" || in.tool == "nx" || !strings.Contains(in.script, ":") && in.script != "")
		})
	}
	return false
}

// left is the packages of a family that the narrowed commands do not reach. Only those with a script of that name need to
// be, when any has one.
func (r repo) left(verb, family, script string, refs []string) (out []core.Package) {
	var need []member
	for _, m := range r.members {
		if m.family == family {
			need = append(need, m)
		}
	}
	if script == "" {
		script = verb
	}
	if with := slices.DeleteFunc(slices.Clone(need), func(m member) bool { return m.json.script(script) == "" }); family == js && len(with) > 0 {
		need = with
	}
	for _, m := range need {
		if !slices.ContainsFunc(refs, m.named) {
			out = append(out, m.Package)
		}
	}
	return out
}

// choose picks the commands of one kind. In a monorepo one that runs over every package stands for those held to some; when
// all are held to some and they do not reach every package between them, the whole-repo form is taken instead.
func (r repo) choose(verb string, list []found) (out []Command) {
	add := func(c Command) {
		same := func(x Command) bool { return x.Text == c.Text && x.Dir == c.Dir }
		if c.Text != "" && c.Dir != unknownDir && !githubOnly.MatchString(c.Text+c.Dir) && !slices.ContainsFunc(out, same) && len(out) < most {
			out = append(out, c)
		}
	}
	command := func(f found) Command {
		text := f.text
		if f.tool == "turbo" && f.script != "" { // one task at a time: `turbo run lint build test` is not the tests
			text = onlyTask(text, f.script)
		}
		return Command{Text: text, Dir: f.dir, From: f.from, CI: true}
	}
	whole := map[string]bool{}
	held := map[string][]string{}
	for i := range list {
		list[i].call = r.expand(list[i].call, 0)
		if list[i].affected {
			list[i] = r.unaffected(verb, list[i])
		}
		if to := r.narrowedTo(list[i].call); len(to) > 0 {
			held[list[i].family] = append(held[list[i].family], to...)
		} else if !r.partial(list[i].call) {
			whole[list[i].family] = true
		}
	}
	widened := map[string]bool{}
	for _, f := range list {
		switch {
		case len(r.members) == 0: // one package: as CI runs it
			add(command(f))
		case len(r.narrowedTo(f.call)) == 0:
			add(command(f))
		case whole[f.family] && f.family != other:
		case verb != Install && len(r.left(verb, f.family, f.script, held[f.family])) == 0:
			add(command(f)) // between them they reach every package
		case verb != Install && !widened[f.family+f.script]:
			widened[f.family+f.script] = true
			for _, c := range r.widen(verb, f) {
				add(c)
			}
		}
	}
	// One install of a family in a folder is enough, however many jobs have their own.
	if verb == Install {
		seen := map[string]bool{}
		out = slices.DeleteFunc(out, func(c Command) bool {
			for _, x := range understand(part{text: c.Text}) {
				if x.family == js || x.family == golan || x.family == cargo {
					k := x.family + " " + c.Dir
					had := seen[k]
					seen[k] = true
					return had
				}
			}
			return false
		})
	}
	return out
}

var turboRun = regexp.MustCompile(`^(.*?\bturbo)(?:@\S+)?\s`)

// onlyTask keeps a turbo command when it runs just the task, else writes it for the task alone.
func onlyTask(text, task string) string {
	words := strings.Fields(text)
	i := slices.Index(words, task)
	others := false
	if j := slices.IndexFunc(words, func(w string) bool { return strings.HasPrefix(w, "turbo") }); j >= 0 {
		for _, w := range words[j+1:] {
			if w == "--" {
				break
			}
			others = others || w != "run" && w != task && !strings.HasPrefix(w, "-")
		}
	}
	if m := turboRun.FindStringSubmatch(text); i >= 0 && others && m != nil {
		return m[1] + " run " + task
	}
	return text
}

var filterFlags = regexp.MustCompile(`\s(?:--filter|-F)(?:=|\s+)(?:"[^"]*"|'[^']*'|\S+)|\s--affected(?:=\S+)?`)

// widen is the form of a narrowed command that runs over every package; nil when none can be told.
func (r repo) widen(verb string, f found) []Command {
	to := func(text, dir string) Command { return Command{Text: text, Dir: dir, From: f.from, CI: true} }
	script := f.script
	if script == "" {
		script = verb
	}
	switch f.family {
	case js:
		if f.tool == "turbo" && f.dir == "" {
			// Its own command without the filter, when that is all that held it.
			head, tail := beforeDashes(f.text)
			text := onlyTask(filterFlags.ReplaceAllString(head, "")+tail, script)
			if !slices.ContainsFunc(calls(text), func(c call) bool { return len(r.narrowedTo(c)) > 0 }) {
				return []Command{to(text, "")}
			}
		}
		if f.tool == "nx" && r.manager != "" {
			return []Command{to(execute[r.manager]+" nx run-many -t "+script, "")}
		}
		if text := r.everywhere(script); text != "" {
			return []Command{to(text, "")}
		}
	case cargo:
		return []Command{to("cargo "+verb+" --workspace", "")}
	case golan:
		var out []Command
		for _, m := range r.members {
			if m.family == golan {
				out = append(out, to("go "+verb+" ./...", inside(m.Dir)))
			}
		}
		return out
	}
	return nil
}

// execute is how each manager runs a tool the repo depends on.
var execute = map[string]string{"npm": "npx", "pnpm": "pnpm exec", "yarn": "yarn", "bun": "bunx"}

// everywhere runs a script, or turbo's task, in every JavaScript package; empty when there is no manager to do it with.
func (r repo) everywhere(script string) string {
	if r.manager == "" {
		return ""
	}
	if r.turbo[script] {
		return execute[r.manager] + " turbo run " + script
	}
	// The top script, when what it runs reaches every package.
	if r.root.script(script) != "" {
		c := r.expand(call{verb: scriptVerb(script), family: js, tool: r.manager, script: script}, 0)
		if len(c.refs) == 0 && !c.affected {
			return r.manager + " run " + script
		}
	}
	switch r.manager {
	case "pnpm":
		return "pnpm -r --if-present run " + script
	case "yarn":
		if _, ok := strings.CutPrefix(r.root.PackageManager, "yarn@1."); ok || r.root.PackageManager == "" {
			return "yarn workspaces run " + script
		}
		return "yarn workspaces foreach -A run " + script
	case "bun":
		return "bun run --filter '*' " + script
	}
	return "npm run " + script + " --workspaces --if-present"
}

// declared is the commands the repo's own files name, for what CI does not run.
func (r repo) declared(files fs.FS, verb string) []Command {
	has := slices.ContainsFunc(r.members, func(m member) bool { return m.family == js && m.json.script(verb) != "" })
	if r.manager != "" && r.root.script(verb) != "" {
		c := r.expand(call{verb: verb, family: js, tool: r.manager, script: verb}, 0)
		if c.affected {
			text := c.text // turbo or nx, without its filter
			if c.tool != "turbo" && c.tool != "nx" {
				text = r.everywhere(verb)
			}
			return []Command{{Text: text, From: "package.json" + affectedNote}}
		}
		if len(c.refs) == 0 || len(r.left(verb, js, verb, c.refs)) == 0 {
			text := r.manager + " run " + verb
			if verb == Test {
				text = r.manager + " test"
				if r.manager == "bun" { // bun test is bun's own runner, not the script
					text = "bun run test"
				}
			}
			return []Command{{Text: text, From: "package.json"}}
		}
	}
	if r.manager != "" && r.turbo[verb] {
		return []Command{{Text: r.everywhere(verb), From: "turbo.json"}}
	}
	makefile := ReadFile(files, "Makefile")
	if regexp.MustCompile(`(?m)^` + verb + `[ \t]*:($|[^=])`).MatchString(makefile) {
		return []Command{{Text: "make " + verb, From: "Makefile"}}
	}
	if has {
		from := "package.json"
		if _, err := fs.Stat(files, "pnpm-workspace.yaml"); err == nil {
			from = "pnpm-workspace.yaml"
		}
		return []Command{{Text: r.everywhere(verb), From: from}}
	}
	return nil
}

// githubOnly is what only a GitHub runner can fill in.
var githubOnly = regexp.MustCompile(expression + `|\$\{?(GITHUB|RUNNER)_`)

// calls is what a line of shell installs, builds and tests.
func calls(line string) (out []call) {
	parts, _ := split(line, "")
	for _, p := range parts {
		out = append(out, understand(p)...)
	}
	return out
}

// Has says the line of shell runs the command, in its folder, and does not hide its failing.
func Has(line string, c Command) bool {
	want, _ := split(c.Text, "")
	parts, _ := split(line, "")
	return len(want) == 1 && slices.ContainsFunc(parts, func(p part) bool {
		return !p.soft && p.dir == c.Dir && p.text == want[0].text
	})
}

// Missed is the packages of a monorepo that the line, taken as the build or the tests, leaves out because it names others.
func (l Learned) Missed(verb, line string) (out []core.Package) {
	r := l.repo
	if len(r.members) == 0 {
		return nil
	}
	whole, held, script := map[string]bool{}, map[string][]string{}, map[string]string{}
	byHand := false
	for _, c := range calls(line) {
		if c.verb != verb {
			continue
		}
		c = r.expand(c, 0)
		if to := r.narrowedTo(c); len(to) > 0 {
			held[c.family], script[c.family] = append(held[c.family], to...), c.script
		} else if !c.soft && !r.partial(c) { // one whose failure is hidden stands for nothing
			whole[c.family] = true
		} else {
			byHand = byHand || l.byHand(c)
		}
	}
	for _, family := range []string{js, golan, cargo} {
		if (len(held[family]) > 0 || family == js && byHand) && !whole[family] && !whole[other] {
			out = append(out, r.left(verb, family, script[family], held[family])...)
		}
	}
	return out
}

// byHand says a compiler is run at the top of a monorepo and neither CI nor the top package's script of that name runs it:
// it builds what is there, not every package.
func (l Learned) byHand(c call) bool {
	if c.tool != "tsc" && c.tool != "next" && c.tool != "vite" || c.dir != "" {
		return false
	}
	words := Commands(c.text)
	same := func(line string) bool {
		return slices.ContainsFunc(calls(line), func(x call) bool {
			got := Commands(x.text)
			return x.dir == "" && len(got) > 0 && len(words) > 0 && slices.Equal(got[0], words[0])
		})
	}
	list := l.Build
	if c.verb == Test {
		list = l.Test
	}
	return !same(l.repo.root.script(c.verb)) && !slices.ContainsFunc(list, func(x Command) bool { return x.CI && x.Dir == "" && same(x.Text) })
}

// NoTest says nothing in the line is a test: it is empty, or all it does is install and build. A command, target or task
// that is not recognised may be one, and so may a Maven or Gradle build, which runs the tests.
func NoTest(line string) bool {
	parts, _ := split(line, "")
	for _, p := range parts {
		found := understand(p)
		if len(found) == 0 || slices.ContainsFunc(found, func(c call) bool {
			return c.verb != Install && c.verb != Build || strings.HasPrefix(c.tool, "mvn") || strings.HasPrefix(c.tool, "gradle")
		}) {
			return false
		}
	}
	return true
}

// OnlyLearned says every command in the line is one read from the repo's files, so none of it is the agent's own.
func (l Learned) OnlyLearned(line string) bool {
	all := slices.Concat(l.Install, l.Build, l.Test)
	parts, _ := split(line, "")
	for _, p := range parts {
		if !slices.ContainsFunc(all, func(c Command) bool {
			want, _ := split(c.Text, "")
			return len(want) == 1 && p.dir == c.Dir && p.text == want[0].text
		}) {
			return false
		}
	}
	return len(parts) > 0
}

// NoTestsFound begins the source of tests when there are none, and so what CI installs and builds is left out.
const NoTestsFound = "no tests found"

// FromAgent is the source of a command that no file of the repo gave.
const FromAgent = "the agent, from the repo's files"

// BuildsWithTests says an app starts from its source: with a start command and no build, what has to be built is built in
// front of the tests, for a build command would have to put the app in {out}.
func BuildsWithTests(p core.Profile) bool { return p.Start != "" && p.Build == "" }

// Sources says, for the install, build and test commands of p, which file each came from.
func (l Learned) Sources(p core.Profile) map[string]string {
	out := map[string]string{}
	build, note := p.Build, ""
	if BuildsWithTests(p) {
		build, note = p.Test, " (the app starts from its source: the build runs as part of the tests line, so a build failure shows as a test failure)"
	}
	// With no tests to run it in front of, what CI builds is not run at all: the person is told.
	if BuildsWithTests(p) && p.Test == "" {
		var from []string
		for _, c := range slices.Concat(l.Install, l.Build) {
			if c.CI && !slices.Contains(from, c.From) {
				from = append(from, c.From)
			}
		}
		if len(from) > 0 {
			out[Test] = NoTestsFound + ": CI's install and build (" + strings.Join(from, " and ") + ") are not run"
		}
	}
	for _, s := range []struct {
		verb string
		list []Command
		line []string
	}{{Install, l.Install, []string{p.Build, p.Test}}, {Build, l.Build, []string{build}}, {Test, l.Test, []string{p.Test}}} {
		var from []string
		for _, c := range s.list {
			if slices.ContainsFunc(s.line, func(line string) bool { return Has(line, c) }) && !slices.Contains(from, c.From) {
				from = append(from, c.From)
			}
		}
		switch {
		case len(from) > 0:
			out[s.verb] = strings.Join(from, " and ")
			if s.verb == Build {
				out[s.verb] += note
			}
		case s.verb != Install && s.line[0] != "" && (s.verb != Build || p.Build != "") && !l.OnlyLearned(s.line[0]):
			out[s.verb] = FromAgent
		}
	}
	return out
}

// Data is what was learned, as JSON for an agent; empty when nothing was.
func (l Learned) Data() string {
	type command struct {
		Run    string `json:"run"`
		From   string `json:"from"`
		FromCI bool   `json:"from_ci"`
	}
	list := func(cs []Command) (out []command) {
		for _, c := range cs {
			out = append(out, command{c.Run(), c.From, c.CI})
		}
		return out
	}
	if len(l.Install)+len(l.Build)+len(l.Test)+len(l.Packages) == 0 {
		return ""
	}
	b, _ := json.MarshalIndent(struct {
		Install  []command      `json:"install,omitempty"`
		Build    []command      `json:"build,omitempty"`
		Test     []command      `json:"test,omitempty"`
		Packages []core.Package `json:"packages,omitempty"`
	}{list(l.Install), list(l.Build), list(l.Test), l.Packages}, "", "  ")
	return string(b)
}
