package check

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/runtimes"
)

// What a check needs is what it was prepared with, from the main branch: a file in the change's own folder says nothing.
func TestNeedsAreThoseOfTheMainBranch(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	needs := ReadNeeds(fstest.MapFS{".nvmrc": &fstest.MapFile{Data: []byte("26\n")}})
	dir, change := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(change, ".nvmrc"), []byte("22\n"), 0o600)
	if _, err := Prepare(dir, core.Profile{Build: "true", Test: "true"}, json.RawMessage(`{"scenarios":[{"name":"opens","steps":[]}]}`), "x", needs); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "needs.json"))
	var got core.Needs
	if json.Unmarshal(b, &got) != nil || got.Node != (core.NodeWant{Version: "26", From: ".nvmrc"}) {
		t.Fatalf("%s", b)
	}
}

func TestNoNodeForTheRepositoryStopsEveryCheck(t *testing.T) {
	var out bytes.Buffer
	r := &runner{w: &out, prof: core.Profile{Build: "b", Test: "t"}, needs: core.Needs{Node: core.NodeWant{Version: "26", From: ".nvmrc"}}}
	err := r.useNode(context.Background())
	if err == nil {
		t.Fatal("went on without it")
	}
	r.stopAll(err.Error(), []step{{Name: "opens"}})
	if r.code() != 2 || r.res.Build != "not_tested" || r.res.Tests != "not_tested" || r.res.NotTested != 3 || len(r.res.Scenarios) != 1 {
		t.Fatalf("%+v", r.res)
	}
	if !strings.Contains(out.String(), "NOT TESTED  build: This repository asks for Node 26 (.nvmrc)") {
		t.Fatal(out.String())
	}
}

func TestBoxesFindADownloadedNodeFirst(t *testing.T) {
	r := &runner{}
	mounts, cmd := r.withNode([]box.Mount{}, "npm test")
	if len(mounts) != 0 || cmd != "npm test" {
		t.Fatal(mounts, cmd)
	}
	r.node = "/home/x/.hexaship/runtimes/node"
	mounts, cmd = r.withNode([]box.Mount{}, "npm test")
	if len(mounts) != 1 || mounts[0] != (box.Mount{Host: r.node, Path: runtimes.Path}) || cmd != "PATH=/opt/hexaship-node/bin:$PATH; export PATH\nnpm test" {
		t.Fatal(mounts, cmd)
	}
}
