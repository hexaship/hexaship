package plan

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/learn"
	"github.com/hexaship/hexaship/internal/work"
)

type fake struct {
	replies []core.AgentResult
	errs    []error
	reqs    []core.AgentRequest
	dirOK   func(string) bool
}

func (f *fake) Available(context.Context) []string { return []string{"claude"} }
func (f *fake) Run(_ context.Context, r core.AgentRequest) (core.AgentResult, error) {
	i := len(f.reqs)
	f.reqs = append(f.reqs, r)
	if f.dirOK != nil && !f.dirOK(r.Dir) {
		panic("bad dir " + r.Dir)
	}
	if i < len(f.errs) && f.errs[i] != nil {
		return core.AgentResult{}, f.errs[i]
	}
	return f.replies[i], nil
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo makes an origin and the person's clone with Home in a temp folder. The clone has an ignored .env, an untracked file and
// an uncommitted change, none of which a planner may see.
func repo(t *testing.T) (clone, home string) {
	t.Helper()
	root := t.TempDir()
	home = filepath.Join(root, "home")
	t.Setenv("HEXASHIP_HOME", home)
	seed := filepath.Join(root, "seed")
	os.MkdirAll(seed, 0o755)
	gitRun(t, seed, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(seed, "a.txt"), []byte("one\n"), 0o644)
	os.WriteFile(filepath.Join(seed, ".gitignore"), []byte(".env\n"), 0o644)
	gitRun(t, seed, "add", "-A")
	gitRun(t, seed, "commit", "-q", "-m", "init")
	gitRun(t, root, "clone", "-q", "--bare", seed, filepath.Join(root, "origin.git"))
	clone = filepath.Join(root, "clone")
	gitRun(t, root, "clone", "-q", filepath.Join(root, "origin.git"), clone)
	os.WriteFile(filepath.Join(clone, ".env"), []byte("SECRET=1\n"), 0o600)
	os.WriteFile(filepath.Join(clone, "untracked.txt"), []byte("u\n"), 0o644)
	os.WriteFile(filepath.Join(clone, "a.txt"), []byte("changed\n"), 0o644)
	return clone, home
}

func text(s string) core.AgentResult { return core.AgentResult{Text: s} }

const goodPlan = `{"title":"Add search","slug":"add-search","summary":"Adds a search box.","steps":["Add box","Wire it"],"risk":"low","touches":[],"questions":[]}`

func TestPlan(t *testing.T) {
	clone, home := repo(t)
	var seen string
	f := &fake{replies: []core.AgentResult{{JSON: json.RawMessage(goodPlan)}}, dirOK: func(d string) bool {
		for _, n := range []string{".env", "untracked.txt", ".git"} {
			if _, err := os.Lstat(filepath.Join(d, n)); err == nil {
				panic("the planner can see " + n)
			}
		}
		b, _ := os.ReadFile(filepath.Join(d, "a.txt"))
		seen = string(b)
		return true
	}}
	j := &core.Job{Request: "add a search box", RepoDir: clone, Base: "main", Builder: "codex",
		Plan: core.Plan{Questions: []string{"Which page?"}}, Answers: []string{"the home page"}}
	pl, err := New(f).Plan(context.Background(), j)
	if err != nil || pl.Slug != "add-search" || len(pl.Touches) != 0 {
		t.Fatalf("%+v %v", pl, err)
	}
	r := f.reqs[0]
	if !r.ReadOnly || r.Tool != "codex" || !strings.HasPrefix(r.Dir, filepath.Join(home, "work")+"/") || r.Dir == clone || len(r.Schema) == 0 {
		t.Errorf("request %+v", r)
	}
	if seen != "one\n" {
		t.Errorf("the planner saw %q, not the base branch", seen)
	}
	if _, err := os.Stat(r.Dir); err == nil {
		t.Error("planner folder not removed")
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "a.txt")); string(b) != "changed\n" {
		t.Error("the person's file changed")
	}
	for _, w := range []string{"add a search box", "Question: Which page?", "the home page", "Do not ask these again"} {
		if !strings.Contains(r.Prompt, w) {
			t.Errorf("prompt lacks %q", w)
		}
	}
	if !json.Valid(r.Schema) {
		t.Error("schema is not JSON")
	}
}

