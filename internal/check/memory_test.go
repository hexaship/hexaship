package check

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
)

// stubReady lets a whole run start without podman: it answers yes to whether boxes can be made.
func stubReady(t *testing.T) {
	t.Helper()
	old := image
	image = "stub"
	t.Cleanup(func() { image = old })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "podman"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// stub stands in for podman: start ends with code, inspect answers oom. It keeps what create and inspect were asked.
func stub(t *testing.T, code int, oom string) (asked func() string) {
	t.Helper()
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	dir := t.TempDir()
	rec := filepath.Join(dir, "asked")
	sh := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\ncreate|inspect) echo \"$@\" >> %s;;\nesac\ncase \"$1\" in\nstart) exit %d;;\ninspect) echo %s;;\nesac\nexit 0\n", rec, code, oom)
	if err := os.WriteFile(filepath.Join(dir, "podman"), []byte(sh), 0o755); err != nil {
		t.Fatal(err)
	}
	old := box.Podman
	box.Podman = filepath.Join(dir, "podman")
	t.Cleanup(func() { box.Podman = old })
	return func() string { b, _ := os.ReadFile(rec); return string(b) }
}

func stageOnce(t *testing.T) (*runner, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	r := &runner{dir: t.TempDir(), src: t.TempDir(), out: t.TempDir(), vol: "hx-test-check", w: &out, memory: 4096, free: 14000}
	r.stage(context.Background(), "build", &r.res.Build, "make")
	return r, &out
}

func TestTheStageLogSaysWhichNodeRan(t *testing.T) {
	stub(t, 0, "false")
	r := &runner{dir: t.TempDir(), src: t.TempDir(), out: t.TempDir(), vol: "hx-test-check", w: &bytes.Buffer{}, memory: 4096,
		nodeNote: "Node: asked 22.12.0, used 22.23.3: same major (.nvmrc)"}
	r.stage(context.Background(), "tests", &r.res.Tests, "make test")
	if b, _ := os.ReadFile(filepath.Join(r.dir, "tests.log")); string(b) != r.nodeNote+"\n" || r.res.Tests != "passed" {
		t.Fatalf("%q %+v", b, r.res)
	}
}

func TestAStageKilledForLackOfMemorySaysSo(t *testing.T) {
	const want = "The build ran out of memory at 4096 MB. Raise it with `hexaship settings check.memory_mb 8192` (this computer has 14000 MB free)."
	for name, c := range map[string]struct {
		code int
		oom  string
		said bool
	}{
		"killed":                   {137, "true", true},
		"a part of it killed":      {1, "true", true},
		"an ordinary failure":      {1, "false", false},
		"passed with a child lost": {0, "true", false},
	} {
		t.Run(name, func(t *testing.T) {
			asked := stub(t, c.code, c.oom)
			r, out := stageOnce(t)
			if c.said != (r.res.OutOfMemory == want) || c.said != strings.Contains(out.String(), "FAIL  build: "+want) {
				t.Fatalf("%+v\n%s", r.res, out)
			}
			// The box has the limit, is kept for the question and is the one asked about.
			made, _, _ := strings.Cut(asked(), "\n")
			if !strings.Contains(made, "--memory 4096m") || strings.Contains(made, " --rm ") {
				t.Fatal(made)
			}
			_, after, _ := strings.Cut(made, "--name ")
			box, _, _ := strings.Cut(after, " ")
			if c.code != 0 && !strings.Contains(asked(), "inspect --format {{.State.OOMKilled}} "+box) {
				t.Fatal(asked())
			}
		})
	}
}

// 137 without podman saying so is something killed for an unknown reason: an ordinary failure, with a hint.
func TestKilledWithoutOOMIsAnOrdinaryFailure(t *testing.T) {
	stub(t, 137, "false")
	r, out := stageOnce(t)
	if r.res.OutOfMemory != "" || r.res.Build != "failed" || r.res.Failed != 1 ||
		!strings.Contains(out.String(), "FAIL  build: The build was killed (exit 137). If this was memory, raise it with `hexaship settings check.memory_mb <MB>`.") {
		t.Fatalf("%+v\n%s", r.res, out)
	}
}
