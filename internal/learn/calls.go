package learn

import (
	"slices"
	"strings"
)

// The kinds of command that are learned. Everything else a CI pipeline does (lint, deploy, release, images) is left out.
const (
	Install = "install"
	Build   = "build"
	Test    = "test"
)

// The families of tools: one that runs over every package of its family says nothing about another's.
const (
	js    = "js"
	golan = "go"
	cargo = "cargo"
	other = "other"
)

// call is one command understood: what it does, and which packages of a monorepo it is narrowed to. A target or task that
// is not recognised is a call too, with no verb: it may be the tests.
type call struct {
	part
	verb, family string
	tool         string   // npm, pnpm, yarn, bun, turbo, nx, go, cargo, …
	script       string   // the package script or task
	refs         []string // the packages it names; empty: every package
	affected     bool     // it runs only what git says changed
}

// scriptVerb is what a package script or a task of this name does. Ones that need a browser, services or never end are
// not taken for the tests.
func scriptVerb(name string) string {
	head, rest, _ := strings.Cut(name, ":")
	for _, no := range []string{"e2e", "integration", "watch", "smoke", "docker", "image", "docs", "storybook"} {
		if strings.Contains(rest, no) {
			return ""
		}
	}
	switch head {
	case "test", "t":
		return Test
	case "build":
		return Build
	}
	return ""
}

// plain are the commands that say what they do in their first words.
var plain = []struct {
	words, verb, family string
}{
	{"go build", Build, golan}, {"go test", Test, golan}, {"gotestsum", Test, golan}, {"go mod download", Install, golan},
	{"cargo build", Build, cargo}, {"cargo test", Test, cargo}, {"cargo nextest run", Test, cargo}, {"cargo fetch", Install, cargo},
	{"make build", Build, other}, {"make test", Test, other}, {"make check", Test, other},
	{"mvn package", Build, other}, {"mvn compile", Build, other}, {"mvn test", Test, other}, {"mvn verify", Test, other},
	{"mvnw package", Build, other}, {"mvnw compile", Build, other}, {"mvnw test", Test, other}, {"mvnw verify", Test, other},
	{"gradle build", Build, other}, {"gradle assemble", Build, other}, {"gradle test", Test, other}, {"gradle check", Test, other},
	{"gradlew build", Build, other}, {"gradlew assemble", Build, other}, {"gradlew test", Test, other}, {"gradlew check", Test, other},
	{"dotnet restore", Install, other}, {"dotnet build", Build, other}, {"dotnet test", Test, other},
	{"mix deps.get", Install, other}, {"mix compile", Build, other}, {"mix test", Test, other},
	{"poetry install", Install, other}, {"uv sync", Install, other}, {"pipenv install", Install, other},
	{"bundle install", Install, other}, {"composer install", Install, other},
	{"pytest", Test, other}, {"tox", Test, other}, {"rspec", Test, other}, {"rake test", Test, other}, {"phpunit", Test, other},
	{"deno test", Test, js}, {"node --test", Test, js}, {"jest", Test, js}, {"vitest", Test, js}, {"mocha", Test, js},
	{"next build", Build, js}, {"vite build", Build, js}, {"tsc", Build, js},
}

// understand reads one command; nil when it installs, builds and tests nothing.
func understand(p part) []call {
	cmds := Commands(p.text)
	if len(cmds) == 0 {
		return nil
	}
	return fromWords(p, cmds[0], nil)
}

func fromWords(p part, words, refs []string) []call {
	if len(words) == 0 {
		return nil
	}
	switch words[0] {
	case "npm", "pnpm", "yarn", "bun":
		return fromManager(p, words, refs)
	case "turbo":
		return fromTurbo(p, words, refs)
	case "nx":
		return fromNx(p, words, refs)
	case "pip", "pip3": // only what installs the project's own: not a tool
		if len(words) > 2 && words[1] == "install" && slices.ContainsFunc(words[2:], func(w string) bool { return w == "-r" || w == "-e" || w == "." }) {
			return []call{{part: p, verb: Install, family: other, tool: "pip"}}
		}
		return nil
	}
	for _, c := range plain {
		if !StartsWith(words, strings.Fields(c.words)) {
			continue
		}
		if words[0] == "tsc" && slices.Contains(words, "--noEmit") { // a type check, not a build
			return nil
		}
		out := call{part: p, verb: c.verb, family: c.family, tool: words[0], refs: refs}
		if c.family == cargo {
			for i, w := range words {
				name, v, has := strings.Cut(w, "=")
				if name != "-p" && name != "--package" {
					continue
				}
				if !has && i+1 < len(words) {
					v = words[i+1]
				}
				out.refs = append(out.refs, unquote(v))
			}
		}
		if words[0] == "make" && targets(words[1:]) > 1 {
			return []call{out, {part: p, tool: "make"}}
		}
		return []call{out}
	}
	return nil
}

// targets counts the targets make is given; flags and variables are not targets.
func targets(args []string) (n int) {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") && !strings.Contains(a, "=") {
			n++
		}
	}
	return n
}

func unquote(s string) string { return strings.Trim(s, `"'`) }

// narrow adds a filter's value to refs. One that only leaves packages out ("!docs"), or takes them all, narrows nothing.
func narrow(refs []string, v string) []string {
	switch v = unquote(v); {
	case v == "" || v == "*" || v == "**" || v == "./**" || strings.HasPrefix(v, "!"):
		return refs
	}
	return append(refs, v)
}

