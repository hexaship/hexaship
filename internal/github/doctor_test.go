package github

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergedChecks(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	d := t.TempDir()
	log := filepath.Join(d, "log")
	out := `[{"number":9,"mergedAt":"2026-01-01T00:00:00Z","statusCheckRollup":[]},{"number":8,"mergedAt":"2026-03-01T00:00:00Z","statusCheckRollup":[{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"FAILURE"},` +
		`{"__typename":"StatusContext","context":"ci/lint","state":"SUCCESS"}]},{"number":7,"mergedAt":"2026-02-01T00:00:00Z","statusCheckRollup":[]}]`
	os.WriteFile(filepath.Join(d, "out"), []byte(out), 0o600)
	os.WriteFile(filepath.Join(d, "gh"), []byte("#!/bin/sh\necho \"$*\" >>"+log+"\ncat "+filepath.Join(d, "out")+"\n"), 0o700)
	old := ghBin
	ghBin = filepath.Join(d, "gh")
	t.Cleanup(func() { ghBin = old })
	prs, err := New().MergedChecks(context.Background(), "o/n", "main", 2) // the two merged last, not opened last
	if err != nil || len(prs) != 2 || prs[0].Number != 8 || prs[1].Number != 7 || strings.Join(prs[0].Checks, ",") != "test,ci/lint" || strings.Join(prs[0].Failed, ",") != "test" || len(prs[1].Checks) != 0 {
		t.Fatalf("%v %+v", err, prs)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "pr list -R o/n --state merged --base=main --limit 30 --json number,mergedAt,statusCheckRollup") {
		t.Fatal(string(b))
	}
}
