package cli_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/repocheck"
)

// repoHub is GitHub for the repo check: the plan's board, plus the review rule and the merged pull requests.
type repoHub struct {
	*board
	review, known bool
	merged        []github.MergedPR
}

func (h *repoHub) OwnToken(context.Context) (string, error) { return "gho_fake", nil }

func (h *repoHub) ReviewRequired(context.Context, string, string) (bool, bool) {
	return h.review, h.known
}
func (h *repoHub) MergedChecks(context.Context, string, string, int) ([]github.MergedPR, error) {
	return h.merged, nil
}

// repoRig is a repo with a web app, no workflow, no review rule, no lockfile and a test command that finds no tests.
func repoRig(t *testing.T) (*rig, *repoHub) {
	r := newRig(t)
	h := &repoHub{board: &board{GitHub: r.h.GH, tickets: map[int][]github.Item{}}, known: true,
		merged: []github.MergedPR{{Number: 4}, {Number: 3}}}
	r.h.Eng.GitHub = h
	r.h.Work.Profile = `{"test":"npm test","start":"npm start"}`
	r.h.Work.ExportFn = func(dir string) error {
		if p := r.h.Work.Profile; p != "" { // the main branch's check settings, as the export holds them
			if err := os.WriteFile(filepath.Join(dir, ".hexaship.json"), []byte(p), 0o600); err != nil {
				return err
			}
		}
		return os.WriteFile(filepath.Join(dir, "package.json"), []byte("{\n  \"dependencies\": {\"next\": \"15\"}\n}\n"), 0o600)
	}
	r.h.Agents.On = func(_ context.Context, q core.AgentRequest) (core.AgentResult, error) {
		if !q.ReadOnly || !q.NoRun || q.Tool != "claude" || len(q.Schema) == 0 {
			t.Errorf("the agent was not held to reading: %+v", q)
		}
		return core.AgentResult{JSON: json.RawMessage(`{"notes":[{"id":"tests","why":"No test file is committed.","fix":"Add one next to package.json."}],
"extra":[{"fact":"the package has no test script","why":"npm test does nothing.","fix":"Add a test script.","file":"package.json","line":1},
{"fact":"invented","why":"x","fix":"y","file":"nothing.js","line":1}]}`)}, nil
	}
	r.app.RepoTests = func(_ context.Context, _, _ string, p core.Profile) repocheck.TestRun {
		if p.Test != "npm test" {
			t.Errorf("ran %q", p.Test)
		}
		return repocheck.TestRun{Build: "none", Tests: "passed", Log: "No tests found\n", Took: 3 * time.Second}
	}
	return r, h
}

func TestDoctorRepoText(t *testing.T) {
	r, h := repoRig(t)
	r.code(0, "doctor", "--repo")
	r.golden("doctor_repo_text")
	if h.writes != 0 {
		t.Fatal("wrote to GitHub")
	}
}

func TestDoctorRepoJSON(t *testing.T) {
	r, h := repoRig(t)
	r.code(0, "doctor", "--repo", "--json")
	var out struct {
		Repo, Base, Version, Settings string
		Findings                      []map[string]any
	}
	if err := json.Unmarshal(r.out.Bytes(), &out); err != nil {
		t.Fatal(err, r.out)
	}
	var ids []string
	for i, f := range out.Findings {
		for _, k := range []string{"id", "rank", "status", "fact", "why", "fix", "evidence", "source", "standard"} {
			if _, ok := f[k]; !ok || len(f) != 9 {
				t.Fatalf("finding %v: want exactly id, rank, status, fact, why, fix, evidence, source, standard", f)
			}
		}
		if f["rank"] != float64(i+1) {
			t.Fatalf("rank %v at %d", f["rank"], i)
		}
		ids = append(ids, f["id"].(string))
	}
	if got := strings.Join(ids, ","); got != "tests,ci,review_rule,browser_check,lockfile,extra_1,test_command" {
		t.Fatal(got)
	}
	if out.Repo != "acme/app" || out.Settings != "main" || h.writes != 0 {
		t.Fatalf("%+v", out)
	}
	r.golden("doctor_repo_json")
}

// Scorecard's findings are printed with their check's name, after ours, and say where they come from. The binary is one
// saved here, pinned as the test says, so nothing is downloaded.
func TestDoctorRepoShowsScorecard(t *testing.T) {
	r, _ := repoRig(t)
	script := []byte("#!/bin/sh\ncat <<'END'\n" + `{"checks":[{"name":"Branch-Protection","score":6,"reason":"not maximal","details":["Warn: one reviewer"]}]}` + "\nEND\n")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "scorecard"), script, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(script)
	r.app.Scorecard = &repocheck.Scorecard{Dir: dir, GOOS: "linux", GOARCH: "amd64",
		Pins: map[string]repocheck.ScorecardPin{"linux_amd64": {Binary: hex.EncodeToString(sum[:])}}}
	r.code(0, "doctor", "--repo", "--quick")
	for _, want := range []string{"! Scorecard       Branch-Protection: not maximal (6 of 10)", "Seen: Warn: one reviewer",
		"checks.md#branch-protection", "Code-Review: Scorecard said nothing about it"} {
		if !strings.Contains(r.out.String(), want) {
			t.Fatalf("no %q in:\n%s", want, r.out)
		}
	}
	r.code(0, "doctor", "--repo", "--quick", "--json")
	if !strings.Contains(r.out.String(), `"source": "scorecard"`) && !strings.Contains(r.out.String(), `"source":"scorecard"`) {
		t.Fatal(r.out)
	}
}

