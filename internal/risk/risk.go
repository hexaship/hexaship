// Package risk decides which changes only the person may decide on. A repo can name more of them in a rules file; no rule can
// take one away, because the file has no way to say so.
package risk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/scrub"
)

// RulesFile is read from the base branch only.
const RulesFile = ".hexaship.rules.json"

// Rules names a repo's own paths, in addition to what Hexaship finds by itself. "*" stays inside a folder, "**" crosses
// folders. A pattern that names a folder covers everything in it, and one without a "/" (other than at its end) matches a
// file or folder name anywhere. A leading "/" means from the top. Case is ignored.
type Rules struct {
	Payments     []string `json:"payments"`
	SignIn       []string `json:"sign-in"`
	CustomerData []string `json:"customer-data"`
	Pipeline     []string `json:"pipeline"`
	Person       []string `json:"person"` // anything else that is always the person's
	// NotTested names tests that Hexaship's check box cannot run, each with the paths they guard. A change to one of those
	// paths is reported as not tested, under that name.
	NotTested map[string][]string `json:"not_tested"`
}

// Untested returns, by name, the tests that cannot run and that one of the changed files needs, with that file.
func Untested(r Rules, files []string) []string {
	var names []string
	for name := range r.NotTested {
		names = append(names, name)
	}
	slices.Sort(names)
	var out []string
	for _, name := range names {
		for _, f := range files {
			if slices.ContainsFunc(r.NotTested[name], func(p string) bool { return match(p, f) }) {
				out = append(out, name+" (this change touches "+f+")")
				break
			}
		}
	}
	return out
}

// UntestedBy is Untested on the rules file as read from the main branch; nil means there is none. Rules that cannot be read
// may have named something, so that counts as not tested too.
func UntestedBy(rules []byte, files []string) []string {
	if rules == nil {
		return nil
	}
	r, err := Parse(rules)
	if err != nil {
		return []string{"whatever " + RulesFile + " on the main branch lists (it cannot be read)"}
	}
	return Untested(r, files)
}

func (r Rules) lists() []struct {
	what     string
	patterns []string
} {
	return []struct {
		what     string
		patterns []string
	}{{"payments", r.Payments}, {"sign-in", r.SignIn}, {"customer-data", r.CustomerData}, {"pipeline", r.Pipeline}, {"person", r.Person}}
}

// Parse reads a rules file. Anything it does not understand is an error, never ignored.
func Parse(b []byte) (Rules, error) {
	var r Rules
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return Rules{}, fmt.Errorf("%s is not readable: %w", RulesFile, err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return Rules{}, fmt.Errorf("%s is not readable: there is text after the rules", RulesFile)
	}
	for _, l := range r.lists() {
		for _, p := range l.patterns {
			if !usable(p) {
				return Rules{}, fmt.Errorf("%s has a pattern under %q that would match nothing: %q", RulesFile, l.what, p)
			}
		}
	}
	for name, patterns := range r.NotTested {
		if strings.TrimSpace(name) == "" || len(patterns) == 0 || slices.ContainsFunc(patterns, func(p string) bool { return !usable(p) }) {
			return Rules{}, fmt.Errorf("%s has an entry under \"not_tested\" that would match nothing: %q", RulesFile, name)
		}
	}
	return r, nil
}

