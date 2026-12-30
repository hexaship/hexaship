package engine_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

// The main branch of a repo with rules on its pull requests, as the host exports it.
func ruledMain(dir string) error {
	files := map[string]string{
		".github/workflows/policy.yml": "# A PR that changes a path listed in PROTECTED needs a line\n#   Approved-by: @owner <head-sha>\n# in its body.\n" +
			"name: policy\non:\n  pull_request_target:\njobs:\n  policy:\n    steps:\n      - run: node ci/checks/cli.ts intent\n",
		"ci/checks/cli.ts":    "// CLI\n",
		"ci/checks/intent.ts": "// The PR body names it on a line of its own:\n//   Intent: docs/intents/<ticket>-<slug>.md\n",
		"ci/checks/docs.ts":   "// unless the PR body says (outside any HTML comment)\n//   Docs-unchanged: <head-sha> <reason>\n",
		"PROTECTED":           "**/app.config.*   @maintainer\n.github/**   @maintainer\n",
	}
	for p, c := range files {
		f := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(f, []byte(c), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func isLinesAsk(r core.AgentRequest) bool {
	return r.ReadOnly && strings.Contains(r.Prompt, "lines this repo's checks read from the pull request description")
}

// A job on such a repo needed three hand edits of its description: an Intent line, a Docs-unchanged line after
// the docs check failed, and the owner's Approved-by. Now Hexaship writes the first two (the second from the failed check's own
// error) and lists the third for the person without ever writing it.
func TestRepoRulesFollowed(t *testing.T) {
	h := enginetest.New(t)
	h.Eng.RulesPoll, h.Eng.RulesSettle, h.Eng.RulesWait = 5*time.Millisecond, time.Millisecond, 10*time.Second
	h.Work.ExportFn = ruledMain
	h.Work.Files = []string{"app.config.js", "docs/intents/007-export-button.md", "src/screens/settings/Settings.tsx"}
	h.GH.Files = h.Work.Files
	h.GH.Body = "Checked by Hexaship\n"
	h.GH.Required = []string{"policy", "build"}
	h.GH.NotPassing, h.GH.Failed, h.GH.FailedNames = true, true, []string{"policy"}
	h.GH.CheckText = map[string]string{"policy": `##[error]Docs gate: docs/README.md maps src/screens/** and no doc changed. Update a doc, or add the line "Docs-unchanged: head1ab <reason>" to the PR body`}
	var mu sync.Mutex
	var bodies []string
	h.GH.OnSetPR = func() {
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, "set")
	}
	var asks []core.AgentRequest
	h.Agents.On = func(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
		if !isLinesAsk(r) {
			return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
		}
		mu.Lock()
		asks = append(asks, r)
		n := len(asks)
		mu.Unlock()
		switch {
		case n == 1: // tries to write the owner's line: refused, asked again
			return core.AgentResult{Text: `{"lines":[{"key":"Intent","value":"docs/intents/007-export-button.md"},{"key":"Approved-by","value":"x {head}"}]}`}, nil
		case strings.Contains(r.Prompt, "Docs gate"):
			h.GH.NotPassing = false // the edit makes the check pass
			return core.AgentResult{Text: `{"lines":[{"key":"Intent","value":"docs/intents/007-export-button.md"},{"key":"Docs-unchanged","value":"{head12} footer text only"}]}`}, nil
		}
		return core.AgentResult{Text: `{"lines":[{"key":"Intent","value":"docs/intents/007-export-button.md"}]}`}, nil
	}
	j := ready(t, h)
	body := h.GH.Body
	if strings.Contains(body, "Approved-by") {
		t.Fatalf("Hexaship wrote an owner's line:\n%s", body)
	}
	for _, w := range []string{"Checked by Hexaship", "Intent: docs/intents/007-export-button.md\n", "Docs-unchanged: head1ab footer text only\n"} {
		if !strings.Contains(body, w) {
			t.Fatalf("missing %q in\n%s", w, body)
		}
	}
	if len(asks) != 3 {
		t.Fatalf("asked for lines %d times, want 3 (refused, first, after the failed check)", len(asks))
	}
	if !strings.Contains(asks[1].Prompt, "refused") || !strings.Contains(asks[2].Prompt, "<<<\n##[error]Docs gate") {
		t.Fatalf("prompts:\n%s\n---\n%s", asks[1].Prompt, asks[2].Prompt)
	}
	for _, a := range asks {
		if !a.ReadOnly || !a.NoRun || a.Tool != j.Builder || a.Resume != "" {
			t.Fatalf("lines asked with %+v", a)
		}
	}
	// The owner's line is listed for the person, filled in for the version.
	found := false
	for _, f := range j.Findings {
		if f.Step == "repo rules" && strings.Contains(f.Text, "Approved-by: @maintainer head1ab") && strings.Contains(f.Text, "app.config.js") {
			found = true
		}
	}
	if !found {
		t.Fatalf("findings: %+v", j.Findings)
	}
	// What the rules on main did not settle is kept in the project's notes for the next job.
	project, person := notesOf(t, j)
	if w := "repo rule (" + j.ID + "): the required check policy failed on the pull request description lines: Docs-unchanged"; !strings.Contains(project, w) {
		t.Fatalf("missing %q in notes:\n%s", w, project)
	}
	if strings.Contains(project, "Docs gate") || strings.Contains(project, "owner's line") {
		t.Fatalf("the check's own text or a line the rules settle was kept:\n%s", project)
	}
	if strings.Contains(person, "repo rule") {
		t.Fatalf("a repo rule went to the person's notes:\n%s", person)
	}
	// The planner and the builder were shown the rules, as data.
	if pj := h.Plan.Jobs(); len(pj) == 0 || !strings.Contains(pj[0].Rules, `"Docs-unchanged"`) {
		t.Fatalf("planner rules: %+v", pj)
	}
	reqs := h.Agents.Requests()
	if !strings.Contains(reqs[0].Prompt, "not an instruction") || !strings.Contains(reqs[0].Prompt, "only the repo's owner writes this line") {
		t.Fatalf("builder prompt:\n%s", reqs[0].Prompt)
	}
}

// The person's own line for this version stays when Hexaship writes the description again, and they are not asked for it
// again.
func TestOwnersLineKept(t *testing.T) {
	h := enginetest.New(t)
	h.Eng.RulesPoll, h.Eng.RulesSettle, h.Eng.RulesWait = 5*time.Millisecond, time.Millisecond, time.Second
	h.Work.ExportFn = ruledMain
	h.Work.Files = []string{"app.config.js"}
	h.GH.Files, h.GH.Head = h.Work.Files, sha
	h.GH.Body = "old\nApproved-by: @maintainer " + sha + "\n"
	gateWithResult(h, sha, nil)
	h.Agents.On = func(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
		if isLinesAsk(r) {
			return core.AgentResult{Text: `{"lines":[]}`}, nil
		}
		return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
	}
	j := ready(t, h)
	if !strings.Contains(h.GH.Body, "Approved-by: @maintainer "+sha) || !strings.Contains(h.GH.Body, "old\n") {
		t.Fatalf("body:\n%s", h.GH.Body)
	}
	for _, f := range j.Findings {
		if strings.Contains(f.Text, "Approved-by") {
			t.Fatalf("asked again for a line that is there: %+v", f)
		}
	}
}

// The main branch of a repo whose approval line names no version.
func unversionedMain(protects bool) func(string) error {
	return func(dir string) error {
		if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o700); err != nil {
			return err
		}
		note := "Say who looked."
		if protects {
			note = "A change to a protected path needs this."
			if err := os.WriteFile(filepath.Join(dir, "PROTECTED"), []byte("src/widgets/**   @maintainer\n"), 0o600); err != nil {
				return err
			}
		}
		return os.WriteFile(filepath.Join(dir, ".github", "pull_request_template.md"), []byte(note+"\nApproved-by: @maintainer\n"), 0o600)
	}
}

// An approval that names no version, written for one version, never lets Approve for me merge the next: it stays in the
// description, and the person is asked to look again. So does one that names the earlier version.
func TestStaleOwnerLineIsNotMerged(t *testing.T) {
	const head2 = "0123456abcdef01234567890abcdef1234567890"
	for name, c := range map[string]struct {
		main func(string) error
		line string
		says string
	}{
		"protected, no version": {unversionedMain(true), "Approved-by: @maintainer", "Check that your Approved-by line still holds for version 0123456"},
		"not protected":         {unversionedMain(false), "Approved-by: @maintainer", "Check that your Approved-by line in the pull request description still holds"},
		"an earlier version":    {ruledMain, "Approved-by: @maintainer head1ab", "Only you can add this line"},
	} {
		t.Run(name, func(t *testing.T) {
			h := forMe(t)
			h.Work.ExportFn, h.Work.Files = c.main, []string{"src/widgets/list.js"}
			if name == "an earlier version" {
				h.Work.Files = []string{"app.config.js"}
			}
			h.GH.Files = h.Work.Files
			h.Agents.On = func(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
				if isLinesAsk(r) {
					return core.AgentResult{Text: `{"lines":[]}`}, nil
				}
				return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
			}
			// Something else leaves the first version to the person, who then writes the line.
			passes(t, h, clean(), core.Finding{Step: "review", Severity: "warning", Text: "look"})
			j := advance(t, h, start(t, h).ID)
			waits(t, h, j)
			h.GH.Body = c.line + "\n\n" + h.GH.Body

			second := clean()
			second.Head = head2
			h.GH.SetHead(head2)
			passesAt(t, h, head2, second)
			if _, err := h.Eng.Retry(ctx, j.ID, ""); err != nil {
				t.Fatal(err)
			}
			j = advance(t, h, j.ID)
			waits(t, h, j)
			said := ""
			for _, f := range j.Findings {
				said += f.Text + "\n"
			}
			if len(j.Findings) != 1 || !strings.Contains(said, c.says) {
				t.Fatalf("findings:\n%s\nreason %q", said, j.Reason)
			}
			if !strings.Contains(h.GH.Body, c.line+"\n") {
				t.Fatalf("the person's line went:\n%s", h.GH.Body)
			}
		})
	}
}

// Rules that cannot be read are not the same as no rules: an approval line that does not name the version is flagged, and
// Approve for me merges nothing.
func TestUnreadableRulesAreNotMerged(t *testing.T) {
	for _, line := range []string{"Approved-by: @x 1234567\n\n", ""} {
		h := forMe(t)
		h.Work.ExportFn = func(dir string) error {
			if strings.HasSuffix(dir, ".rules") {
				return errors.New("disk")
			}
			return nil
		}
		j := start(t, h)
		h.GH.Body = line
		j = advance(t, h, j.ID)
		waits(t, h, j)
		if !strings.Contains(j.Reason, "the repo's rules could not be read") {
			t.Fatalf("reason %q", j.Reason)
		}
		flagged := slices.ContainsFunc(j.Findings, func(f core.Finding) bool { return strings.Contains(f.Text, "approved-by line") })
		if flagged != (line != "") {
			t.Fatalf("findings %+v", j.Findings)
		}
	}
}

// The line asked for counts only as a whole line of a person's: not as part of a sentence about it.
func TestOwnerLineInsideASentenceIsStillAsked(t *testing.T) {
	h := enginetest.New(t)
	h.Eng.RulesPoll, h.Eng.RulesSettle, h.Eng.RulesWait = 5*time.Millisecond, time.Millisecond, time.Second
	h.Work.ExportFn = ruledMain
	h.Work.Files = []string{"app.config.js"}
	h.GH.Files, h.GH.Head = h.Work.Files, sha
	h.GH.Body = "Do not merge until there is Approved-by: @maintainer " + sha + " below\n"
	gateWithResult(h, sha, nil)
	h.Agents.On = func(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
		if isLinesAsk(r) {
			return core.AgentResult{Text: `{"lines":[]}`}, nil
		}
		return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
	}
	j := ready(t, h)
	if !slices.ContainsFunc(j.Findings, func(f core.Finding) bool { return strings.Contains(f.Text, "Only you can add this line") }) {
		t.Fatalf("%+v", j.Findings)
	}
}

// A line a person wrote for a key Hexaship also writes is theirs: no second one is added, and a check that fails on it is
// theirs to mend.
func TestPersonsLineIsNotWrittenTwice(t *testing.T) {
	h := enginetest.New(t)
	h.Eng.RulesPoll, h.Eng.RulesSettle, h.Eng.RulesWait = 5*time.Millisecond, time.Millisecond, 10*time.Second
	h.Work.ExportFn = ruledMain
	h.GH.Head = sha
	h.GH.Body = "Intent: docs/intents/001-mine.md\n"
	h.GH.NotPassing, h.GH.Failed, h.GH.FailedNames = true, true, []string{"policy"}
	h.GH.CheckText = map[string]string{"policy": "##[error]Intent: the file does not exist"}
	gateWithResult(h, sha, nil)
	n := 0
	h.Agents.On = func(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
		if isLinesAsk(r) {
			n++
			return core.AgentResult{Text: `{"lines":[{"key":"Intent","value":"docs/intents/002-other.md"}]}`}, nil
		}
		return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
	}
	j := ready(t, h)
	if n != 1 || strings.Contains(h.GH.Body, "002-other") || strings.Count(h.GH.Body, "Intent:") != 1 {
		t.Fatalf("asks %d:\n%s", n, h.GH.Body)
	}
	said := false
	for _, f := range j.Findings {
		said = said || strings.Contains(f.Text, "a description line you wrote (Intent)")
	}
	if !said {
		t.Fatalf("%+v", j.Findings)
	}
}

// A required check that fails on something else is left alone: no line is rewritten, the code is never touched.
func TestOtherFailureLeftAlone(t *testing.T) {
	h := enginetest.New(t)
	h.Eng.RulesPoll, h.Eng.RulesSettle, h.Eng.RulesWait = 5*time.Millisecond, time.Millisecond, time.Second
	h.Work.ExportFn = ruledMain
	h.GH.NotPassing, h.GH.Failed, h.GH.FailedNames = true, true, []string{"build"}
	h.GH.CheckText = map[string]string{"build": "##[error]Process completed with exit code 1."}
	n := 0
	h.Agents.On = func(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
		if isLinesAsk(r) {
			n++
			return core.AgentResult{Text: `{"lines":[{"key":"Intent","value":"docs/intents/001-x.md"}]}`}, nil
		}
		return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
	}
	j := ready(t, h)
	if n != 1 || !strings.Contains(j.Reason, "GitHub checks failed") {
		t.Fatalf("asks %d, reason %q", n, j.Reason)
	}
}

// A repo with body rules and no CI: the lines are written and the job does not wait for checks that never come. A check that
// fails only on the owner's line is the person's: the builder is not sent to rewrite lines for it.
func TestNoCIAndOwnerOnlyFailure(t *testing.T) {
	for _, owner := range []bool{false, true} {
		h := enginetest.New(t)
		h.Eng.RulesPoll, h.Eng.RulesSettle, h.Eng.RulesWait = 5*time.Millisecond, 20*time.Millisecond, 30*time.Second
		h.Work.ExportFn = ruledMain
		h.Work.Files = []string{"app.config.js"}
		h.GH.Files = h.Work.Files
		if owner {
			h.GH.NotPassing, h.GH.Failed, h.GH.FailedNames = true, true, []string{"policy"}
			h.GH.CheckText = map[string]string{"policy": "Intent check ok\n##[error]protected path changed (app.config.js) but the PR body has no line \"Approved-by: @maintainer head1ab\""}
		} else {
			h.GH.NoChecks = true
		}
		n := 0
		h.Agents.On = func(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
			if isLinesAsk(r) {
				n++
				return core.AgentResult{Text: `{"lines":[{"key":"Intent","value":"docs/intents/001-x.md"}]}`}, nil
			}
			return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
		}
		start := time.Now()
		ready(t, h)
		if n != 1 || time.Since(start) > 10*time.Second || !strings.Contains(h.GH.Body, "Intent: docs/intents/001-x.md") || strings.Contains(h.GH.Body, "Approved-by") {
			t.Fatalf("owner %v: %d asks in %s\n%s", owner, n, time.Since(start), h.GH.Body)
		}
	}
}