func TestDoctorRepoWithoutScorecard(t *testing.T) {
	r, _ := repoRig(t)
	r.app.Scorecard = &repocheck.Scorecard{Dir: t.TempDir(), BaseURL: "http://127.0.0.1:1"} // it would say it could not run
	r.code(0, "doctor", "--repo", "--quick", "--no-scorecard")
	if out := r.out.String(); !strings.Contains(out, "Scorecard not run: --no-scorecard\n") || strings.Contains(out, "! Scorecard") {
		t.Fatal(out)
	}
	r.code(2, "doctor", "--no-scorecard")
}

// With no file on main, the check uses what jobs would: the settings saved on this computer.
func TestDoctorRepoUsesLocalSettings(t *testing.T) {
	r, _ := repoRig(t)
	r.h.Work.Profile = ""
	path, err := core.SaveLocalProfile("acme/app", []byte(`{"test":"npm test"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.code(0, "doctor", "--repo", "--json")
	var out struct {
		Settings string
		File     string `json:"settings_file"`
	}
	if err := json.Unmarshal(r.out.Bytes(), &out); err != nil || out.Settings != "local" || out.File != path {
		t.Fatal(err, r.out)
	}
	if !strings.Contains(r.out.String(), "`npm test` ("+path+")") {
		t.Fatal(r.out)
	}
	// The model is told the file's name, never where it is on this computer.
	for _, q := range r.h.Agents.Reqs {
		if strings.Contains(q.Prompt, core.Home()) || !strings.Contains(q.Prompt, "app.json") {
			t.Fatal(q.Prompt)
		}
	}
	if len(r.h.Agents.Reqs) != 1 {
		t.Fatal(len(r.h.Agents.Reqs))
	}
}

func TestDoctorRepoQuickRunsNoTests(t *testing.T) {
	r, _ := repoRig(t)
	r.app.RepoTests = func(context.Context, string, string, core.Profile) repocheck.TestRun {
		t.Fatal("ran the tests")
		return repocheck.TestRun{}
	}
	r.code(0, "doctor", "--repo", "--quick")
	if !strings.Contains(r.out.String(), "! Tests           not run (--quick)") {
		t.Fatal(r.out)
	}
}

func TestDoctorRepoSuggestNeedsTheYes(t *testing.T) {
	r, h := repoRig(t)
	r.code(0, "doctor", "--repo", "--suggest")
	out := r.out.String()
	for _, want := range []string{"Nothing is on GitHub yet", "Make the tests run and pass", "Run the tests on every pull request",
		"Only a repo admin can do this", "3 issue(s)", `--said "their words"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if h.writes != 0 {
		t.Fatal("wrote to GitHub without a yes")
	}
	_, rest, _ := strings.Cut(out, "\nPlan ")
	id, _, _ := strings.Cut(rest, " ")
	r.code(1, "plan", "approve", id) // no terminal, no words
	r.envVar = []string{"HEXASHIP_AGENT=1"}
	r.code(1, "plan", "approve", id, "--said", "yes")
	r.envVar = nil
	r.code(2, "doctor", "--repo", "--suggest", "--said", "yes") // the yes is to a plan that was shown, not to this command
	if h.writes != 0 {
		t.Fatal("wrote to GitHub without a yes")
	}
	r.code(0, "plan", "approve", id, "--said", "go ahead")
	if h.count() != 4 { // a milestone and three issues
		t.Fatalf("made %d: %v %v", h.count(), h.milestones, h.tickets)
	}
}

func TestDoctorRepoSuggestAsksAtATerminal(t *testing.T) {
	r, h := repoRig(t)
	r.tty = true
	r.app.In = strings.NewReader("not yet\n")
	r.code(0, "doctor", "--repo", "--suggest", "1")
	if h.writes != 0 || !strings.Contains(r.errb.String(), "Type yes") {
		t.Fatal(h.writes, r.errb)
	}
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "doctor", "--repo", "--suggest=1")
	if h.count() != 2 {
		t.Fatalf("made %d: %v %v", h.count(), h.milestones, h.tickets)
	}
}

func TestDoctorRepoSuggestJSON(t *testing.T) {
	r, h := repoRig(t)
	r.tty = true
	r.code(0, "doctor", "--repo", "--suggest=2", "--json")
	var out struct {
		Plan struct {
			ID, Next   string
			Milestones []struct{ Tickets []struct{ Title string } }
		}
	}
	if err := json.Unmarshal(r.out.Bytes(), &out); err != nil {
		t.Fatal(err, r.out)
	}
	if out.Plan.ID == "" || len(out.Plan.Milestones) != 1 || len(out.Plan.Milestones[0].Tickets) != 2 || h.writes != 0 {
		t.Fatalf("%+v %d", out, h.writes)
	}
}

func TestDoctorRepoUsage(t *testing.T) {
	r, _ := repoRig(t)
	r.code(2, "doctor", "--quick")
	r.code(2, "doctor", "--suggest")
	r.code(2, "doctor", "--repo", "--install")
	r.code(2, "doctor", "--repo", "--build-image")
	r.code(2, "doctor", "--repo", "extra")
	r.code(2, "doctor", "--repo", "--suggest=0")
	r.code(2, "doctor", "--repo", "--suggest-extras")
	r.code(2, "doctor", "--repo", "--suggest=false", "--suggest-extras")
	r.code(0, "doctor", "--repo", "--suggest=false")
	if strings.Contains(r.out.String(), "Plan ") {
		t.Fatal(r.out)
	}
	r.h.Work.ExportFn = func(string) error { return errors.New("GitHub is down") }
	r.code(1, "doctor", "--repo")
}
