package learn

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Plain SQL migrations, in the golang-migrate naming: <version>_<name>.up.sql and <version>_<name>.down.sql in one folder.
// Only these, for now. The commands init proposes for them run Hexaship's own `hexaship-sql`, which exists inside the box of the
// migrations check and nowhere else: it applies the files in order and records each in a table, so that a second run does
// nothing, and undoes the latest with its down file.
const (
	// Migrate and Rollback are the keys of the sources init shows beside these commands.
	Migrate  = "migrate"
	Rollback = "rollback"

	sqlTool = "hexaship-sql"
	maxDeep = 4 // folders below the top that are looked in
)

// safePath is a folder name that goes into a command as it is, with no quoting.
var safePath = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)

// versioned is a migration's name as hexaship-sql needs it: a number, an underscore, then letters, digits, _ . and -.
var versioned = regexp.MustCompile(`^[0-9]+_[A-Za-z0-9_.-]*$`)

// skipped holds other people's code, never the repo's own migrations.
var skipped = map[string]bool{"node_modules": true, "vendor": true, "third_party": true, "dist": true, "build": true, "target": true}

// PlainSQL looks for plain SQL migrations in files, a copy of the default branch. dir is the folder that holds the most, "" when
// none does. A folder with any file that is not named <number>_<name>, in letters, digits and _ . -, is left out: hexaship-sql would
// refuse it. All says every .up.sql there has its .down.sql, which is what a rollback of the latest one needs.
func PlainSQL(files fs.FS) (dir string, all bool) {
	type folder struct {
		up, down map[string]bool
		odd      bool // a file whose name hexaship-sql would refuse
	}
	found := map[string]*folder{}
	fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != "." && (strings.HasPrefix(name, ".") || skipped[name] || strings.Count(p, "/") >= maxDeep) {
				return fs.SkipDir
			}
			return nil
		}
		var up bool
		switch {
		case strings.HasSuffix(name, ".up.sql"):
			up = true
		case strings.HasSuffix(name, ".down.sql"):
		default:
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f := found[path.Dir(p)]
		if f == nil {
			f = &folder{up: map[string]bool{}, down: map[string]bool{}}
			found[path.Dir(p)] = f
		}
		n := strings.TrimSuffix(strings.TrimSuffix(name, ".up.sql"), ".down.sql")
		f.odd = f.odd || !versioned.MatchString(n)
		if up {
			f.up[n] = true
		} else {
			f.down[n] = true
		}
		return nil
	})
	var dirs []string
	for d, f := range found {
		if len(f.up) > 0 && !f.odd && safePath.MatchString(d) {
			dirs = append(dirs, d)
		}
	}
	// the most files; then the shallowest; then by name, so that the answer does not depend on the order of a map
	slices.SortFunc(dirs, func(a, b string) int {
		switch {
		case len(found[a].up) != len(found[b].up):
			return len(found[b].up) - len(found[a].up)
		case strings.Count(a, "/") != strings.Count(b, "/"):
			return strings.Count(a, "/") - strings.Count(b, "/")
		}
		return strings.Compare(a, b)
	})
	if len(dirs) == 0 {
		return "", false
	}
	f := found[dirs[0]]
	all = true
	for n := range f.up {
		all = all && f.down[n]
	}
	return dirs[0], all
}

// MigrateCommands are the commands for plain SQL migrations in dir, and what to say about where they came from. rollback is
// empty when some migration has no down file: it could not be undone, and the check says so rather than pretending.
func MigrateCommands(dir string, all bool) (migrate, rollback string, sources map[string]string) {
	migrate = sqlTool + " migrate " + dir
	from := "the .up.sql files in " + dir + ", applied by " + sqlTool + ", a tool Hexaship puts in the migrations check's box"
	sources = map[string]string{Migrate: from}
	if all {
		rollback = sqlTool + " rollback " + dir
		sources[Rollback] = "the .down.sql files in " + dir + ", by " + sqlTool
	} else {
		sources[Rollback] = "none proposed: not every .up.sql in " + dir + " has a .down.sql"
	}
	return migrate, rollback, sources
}