// fromManager reads an npm, pnpm, yarn or bun command.
func fromManager(p part, words, refs []string) []call {
	tool, all, global, affected := words[0], false, false, false
	var pos []string
	at := []int{} // where each of pos is in words
	for i := 1; i < len(words) && words[i] != "--"; i++ {
		name, v, has := strings.Cut(words[i], "=")
		takes := func() string {
			if !has && i+1 < len(words) {
				i++
				v = words[i]
			}
			return v
		}
		switch {
		case name == "--filter" || name == "-F" || tool == "npm" && (name == "-w" || name == "--workspace"):
			if v := takes(); gitRange(v) {
				affected = true
			} else {
				refs = narrow(refs, v)
			}
		case name == "-C" || name == "--dir" || name == "--prefix" || name == "--cwd":
			refs = narrow(refs, takes())
		case name == "-r" || name == "--recursive" || name == "--workspaces" || name == "--ws":
			all = true
		case name == "-g" || name == "--global":
			global = true
		case name == "--reporter" || name == "--loglevel":
			takes()
		case strings.HasPrefix(name, "-"):
		default:
			pos, at = append(pos, words[i]), append(at, i)
		}
	}
	if tool == "yarn" && len(pos) > 1 && pos[0] == "workspace" {
		refs, pos, at = narrow(refs, pos[1]), pos[2:], at[2:]
	} else if tool == "yarn" && len(pos) > 0 && pos[0] == "workspaces" {
		all = true
		for len(pos) > 0 && (pos[0] == "workspaces" || pos[0] == "foreach" || pos[0] == "run") {
			pos, at = pos[1:], at[1:]
		}
	}
	install := func() []call {
		return []call{{part: p, verb: Install, family: js, tool: tool, refs: refs, affected: affected}}
	}
	// what a command inside this one does is held to what this one's filters say
	inner := func(words []string) []call {
		out := fromWords(p, words, refs)
		for i := range out {
			out[i].affected = out[i].affected || affected
		}
		return out
	}
	if len(pos) == 0 {
		if tool == "yarn" && !all && !slices.Contains(words, "--version") && !slices.Contains(words, "-v") {
			return install()
		}
		return nil
	}
	sub := pos[0]
	switch sub {
	case "install", "i", "ci":
		if len(pos) > 1 || global { // adds a package or a tool
			return nil
		}
		return install()
	case "exec", "dlx", "x":
		if len(at) < 2 {
			return nil
		}
		return inner(words[at[1]:])
	case "run", "run-script":
		if len(pos) < 2 {
			return nil
		}
		sub = pos[1]
	}
	if verb := scriptVerb(sub); verb != "" {
		if sub == "t" {
			sub = Test
		}
		return []call{{part: p, verb: verb, family: js, tool: tool, script: sub, refs: refs, affected: affected}}
	}
	return inner(words[at[0]:]) // pnpm turbo …, yarn vitest
}

// turboValue are the flags of turbo whose value may be the next word.
var turboValue = map[string]bool{"--concurrency": true, "--output-logs": true, "--log-order": true, "--log-prefix": true,
	"--cache-dir": true, "--cache": true, "--env-mode": true, "--ui": true, "--cwd": true}

// fromTurbo reads `turbo run build test`: a call for each task.
func fromTurbo(p part, words, refs []string) []call {
	var tasks []string
	affected := false
	for i := 1; i < len(words) && words[i] != "--"; i++ {
		name, v, has := strings.Cut(words[i], "=")
		switch {
		case name == "--filter" || name == "-F":
			if !has && i+1 < len(words) {
				i++
				v = words[i]
			}
			if gitRange(v) {
				affected = true
			} else {
				refs = narrow(refs, v)
			}
		case name == "--affected":
			affected = true
		case turboValue[name] && !has:
			i++ // its value is not a task
		case strings.HasPrefix(name, "-") || name == "run":
		default:
			tasks = append(tasks, name)
		}
	}
	var out []call
	for _, t := range tasks {
		c := call{part: p, family: js, tool: "turbo", script: t, refs: refs, affected: affected}
		if pkg, task, ok := strings.Cut(t, "#"); ok {
			c.script, c.refs = task, append(slices.Clone(refs), pkg)
		}
		c.verb = scriptVerb(c.script)
		out = append(out, c)
	}
	return out
}

// fromNx reads `nx run-many -t build`, `nx affected -t test` and `nx build app`.
func fromNx(p part, words, refs []string) []call {
	if len(words) < 2 {
		return nil
	}
	var tasks []string
	sub, one, _ := strings.Cut(words[1], ":") // affected:test
	affected := sub == "affected"
	switch sub {
	case "run-many", "affected":
		if one != "" {
			tasks = []string{one}
		}
		taking := false
		for _, w := range words[2:] {
			name, v, has := strings.Cut(w, "=")
			switch {
			case name == "-t" || name == "--target" || name == "--targets":
				if taking = !has; has {
					tasks = append(tasks, strings.Split(v, ",")...)
				}
			case name == "-p" || name == "--projects":
				for _, x := range strings.Split(v, ",") {
					refs = narrow(refs, x)
				}
				taking = false
			case strings.HasPrefix(w, "-"):
				taking = false
			case taking:
				tasks = append(tasks, strings.Split(w, ",")...)
			}
		}
	case "run":
		if len(words) > 2 {
			project, task, _ := strings.Cut(words[2], ":")
			tasks, refs = []string{task}, narrow(refs, project)
		}
	default:
		tasks = []string{words[1]}
		if len(words) > 2 && !strings.HasPrefix(words[2], "-") {
			refs = narrow(refs, words[2])
		}
	}
	var out []call
	for _, t := range tasks {
		out = append(out, call{part: p, verb: scriptVerb(t), family: js, tool: "nx", script: t, refs: refs, affected: affected})
	}
	return out
}