// usable refuses a pattern that could never match a path in a repo, so nobody believes a folder is kept when it is not.
func usable(p string) bool {
	if p != strings.TrimSpace(p) || strings.ContainsAny(p, "\\[]{}!") {
		return false
	}
	p = strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/")
	if p == "" {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func match(pattern, file string) bool {
	pattern, file = strings.ToLower(pattern), strings.ToLower(file)
	top := strings.HasPrefix(pattern, "/")
	pattern = strings.TrimSuffix(strings.TrimPrefix(pattern, "/"), "/")
	re := regexp.QuoteMeta(pattern)
	re = strings.ReplaceAll(re, `\*\*/`, `(?:.*/)?`)
	re = strings.ReplaceAll(re, `\*\*`, `.*`)
	re = strings.ReplaceAll(re, `\*`, `[^/]*`)
	re = strings.ReplaceAll(re, `\?`, `[^/]`)
	if !top && !strings.Contains(pattern, "/") {
		re = `(?:.*/)?` + re // a name, at any depth
	}
	return regexp.MustCompile(`^` + re + `(?:/.*)?$`).MatchString(file) // the path itself, or anything inside it
}

// Reserved is Assess for a job: rules is the rules file as read from the main branch (nil when there is none), and touches
// is what the plan and the files were already said to touch. Rules that cannot be read may have named something, so that
// counts too. Empty means nothing was found.
func Reserved(rules []byte, files, touches []string) []string {
	var r Rules
	if rules != nil {
		var err error
		if r, err = Parse(rules); err != nil {
			return []string{RulesFile + " on the main branch cannot be read"}
		}
	}
	out := Assess(r, files, nil)
	if len(out) == 0 && len(touches) > 0 {
		out = []string{"it touches " + strings.Join(touches, ", ")}
	}
	return out
}

// Marked returns the changed files that the repo's own rules put under payments, sign-in, customer-data or pipeline. Unlike
// Assess it says nothing about what Hexaship finds by itself. Rules that cannot be read are an error.
func Marked(rules []byte, files []string) (map[string][]string, error) {
	r, err := Parse(rules)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, l := range r.lists() {
		if l.what == "person" {
			continue
		}
		for _, f := range files {
			if slices.ContainsFunc(l.patterns, func(p string) bool { return match(p, f) }) {
				out[l.what] = append(out[l.what], f)
			}
		}
	}
	return out, nil
}

// Assess looks at every changed file (both names of a rename, and removed ones) and returns, one plain line each, why only
// the person may decide. extra is what a reviewer saw in the content; it can only add. Empty means nothing was found.
func Assess(r Rules, files, extra []string) []string {
	return assess(r, files, extra, nil, false)
}

// AssessChange is Assess with the change's patch read as well, so the lines say what the change does and not only where:
// an added line that looks like a key or password is "secrets", and a database change is either one that alters or removes
// data already there, or, only when the whole patch was read, one that adds only. whole says the patch holds all of it.
func AssessChange(r Rules, files []string, patch []byte, whole bool) []string {
	return assess(r, files, nil, patch, whole)
}

func assess(r Rules, files, extra []string, patch []byte, whole bool) []string {
	found := map[string]string{} // what -> first file
	add := func(what, file string) {
		if _, ok := found[what]; !ok {
			found[what] = file
		}
	}
	addOnly := false
	if patch != nil {
		pf := parsePatch(patch)
		for _, a := range pf.added {
			if secretLine(a) {
				add("secrets", a.file)
			}
		}
		addOnly = whole
		dbFiles := 0
		for _, f := range pf.order {
			if touches, _ := engine.Risk(nil, "", []string{f}); !slices.Contains(touches, "database") {
				continue
			}
			dbFiles++
			d := pf.files[f]
			switch {
			case d.removed || d.deleted || altersData(d.text):
				add("database-data", f) // a removed line in a schema or migration drops or changes something stored
				addOnly = false
			case !d.created || !addsOnly(f, d.text):
				addOnly = false // "adding only" is said only for new SQL files whose every statement adds
			}
		}
		addOnly = addOnly && dbFiles > 0
	}
	for _, f := range files {
		if slices.ContainsFunc(strings.Split(strings.ToLower(f), "/"), func(p string) bool { return strings.HasPrefix(p, ".hexaship") }) {
			add("rules", f) // the file itself, or anything in such a folder
		}
		touches, _ := engine.Risk(nil, "", []string{f})
		for _, t := range touches {
			add(t, f)
		}
		for _, l := range r.lists() {
			if slices.ContainsFunc(l.patterns, func(p string) bool { return match(p, f) }) {
				add(l.what, f)
			}
		}
	}
	for _, t := range extra {
		add(t, "")
	}
	var out []string
	dataSaid := false
	for _, w := range []struct{ what, text string }{
		{"rules", "it changes Hexaship's own settings or rules"}, {"payments", "it touches payments"}, {"sign-in", "it touches sign-in"},
		{"customer-data", "it touches customer data"}, {"pipeline", "it changes how things are built, tested or shipped"},
		{"secrets", "it may add a secret, such as a key or a password"},
		{"database-data", "it changes or removes data already in the database"}, {"database", "it changes the database"},
		{"person", "the repo's rules leave it to you"},
	} {
		if w.what == "database" && addOnly {
			w.text = "it changes the database, adding only"
		}
		if w.what == "database" && dataSaid {
			delete(found, "database") // said already, and more exactly
			continue
		}
		file, ok := found[w.what]
		if !ok {
			continue
		}
		dataSaid = dataSaid || w.what == "database-data"
		if file == "" {
			out = append(out, w.text+" (seen by the reviewer)")
		} else {
			out = append(out, w.text+" ("+file+")")
		}
		delete(found, w.what)
	}
	for w := range found { // anything unknown still counts
		out = append(out, "it touches "+w)
	}
	return out
}

// addedLine is one line a patch adds, with the file it goes to.
type addedLine struct{ file, text string }

// patchFile is what a patch does to one file.
type patchFile struct {
	text                      string // its added lines
	removed, deleted, created bool
}

type parsed struct {
	added []addedLine
	files map[string]*patchFile
	order []string
}

// parsePatch reads a unified diff. A file's names are read only from its header, between "diff --git" and the first "@@",
// so an added line that reads "++ b/other" (shown as "+++ b/other") stays content of the file it is in. Quoted names are
// unquoted.
func parsePatch(patch []byte) parsed {
	p := parsed{files: map[string]*patchFile{}}
	var cur *patchFile
	file, header, deleted, created := "", false, false, false
	for _, l := range strings.Split(strings.ReplaceAll(string(patch), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "diff --git ") {
			file, header, deleted, created, cur = "", true, false, false, nil
			continue
		}
		if header {
			switch {
			case strings.HasPrefix(l, "--- "):
				created = patchName(l[4:]) == "/dev/null"
			case strings.HasPrefix(l, "+++ "):
				if n := patchName(l[4:]); n == "/dev/null" {
					deleted = true
				} else {
					file = strings.TrimPrefix(n, "b/")
				}
			case strings.HasPrefix(l, "@@"):
				header = false
				if file == "" && deleted {
					continue
				}
			}
			if header || file == "" {
				continue
			}
			cur = p.files[file]
			if cur == nil {
				cur = &patchFile{created: created}
				p.files[file] = cur
				p.order = append(p.order, file)
			}
			continue
		}
		if strings.HasPrefix(l, "@@") || cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(l, "+"):
			p.added = append(p.added, addedLine{file, l[1:]})
			cur.text += l[1:] + "\n"
		case strings.HasPrefix(l, "-"):
			cur.removed = true
		}
	}
	// A removed file has no "+++ b/" name: it is known by its "--- a/" one.
	p.markDeleted(patch)
	return p
}

// markDeleted records the files a patch removes, by the "--- a/" name of a header whose "+++" is /dev/null.
func (p *parsed) markDeleted(patch []byte) {
	lines := strings.Split(strings.ReplaceAll(string(patch), "\r\n", "\n"), "\n")
	header, from := false, ""
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			header, from = true, ""
		case header && strings.HasPrefix(l, "--- "):
			from = strings.TrimPrefix(patchName(l[4:]), "a/")
		case header && strings.HasPrefix(l, "+++ "):
			if patchName(l[4:]) == "/dev/null" && from != "" && from != "/dev/null" {
				if p.files[from] == nil {
					p.files[from] = &patchFile{}
					p.order = append(p.order, from)
				}
				p.files[from].deleted = true
			}
		case strings.HasPrefix(l, "@@"):
			header = false
		}
	}
}

