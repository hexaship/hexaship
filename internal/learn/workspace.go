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

// PackageJSON is what Hexaship reads of a package.json.
type PackageJSON struct {
	Name            string          `json:"name"`
	PackageManager  string          `json:"packageManager"`
	Scripts         map[string]any  `json:"scripts"`
	Workspaces      json.RawMessage `json:"workspaces"`
	Dependencies    map[string]any  `json:"dependencies"`
	DevDependencies map[string]any  `json:"devDependencies"`
}

func packageJSON(files fs.FS, name string) (p PackageJSON) {
	json.Unmarshal([]byte(ReadFile(files, name)), &p) // one that cannot be read has no scripts and no workspaces
	return p
}

// script is the text of a script; empty when there is none, or it is the one `npm init` writes.
func (p PackageJSON) script(name string) string {
	s, _ := p.Scripts[name].(string)
	if strings.Contains(s, "no test specified") {
		return ""
	}
	return s
}

// member is one package of a monorepo.
type member struct {
	core.Package
	family string
	json   PackageJSON
}

var (
	yamlItem  = regexp.MustCompile(`^\s*-\s*(.+?)\s*$`)
	goUse     = regexp.MustCompile(`(?m)^use[ \t]+([^\s(]+)`)
	goUses    = regexp.MustCompile(`(?ms)^use[ \t]*\((.*?)\)`)
	cargoList = regexp.MustCompile(`(?ms)^\[workspace\][^\[]*?^members\s*=\s*\[(.*?)\]`)
	cargoName = regexp.MustCompile(`(?ms)^\[package\][^\[]*?^name\s*=\s*"([^"]+)"`)
	quoted    = regexp.MustCompile(`["']([^"']+)["']`)
)

// pnpmPatterns is the packages: list of a pnpm-workspace.yaml.
func pnpmPatterns(text string) (out []string) {
	in := false
	for _, l := range strings.Split(text, "\n") {
		l, _, _ = strings.Cut(l, " #")
		t := strings.TrimSpace(l)
		if v, ok := strings.CutPrefix(l, "packages:"); ok {
			in = true
			for _, m := range quoted.FindAllStringSubmatch(v, -1) { // [a, b] on the same line
				out = append(out, m[1])
			}
			continue
		}
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if m := yamlItem.FindStringSubmatch(l); in && m != nil {
			out = append(out, unquote(m[1]))
		} else if !strings.HasPrefix(l, " ") {
			in = false
		}
	}
	return out
}

func npmPatterns(raw json.RawMessage) []string {
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var v struct{ Packages []string }
	json.Unmarshal(raw, &v)
	return v.Packages
}

// matching is the folders holding a manifest that the workspace patterns take in; a pattern starting with ! takes away.
func matching(files fs.FS, manifest string, patterns []string) (out []string) {
	var take, drop []*regexp.Regexp
	for _, p := range patterns {
		p, no := strings.CutPrefix(p, "!")
		p = path.Clean(p)
		re, err := branchPattern(p) // * stops at a slash and ** does not, as here
		if err != nil {
			continue
		}
		if no {
			drop = append(drop, re)
		} else {
			take = append(take, re)
		}
	}
	if len(take) == 0 {
		return nil
	}
	fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
		case d.IsDir() && (d.Name() == "node_modules" || d.Name() == "vendor" || d.Name() == ".git" || strings.Count(p, "/") >= 5):
			return fs.SkipDir
		case d.Name() == manifest && d.Type().IsRegular() && len(out) < 500:
			dir := path.Dir(p)
			is := func(re *regexp.Regexp) bool { return re.MatchString(dir) }
			if slices.ContainsFunc(take, is) && !slices.ContainsFunc(drop, is) {
				out = append(out, dir)
			}
		}
		return nil
	})
	return out
}

// members lists the packages of a monorepo from its workspace settings: pnpm, npm and yarn, go.work and Cargo.
func members(files fs.FS, root PackageJSON) (out []member) {
	patterns := pnpmPatterns(ReadFile(files, "pnpm-workspace.yaml"))
	if len(patterns) == 0 {
		patterns = npmPatterns(root.Workspaces)
	}
	for _, dir := range matching(files, "package.json", patterns) {
		if dir == "." {
			continue
		}
		p := packageJSON(files, path.Join(dir, "package.json"))
		name := p.Name
		if name == "" {
			name = path.Base(dir)
		}
		out = append(out, member{core.Package{Name: name, Dir: dir}, js, p})
	}
	work := ReadFile(files, "go.work")
	var uses []string
	for _, m := range goUse.FindAllStringSubmatch(work, -1) {
		uses = append(uses, m[1])
	}
	for _, m := range goUses.FindAllStringSubmatch(work, -1) {
		for _, l := range strings.Split(m[1], "\n") {
			if l, _, _ = strings.Cut(l, "//"); strings.TrimSpace(l) != "" {
				uses = append(uses, strings.TrimSpace(l))
			}
		}
	}
	for _, u := range uses {
		if dir := path.Clean(unquote(u)); fs.ValidPath(dir) && ReadFile(files, path.Join(dir, "go.mod")) != "" {
			out = append(out, member{Package: core.Package{Name: dir, Dir: dir}, family: golan})
		}
	}
	if m := cargoList.FindStringSubmatch(ReadFile(files, "Cargo.toml")); m != nil {
		var list []string
		for _, q := range quoted.FindAllStringSubmatch(m[1], -1) {
			list = append(list, q[1])
		}
		for _, dir := range matching(files, "Cargo.toml", list) {
			name := path.Base(dir)
			if n := cargoName.FindStringSubmatch(ReadFile(files, path.Join(dir, "Cargo.toml"))); n != nil {
				name = n[1]
			}
			out = append(out, member{Package: core.Package{Name: name, Dir: dir}, family: cargo})
		}
	}
	return out
}

// named says a filter's value names the package: by its name, with or without its scope, or its folder; * and ** as in a
// workspace. pkg... also takes what pkg needs, which is not counted.
func (m member) named(ref string) bool {
	if strings.Contains(ref, "[") { // only those of them that changed: not all of any
		return false
	}
	ref = strings.Trim(strings.ReplaceAll(ref, "...", ""), "{}^ ")
	ref = strings.TrimSuffix(strings.TrimPrefix(ref, "./"), "/")
	short := m.Name
	if _, s, ok := strings.Cut(m.Name, "/"); ok && strings.HasPrefix(m.Name, "@") {
		short = s
	}
	re, err := branchPattern(ref)
	if err != nil || ref == "" {
		return false
	}
	return re.MatchString(m.Name) || re.MatchString(short) || re.MatchString(m.Dir)
}

// turboTasks is the tasks a turbo.json names. It may hold comments.
func turboTasks(text string) map[string]bool {
	var v struct{ Tasks, Pipeline map[string]json.RawMessage }
	var b strings.Builder
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "//") {
			b.WriteString(l + "\n")
		}
	}
	json.Unmarshal([]byte(b.String()), &v)
	out := map[string]bool{}
	for _, m := range []map[string]json.RawMessage{v.Tasks, v.Pipeline} {
		for name := range m {
			out[strings.TrimPrefix(name, "//#")] = true
		}
	}
	return out
}
