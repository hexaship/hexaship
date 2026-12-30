// Package reporules reads what a repo's own CI and pull request checks ask of a change: its workflows, the paths only a named
// person may approve, and the lines its checks read from a pull request's description (such as "Intent:" or
// "Docs-unchanged:"). It reads a plain export of the default branch on the host, never the change, and runs nothing.
//
// Everything it reads is text the repo wrote, so it is untrusted: it is shown to agents as data, and it can only ever add
// lines to a description, checked here (Lines). A line only a person may write, such as "Approved-by:", is never written by
// Hexaship: it is listed for the person (OwnerAsks) and cut from anything Hexaship writes (Sanitize).
package reporules

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

const (
	maxFile    = 256 << 10 // a bigger file is not read
	maxScripts = 40        // scripts named by workflows, and their neighbours, read for body lines
	maxForms   = 4
	maxLines   = 8   // lines Hexaship writes in one description
	maxValue   = 200 // characters in one line's value
)

// ownerKeys are keys that only a person may ever write, whatever the repo says about them.
var ownerKeys = []string{"approved-by", "approved", "approver", "reviewed-by", "acked-by", "lgtm", "approval", "approve", "sign-off", "signoff",
	"signed-off-by", "owner-approval", "ok-to-merge", "co-authored-by"}

// notKeys are words that look like a directive in comments and docs but never are one.
var notKeys = []string{"format", "example", "examples", "note", "notes", "usage", "run", "see", "default", "type", "rule", "rules",
	"old", "new", "install", "steps", "output", "input", "returns", "why", "todo", "fixme", "warning", "error", "http", "https"}

var (
	directiveRe   = regexp.MustCompile(`^([A-Z][A-Za-z0-9]*(?:-[A-Za-z0-9]+)*):[ \t]+(\S.*)$`)
	placeholderRe = regexp.MustCompile(`<[A-Za-z][A-Za-z0-9 _-]*>`)
	bodyWordRe    = regexp.MustCompile(`(?i)\b(body|description)\b`)
	ownerWordRe   = regexp.MustCompile(`(?i)only the owner|by that owner|owner writes|a builder never|never written by|agents never write|only (?:a|the) (?:human|person|maintainer)`)
	protectWordRe = regexp.MustCompile(`(?i)protected`)
	scriptRe      = regexp.MustCompile(`[A-Za-z0-9_][A-Za-z0-9_./-]*\.(?:ts|js|mjs|cjs|py|sh|go|rb)\b`)
	loginRe       = regexp.MustCompile(`^@([A-Za-z0-9][A-Za-z0-9-]*(?:/[A-Za-z0-9._-]+)?)$`)
)

var scriptExt = []string{".ts", ".js", ".mjs", ".cjs", ".py", ".sh", ".go", ".rb"}

// templates are pull request templates: every "Key: value" line in one is a line the description should carry.
var templates = []string{".github/pull_request_template.md", ".github/PULL_REQUEST_TEMPLATE.md", "pull_request_template.md",
	"PULL_REQUEST_TEMPLATE.md", "docs/pull_request_template.md", "docs/PULL_REQUEST_TEMPLATE.md"}

var docs = []string{"CONTRIBUTING.md", ".github/CONTRIBUTING.md", "docs/CONTRIBUTING.md", "ci/README.md", "PROTECTED"}

