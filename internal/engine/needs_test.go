package engine_test

import (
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
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	node := core.NodeWant{Version: "24", From: ".nvmrc"}
	if len(h.Check.Needs) != 1 || h.Check.Needs[0].Node != node {
		t.Fatalf("%+v", h.Check.Needs)
	}
	if got := runtimes.Noted(j.WorkDir); got != node {
		t.Fatalf("the builder's note: %+v", got)
	}
}
