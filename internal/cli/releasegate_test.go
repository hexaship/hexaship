package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
)

// The release gate reads `show --json` with scripts/release-gate-job.jq. This runs that file on what the command prints, so a
// renamed field fails here and not on the day of a release.
func TestReleaseGateReadsShow(t *testing.T) {
	jq, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("jq is not installed")
	}
	// problems runs a job to where it waits for a yes, and returns what the gate would say is missing.
	problems := func(t *testing.T, reviewer, review, build string) string {
		r := newRig(t)
		r.h.Gate.On = func(_ context.Context, req core.GateRequest, _ func(string)) (core.GateResult, error) {
			b, _ := json.Marshal(check.Result{Head: "head1ab", Build: build, Tests: "passed"})
			if err := os.WriteFile(filepath.Join(filepath.Dir(req.CheckCmd), "result.json"), b, 0o600); err != nil {
				return core.GateResult{}, err
			}
			return core.GateResult{Passed: true, Head: "head1ab", PR: 7, PRURL: "https://github.com/acme/app/pull/7",
				Reviewer: reviewer, Review: review}, nil
		}
		r.code(3, "build", "add the thing", "--with", "claude", "--wait", "--json")
		var built struct{ ID string }
		if err := json.Unmarshal(r.out.Bytes(), &built); err != nil || built.ID == "" {
			t.Fatalf("build --wait --json: %v: %s", err, r.out)
		}
		r.h.GH.Store, r.h.GH.JobID = r.h.Store, built.ID
		r.code(0, "show", built.ID, "--json")
		cmd := exec.Command(jq, "-r", "--arg", "tool", "claude", "-f", "../../scripts/release-gate-job.jq")
		cmd.Stdin = bytes.NewReader(r.out.Bytes())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("jq: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	for _, c := range []struct{ name, reviewer, review, build, want string }{
		{"passed", "codex (its own default model)", "passed", "passed", ""},
		{"same tool, another model", "claude (another-model)", "passed", "passed", ""},
		{"reviewed its own work", "claude (its own default model)", "passed", "passed",
			"the reviewer is the builder, claude (its own default model)"},
		{"no review", "", "", "passed", "the review did not pass (none ran)\nno reviewer is named"},
		{"no build step", "codex (its own default model)", "passed", "none", "the build did not pass"},
		{"build not run", "codex (its own default model)", "passed", "not_tested", "the build did not pass\na check that is set up did not run"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := problems(t, c.reviewer, c.review, c.build); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
