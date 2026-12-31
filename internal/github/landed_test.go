package github

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

const landedSHA = "7aafd6a01d84b653734e22da33618c73c92bdf0e"

// fakeLanded is a fake gh that answers each read of a commit from a recorded file in a folder, and logs every call. A read
// with no file is GitHub's 404.
const fakeLanded = `#!/bin/sh
echo "$@" >> "$FAKE_LOG"
if [ "$1" = "pr" ]; then f=pr.json
else
  for a in "$@"; do p="$a"; done
  case "$p" in
    */check-runs*) f=check-runs.json ;;
    */actions/runs*) f=runs.json ;;
    */deployments/*/statuses*) id=${p#*/deployments/}; id=${id%%/*}; f=statuses-$id.json ;;
    */deployments*) f=deployments.json ;;
    */commits/*/status*) f=status.json ;;
  esac
fi
if [ -f "$FAKE_DIR/$f" ]; then cat "$FAKE_DIR/$f"; else echo "gh: Not Found (HTTP 404)" >&2; exit 1; fi
`

// landed puts a fake gh on PATH that serves the named files of testdata/landed (as the file names the script reads) and
// returns the call log.
func landed(t *testing.T, files map[string]string) string {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(fakeLanded), 0o755); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	for as, from := range files {
		b, err := os.ReadFile(filepath.Join("testdata", "landed", from))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(data, as), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(d, "log")
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_DIR", data)
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	return log
}

func byKey(seen []core.Seen) map[string]core.Seen {
	m := map[string]core.Seen{}
	for _, s := range seen {
		m[s.Kind+"/"+s.Name] = s
	}
	return m
}

func TestCommitStateRecordedWorkflowsAndChecks(t *testing.T) {
	landed(t, map[string]string{"runs.json": "runs-recorded.json", "check-runs.json": "check-runs-recorded.json",
		"deployments.json": "deployments-empty.json", "status.json": "status-empty.json"})
	seen, err := New().CommitState(context.Background(), "o/n", landedSHA)
	if err != nil {
		t.Fatal(err)
	}
	m := byKey(seen)
	// Every check run of the recorded commit belongs to one of the two workflow runs, which say it once, by their names.
	if len(seen) != 2 {
		t.Fatalf("%+v", seen)
	}
	if b := m["workflow/boxes"]; b.State != core.SeenOK {
		t.Errorf("%+v", b)
	}
	ci := m["workflow/ci"]
	if ci.State != core.SeenFailed || ci.Link != "https://github.com/hexaship/hexaship/actions/runs/52783176337" || ci.Detail != "failure" {
		t.Errorf("%+v", ci)
	}
}

func TestCommitStateKeepsChecksOfOtherApps(t *testing.T) {
	// With no workflow run listed, the recorded jobs are all there is. The cancelled one is not red: it is told at the end.
	landed(t, map[string]string{"runs.json": "runs-empty.json", "check-runs.json": "check-runs-recorded.json",
		"deployments.json": "deployments-empty.json", "status.json": "status-empty.json"})
	seen, err := New().CommitState(context.Background(), "o/n", landedSHA)
	if err != nil {
		t.Fatal(err)
	}
	m := byKey(seen)
	if len(seen) != 5 || m["check/test"].State != core.SeenOK {
		t.Fatalf("%+v", seen)
	}
	if mac := m["check/macos"]; mac.State != core.SeenCancelled || mac.Detail != "cancelled" || !strings.Contains(mac.Link, "/job/163397465885") {
		t.Errorf("%+v", mac)
	}
}

func mustRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "landed", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCommitStateDeployments(t *testing.T) {
	landed(t, map[string]string{"runs.json": "runs-empty.json", "check-runs.json": "runs-empty.json", "status.json": "status-empty.json",
		"deployments.json": "deployments-recorded-shape.json", "statuses-11.json": "statuses-11-failure.json", "statuses-12.json": "statuses-none.json"})
	seen, err := New().CommitState(context.Background(), "o/n", landedSHA)
	if err != nil {
		t.Fatal(err)
	}
	m := byKey(seen)
	if len(seen) != 2 {
		t.Fatalf("an older deployment of an environment is not read: %+v", seen)
	}
	p := m["deployment/production"]
	if p.State != core.SeenFailed || p.Link != "https://deploys.example.test/d/11/log" || !strings.HasPrefix(p.Detail, "failure: Build failed: exit 2") || strings.ContainsRune(p.Detail, 0x1b) {
		t.Errorf("%+v", p)
	}
	if s := m["deployment/staging"]; s.State != core.SeenPending || s.Detail != "no status yet" {
		t.Errorf("%+v", s)
	}
}

