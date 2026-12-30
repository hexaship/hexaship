package check

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
)

// The question names the host, what tried to reach it, what a yes means and how to say it.
func TestTheQuestionAboutABlockedHost(t *testing.T) {
	out := &bytes.Buffer{}
	r := &runner{w: out}
	r.blocked("build", "pnpm install", []box.Blocked{{Host: "files.acme.dev", Method: "GET", Path: "/a.tgz"}})
	r.blocked("tests", "pnpm test", []box.Blocked{{Host: "files.acme.dev"}})
	if len(r.res.BlockedHosts) != 1 || !strings.Contains(out.String(), "BLOCKED  files.acme.dev") {
		t.Fatalf("%+v %s", r.res.BlockedHosts, out)
	}
	q := Question("acme/app", r.res.BlockedHosts)
	for _, want := range []string{"files.acme.dev", "`pnpm install` in the build step, GET `/a.tgz`", "Nothing was downloaded",
		"for acme/app only", "`hexaship allow-host files.acme.dev`", "dashboard", "no headers, no query, no body",
		"Anyone who can change the repository's build", "A yes may not be enough", "http://127.0.0.1:3128/_host/files.acme.dev/",
		"on the default branch (or this computer's settings)", "an edit in the change is ignored", "still fails"} {
		if !strings.Contains(q, want) {
			t.Errorf("the question lacks %q: %s", want, q)
		}
	}
}

// Which repo's hosts the boxes get is written by the host beside the check, never taken from a file of the change.
func TestPrepareKeepsTheRepo(t *testing.T) {
	dir := t.TempDir()
	for _, repo := range []string{"acme/app", ""} {
		if _, err := Prepare(dir, core.Profile{Test: "true", Repo: repo}, nil, "hexaship", core.Needs{}); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, repoName)); err != nil || string(b) != repo {
			t.Errorf("%q: %q %v", repo, b, err)
		}
	}
}
