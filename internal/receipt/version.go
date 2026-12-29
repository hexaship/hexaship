package receipt

import (
	"errors"
	"slices"
)

// Reader is how a version's files and changes are read; the engine reads a job's copy, `hexaship check` reads the host's own
// fetched git folder. Both give the same words because both go through Compare.
type Reader struct {
	// Base reads one file of the main branch; an error means it is not there or cannot be read, and is skipped.
	Base func(name string) ([]byte, error)
	// Changes lists the wanted files that differ between the main branch commit and the checked version.
	Changes func(want func(path string) bool) ([]Change, error)
	// Failed is told why git could not read the change, for the person's own history; may be nil.
	Failed func(err error)
}

// CompareVersion compares the tests of a version with those of the main branch commit it contains, and what runs them, from
// the repo's test command. What the main branch's Makefile includes is part of that command, so it is followed.
func CompareVersion(test string, r Reader) Delta {
	scope := For(test)
	if scope.Make() {
		read := map[string]bool{}
		todo := []string{"GNUmakefile", "makefile", "Makefile"}
		for len(todo) > 0 && len(read) < 50 {
			name := todo[0]
			todo = todo[1:]
			if read[name] {
				continue
			}
			read[name] = true
			if b, err := r.Base(name); err == nil {
				scope = scope.WithMakefile(name, b)
				todo = append(todo, scope.Files()...) // what it includes may include more
			}
		}
	}
	var changes []Change
	for round := 0; ; round++ {
		var err error
		changes, err = r.Changes(scope.Relevant)
		var unreadable *Unreadable
		if errors.As(err, &unreadable) {
			return Delta{Unknown: unreadable.Error()}
		}
		if err != nil {
			if r.Failed != nil {
				r.Failed(err)
			}
			return Delta{Unknown: "git could not read the change"}
		}
		// A changed Makefile, or a changed file it includes, may include more: follow them a few levels.
		wider := scope
		for _, c := range changes {
			if MakefileLike(c.Path) || slices.Contains(scope.Files(), c.Path) {
				wider = wider.WithMakefile(c.Path, c.Old).WithMakefile(c.Path, c.New)
			}
		}
		if len(wider.Files()) == len(scope.Files()) {
			break
		}
		if round == 3 {
			return Delta{Unknown: "the Makefiles include each other too deeply to follow"}
		}
		scope = wider
	}
	return scope.Compare(changes)
}
