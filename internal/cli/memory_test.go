package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/memory"
)

// gitRepo makes a checkout whose origin is github.com/acme/shop.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/acme/shop.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func TestMemoryCommand(t *testing.T) {
	r := newRig(t)
	repo := gitRepo(t)
	r.app.Cwd = filepath.Join(repo)
	if c := r.run("memory"); c != 0 || !strings.Contains(r.out.String(), "Notes for acme/shop are on, kept in Hexaship's folder.") ||
		!strings.Contains(r.out.String(), "Nothing yet.") {
		t.Fatalf("%d %s %s", c, r.out, r.errb)
	}
	if c := r.run("memory", "off"); c != 0 {
		t.Fatalf("%d %s", c, r.errb)
	}
	if on, _ := core.ReadSettings().Memory.For("acme/shop"); on {
		t.Fatal("still on")
	}
	if on, _ := core.ReadSettings().Memory.For("acme/other"); !on {
		t.Fatal("off for another repo")
	}
	if c := r.run("memory", "where", "repo"); c != 0 {
		t.Fatalf("%d %s", c, r.errb)
	}
	if c := r.run("memory", "path"); c != 0 || strings.TrimSpace(r.out.String()) != filepath.Join(realPath(t, repo), ".hexaship", "memory", "notes.md") {
		t.Fatalf("%d %q", c, r.out)
	}
	if c := r.run("memory", "path", "--person"); c != 0 || strings.TrimSpace(r.out.String()) != filepath.Join(core.Home(), "memory", "person.md") {
		t.Fatalf("%d %q", c, r.out)
	}
	if c := r.run("memory", "off", "--all"); c != 0 {
		t.Fatalf("%d %s", c, r.errb)
	}
	if s := core.ReadSettings().Memory; !s.Off {
		t.Fatalf("%+v", s)
	}
	if c := r.run("memory", "sideways"); c != 2 {
		t.Fatalf("%d", c)
	}
	r.app.Cwd = t.TempDir()
	if c := r.run("memory", "on"); c != 2 || !strings.Contains(r.errb.String(), "--all") {
		t.Fatalf("%d %s", c, r.errb)
	}
	// A key in the notes is shown as a problem, with its line.
	r.app.Cwd = repo
	r.run("memory", "on")
	p := memory.Locate(core.ReadSettings().Memory, "acme/shop", repo)
	os.MkdirAll(filepath.Dir(p.Project), 0o700)
	os.WriteFile(p.Project, []byte("# x\npassword: hunter2hunter2\n"), 0o600)
	if c := r.run("memory"); c != 0 || !strings.Contains(r.out.String(), "Not used: line 2 looks like") || strings.Contains(r.out.String(), "hunter2") {
		t.Fatalf("%d %s", c, r.out)
	}
}

func TestDashboardMemory(t *testing.T) {
	r := newRig(t)
	repo := gitRepo(t)
	r.app.Cwd = repo
	p := r.page()

	code, body := p.get("/api/memory?repo=acme/shop")
	var got struct {
		On      bool
		Where   string
		Project struct{ Path, Text, Problem string }
		Person  struct{ Path string }
	}
	if json.Unmarshal([]byte(body), &got); code != 200 || !got.On || got.Where != "home" ||
		got.Project.Path != filepath.Join(core.Home(), "memory", "acme", "shop", "notes.md") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := p.get("/api/memory?repo=../etc"); code != 400 {
		t.Fatalf("bad repo: %d", code)
	}
	// Saving text: the token is needed, a key is refused, plain notes are kept.
	h := p.ours()
	h["X-Hexaship-Token"] = ""
	if code, _ := p.do("POST", "/api/memory/text", `{"repo":"acme/shop","text":"x"}`, h); code != 403 {
		t.Fatalf("no token: %d", code)
	}
	if code, body := p.post("/api/memory/text", map[string]any{"repo": "acme/shop", "text": "ok\napi_key = abcdef123456"}); code != 400 || !strings.Contains(body, "line 2") {
		t.Fatalf("key: %d %s", code, body)
	}
	if code, body := p.post("/api/memory/text", map[string]any{"repo": "acme/shop", "text": "## Your notes\nsnake_case answers"}); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	if code, body := p.post("/api/memory/text", map[string]any{"repo": "acme/shop", "person": true, "text": "x"}); code != 400 {
		t.Fatalf("both: %d %s", code, body)
	}
	if code, body := p.post("/api/memory/text", map[string]any{"person": true, "text": "short answers"}); code != 200 {
		t.Fatalf("person: %d %s", code, body)
	}
	code, body = p.get("/api/memory?repo=acme/shop")
	if json.Unmarshal([]byte(body), &got); code != 200 || got.Project.Text != "## Your notes\nsnake_case answers\n" {
		t.Fatalf("%d %s", code, body)
	}
	// Settings.
	if code, body := p.post("/api/memory/settings", map[string]any{"repo": "acme/shop", "where": "repo"}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	code, body = p.get("/api/memory?repo=acme/shop")
	if json.Unmarshal([]byte(body), &got); got.Where != "repo" || got.Project.Path != filepath.Join(realPath(t, repo), ".hexaship", "memory", "notes.md") {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := p.post("/api/memory/settings", map[string]any{"on": false}); code != 200 || !core.ReadSettings().Memory.Off {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := p.post("/api/memory/settings", map[string]any{"where": "cloud"}); code != 400 {
		t.Fatalf("bad where: %d", code)
	}
	if code, _ := p.post("/api/memory/settings", map[string]any{}); code != 400 {
		t.Fatalf("nothing: %d", code)
	}
	// A repo kept in the repo with no checkout here has no file to show or save.
	core.SaveMemory("acme/elsewhere", nil, "repo")
	code, body = p.get("/api/memory?repo=acme/elsewhere")
	if json.Unmarshal([]byte(body), &got); code != 200 || got.Project.Path != "" || !strings.Contains(got.Project.Problem, "no folder") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := p.post("/api/memory/text", map[string]any{"repo": "acme/elsewhere", "text": "x"}); code != 400 {
		t.Fatalf("no checkout: %d", code)
	}
}

// realPath is dir with its links resolved: on a Mac the temp folder is under /var, a link to /private/var, and the notes'
// path is reported resolved.
func realPath(t *testing.T, dir string) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