func TestPlanRetriesOnceThenFails(t *testing.T) {
	bad := `{"title":"x","slug":"Bad Slug","summary":"s","steps":["a"],"risk":"low","touches":[],"questions":[]}`
	f := &fake{replies: []core.AgentResult{text("```json\n" + bad + "\n```"), text(goodPlan)}}
	clone, _ := repo(t)
	pl, err := New(f).Plan(context.Background(), &core.Job{Request: "r", RepoDir: clone, Base: "main"})
	if err != nil || pl.Slug != "add-search" || len(f.reqs) != 2 {
		t.Fatalf("%+v %v %d", pl, err, len(f.reqs))
	}
	if !strings.Contains(f.reqs[1].Prompt, "slug must be kebab-case") {
		t.Error("retry did not carry the error")
	}
	f = &fake{replies: []core.AgentResult{text(bad), text(bad)}}
	if _, err := New(f).Plan(context.Background(), &core.Job{Request: "r", RepoDir: clone, Base: "main"}); err == nil || len(f.reqs) != 2 {
		t.Errorf("want failure after two tries: %v", err)
	}
}

func TestPlanValidation(t *testing.T) {
	for _, bad := range []string{
		`{"title":"t","slug":"a","summary":"s","steps":[],"risk":"low","touches":[],"questions":[]}`,
		`{"title":"t","slug":"a","summary":"s","steps":["x"],"risk":"extreme","touches":[],"questions":[]}`,
		`{"title":"t","slug":"a","summary":"s","steps":["x"],"risk":"low","touches":["email"],"questions":[]}`,
		`nope`,
	} {
		if _, err := validatePlan(extractJSON(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := validatePlan(json.RawMessage(`{"title":"t","slug":"a","summary":"s","steps":["x"],"risk":"high","touches":["payments","database"],"questions":["Which currency?"]}`)); err != nil {
		t.Error(err)
	}
}

func TestPlanPassesAgentErrors(t *testing.T) {
	f := &fake{errs: []error{core.ErrLimit}}
	clone, _ := repo(t)
	if _, err := New(f).Plan(context.Background(), &core.Job{Request: "uses POST /x", RepoDir: clone, Base: "main"}); !errors.Is(err, core.ErrLimit) {
		t.Errorf("%v", err)
	}
}

const goodChecks = `{"scenarios":[{"name":"adds a note","steps":[{"do":"open","path":"/"},{"do":"type","field":"note","text":"hi"},{"do":"click","name":"add"},{"do":"see","text":"hi"},{"do":"items","count":1},{"do":"loop","from":1,"to":3,"steps":[{"do":"type","field":"note","text":"n{i}"},{"do":"click","name":"add"}]},{"do":"request","method":"POST","path":"/x","form":{"*":{"text":"a","times":201}},"status":[400,413]},{"do":"restart","env":{"A":"b"}},{"do":"button","name":"add","state":"disabled"},{"do":"order","texts":["a","b"]},{"do":"not_see","text":"zzz"}]}]}`

func TestChecks(t *testing.T) {
	var dir string
	f := &fake{replies: []core.AgentResult{text("Here:\n```json\n" + goodChecks + "\n```"), text(`{"wrong":[]}`)}, dirOK: func(d string) bool { dir = d; return true }}
	j := &core.Job{Request: "POST /x, a notes app", RepoDir: "/the/repo", WorkDir: "/the/work", Builder: "claude"}
	out, err := New(f).Checks(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Scenarios []struct{ Name string } }
	if json.Unmarshal(out, &doc) != nil || len(doc.Scenarios) != 1 {
		t.Errorf("%s", out)
	}
	r := f.reqs[0]
	if !r.ReadOnly || strings.Contains(dir, "/the/") || r.Dir != dir {
		t.Errorf("checks must run in an empty temp folder, got %q", dir)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("temp folder not removed")
	}
	if strings.Contains(r.Prompt, "ADMIN_TOKEN") || !strings.HasSuffix(strings.TrimSpace(r.Prompt), "a notes app") {
		t.Errorf("prompt: %s", r.Prompt)
	}
}

func TestChecksEmptyAndRetry(t *testing.T) {
	f := &fake{replies: []core.AgentResult{text(`{"scenarios":[]}`)}}
	out, err := New(f).Checks(context.Background(), &core.Job{Request: "refactor"})
	if err != nil || string(out) != `{"scenarios":[]}` {
		t.Fatalf("%s %v", out, err)
	}
	f = &fake{replies: []core.AgentResult{text(`{"scenarios":[{"name":"a","steps":[{"do":"teleport"}]}]}`), text(goodChecks), text(`{"wrong":[]}`)}}
	if _, err := New(f).Checks(context.Background(), &core.Job{Request: "uses POST /x"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.reqs[1].Prompt, `unknown step "teleport"`) {
		t.Error("retry lacks the error")
	}
}

func TestValidateChecksRejects(t *testing.T) {
	for _, bad := range []string{
		`{}`, `{"scenarios":[{"name":"","steps":[{"do":"open","path":"/"}]}]}`,
		`{"scenarios":[{"name":"a","steps":[]}]}`,
		`{"scenarios":[{"name":"a","steps":[{"do":"open","path":"x"}]}]}`,
		`{"scenarios":[{"name":"a","steps":[{"do":"button","name":"b","state":"on"}]}]}`,
		`{"scenarios":[{"name":"a","steps":[{"do":"request","method":"POST","path":"/","status":[]}]}]}`,
		`{"scenarios":[{"name":"a","steps":[{"do":"loop","from":1,"to":2,"steps":[]}]}]}`,
		`{"scenarios":[{"name":"a","steps":[{"do":"see","text":"x","times":0}]}]}`,
	} {
		if _, err := ValidateChecks(json.RawMessage(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestProfile(t *testing.T) {
	f := &fake{replies: []core.AgentResult{{JSON: json.RawMessage(`{"build":"go build -o {out}/app ./cmd/x","start":"./app","test":"go test ./...","env":[{"name":"MODE","value":"test"}]}`)}}}
	clone, home := repo(t)
	f.dirOK = func(d string) bool {
		for _, n := range []string{".env", "untracked.txt", ".git"} {
			if _, err := os.Lstat(filepath.Join(d, n)); err == nil {
				panic("the profile reader can see " + n)
			}
		}
		if b, _ := os.ReadFile(filepath.Join(d, "a.txt")); string(b) != "one\n" {
			panic("not the committed file")
		}
		return true
	}
	p, err := New(f).Profile(context.Background(), clone, "", "claude")
	if err != nil || p.Build == "" || p.Env["MODE"] != "test" || !strings.HasPrefix(f.reqs[0].Dir, filepath.Join(home, "work")+"/") || !f.reqs[0].ReadOnly {
		t.Fatalf("%+v %v", p, err)
	}
	f = &fake{replies: []core.AgentResult{text(`{"build":"","start":"","test":"","env":[]}`), text(`{"build":"","start":"","test":"make test","env":[]}`)}}
	p, err = New(f).Profile(context.Background(), clone, "", "")
	if err != nil || p.Test != "make test" || len(f.reqs) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
}

const twoChecks = `{"scenarios":[{"name":"good","steps":[{"do":"open","path":"/"}]},{"name":"guess","steps":[{"do":"open","path":"/"},{"do":"see","text":"x","at_least":2}]}]}`

func TestWrongChecksAreDropped(t *testing.T) {
	f := &fake{replies: []core.AgentResult{text(twoChecks), text(`{"wrong":[{"name":"guess","why":"nobody said x"}]}`)}}
	out, err := New(f).Checks(context.Background(), &core.Job{Request: "uses POST /x"})
	if err != nil || strings.Contains(string(out), "guess") || !strings.Contains(string(out), "good") {
		t.Fatalf("%s %v", out, err)
	}
	if !strings.Contains(f.reqs[1].Prompt, "nobody stated") || f.reqs[1].Dir != f.reqs[0].Dir {
		t.Error("the second reader must work from the same empty folder")
	}
	// Dropping everything is refused.
	f = &fake{replies: []core.AgentResult{text(goodChecks), text(`{"wrong":[{"name":"` + checkNames(json.RawMessage(goodChecks))[0] + `","why":"x"}]}`), text(`{"wrong":[]}`)}}
	if out, err := New(f).Checks(context.Background(), &core.Job{Request: "uses POST /x"}); err != nil || len(checkNames(out)) != 1 {
		t.Fatalf("%s %v", out, err)
	}
}

func TestNotesSayWhatWasLeftOut(t *testing.T) {
	f := &fake{replies: []core.AgentResult{text(twoChecks), text(`{"wrong":[{"name":"guess","why":"nobody said x"}]}`)}}
	out, notes, err := New(f).ChecksWithNotes(context.Background(), &core.Job{Request: "uses POST /x"})
	if err != nil || len(checkNames(out)) != 1 || len(notes) != 1 || notes[0] != "Left out: guess: nobody said x." {
		t.Fatalf("%s %q %v", out, notes, err)
	}
	f = &fake{replies: []core.AgentResult{text(twoChecks), text(`{"wrong":[]}`)}}
	if _, notes, err := New(f).ChecksWithNotes(context.Background(), &core.Job{Request: "uses POST /x"}); err != nil || len(notes) != 0 {
		t.Fatalf("%q %v", notes, err)
	}
}

func TestMoreThanHalfDroppedIsRejectedAndRetried(t *testing.T) {
	var cs []string
	var all []string
	for _, n := range []string{"a", "b", "c", "d"} {
		cs = append(cs, `{"name":"`+n+`","steps":[{"do":"open","path":"/"}]}`)
	}
	all = append(all, `{"name":"a","why":"x"}`, `{"name":"b","why":"x"}`, `{"name":"c","why":"x"}`)
	checks := `{"scenarios":[` + strings.Join(cs, ",") + `]}`
	f := &fake{replies: []core.AgentResult{text(checks), text(`{"wrong":[` + strings.Join(all, ",") + `]}`), text(`{"wrong":[` + strings.Join(all[:2], ",") + `]}`)}}
	out, notes, err := New(f).ChecksWithNotes(context.Background(), &core.Job{Request: "x"})
	if err != nil || len(checkNames(out)) != 2 || len(notes) != 2 {
		t.Fatalf("%s %q %v", out, notes, err)
	}
	if !strings.Contains(f.reqs[2].Prompt, "at most half") {
		t.Error("the retry lacks the reason")
	}
}

func TestGuessedAddressIsRefused(t *testing.T) {
	call := func(m, p string) json.RawMessage {
		return json.RawMessage(`{"scenarios":[{"name":"a","steps":[{"do":"loop","from":1,"to":1,"steps":[{"do":"request","method":"` + m + `","path":"` + p + `","status":[200]}]}]}]}`)
	}
	j := &core.Job{Request: "Only an admin deletes with POST /notes/{id}/delete", Plan: core.Plan{Today: []string{"POST /login with field user"}}}
	for p, ok := range map[string]bool{"/": false, "/notes/1/delete": true, "/login?x=1": true, "/api/items": false} {
		if err := knownPaths(call("POST", p), j); (err == nil) != ok {
			t.Errorf("%s: %v", p, err)
		}
	}
	if err := knownPaths(call("GET", "/"), j); err != nil {
		t.Error(err)
	}
}

func TestCheckNeedingMissingControlIsLeftOut(t *testing.T) {
	checks := `{"scenarios":[{"name":"count shows","steps":[{"do":"open","path":"/"}]},{"name":"count drops after delete","steps":[{"do":"open","path":"/"},{"do":"click","name":"Delete"}]}]}`
	why := "The page has no Delete button, deleting is admin only."
	f := &fake{replies: []core.AgentResult{text(checks), text(`{"wrong":[{"name":"count drops after delete","why":"` + why + `"}]}`)}}
	j := &core.Job{Request: "The count drops after a delete", Plan: core.Plan{Today: []string{"GET / shows the note count", "Only an admin deletes, with POST /notes/{id}/delete"}}}
	out, notes, err := New(f).ChecksWithNotes(context.Background(), j)
	if err != nil || strings.Contains(string(out), "Delete") || len(checkNames(out)) != 1 {
		t.Fatalf("%s %v", out, err)
	}
	if len(notes) != 1 || notes[0] != "Left out: count drops after delete: "+why {
		t.Fatalf("%q", notes)
	}
	p := f.reqs[1].Prompt
	for _, want := range []string{"How the app works today", "Only an admin deletes", "needs a button, link or field that neither exists today", "which control is missing", "the missing-control rule above always wins"} {
		if !strings.Contains(p, want) {
			t.Errorf("review prompt lacks %q", want)
		}
	}
}

// A retry note goes to the checks planner with the checks so far, and to the reviewer who throws out wrong checks.
func TestChecksPromptCarriesTheRetryNote(t *testing.T) {
	checks := `{"scenarios":[{"name":"right one","steps":[{"do":"open","path":"/"}]}]}`
	f := &fake{replies: []core.AgentResult{text(checks), text(`{"wrong":[]}`)}}
	j := &core.Job{Request: "x", CheckNote: "the check named old one is wrong", OldChecks: []byte(`{"scenarios":[{"name":"old one","steps":[]},{"name":"kept","steps":[]}]}`)}
	out, _, err := New(f).ChecksWithNotes(context.Background(), j)
	if err != nil || len(checkNames(out)) != 1 {
		t.Fatalf("%s %v", out, err)
	}
	for _, want := range []string{"the check named old one is wrong", `"name":"kept"`, "Keep every check the note does not touch"} {
		if !strings.Contains(f.reqs[0].Prompt, want) {
			t.Errorf("checks prompt lacks %q", want)
		}
	}
	if !strings.Contains(f.reqs[1].Prompt, "Note from the person on a retry: the check named old one is wrong") {
		t.Errorf("review prompt lacks the note")
	}
	plain := checksPrompt(&core.Job{Request: "x"})
	if strings.Contains(plain, "retry") {
		t.Error("a first plan mentions a retry")
	}
}

// With no base the person's HEAD is read, so it must be something they have already pushed.
func TestProfileRefusesUnpushedHead(t *testing.T) {
	clone, _ := repo(t)
	gitRun(t, clone, "commit", "-q", "-am", "local only")
	f := &fake{replies: []core.AgentResult{text(`{"build":"","start":"","test":"make test","env":[]}`)}}
	_, err := New(f).Profile(context.Background(), clone, "", "claude")
	if !errors.Is(err, work.ErrNotPushed) || len(f.reqs) != 0 {
		t.Fatalf("an unpushed commit reached the agent: %v", err)
	}
	gitRun(t, clone, "push", "-q", "origin", "HEAD")
	if p, err := New(f).Profile(context.Background(), clone, "", "claude"); err != nil || p.Test != "make test" {
		t.Fatalf("%+v %v", p, err)
	}
}

// The planner chosen at the job's start plans it, on the planner's model; a job from before roles is planned by its builder.
func TestPlanRunsThePlannerRole(t *testing.T) {
	clone, home := repo(t)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"roles":{"planner":{"tool":"claude","model":"opus"},"builder":{"tool":"codex"},"reviewer":{"tool":"none"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ planner, tool, model string }{{"claude", "claude", "opus"}, {"", "codex", ""}} {
		f := &fake{replies: []core.AgentResult{{JSON: json.RawMessage(goodPlan)}}}
		j := &core.Job{Request: "add a search box", RepoDir: clone, Base: "main", Builder: "codex", Planner: c.planner}
		if _, err := New(f).Plan(context.Background(), j); err != nil {
			t.Fatal(err)
		}
		if r := f.reqs[0]; r.Tool != c.tool || r.Model != c.model {
			t.Errorf("planner %q: tool %q model %q", c.planner, r.Tool, r.Model)
		}
	}
}

// The planner's instructions ("soul") from the settings go with the plan prompt.
func TestPlanPromptCarriesThePlannersSoul(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	r := core.DefaultRoles()
	r.Planner.Soul = &core.Soul{Name: "Thorough", Text: "Read widely."}
	if err := core.SaveRoles(r); err != nil {
		t.Fatal(err)
	}
	if p := planPrompt(&core.Job{Request: "add it"}); !strings.Contains(p, "standing instructions for the planner (Thorough)") || !strings.Contains(p, "Read widely.") {
		t.Fatal(p)
	}
}

// commitFiles puts files on the origin's main branch.
func commitFiles(t *testing.T, clone string, list map[string]string) {
	t.Helper()
	gitRun(t, clone, "checkout", "-q", "a.txt")
	for name, body := range list {
		os.MkdirAll(filepath.Dir(filepath.Join(clone, name)), 0o755)
		os.WriteFile(filepath.Join(clone, name), []byte(body), 0o644)
		gitRun(t, clone, "add", name)
	}
	gitRun(t, clone, "commit", "-q", "-m", "more")
	gitRun(t, clone, "push", "-q", "origin", "HEAD:main")
}

func monorepo(ciBuild string) map[string]string {
	return map[string]string{
		"package.json":                   `{"scripts":{"build":"turbo run build","test":"turbo run test"}}`,
		"pnpm-lock.yaml":                 "lockfileVersion: '9.0'\n",
		"pnpm-workspace.yaml":            "packages:\n  - apps/*\n  - packages/*\n",
		"turbo.json":                     `{"tasks":{"build":{},"test":{}}}`,
		"apps/web/package.json":          `{"name":"@acme/web","scripts":{"build":"next build","test":"vitest run"}}`,
		"apps/api/package.json":          `{"name":"@acme/api","scripts":{"build":"tsc","test":"vitest run"}}`,
		"packages/renderer/package.json": `{"name":"@acme/renderer","scripts":{"build":"tsc"}}`,
		".github/workflows/ci.yml": "on: pull_request\njobs:\n  ci:\n    steps:\n      - run: pnpm install --frozen-lockfile\n" +
			"      - run: " + ciBuild + "\n      - run: pnpm test\n",
	}
}

func answer(build, test string) core.AgentResult {
	b, _ := json.Marshal(map[string]any{"build": build, "start": "", "test": test, "env": []any{}})
	return core.AgentResult{JSON: b}
}

func TestProfileHoldsAMonorepoToEveryPackage(t *testing.T) {
	clone, _ := repo(t)
	commitFiles(t, clone, monorepo("pnpm turbo run build --filter=@acme/web"))
	const install = "pnpm install --frozen-lockfile"
	narrow, whole := answer(install+" && pnpm turbo run build --filter=@acme/web", "pnpm test"), answer(install+" && pnpm turbo run build", "pnpm test")

	// One app is rejected and asked again.
	f := &fake{replies: []core.AgentResult{narrow, whole}}
	p, err := New(f).Profile(context.Background(), clone, "main", "claude")
	if err != nil || p.Build != install+" && pnpm turbo run build" || p.Test != "pnpm test" || len(f.reqs) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, want := range []string{`"run": "pnpm turbo run build"`, `"from": ".github/workflows/ci.yml"`, "apps/api", "packages/renderer"} {
		if !strings.Contains(f.reqs[0].Prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if p.Sources["build"] != ".github/workflows/ci.yml" || p.Sources["test"] != ".github/workflows/ci.yml" || p.Sources["install"] == "" || len(p.Packages) != 3 {
		t.Fatalf("%v %v", p.Sources, p.Packages)
	}

	// Twice the same: with no app to start, the host puts in what CI runs.
	f = &fake{replies: []core.AgentResult{narrow, narrow}}
	if p, err = New(f).Profile(context.Background(), clone, "main", "claude"); err != nil || p.Build != install+" && pnpm turbo run build" {
		t.Fatalf("%+v %v", p, err)
	}
	if !strings.Contains(f.reqs[1].Prompt, "was rejected: the CI pipeline runs `pnpm turbo run build`") {
		t.Error(f.reqs[1].Prompt)
	}

	// With no CI to put in, a filter that leaves packages out is never taken.
	gitRun(t, clone, "rm", "-q", ".github/workflows/ci.yml")
	commitFiles(t, clone, nil)
	web := core.AgentResult{JSON: json.RawMessage(`{"build":"pnpm --filter web build && cp -r apps/web/.next {out}","start":"next start","test":"pnpm test","env":[]}`)}
	f = &fake{replies: []core.AgentResult{web, web}}
	if _, err = New(f).Profile(context.Background(), clone, "main", "claude"); err == nil || !strings.Contains(err.Error(), "leaves out @acme/") {
		t.Fatal(err)
	}
}

func TestProfileTakesTheTestsCIRuns(t *testing.T) {
	clone, _ := repo(t)
	commitFiles(t, clone, map[string]string{"go.mod": "module example/app\n",
		".github/workflows/ci.yml": "on: pull_request\njobs:\n  ci:\n    steps:\n      - run: go test ./...\n"})
	f := &fake{replies: []core.AgentResult{answer("", "go test ./pkg"), answer("", "go test ./pkg")}}
	p, err := New(f).Profile(context.Background(), clone, "main", "claude")
	if err != nil || p.Test != "go test ./..." || p.Sources["test"] != ".github/workflows/ci.yml" || len(p.Packages) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
}

// Plain SQL migrations are found in the files by the host, whatever the agent answers; each command says where it came from.
func TestProfileProposesCommandsForPlainSQLMigrations(t *testing.T) {
	clone, _ := repo(t)
	commitFiles(t, clone, map[string]string{"db/migrations/0001_a.up.sql": "select 1;\n", "db/migrations/0001_a.down.sql": "select 1;\n",
		"db/migrations/0002_b.up.sql": "select 1;\n", "db/migrations/0002_b.down.sql": "select 1;\n"})
	f := &fake{replies: []core.AgentResult{{JSON: json.RawMessage(`{"build":"","start":"","test":"make test","env":[]}`)}}}
	p, err := New(f).Profile(context.Background(), clone, "main", "claude")
	if err != nil || p.Migrate != "hexaship-sql migrate db/migrations" || p.Rollback != "hexaship-sql rollback db/migrations" ||
		!strings.Contains(p.Sources["migrate"], "db/migrations") || !strings.Contains(p.Sources["rollback"], ".down.sql") {
		t.Fatalf("%+v %v", p, err)
	}
	// the agent is not told, so it cannot decide them
	if strings.Contains(f.reqs[0].Prompt, "hexaship-sql") {
		t.Error(f.reqs[0].Prompt)
	}
	// a down file missing: migrate only, and the source says why
	commitFiles(t, clone, map[string]string{"db/migrations/0003_c.up.sql": "select 1;\n"})
	f = &fake{replies: []core.AgentResult{{JSON: json.RawMessage(`{"build":"","start":"","test":"make test","env":[]}`)}}}
	p, err = New(f).Profile(context.Background(), clone, "main", "claude")
	if err != nil || p.Migrate == "" || p.Rollback != "" || !strings.Contains(p.Sources["rollback"], "not every .up.sql") {
		t.Fatalf("%+v %v", p, err)
	}
	// no migrations: nothing is proposed
	clone, _ = repo(t)
	f = &fake{replies: []core.AgentResult{{JSON: json.RawMessage(`{"build":"","start":"","test":"make test","env":[]}`)}}}
	if p, err = New(f).Profile(context.Background(), clone, "", "claude"); err != nil || p.Migrate != "" || p.Rollback != "" || p.Sources["migrate"] != "" {
		t.Fatalf("%+v %v", p, err)
	}
}

// An affected-only filter has nothing to go by in a box: it is taken out, never a reason to fail init.
func TestProfileWidensAffectedOnly(t *testing.T) {
	const install = "pnpm install --frozen-lockfile"
	for ci, build := range map[string]string{
		"pnpm turbo run build --filter=...[origin/main]": "pnpm turbo run build --filter=...[origin/main]",
		"pnpm turbo run build --filter=[HEAD^1]":         "pnpm turbo run build --filter=[HEAD^1]",
		"pnpm turbo run build --affected":                "pnpm turbo run build --affected",
		"pnpm nx affected -t build":                      "pnpm exec nx affected -t build",
	} {
		clone, _ := repo(t)
		commitFiles(t, clone, monorepo(ci))
		b, _ := json.Marshal(map[string]any{"build": install + " && " + build + " && cp -r x {out}", "start": "node x", "test": "pnpm test", "env": []any{}})
		f := &fake{replies: []core.AgentResult{{JSON: b}, {JSON: b}}}
		p, err := New(f).Profile(context.Background(), clone, "main", "claude")
		if err != nil {
			t.Errorf("%s: %v", ci, err)
			continue
		}
		if strings.ContainsAny(p.Build, "[") || strings.Contains(p.Build, "affected") || !strings.Contains(p.Sources["build"], "the box has no git history") {
			t.Errorf("%s: %q %v", ci, p.Build, p.Sources)
		}
	}
}

func TestProfilePutsCIsBuildBeforeTheAgents(t *testing.T) {
	clone, _ := repo(t)
	commitFiles(t, clone, monorepo("pnpm turbo run build"))
	const install = "pnpm install --frozen-lockfile"
	b := json.RawMessage(`{"build":"pnpm install --frozen-lockfile && npx next build && cp -r .next {out}","start":"next start","test":"pnpm test","env":[]}`)
	f := &fake{replies: []core.AgentResult{{JSON: b}, {JSON: b}}}
	p, err := New(f).Profile(context.Background(), clone, "main", "claude")
	want := install + " && pnpm turbo run build && " + install + " && npx next build && cp -r .next {out}"
	if err != nil || p.Build != want {
		t.Fatalf("%q %v", p.Build, err)
	}
	if got := p.Sources["build"]; got != ".github/workflows/ci.yml and "+learn.FromAgent {
		t.Fatal(got)
	}
}

// With no CI to go by, a compiler run at the top of a monorepo is asked again.
func TestProfileRejectsACompilerByHandInAMonorepo(t *testing.T) {
	clone, _ := repo(t)
	list := monorepo("x")
	delete(list, ".github/workflows/ci.yml")
	commitFiles(t, clone, list)
	f := &fake{replies: []core.AgentResult{answer("npx next build", "pnpm test"), answer("pnpm run build", "pnpm test")}}
	p, err := New(f).Profile(context.Background(), clone, "main", "claude")
	if err != nil || p.Build != "pnpm run build" || len(f.reqs) != 2 || !strings.Contains(f.reqs[1].Prompt, "leaves out @acme/") {
		t.Fatalf("%+v %v", p, err)
	}
}

// An app that starts from its source has no build command: one would have to fill {out}, or the app starts in an empty
// folder. What CI builds goes in front of the tests.
func TestProfileBuildsBeforeTheTestsForAnAppThatRunsFromSource(t *testing.T) {
	clone, _ := repo(t)
	commitFiles(t, clone, monorepo("pnpm turbo run build"))
	const install = "pnpm install --frozen-lockfile"
	const ci = ".github/workflows/ci.yml"
	answer := func(test string) core.AgentResult {
		b, _ := json.Marshal(map[string]any{"build": "", "start": "node apps/api/server.js", "test": test, "env": []any{}})
		return core.AgentResult{JSON: b}
	}
	want := install + " && pnpm turbo run build && pnpm test"
	// Dropped twice: the host puts it in. Given in the tests at once: taken as it is.
	for _, replies := range [][]core.AgentResult{{answer("pnpm test"), answer("pnpm test")}, {answer(want)}} {
		f := &fake{replies: replies}
		p, err := New(f).Profile(context.Background(), clone, "main", "claude")
		if err != nil || p.Build != "" || p.Test != want || len(f.reqs) != len(replies) {
			t.Fatalf("%+v %v", p, err)
		}
		if got := p.Sources["build"]; got != ci+" (the app starts from its source: the build runs as part of the tests line, so a build failure shows as a test failure)" {
			t.Fatal(got)
		}
		if p.Sources["test"] != ci || p.Sources["install"] != ci {
			t.Fatal(p.Sources)
		}
		if len(replies) > 1 && !strings.Contains(f.reqs[1].Prompt, "put it, as written, in test before the tests, leaving build empty") {
			t.Error(f.reqs[1].Prompt)
		}
	}
}

// The person sees when the agent's own command was changed.
func TestProfileSaysAnAgentsFilterWasTakenOut(t *testing.T) {
	clone, _ := repo(t)
	list := monorepo("x")
	delete(list, ".github/workflows/ci.yml")
	commitFiles(t, clone, list)
	f := &fake{replies: []core.AgentResult{answer("pnpm turbo run build --affected", "pnpm test")}}
	p, err := New(f).Profile(context.Background(), clone, "main", "claude")
	if err != nil || p.Build != "pnpm turbo run build" || !strings.Contains(p.Sources["build"], "affected-only filter taken out") || strings.Contains(p.Sources["test"], "affected") {
		t.Fatalf("%+v %v", p, err)
	}
}

// With no tests anywhere, a build is not made into a test line: the check would say tests passed when none ran.
func TestProfileMakesNoTestsOutOfABuild(t *testing.T) {
	clone, _ := repo(t)
	list := monorepo("x")
	list[".github/workflows/ci.yml"] = "on: pull_request\njobs:\n  ci:\n    steps:\n      - run: pnpm install --frozen-lockfile\n      - run: pnpm turbo run build\n"
	commitFiles(t, clone, list)
	for _, test := range []string{"", "pnpm install --frozen-lockfile && pnpm turbo run build"} {
		b, _ := json.Marshal(map[string]any{"build": "", "start": "node apps/api/server.js", "test": test, "env": []any{}})
		f := &fake{replies: []core.AgentResult{{JSON: b}}}
		p, err := New(f).Profile(context.Background(), clone, "main", "claude")
		if err != nil || p.Build != "" || p.Test != "" || len(f.reqs) != 1 || len(p.Sources) != 1 {
			t.Errorf("%q: %+v %v", test, p, err)
		}
		if got := p.Sources["test"]; got != "no tests found: CI's install and build (.github/workflows/ci.yml) are not run" {
			t.Error(got)
		}
	}
	// A test of the agent's own is one: the build goes in front, and CI's is never called the agent's.
	b := json.RawMessage(`{"build":"","start":"node apps/api/server.js","test":"node check.js","env":[]}`)
	f := &fake{replies: []core.AgentResult{{JSON: b}, {JSON: b}}}
	p, err := New(f).Profile(context.Background(), clone, "main", "claude")
	if err != nil || p.Test != "pnpm install --frozen-lockfile && pnpm turbo run build && node check.js" || !strings.HasPrefix(p.Sources["build"], ".github/workflows/ci.yml (") {
		t.Fatalf("%+v %v", p, err)
	}
}