// Learn reads the rules from dir, a plain export of the default branch. Required checks come from GitHub, not from here.
func Learn(dir string) core.RepoRules {
	var r core.RepoRules
	var scripts []string
	wfs, _ := filepath.Glob(filepath.Join(dir, ".github", "workflows", "*"))
	sort.Strings(wfs)
	for _, f := range wfs {
		if ext := filepath.Ext(f); ext != ".yml" && ext != ".yaml" {
			continue
		}
		b, ok := read(f)
		if !ok {
			continue
		}
		rel := rel(dir, f)
		r.Workflows = append(r.Workflows, workflow(rel, b))
		learnBody(&r, rel, b, false)
		for _, m := range scriptRe.FindAllString(b, -1) {
			m = strings.TrimPrefix(m, "./")
			if !slices.Contains(scripts, m) {
				scripts = append(scripts, m)
			}
		}
	}
	// The scripts the workflows run, and the files next to them (a CLI's checks live beside it).
	var more []string
	for _, s := range scripts {
		if !inside(dir, s) {
			continue
		}
		more = append(more, s)
		ents, _ := os.ReadDir(filepath.Join(dir, filepath.Dir(s)))
		for _, e := range ents {
			if !e.IsDir() && slices.Contains(scriptExt, filepath.Ext(e.Name())) {
				more = append(more, filepath.ToSlash(filepath.Join(filepath.Dir(s), e.Name())))
			}
		}
	}
	seen := map[string]bool{}
	n := 0
	for _, s := range more {
		if seen[s] || n >= maxScripts {
			continue
		}
		seen[s] = true
		if b, ok := read(filepath.Join(dir, s)); ok {
			n++
			learnBody(&r, s, b, false)
		}
	}
	for _, t := range templates {
		if b, ok := read(filepath.Join(dir, t)); ok {
			learnBody(&r, t, b, true)
		}
	}
	if ents, err := os.ReadDir(filepath.Join(dir, ".github", "PULL_REQUEST_TEMPLATE")); err == nil {
		for _, e := range ents {
			p := ".github/PULL_REQUEST_TEMPLATE/" + e.Name()
			if b, ok := read(filepath.Join(dir, p)); ok && strings.HasSuffix(e.Name(), ".md") {
				learnBody(&r, p, b, true)
			}
		}
	}
	for _, d := range docs {
		if b, ok := read(filepath.Join(dir, d)); ok {
			learnBody(&r, d, b, false)
		}
	}
	if b, ok := read(filepath.Join(dir, "PROTECTED")); ok {
		r.Protected = append(r.Protected, owners(b, "PROTECTED")...)
	}
	for _, c := range []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"} {
		if b, ok := read(filepath.Join(dir, c)); ok {
			r.Protected = append(r.Protected, owners(b, c)...)
			break // GitHub uses the first one it finds
		}
	}
	return r
}

func rel(dir, f string) string {
	r, err := filepath.Rel(dir, f)
	if err != nil {
		return filepath.Base(f)
	}
	return filepath.ToSlash(r)
}

// inside says p is a plain relative path under dir that is a regular file (no link, no way out).
func inside(dir, p string) bool {
	if p == "" || filepath.IsAbs(p) || strings.Contains(p, "..") {
		return false
	}
	fi, err := os.Lstat(filepath.Join(dir, p))
	return err == nil && fi.Mode().IsRegular()
}

func read(f string) (string, bool) {
	fi, err := os.Lstat(f)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxFile {
		return "", false
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// workflow reads a workflow's name, events and job names line by line: enough to name its checks, no YAML library.
func workflow(file, text string) core.Workflow {
	w := core.Workflow{File: file, Name: filepath.Base(file)}
	section := ""
	job := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64<<10), maxFile)
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		t := strings.TrimSpace(line)
		key, val, _ := strings.Cut(t, ":")
		key = strings.Trim(key, `"'`)
		val = strings.TrimSpace(stripComment(val))
		switch {
		case indent == 0:
			section, job = key, ""
			switch key {
			case "name":
				if v := strings.Trim(val, `"'`); v != "" {
					w.Name = v
				}
			case "on", "true": // YAML 1.1 reads a bare on as true
				for _, e := range strings.FieldsFunc(strings.Trim(val, "[]"), func(r rune) bool { return r == ',' || r == ' ' }) {
					w.On = append(w.On, e)
				}
			}
		case section == "on" || section == "true":
			if indent == 2 && key != "" && !strings.HasPrefix(t, "-") {
				w.On = append(w.On, key)
			} else if strings.HasPrefix(t, "- ") && indent <= 2 {
				w.On = append(w.On, strings.TrimSpace(t[2:]))
			}
		case section == "jobs":
			if indent == 2 && strings.HasSuffix(t, ":") {
				job = key
				w.Jobs = append(w.Jobs, job)
			} else if indent == 4 && key == "name" && job != "" {
				if v := strings.Trim(val, `"'`); v != "" && !strings.Contains(v, "${{") {
					w.Jobs[len(w.Jobs)-1] = v
				}
			}
		}
	}
	return w
}

func stripComment(s string) string {
	if i := strings.Index(s, " #"); i >= 0 {
		return s[:i]
	}
	return s
}

// owners reads PROTECTED or CODEOWNERS lines: "<glob> @owner [@owner] [# note]".
func owners(text, source string) []core.ProtectedRule {
	var out []core.ProtectedRule
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, "#"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		var who []string
		for _, o := range f[1:] {
			if m := loginRe.FindStringSubmatch(o); m != nil {
				who = append(who, m[1])
			}
		}
		if len(who) > 0 {
			out = append(out, core.ProtectedRule{Glob: f[0], Owners: who, Source: source})
		}
	}
	return out
}

