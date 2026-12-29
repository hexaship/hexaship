package incoming_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
	"github.com/hexaship/hexaship/internal/receipt"
)

// A version that only deletes a test is told so on the receipt, though every check passes.
func TestCheckSaysADeletedTestFromRealGit(t *testing.T) {
	r, _ := checkRig(t, checkout{branch: "fix", head: sha(1)})
	dir := filepath.Join(core.Home(), "incoming", "o_n.git") // where Git keeps the versions it fetched for o/n
	run := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "--git-dir=" + dir}, args...)...)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	run("init", "-q", "--bare", dir)
	commit := func(parent string, files map[string]string) string {
		work := t.TempDir()
		idx := filepath.Join(work, "index")
		for name, body := range files {
			os.WriteFile(filepath.Join(work, name), []byte(body), 0o644)
			c := exec.Command("git", "--git-dir="+dir, "hash-object", "-w", filepath.Join(work, name))
			blob, err := c.Output()
			if err != nil {
				t.Fatal(err)
			}
			c = exec.Command("git", "--git-dir="+dir, "update-index", "--add", "--cacheinfo", "100644,"+strings.TrimSpace(string(blob))+","+name)
			c.Env = append(os.Environ(), "GIT_INDEX_FILE="+idx)
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
		}
		c := exec.Command("git", "--git-dir="+dir, "write-tree")
		c.Env = append(os.Environ(), "GIT_INDEX_FILE="+idx)
		tree, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"commit-tree", strings.TrimSpace(string(tree)), "-m", "x"}
		if parent != "" {
			args = append(args, "-p", parent)
		}
		return run(args...)
	}
	base := commit("", map[string]string{
		"go.mod":       "module x\n",
		"page.go":      "package x\n",
		"page_test.go": "package x\n\nimport \"testing\"\n\nfunc TestHealthPage(t *testing.T) { t.Fatal(\"broken\") }\n",
	})
	head := commit(base, map[string]string{"go.mod": "module x\n", "page.go": "package x\n"})

	d := incoming.Git{}.TestDelta(ctx, "o/n", base, head, "go test ./...")
	if len(d.Deleted) != 1 || d.Deleted[0] != "page_test.go: TestHealthPage" || d.Unknown != "" {
		t.Fatalf("%+v", d)
	}
	// An unknown version is said so, never read as no change.
	if d := (incoming.Git{}).TestDelta(ctx, "o/n", base, strings.Repeat("0", 40), "go test ./..."); d.Unknown == "" {
		t.Fatalf("%+v", d)
	}

	// Main moved on after the branch point, adding a test the branch never saw: that is not the branch's doing.
	main2 := commit(base, map[string]string{
		"go.mod": "module x\n", "page.go": "package x\n",
		"page_test.go":  "package x\n\nimport \"testing\"\n\nfunc TestHealthPage(t *testing.T) { t.Fatal(\"broken\") }\n",
		"fresh_test.go": "package x\n\nimport \"testing\"\n\nfunc TestFresh(t *testing.T) {}\n",
	})
	behind := incoming.Git{}.TestDelta(ctx, "o/n", main2, head, "go test ./...")
	if len(behind.Deleted) != 1 || behind.Deleted[0] != "page_test.go: TestHealthPage" || len(behind.Removed) != 1 || len(behind.Added) != 0 || behind.Unknown != "" {
		t.Fatalf("%+v", behind)
	}

	// The same through the whole check: nothing failed, and the deletion is still on the receipt, for a person.
	r.w.Source = realDelta{r.src, base, head}
	r.src.ch.Files = []string{"page_test.go"}
	r.src.ch.Subjects = []string{"Remove a test"}
	got, err := r.w.Check(ctx, ".", incoming.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Passed || !strings.Contains(strings.Join(got.TestDelta, "\n"), "Deleted test: page_test.go: TestHealthPage") ||
		!strings.Contains(strings.Join(got.Person, "\n"), "1 test was deleted") || !strings.Contains(got.Result, "only a person can judge") {
		t.Fatalf("%+v", got)
	}
}

// realDelta reads the test delta from the real git folder, for the commits made there, and the rest from the rig's fake.
type realDelta struct {
	*src
	base, head string
}

func (d realDelta) TestDelta(ctx context.Context, remote, _, _, test string) receipt.Delta {
	return incoming.Git{}.TestDelta(ctx, remote, d.base, d.head, test)
}

// A verdict from before the test delta is tested again, so no deleted test slips through on it.
func TestAVerdictFromBeforeTheTestDeltaIsTestedAgain(t *testing.T) {
	r := newRig(t)
	r.open(1, "ann")
	r.once()
	if r.tester.calls != 1 {
		t.Fatalf("tested %d times", r.tester.calls)
	}
	r.once() // a verdict with a delta stands
	if r.tester.calls != 1 {
		t.Fatalf("tested again: %d", r.tester.calls)
	}
	v := r.verdict(1)
	v.TestDelta, v.TestsNotCompared, v.CheckVersion = nil, "", 0
	v.At = v.At.Add(time.Second)
	if err := r.store.SaveVerdict(ctx, v); err != nil {
		t.Fatal(err)
	}
	r.once()
	if r.tester.calls != 2 || len(r.verdict(1).TestDelta) == 0 {
		t.Fatalf("tested %d times, %+v", r.tester.calls, r.verdict(1))
	}
}
