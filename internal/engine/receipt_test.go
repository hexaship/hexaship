package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
)

// The done-when case of the receipt, on real git: the builder deletes the test that fails, the checks then pass, and
// "Approve for me" still leaves it to the person.
func TestADeletedFailingTestIsOnTheReceiptAndNotApprovedForYou(t *testing.T) {
	r := newReal(t)
	switchOn(t, r.H)
	save(t, strict)
	// The receipt names the models the runs were told to use, not what settings say when it is written.
	if err := core.SaveSettings(nil, map[string]string{"claude": "settings-model"}); err != nil {
		t.Fatal(err)
	}
	r.commit("page_test.go", "package page\n\nimport \"testing\"\n\nfunc TestPageIsGood(t *testing.T) { t.Fatal(\"it is not\") }\n")
	git(t, r.repo, "pull", "-q")
	r.alsoDoes = func(dir string) {
		if err := os.Remove(filepath.Join(dir, "page_test.go")); err != nil {
			t.Error(err)
		}
	}
	j := r.start()
	want(t, j, core.NeedsYou, core.NeedApproval)
	if len(r.GH.Merged) != 0 || !strings.Contains(j.Reason, "Approve for me left this to you: 1 test was deleted.") {
		t.Fatal(j.Reason, r.GH.Merged)
	}
	evs, _ := r.Store.Events(context.Background(), j.ID)
	rc := engine.ReceiptOf(evs, j.Head)
	if rc == nil {
		t.Fatal("no receipt")
	}
	for _, w := range []string{"PASS  the repo's own tests", "Deleted test: page_test.go: TestPageIsGood",
		"Removed test file: page_test.go", "Not eligible for Approve for me", "Builder: claude (run-builder-model)",
		"(run-reviewer-model)", "PASS  the review", "outside a box): git checkout " + j.Head + " && grep -q GOOD page.txt"} {
		if !strings.Contains(rc.Text(), w) {
			t.Errorf("no %q in\n%s", w, rc.Text())
		}
	}
	if strings.Contains(rc.Text(), "settings-model") {
		t.Error(rc.Text())
	}
	if !strings.Contains(r.GH.Body, "## Test delta") || !strings.Contains(r.GH.Body, `Deleted test: page\_test.go: TestPageIsGood`) {
		t.Error(r.GH.Body)
	}
	t.Log("\n" + rc.Text())
}

func TestAChangedTestScriptCountsAsPipeline(t *testing.T) {
	r := newReal(t)
	save(t, strict)
	r.commit("Makefile", "test:\n\tgo test ./...\n")
	git(t, r.repo, "pull", "-q")
	r.alsoDoes = func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("test:\n\ttrue\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
	j := r.start()
	want(t, j, core.NeedsYou, core.NeedPush) // a Makefile is pipeline: the push is asked about first
	if _, err := r.Eng.ApproveVia(context.Background(), j.ID, j.Head, core.ViaTerminal, "push it"); err != nil {
		t.Fatal(err)
	}
	j = r.advance(j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	evs, _ := r.Store.Events(context.Background(), j.ID)
	rc := engine.ReceiptOf(evs, j.Head)
	if rc == nil || len(rc.Delta.Script) != 1 || !strings.Contains(strings.Join(j.Plan.Touches, " "), "pipeline") || j.Plan.Risk != "high" {
		t.Fatalf("%+v %v %s", rc, j.Plan.Touches, j.Plan.Risk)
	}
}

// The command to run by hand says it runs the change's code outside a box, and gives the build a fresh private folder.
func TestReRunByHandSaysWhereItRuns(t *testing.T) {
	r := newReal(t)
	save(t, `{"build":"mkdir -p {out} && cp page.txt {out}/","start":"","test":"grep -q GOOD {out}/page.txt","env":{}}`)
	j := r.start() // the test rig's checks do not run the build, so this one fails: a failed check has a receipt too
	evs, _ := r.Store.Events(context.Background(), j.ID)
	rc := engine.ReceiptOf(evs, j.Head)
	if rc == nil {
		t.Fatal("no receipt")
	}
	byHand := rc.ReRun[len(rc.ReRun)-1]
	if !strings.Contains(byHand, "on your computer, outside a box") || strings.Contains(byHand, "/tmp") ||
		!strings.Contains(byHand, `out=$(mktemp -d) && mkdir -p "$out" && cp page.txt "$out"/ && grep -q GOOD "$out"/page.txt`) {
		t.Error(byHand)
	}
}

// A test command that moved to a script: the change empties the script, the checks pass, and the job still waits for the person.
func TestAChangedScriptTheTestCommandRunsIsPipeline(t *testing.T) {
	r := newReal(t)
	switchOn(t, r.H)
	save(t, `{"build":"","start":"","test":"sh ./test.sh","env":{}}`)
	r.commit("test.sh", "grep -q GOOD page.txt && grep -q nothing-here page.txt\n")
	git(t, r.repo, "pull", "-q")
	r.alsoDoes = func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "test.sh"), []byte("exit 0\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
	j := r.start()
	want(t, j, core.NeedsYou, core.NeedApproval)
	evs, _ := r.Store.Events(context.Background(), j.ID)
	rc := engine.ReceiptOf(evs, j.Head)
	if rc == nil || len(rc.Delta.Script) != 1 || !strings.Contains(rc.Delta.Script[0], "test.sh, which the test command runs, changed") ||
		len(r.GH.Merged) != 0 || !strings.Contains(j.Reason, "the test command changed") {
		t.Fatalf("%+v %s %v", rc, j.Reason, r.GH.Merged)
	}
}

// The test command runs make and the Makefile includes test.make: emptying the target there is a change to the test command.
func TestAMakefileIncludeIsPartOfTheTestCommand(t *testing.T) {
	r := newReal(t)
	switchOn(t, r.H)
	save(t, `{"build":"","start":"","test":"make check","env":{}}`)
	r.commit("Makefile", "include test.make\n")
	r.commit("test.make", "check:\n\tgrep -q GOOD page.txt\n")
	git(t, r.repo, "pull", "-q")
	r.alsoDoes = func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "test.make"), []byte("check:\n\ttrue\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
	j := r.start()
	evs, _ := r.Store.Events(context.Background(), j.ID)
	rc := engine.ReceiptOf(evs, j.Head)
	if rc == nil || len(rc.Delta.Script) != 1 || !strings.Contains(rc.Delta.Script[0], "test.make") || len(r.GH.Merged) != 0 {
		t.Fatalf("%+v %s %v", rc, j.Reason, r.GH.Merged)
	}
}