func TestCommitStateDeploymentSucceeded(t *testing.T) {
	landed(t, map[string]string{"runs.json": "runs-empty.json", "check-runs.json": "runs-empty.json", "status.json": "status-empty.json",
		"deployments.json": "deployments-recorded-shape.json", "statuses-11.json": "statuses-11-success.json", "statuses-12.json": "statuses-11-success.json"})
	seen, err := New().CommitState(context.Background(), "o/n", landedSHA)
	if err != nil || len(seen) != 2 || seen[0].State != core.SeenOK || seen[1].State != core.SeenOK {
		t.Fatalf("%+v %v", seen, err)
	}
}

func TestCommitStateStatuses(t *testing.T) {
	landed(t, map[string]string{"runs.json": "runs-empty.json", "check-runs.json": "runs-empty.json", "deployments.json": "deployments-empty.json",
		"status.json": "status-mixed.json"})
	seen, err := New().CommitState(context.Background(), "o/n", landedSHA)
	if err != nil {
		t.Fatal(err)
	}
	m := byKey(seen)
	if len(seen) != 3 || m["status/ci/lint"].State != core.SeenOK {
		t.Fatalf("%+v", seen)
	}
	if d := m["status/deploy/preview"]; d.State != core.SeenFailed || d.Link != "https://deploy.example.test/p/2" || d.Detail != "failure: Preview deploy failed second line" {
		t.Errorf("%+v", d)
	}
	if d := m["status/deploy/docs"]; d.State != core.SeenPending || d.Link != "" {
		t.Errorf("a link that is not http(s) is dropped: %+v", d)
	}
}

func TestCommitStateUnreadSourceIsNotGreen(t *testing.T) {
	// No deployments file: GitHub answers 404 for that one read, and it must not pass for "no deployments".
	landed(t, map[string]string{"runs.json": "runs-empty.json", "check-runs.json": "runs-empty.json", "status.json": "status-empty.json"})
	seen, err := New().CommitState(context.Background(), "o/n", landedSHA)
	if err != nil || len(seen) != 1 || seen[0].State != core.SeenUnread || seen[0].Kind != core.SeenDeployment {
		t.Fatalf("%+v %v", seen, err)
	}
}

func TestCommitStateNothingReadable(t *testing.T) {
	landed(t, nil)
	if seen, err := New().CommitState(context.Background(), "o/n", landedSHA); err == nil {
		t.Fatalf("%+v", seen)
	}
	if _, err := New().CommitState(context.Background(), "o/n", "main"); err == nil {
		t.Error("a name is not a version")
	}
	if _, err := New().CommitState(context.Background(), "o/n; rm", landedSHA); err == nil {
		t.Error("bad repo")
	}
}

func TestCommitStateOnlyReads(t *testing.T) {
	log := landed(t, map[string]string{"runs.json": "runs-recorded.json", "check-runs.json": "check-runs-recorded.json",
		"deployments.json": "deployments-recorded-shape.json", "statuses-11.json": "statuses-11-failure.json", "statuses-12.json": "statuses-none.json",
		"status.json": "status-mixed.json", "pr.json": "pr-merged.json"})
	c := New()
	if _, err := c.CommitState(context.Background(), "o/n", landedSHA); err != nil {
		t.Fatal(err)
	}
	if _, err := c.MergeCommit(context.Background(), "o/n", 7); err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(logText(log)), "\n")
	if len(calls) < 7 {
		t.Fatalf("%q", calls)
	}
	for _, line := range calls {
		args := strings.Fields(line)
		if args[0] == "pr" && args[1] == "view" {
			continue
		}
		if args[0] != "api" {
			t.Errorf("not a read: %s", line)
		}
		for _, a := range args {
			switch a {
			case "-X", "--method", "-f", "-F", "--field", "--raw-field", "--input":
				t.Errorf("a call that is not a plain GET: %s", line)
			}
		}
	}
}

func TestMergeCommit(t *testing.T) {
	landed(t, map[string]string{"pr.json": "pr-merged.json"})
	sha, err := New().MergeCommit(context.Background(), "o/n", 7)
	if err != nil || sha != landedSHA {
		t.Fatalf("%q %v", sha, err)
	}
	landed(t, nil) // gh fails
	if _, err := New().MergeCommit(context.Background(), "o/n", 7); err == nil {
		t.Error("an unreadable pull request has no merge commit")
	}
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "pr.json"), []byte(`{"mergeCommit":null}`), 0o644)
	t.Setenv("FAKE_DIR", d)
	if _, err := New().MergeCommit(context.Background(), "o/n", 7); err == nil {
		t.Error("no merge commit named")
	}
}
