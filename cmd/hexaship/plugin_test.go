package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const pluginDir = "../../plugins/hexaship"

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// script writes an executable shell script, for stubbing a program on PATH.
func script(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPluginManifests(t *testing.T) {
	var market struct {
		Name  string
		Owner struct{ Name string }
		// Source is a path from the repo root.
		Plugins []struct{ Name, Source string }
	}
	readJSON(t, "../../.claude-plugin/marketplace.json", &market)
	if market.Name != "hexaship" || market.Owner.Name == "" || len(market.Plugins) != 1 {
		t.Fatalf("marketplace.json: %+v", market)
	}
	entry := market.Plugins[0]
	if !strings.HasPrefix(entry.Source, "./") || filepath.Join("../..", entry.Source) != filepath.Clean(pluginDir) {
		t.Fatalf("marketplace.json source %q is not the plugin folder", entry.Source)
	}
	var plugin struct{ Name string }
	readJSON(t, filepath.Join(pluginDir, ".claude-plugin/plugin.json"), &plugin)
	if plugin.Name != entry.Name {
		t.Fatalf("plugin.json is %q, the marketplace entry is %q", plugin.Name, entry.Name)
	}
	var servers struct {
		MCPServers map[string]struct{ Command string } `json:"mcpServers"`
	}
	readJSON(t, filepath.Join(pluginDir, ".mcp.json"), &servers)
	rel, ok := strings.CutPrefix(servers.MCPServers["hexaship"].Command, "${CLAUDE_PLUGIN_ROOT}/")
	if !ok {
		t.Fatalf(".mcp.json: %+v", servers)
	}
	if st, err := os.Stat(filepath.Join(pluginDir, rel)); err != nil || st.Mode()&0o111 == 0 {
		t.Fatalf("%s is missing or cannot be run: %v", rel, err)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "skills/hexaship/SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

func TestPluginMCPWrapper(t *testing.T) {
	wrapper, err := filepath.Abs(filepath.Join(pluginDir, "scripts/hexaship-mcp"))
	if err != nil {
		t.Fatal(err)
	}
	const stub = `echo "$0 $* in $(pwd -P)"`
	run := func(home, path, project string) (string, error) {
		c := exec.Command(wrapper)
		c.Env = []string{"HOME=" + home, "PATH=" + path, "CLAUDE_PROJECT_DIR=" + project}
		out, err := c.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, onPath, empty := t.TempDir(), t.TempDir(), t.TempDir()

	out, err := run(home, empty, project)
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 1 || out != "Hexaship is not installed yet: run /hexaship" {
		t.Fatalf("not installed: %q %v", out, err)
	}

	local := filepath.Join(home, ".local/bin/hexaship")
	script(t, local, stub)
	if out, err := run(home, empty, project); err != nil || out != local+" mcp in "+project {
		t.Fatalf("from ~/.local/bin: %q %v", out, err)
	}

	found := filepath.Join(onPath, "hexaship")
	script(t, found, stub)
	if out, err := run(home, onPath, project); err != nil || out != found+" mcp in "+project {
		t.Fatalf("from PATH: %q %v", out, err)
	}

	// Without CLAUDE_PROJECT_DIR it stays where it was started; with one that is gone it runs nothing.
	c := exec.Command(wrapper)
	c.Dir, c.Env = project, []string{"HOME=" + home, "PATH=" + onPath}
	if b, err := c.CombinedOutput(); err != nil || strings.TrimSpace(string(b)) != found+" mcp in "+project {
		t.Fatalf("no CLAUDE_PROJECT_DIR: %q %v", b, err)
	}
	if out, err := run(home, onPath, filepath.Join(project, "gone")); err == nil || strings.Contains(out, " mcp in ") {
		t.Fatalf("missing CLAUDE_PROJECT_DIR: %q %v", out, err)
	}

	// A hexaship in the project is not run just because PATH holds ".".
	script(t, filepath.Join(project, "hexaship"), stub)
	c = exec.Command(wrapper)
	c.Dir, c.Env = empty, []string{"HOME=" + empty, "PATH=.", "CLAUDE_PROJECT_DIR=" + project}
	if b, err := c.CombinedOutput(); err == nil || strings.Contains(string(b), " mcp in ") {
		t.Fatalf("PATH=.: %q %v", b, err)
	}
}

// The skill's install block, run as the skill says, with curl and gh stubbed. The Codex prompt carries the same block.
func TestPluginSkillInstallLine(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(pluginDir, "skills/hexaship/SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	// The install block is the sh block that runs with HEXASHIP_NO_PROMPT; the others are lines for the person.
	block := ""
	for _, part := range strings.Split(string(b), "```sh\n")[1:] {
		if body, _, closed := strings.Cut(part, "```"); closed && strings.Contains(body, "HEXASHIP_NO_PROMPT=1") {
			block = body
			break
		}
	}
	if block == "" {
		t.Fatal("SKILL.md has no install block")
	}
	docs, err := os.ReadFile("../../docs/agents.md")
	if err != nil {
		t.Fatal(err)
	}
	indented := "    " + strings.ReplaceAll(strings.TrimSuffix(block, "\n"), "\n", "\n    ") + "\n"
	if !strings.Contains(string(docs), indented) {
		t.Error("the Codex prompt in docs/agents.md does not carry the skill's install block")
	}

	dir := t.TempDir()
	served := filepath.Join(dir, "install.sh")
	const installer = "#!/usr/bin/env bash\necho \"ran, no prompt $HEXASHIP_NO_PROMPT\"\nexit 10\n"
	if err := os.WriteFile(served, []byte(installer), 0o644); err != nil {
		t.Fatal(err)
	}
	// What curl does for hexaship.dev: the script, a web page, or a failure.
	const (
		page  = `echo '<!doctype html>' >"$out"`
		fails = `exit 22`
	)
	serves := `cp '` + served + `' "$out"`
	ghHas, ghFails, ghPage := `cat '`+served+`'`, `echo '{"message":"Not Found"}'; exit 1`, `echo '<!doctype html>'`

	for _, c := range []struct {
		name, curl, gh, want string
		ran                  bool
	}{
		{"hexaship.dev", serves, ghFails, "exit=10", true},
		{"web page falls back to gh", page, ghHas, "exit=10", true},
		{"curl failure falls back to gh", fails, ghHas, "exit=10", true},
		{"no download", fails, ghFails, "exit=1", false},
		{"web page and no gh", page, ghFails, "exit=1", false},
		{"not a script from either", page, ghPage, "exit=1", false},
	} {
		bin := t.TempDir()
		script(t, filepath.Join(bin, "curl"), `case "$*" in *https://hexaship.dev/install.sh*) ;; *) exit 3 ;; esac
while [ "$1" != -o ]; do shift; done; out=$2
`+c.curl)
		script(t, filepath.Join(bin, "gh"), c.gh)
		cmd := exec.Command("bash", "-c", block)
		cmd.Env = []string{"HOME=" + dir, "PATH=" + bin + ":" + os.Getenv("PATH"), "TMPDIR=" + dir}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), c.want+"\n") || strings.Contains(string(out), "ran, no prompt 1") != c.ran {
			t.Errorf("%s: %q %v", c.name, out, err)
		}
	}
}
