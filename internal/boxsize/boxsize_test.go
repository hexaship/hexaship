package boxsize

import (
	"fmt"
	"testing"
	"testing/fstest"

	"github.com/hexaship/hexaship/internal/core"
)

// tree is a repository with these files, each empty unless it is given a body, and filler more.
func tree(filler int, files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, body := range files {
		m[name] = &fstest.MapFile{Data: []byte(body)}
	}
	for i := range filler {
		m[fmt.Sprintf("src/%d.txt", i)] = &fstest.MapFile{}
	}
	return m
}

func TestPropose(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		extra int
		want  core.MemoryWant
	}{
		{"nothing known", map[string]string{"README.md": ""}, 0, core.MemoryWant{}},
		{"go", map[string]string{"go.mod": ""}, 0, core.MemoryWant{MB: 4096, What: "Go, 1 file"}},
		{"node", map[string]string{"package.json": `{}`}, 0, core.MemoryWant{MB: 4096, What: "Node, 1 file"}},
		{"a vite app", map[string]string{"package.json": `{"devDependencies":{"vite":"^7"}}`, "pnpm-lock.yaml": ""}, 0,
			core.MemoryWant{MB: 6144, What: "pnpm project with vite, 2 files"}},
		{"a pnpm monorepo with turbo", map[string]string{"package.json": `{}`, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "", "turbo.json": "",
			"apps/web/package.json": `{"dependencies":{"next":"16"}}`}, 2395,
			core.MemoryWant{MB: 6144, What: "pnpm monorepo with turbo and Next.js, 2,400 files"}},
		{"a plain monorepo", map[string]string{"package.json": `{"workspaces":["a"]}`, "yarn.lock": ""}, 0, core.MemoryWant{MB: 4096, What: "yarn monorepo, 2 files"}},
		{"rust", map[string]string{"Cargo.toml": ""}, 0, core.MemoryWant{MB: 6144, What: "Rust, 1 file"}},
		{"java", map[string]string{"build.gradle.kts": ""}, 0, core.MemoryWant{MB: 6144, What: "Java, 1 file"}},
		{"the hungriest decides", map[string]string{"go.mod": "", "web/package.json": `{"dependencies":{"next":"16"}}`}, 0, core.MemoryWant{MB: 6144, What: "Node with Next.js, 2 files"}},
		{"a big one", map[string]string{"go.mod": ""}, 6000, core.MemoryWant{MB: 5120, What: "Go, 6,001 files"}},
		{"a huge one", map[string]string{"go.mod": ""}, 25000, core.MemoryWant{MB: 6144, What: "Go, 25,001 files"}},
		{"test data is not the app", map[string]string{"go.mod": "", "testdata/x/package.json": `{}`, "examples/next.config.js": ""}, 0,
			core.MemoryWant{MB: 4096, What: "Go, 3 files"}},
	} {
		if got := Propose(tree(c.extra, c.files)); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestLimit(t *testing.T) {
	big := core.MemoryWant{MB: 6144, What: "Rust, 1 file"}
	for _, c := range []struct {
		name           string
		want           core.MemoryWant
		override, free int
		mb             int
		line           string
	}{
		{"room for it", big, 0, 14336, 6144, "6 GB: Rust, 1 file; 14 GB free"},
		{"free not known", big, 0, 0, 6144, "6 GB: Rust, 1 file"},
		{"nothing known", core.MemoryWant{}, 0, 0, 4096, "4 GB: the usual"},
		{"lowered to leave 1 GB", big, 0, 5120, 4096, "4 GB: Rust, 1 file; lowered from 6 GB to fit; 5 GB free"},
		{"never below 4 GB", big, 0, 2560, 4096, "4 GB: Rust, 1 file; lowered from 6 GB to fit; 2.5 GB free"},
		{"4 GB however little is free", core.MemoryWant{MB: 4096, What: "Go, 1 file"}, 0, 1024, 4096, "4 GB: Go, 1 file; 1 GB free"},
		{"nothing known, little free", core.MemoryWant{}, 0, 1024, 4096, "4 GB: the usual; 1 GB free"},
		{"the person's number wins", big, 12288, 5120, 12288, "12 GB: set by you, check.memory_mb; 5 GB free"},
		{"even a small one", big, 1024, 14336, 1024, "1 GB: set by you, check.memory_mb; 14 GB free"},
	} {
		if mb, _ := Limit(c.want, c.override, c.free); mb != c.mb {
			t.Errorf("%s: %d MB, want %d", c.name, mb, c.mb)
		}
		if line := Line(c.want, c.override, c.free); line != c.line {
			t.Errorf("%s: %q, want %q", c.name, line, c.line)
		}
	}
}

func TestOutOfMemory(t *testing.T) {
	for _, c := range []struct {
		mb, free int
		want     string
	}{
		{4096, 14000, "The build ran out of memory at 4096 MB. Raise it with `hexaship settings check.memory_mb 8192` (this computer has 14000 MB free)."},
		{4096, 7000, "The build ran out of memory at 4096 MB. Raise it with `hexaship settings check.memory_mb 5976` (this computer has 7000 MB free)."},
		{4096, 0, "The build ran out of memory at 4096 MB. Raise it with `hexaship settings check.memory_mb 8192`."},
		{4096, 4500, "The build ran out of memory at 4096 MB. This computer has only 4500 MB free: close other programs and run it again, or set a higher limit with `hexaship settings check.memory_mb <MB>`."},
	} {
		if got := OutOfMemory("build", c.mb, c.free); got != c.want {
			t.Errorf("%d, %d free: %q", c.mb, c.free, got)
		}
	}
}