// strip takes comment markers, bullets and quotes off the start of a line, and a closing backtick off its end.
func strip(s string) string {
	s = strings.TrimSpace(s)
	for {
		t := strings.TrimLeft(s, " \t")
		for _, p := range []string{"///", "//", "/*", "*", "#", "--", "-", ">", "`", "\"", "'"} {
			if strings.HasPrefix(t, p) {
				t = t[len(p):]
				break
			}
		}
		t = strings.TrimLeft(t, " \t")
		if t == s {
			break
		}
		s = t
	}
	return strings.TrimRight(strings.TrimSuffix(strings.TrimSpace(s), "*/"), "` \t\"'")
}

// learnBody finds "Key: <form>" lines that the text says go in a pull request's body. In a template every such line counts;
// elsewhere the form must hold a <placeholder> and the lines around it must speak of the body or description.
func learnBody(r *core.RepoRules, file, text string, template bool) {
	lines := strings.Split(text, "\n")
	for i, raw := range lines {
		m := directiveRe.FindStringSubmatch(strip(raw))
		if m == nil {
			continue
		}
		key, form := m[1], strings.TrimSpace(m[2])
		for _, cut := range []string{"  ", "`", " (or"} { // "docs/intents/<t>.md      (or: Intent: <t>)", "<sha>` on a line"
			if i := strings.Index(form, cut); i > 0 {
				form = strings.TrimSpace(form[:i])
			}
		}
		if len(key) > 30 || len(form) > 160 || slices.Contains(notKeys, strings.ToLower(key)) {
			continue
		}
		around := window(lines, i, 4, 2)
		if !template && (!placeholderRe.MatchString(form) || !bodyWordRe.MatchString(around)) {
			continue
		}
		owner := slices.Contains(ownerKeys, strings.ToLower(key)) || strings.Contains(form, "@") || ownerWordRe.MatchString(window(lines, i, 2, 3))
		add(r, core.BodyRule{Key: key, Forms: []string{form}, Owner: owner, Source: fmt.Sprintf("%s:%d", file, i+1),
			Protects: protectWordRe.MatchString(around) || file == "PROTECTED"})
	}
}

func window(lines []string, i, before, after int) string {
	a, b := max(0, i-before), min(len(lines), i+after+1)
	return strings.Join(lines[a:b], "\n")
}

func add(r *core.RepoRules, b core.BodyRule) {
	for i := range r.Body {
		have := &r.Body[i]
		if !strings.EqualFold(have.Key, b.Key) {
			continue
		}
		have.Owner = have.Owner || b.Owner
		have.Protects = have.Protects || b.Protects
		for _, f := range b.Forms {
			if !slices.Contains(have.Forms, f) && len(have.Forms) < maxForms {
				have.Forms = append(have.Forms, f)
			}
		}
		return
	}
	r.Body = append(r.Body, b)
}

// IsOwnerKey says a line with this key is only a person's to write, by the repo's rules or Hexaship's own.
func IsOwnerKey(r core.RepoRules, key string) bool {
	if slices.Contains(ownerKeys, strings.ToLower(key)) {
		return true
	}
	for _, b := range r.Body {
		if b.Owner && strings.EqualFold(b.Key, key) {
			return true
		}
	}
	return false
}

// Writable is the body rules Hexaship may write lines for.
func Writable(r core.RepoRules) []core.BodyRule {
	var out []core.BodyRule
	for _, b := range r.Body {
		if !IsOwnerKey(r, b.Key) {
			out = append(out, b)
		}
	}
	return out
}

// Empty says the repo asks nothing Hexaship can act on.
// AsksForFile says a line Hexaship writes names a file, such as "Intent: docs/intents/<ticket>.md": the rules then ask a
// change to carry that file.
func AsksForFile(r core.RepoRules) bool {
	return slices.ContainsFunc(Writable(r), func(b core.BodyRule) bool { return slices.ContainsFunc(b.Forms, filePath.MatchString) })
}

// filePath is a folder and a file with an ending, placeholders allowed.
var filePath = regexp.MustCompile(`[\w.<>-]+/[\w./<>-]*\.[A-Za-z0-9]+`)

func Empty(r core.RepoRules) bool { return len(r.Body) == 0 }
