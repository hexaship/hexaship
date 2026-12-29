package github

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

const redRollup = `"statusCheckRollup":[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"},`

// The checks are read again right before the merge: green at the first look and red by then does not merge.
func TestMergeReadsTheChecksAgainBeforeMerging(t *testing.T) {
	log, pr := fake(t, prJSON("abc1234", "OPEN"))
	appInUse(t)
	red := filepath.Join(filepath.Dir(pr), "red.json")
	os.WriteFile(red, []byte(strings.Replace(prJSON("abc1234", "OPEN"), `"statusCheckRollup":[`, redRollup, 1)), 0o644)
	t.Setenv("FAKE_PR_THEN", red)
	err := New().Merge(context.Background(), "o/n", 7, "abc1234", "A change")
	if !errors.Is(err, core.ErrChecksFailed) || strings.Contains(logText(log), "pr merge") {
		t.Fatalf("%v\n%s", err, logText(log))
	}
}

func TestChecksCountsRunningAndNamesFailed(t *testing.T) {
	_, pr := fake(t, prJSON("abc1234", "OPEN"))
	rollup := `"statusCheckRollup":[{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"FAILURE"},` +
		`{"__typename":"CheckRun","name":"build","status":"IN_PROGRESS"},{"__typename":"StatusContext","context":"ci/deploy","state":"ERROR"},` +
		`{"__typename":"StatusContext","context":"ci/lint","state":"PENDING"},`
	os.WriteFile(pr, []byte(strings.Replace(prJSON("abc1234", "OPEN"), `"statusCheckRollup":[`, rollup, 1)), 0o644)
	c, err := New().Checks(context.Background(), "o/n", 7)
	if err != nil || c.Head != "abc1234" || c.Running != 2 || strings.Join(c.Failed, ",") != "test,ci/deploy" {
		t.Fatalf("%v %+v", err, c)
	}
}

// An empty list is told apart from a passing one, and so is a repo with workflows.
func TestAnEmptyRollupAndWorkflows(t *testing.T) {
	log, pr := fake(t, prJSON("abc1234", "OPEN"))
	full := prJSON("abc1234", "OPEN")
	empty := full[:strings.Index(full, `"statusCheckRollup":`)] + `"statusCheckRollup":[]}`
	os.WriteFile(pr, []byte(empty), 0o644)
	c, err := New().Checks(context.Background(), "o/n", 7)
	if err != nil || c.Total != 0 || c.Running != 0 || len(c.Failed) != 0 {
		t.Fatalf("%v %+v", err, c)
	}
	os.WriteFile(pr, []byte(full), 0o644)
	if c, err := New().Checks(context.Background(), "o/n", 7); err != nil || c.Total != 2 {
		t.Fatalf("%v %+v", err, c)
	}
	// The fake gh prints nothing for this call: a folder with no workflow file.
	if has, err := New().HasWorkflows(context.Background(), "o/n", "abc1234"); err != nil || has {
		t.Fatal(has, err)
	}
	if !strings.Contains(logText(log), "api repos/o/n/contents/.github/workflows?ref=abc1234") {
		t.Fatal(logText(log))
	}
}

// A new commit between the first read and the checks' read is the moved error, not "checks running".
func TestMergeSaysMovedWhenACommitArrivesBetweenReads(t *testing.T) {
	log, pr := fake(t, prJSON("abc1234", "OPEN"))
	appInUse(t)
	later := filepath.Join(filepath.Dir(pr), "later.json")
	os.WriteFile(later, []byte(prJSON("def5678", "OPEN")), 0o644)
	t.Setenv("FAKE_PR_THEN", later)
	err := New().Merge(context.Background(), "o/n", 7, "abc1234", "A change")
	if !errors.Is(err, core.ErrMoved) || errors.Is(err, core.ErrChecksPending) || strings.Contains(logText(log), "pr merge") {
		t.Fatalf("%v\n%s", err, logText(log))
	}
}

// gh pages through the checks itself: a pull request with 150 of them has 150, and all green passes.
func TestManyGreenChecksCountAndPass(t *testing.T) {
	full := prJSON("abc1234", "OPEN")
	green := `{"__typename":"CheckRun","status":"COMPLETED","conclusion":"SUCCESS"}`
	many := full[:strings.Index(full, `"statusCheckRollup":`)] + `"statusCheckRollup":[` + strings.Repeat(green+",", 149) + green + `]}`
	log, pr := fake(t, many)
	appInUse(t)
	os.WriteFile(pr, []byte(many), 0o644)
	after := filepath.Join(filepath.Dir(pr), "after.json")
	os.WriteFile(after, []byte(strings.Replace(many, `"state":"OPEN"`, `"state":"MERGED"`, 1)), 0o644)
	t.Setenv("FAKE_AFTER", after)
	ctx := context.Background()
	if p, err := New().PR(ctx, "o/n", 7); err != nil || !p.ChecksPassing || p.ChecksFailed {
		t.Errorf("PR: %v %+v", err, p)
	}
	if c, err := New().Checks(ctx, "o/n", 7); err != nil || c.Total != 150 || c.Running != 0 || len(c.Failed) != 0 {
		t.Errorf("Checks: %v %+v", err, c)
	}
	if err := New().Merge(ctx, "o/n", 7, "abc1234", "A change"); err != nil || !strings.Contains(logText(log), "pr merge") {
		t.Errorf("Merge: %v\n%s", err, logText(log))
	}
}
