package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/runtimes"
)

// The Node a job's boxes get is the main branch's, whatever the job's own copy says.
func TestChecksAndBuilderGetTheMainBranchsNode(t *testing.T) {
	h := enginetest.New(t)
	h.Work.ExportFn = func(dir string) error {
		return os.WriteFile(filepath.Join(dir, ".nvmrc"), []byte("24\n"), 0o600)
	}
	// The builder pins another version in the job's own copy.
	h.Agents.On = func(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
		if !r.ReadOnly {
			if err := os.MkdirAll(r.Dir, 0o700); err != nil {
				return core.AgentResult{}, err
			}
			if err := os.WriteFile(filepath.Join(r.Dir, ".nvmrc"), []byte("26\n"), 0o600); err != nil {
				return core.AgentResult{}, err
			}
		}
		return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
	}
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if b, err := os.ReadFile(filepath.Join(j.WorkDir, ".nvmrc")); err != nil || string(b) != "26\n" {
		t.Fatalf("the job's copy does not differ from main: %q %v", b, err)
	}
	node := core.NodeWant{Version: "24", From: ".nvmrc"}
	if len(h.Check.Needs) != 1 || h.Check.Needs[0].Node != node {
		t.Fatalf("%+v", h.Check.Needs)
	}
	if got := runtimes.Noted(j.WorkDir); got != node {
		t.Fatalf("the builder's note: %+v", got)
	}
}