// patchName is a header's file name, unquoted when git quoted it, without a trailing tab and timestamp.
func patchName(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	if i := strings.IndexByte(s, '\t'); i >= 0 {
		s = s[:i]
	}
	return s
}

// secretLine says whether an added line holds what looks like a key, a token or a password, as the log scrubber knows them,
// or a password-like setting given a literal value that looks like one.
func secretLine(a addedLine) bool {
	if scrub.String(a.text) != a.text {
		return true
	}
	for _, m := range secretAssign.FindAllStringSubmatch(a.text, -1) {
		v := m[1]
		if strings.HasPrefix(v, "/") || strings.HasPrefix(v, "http") || allCaps.MatchString(v) ||
			len(v) < 16 && !strings.ContainsAny(v, "0123456789!@#%^&*+=~?-_.") {
			continue // a path, an address, the name of a variable, or a short plain word
		}
		return true
	}
	return false
}

var (
	// A setting named like a secret, given a quoted literal of 12 or more characters. A value read from elsewhere
	// (process.env, ${VAR}, os.Getenv) is not a literal. secretLine then keeps only what looks like a password: 16 or more
	// characters, or a digit or symbol in it, and not a path, an address or an all-caps name.
	secretAssign = regexp.MustCompile(`(?i)\b[a-z0-9_]*(?:password|passwd|secret|api_?key|private_?key|access_?key|auth_?token|client_?secret)[a-z0-9_]*["']?\s*[:=]\s*["']([^"'\s$]{12,})["']`)
	allCaps      = regexp.MustCompile(`^[A-Z0-9_]+$`)
	// Statements that change or remove what is already stored: rows, tables or columns, in SQL dialects and in the usual
	// migration tools' own words. Comments are not taken out first: a DROP in a comment over-flags, which is the safe way.
	alters = regexp.MustCompile(`(?is)\bupdate\s+\S+\s+set\b|\bupdate\b[^;]*?\bset\b|\bdelete\s+from\b|\btruncate\b|\bmerge\s+into\b|` +
		`\bdrop\s+(?:table|column|schema|database|type|view|materialized|constraint|index)\b|` +
		`\balter\s+table\b[^;]*?\b(?:drop|rename|type|set\s+not\s+null|modify|change)\b|\balter\s+column\b|\brename\s+(?:to|column|table)\b|` +
		`\bon\s+duplicate\s+key\s+update\b|\bon\s+conflict\b[^;]*?\bdo\s+update\b|\bsp_rename\b|` +
		`\b(?:remove_column|change_column|change_column_null|rename_column|rename_table|drop_table|update_all|delete_all|remove_reference|execute)\b|` +
		`\bop\.(?:drop_\w+|alter_column|rename_table|execute)\b|` +
		`\b(?:RemoveField|DeleteModel|RenameField|RenameModel|AlterField|RunPython|RunSQL)\b|` +
		`\b(?:dropColumn|renameColumn|dropTable|renameTable|dropColumns|removeColumn|changeColumn|renameTable|bulkUpdate|bulkDelete)\b|\.alter\(\)|` +
		`(?m)^\s*(?:remove|modify|rename)\s+:`)
	// The shapes of a statement that only adds: new tables, indexes, columns, types, rows (that do not overwrite).
	addShape = regexp.MustCompile(`(?is)^(?:create\s+(?:unique\s+)?index\b|create\s+table\b|create\s+(?:type|sequence|extension|schema)\b|` +
		`alter\s+table\s+\S+\s+add\s+(?:column\s+)?\S+[^;]*$|insert\s+into\b|comment\s+on\b|begin\b|commit\b|start\s+transaction\b)`)
)

// altersData says whether added migration text changes or removes data already in the database.
func altersData(text string) bool { return alters.MatchString(text) }

// addsOnly says whether a new file's text is SQL whose every statement has a shape that only adds. Anything else, another
// language or a statement not known, is not said to add only.
func addsOnly(file, text string) bool {
	if !strings.HasSuffix(strings.ToLower(file), ".sql") {
		return false
	}
	var kept []string
	for _, l := range strings.Split(text, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "--") {
			kept = append(kept, l)
		}
	}
	n := 0
	for _, st := range strings.Split(strings.Join(kept, "\n"), ";") {
		st = strings.TrimSpace(st)
		if st == "" {
			continue
		}
		n++
		if !addShape.MatchString(st) {
			return false
		}
	}
	return n > 0
}
