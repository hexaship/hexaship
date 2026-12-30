// Package boxsize proposes how much memory the box that builds and tests a repository gets: from what it is built with and
// how big it is, read from plain files of the default branch, within what the computer has free.
package boxsize

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

const (
	// Setting is the key in config.json that overrides what is proposed.
	Setting = "check.memory_mb"
	// Usual is the limit when nothing in a repository says otherwise, and the least proposed for any tool: only a computer
	// short of free memory gets less.
	Usual = 4096
	// least is the lowest a limit is brought down to fit, and spare what is left to the rest of the computer.
	least = 2048
	spare = 1024

	maxPackages = 200
	maxPackage  = 1 << 20
)

// Folders whose files say nothing about what the repository is built with.
var notTheApp = map[string]bool{"node_modules": true, "vendor": true, "testdata": true, "fixtures": true, "__fixtures__": true, "examples": true}

// repo is what was seen in the files.
type repo struct {
	files                             int
	node, golang, rust, java          bool
	manager                           string // of a Node repository
	workspaces, turbo, nx             bool
	next, webpack, vite, packagesRead bool
}

// Propose says what a repository with these files needs. MB is 0 when nothing in them says, and the usual limit holds.
func Propose(files fs.FS) core.MemoryWant {
	r := look(files)
	mb, what := 0, ""
	// The most hungry of what the repository holds decides.
	use := func(n int, name string) {
		if n > mb {
			mb, what = n, name
		}
	}
	if r.node {
		use(r.nodeNeeds())
	}
	if r.golang {
		use(Usual, "Go")
	}
	if r.rust {
		use(6144, "Rust")
	}
	if r.java {
		use(6144, "Java")
	}
	if mb == 0 {
		return core.MemoryWant{}
	}
	switch {
	case r.files > 20000:
		mb += 2048
	case r.files > 5000:
		mb += 1024
	}
	noun := "files"
	if r.files == 1 {
		noun = "file"
	}
	return core.MemoryWant{MB: mb, What: what + ", " + thousands(r.files) + " " + noun}
}

func (r repo) nodeNeeds() (int, string) {
	name := r.manager
	if name == "" {
		name = "Node"
	}
	mono := r.workspaces || r.turbo || r.nx
	if mono {
		name += " monorepo"
	} else if name != "Node" {
		name += " project"
	}
	var heavy []string
	for _, t := range []struct {
		on   bool
		name string
	}{{r.turbo, "turbo"}, {r.nx, "nx"}, {r.next, "Next.js"}, {r.webpack, "webpack"}, {r.vite, "vite"}} {
		if t.on {
			heavy = append(heavy, t.name)
		}
	}
	if len(heavy) > 0 {
		return 6144, name + " with " + strings.Join(heavy, " and ")
	}
	return Usual, name
}

func look(files fs.FS) repo {
	var r repo
	packages := 0
	fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		r.files++
		for _, part := range strings.Split(path.Dir(p), "/") {
			if notTheApp[part] {
				return nil
			}
		}
		name := d.Name()
		stem := strings.TrimSuffix(name, path.Ext(name))
		switch {
		case name == "package.json":
			r.node = true
			if packages < maxPackages && d.Type().IsRegular() {
				packages++
				r.readPackage(files, p)
			}
		case name == "go.mod":
			r.golang = true
		case name == "Cargo.toml":
			r.rust = true
		case name == "pom.xml", name == "build.gradle", name == "build.gradle.kts":
			r.java = true
		case name == "pnpm-lock.yaml":
			r.manager = "pnpm"
		case name == "yarn.lock":
			r.manager = "yarn"
		case name == "package-lock.json":
			r.manager = "npm"
		case name == "pnpm-workspace.yaml", name == "lerna.json":
			r.workspaces = true
		case name == "turbo.json":
			r.turbo = true
		case name == "nx.json":
			r.nx = true
		case stem == "next.config":
			r.next = true
		case stem == "webpack.config":
			r.webpack = true
		case stem == "vite.config":
			r.vite = true
		}
		return nil
	})
	return r
}

func (r *repo) readPackage(files fs.FS, name string) {
	f, err := files.Open(name)
	if err != nil {
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPackage))
	if err != nil {
		return
	}
	var p struct {
		Workspaces      json.RawMessage   `json:"workspaces"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal(b, &p) != nil {
		return
	}
	if name == "package.json" && len(p.Workspaces) > 0 {
		r.workspaces = true
	}
	has := func(dep string) bool { _, a := p.Dependencies[dep]; _, b := p.DevDependencies[dep]; return a || b }
	r.turbo = r.turbo || has("turbo")
	r.nx = r.nx || has("nx")
	r.next = r.next || has("next")
	r.webpack = r.webpack || has("webpack")
	r.vite = r.vite || has("vite")
}

// Limit is the memory the box gets, and where the number came from. override is the person's setting, 0 when there is none;
// free is what the computer has, 0 when it cannot be told.
func Limit(want core.MemoryWant, override, free int) (mb int, why string) {
	switch {
	case override > 0: // the person's number stands
		mb, why = override, "set by you, "+Setting
	case want.MB > 0:
		mb, why = want.MB, want.What
	default:
		mb, why = Usual, "the usual"
	}
	if override == 0 && free > 0 && mb > free-spare {
		if fits := max(free-spare, least); fits < mb {
			why += "; lowered from " + gb(mb) + " to fit"
			mb = fits
		}
	}
	if free > 0 {
		why += "; " + gb(free) + " free"
	}
	return mb, why
}

// Line is the limit as a person reads it: "6 GB: pnpm monorepo with turbo, 2,400 files; 14 GB free".
func Line(want core.MemoryWant, override, free int) string {
	mb, why := Limit(want, override, free)
	return gb(mb) + ": " + why
}

// OutOfMemory says that what ran ("build" or "tests") was stopped at mb, and what to change. free is 0 when not known.
func OutOfMemory(what string, mb, free int) string {
	more := mb * 2
	if free > 0 {
		more = min(more, free-spare)
	}
	msg := fmt.Sprintf("The %s ran out of memory at %d MB.", what, mb)
	switch {
	case more <= mb:
		return msg + fmt.Sprintf(" This computer has only %d MB free: close other programs and run it again, or set a higher limit with `hexaship settings %s <MB>`.", free, Setting)
	case free > 0:
		return msg + fmt.Sprintf(" Raise it with `hexaship settings %s %d` (this computer has %d MB free).", Setting, more, free)
	}
	return msg + fmt.Sprintf(" Raise it with `hexaship settings %s %d`.", Setting, more)
}

func gb(mb int) string {
	return strings.TrimSuffix(strconv.FormatFloat(float64(mb)/1024, 'f', 1, 64), ".0") + " GB"
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
