package cli_test

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
)

// readyRig is a rig where every check passes and the claude token is saved.
func readyRig(t *testing.T) *rig {
	r := newRig(t)
	r.app.Doctor = func() []cli.Tool {
		return []cli.Tool{{Name: "git", OK: true}, {Name: "GitHub sign-in", OK: true}, {Name: "containers", OK: true},
			{Name: "coding tools", OK: true, Detail: "claude, codex"}}
	}
	r.app.ClaudeToken = func() (string, error) { return "/h/claude.token", nil }
	r.app.GitHubStatus = func(context.Context) cli.RepoState {
		return cli.RepoState{Message: "no login is chosen yet; this folder is not a GitHub repo Hexaship can reach.", Unreachable: true}
	}
	return r
}

const readyDoctor = `✓ Git
✓ GitHub sign-in
✓ Containers
✓ Coding agents   Claude, Codex
! Repository      not reachable from this folder
! Claude sign-in is saved on this computer. Agents use it only while they run  Details: hexaship doctor --verbose
Not ready. Next: run ` + "`hexaship doctor`" + ` inside your repo's checkout
`

// #94: marks, one naming scheme in one column, one line about the token, and only the next command at the end.
func TestDoctorOutput(t *testing.T) {
	r := readyRig(t)
	r.code(0, "doctor")
	if got := r.out.String(); got != readyDoctor {
		t.Fatalf("got:\n%s\nwant:\n%s", got, readyDoctor)
	}

	r.app.Doctor = func() []cli.Tool {
		return []cli.Tool{{Name: "git", OK: true}, {Name: "containers", TimedOut: true, Fix: "No answer."},
			{Name: "settings", Fix: "Fix it."}, {Name: "coding tools", Fix: "Install and sign in to Claude Code or Codex."}}
	}
	r.app.GitHubStatus = func(context.Context) cli.RepoState {
		return cli.RepoState{Message: "Ready: the Hexaship App is installed on acme/app.", Ready: true}
	}
	r.code(1, "doctor")
	want := `✓ Git
! Containers      timed out. No answer.
x Settings        Fix it.
x Coding agents   Install and sign in to Claude Code or Codex.
✓ Repository      Ready: the Hexaship App is installed on acme/app.
! Claude sign-in is saved on this computer. Agents use it only while they run  Details: hexaship doctor --verbose
Not ready. Next: hexaship doctor
`
	if got := r.out.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// The last line is the one command that gets on with it.
func TestDoctorEndsWithTheNextCommand(t *testing.T) {
	image := cli.Tool{Name: "containers", Fix: "Install podman, then run `hexaship doctor --install` once to build the image."}
	signIn := cli.Tool{Name: "GitHub sign-in", Fix: "You are not signed in with gh; run `gh auth login`."}
	slow := cli.Tool{Name: "git", TimedOut: true, Fix: "No answer: run `hexaship doctor` again."}
	for name, c := range map[string]struct {
		tools []cli.Tool
		last  string
	}{
		"nothing missing":        {nil, "Ready. Next: hexaship init"}, // the repo below can push
		"no image":               {[]cli.Tool{image}, "Not ready. Next: hexaship doctor --install"},
		"the first problem":      {[]cli.Tool{slow, signIn, image}, "Not ready. Next: gh auth login"},
		"only timed out":         {[]cli.Tool{slow}, "Not ready. Next: hexaship doctor"},
		"a fix with no command":  {[]cli.Tool{{Name: "git", Fix: "Install git."}, image}, "Not ready. Next: hexaship doctor"},
		"a repo problem is none": {[]cli.Tool{{Name: "git", OK: true}}, "Ready. Next: hexaship init"},
	} {
		r := readyRig(t)
		r.app.GitHubStatus = func(context.Context) cli.RepoState {
			return cli.RepoState{Message: "Ready: the Hexaship App is installed on acme/app.", Ready: true}
		}
		r.app.Doctor = func() []cli.Tool { return c.tools }
		r.run("doctor")
		lines := strings.Split(strings.TrimSuffix(r.out.String(), "\n"), "\n")
		if got := lines[len(lines)-1]; got != c.last {
			t.Errorf("%s: last line %q, want %q", name, got, c.last)
		}
	}
}

// onlyThese makes the named coding tools the ones installed on this computer.
func onlyThese(t *testing.T, names ...string) {
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", t.TempDir())
}

// --verbose has the long words about both sign-ins; without it there is one line.
func TestDoctorVerboseSignIns(t *testing.T) {
	onlyThese(t, "claude", "codex")
	r := readyRig(t)
	long := []string{"To revoke it: remove it at claude.ai", "Anthropic does not document", "Deleting the file does not revoke it",
		"code in it can spend your AI allowance"}
	r.code(0, "doctor")
	for _, s := range long {
		if strings.Contains(r.out.String(), s) {
			t.Errorf("by default: %q in\n%s", s, r.out)
		}
	}
	r.code(0, "doctor", "--verbose")
	got := r.out.String()
	for _, s := range append(long, "! Claude sign-in  Saved in /h/claude.token (not tried", "! Codex sign-in   Your login stays on this computer",
		"! Repository      no login is chosen yet; this folder is not a GitHub repo Hexaship can reach.") {
		if !strings.Contains(got, s) {
			t.Errorf("--verbose: no %q in\n%s", s, got)
		}
	}
	if strings.Contains(got, "Details: hexaship doctor") || !strings.HasSuffix(got, "Not ready. Next: run `hexaship doctor` inside your repo's checkout\n") {
		t.Error(got)
	}

	// A token that is not saved is still said, unless claude is not there to want one.
	r.app.ClaudeToken = func() (string, error) { return "", os.ErrNotExist }
	r.code(0, "doctor")
	if !strings.Contains(r.out.String(), "! Claude sign-in is not saved for containers  Details: hexaship doctor --verbose\n") {
		t.Error(r.out)
	}
	// A token file that is there and cannot be used is not one that was never saved.
	file := filepath.Join(t.TempDir(), "claude.token")
	if err := os.WriteFile(file, []byte("cut"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.app.ClaudeToken = func() (string, error) { return file, os.ErrPermission }
	r.code(0, "doctor")
	if got := r.out.String(); !strings.Contains(got, "! Claude sign-in is saved but cannot be used  Details: hexaship doctor --verbose\n") ||
		strings.Contains(got, "not saved") {
		t.Error(got)
	}

	r.app.ClaudeToken = func() (string, error) { return "", os.ErrNotExist }
	r.app.Doctor = func() []cli.Tool { return []cli.Tool{{Name: "coding tools", OK: true, Detail: "codex"}} }
	r.code(0, "doctor")
	if strings.Contains(r.out.String(), "Claude") {
		t.Error(r.out)
	}

	// With no codex on this computer, --verbose says nothing about its sign-in.
	onlyThese(t, "claude")
	r.code(0, "doctor", "--verbose")
	if got := r.out.String(); strings.Contains(got, "Codex sign-in") || !strings.Contains(got, "! Claude sign-in  ") {
		t.Error(got)
	}
}

// Colour is for a terminal only, and NO_COLOR turns it off. The marks and words are the same either way.
func TestColourOnlyOnATerminal(t *testing.T) {
	r := readyRig(t)
	r.app.OutTTY = true
	r.code(0, "doctor")
	got := r.out.String()
	for _, want := range []string{"\x1b[32m✓\x1b[0m Git", "\x1b[33m!\x1b[0m Repository"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	r.app.Doctor = func() []cli.Tool { return []cli.Tool{{Name: "git", Fix: "Install git."}} }
	r.code(1, "doctor")
	if !strings.Contains(r.out.String(), "\x1b[31mx\x1b[0m Git") {
		t.Errorf("%q", r.out)
	}

	for name, set := range map[string]func(r *rig){
		"not a terminal": func(*rig) {},
		"NO_COLOR":       func(r *rig) { r.app.OutTTY, r.envVar = true, []string{"NO_COLOR=1"} },
	} {
		r := readyRig(t)
		set(r)
		r.code(0, "doctor")
		if r.out.String() != readyDoctor {
			t.Errorf("%s: %q", name, r.out)
		}
	}
}

// --json is what scripts and agents read: how the text looks changes nothing in it.
func TestDoctorAndInitJSONKeys(t *testing.T) {
	r := readyRig(t)
	r.app.Cwd = t.TempDir()
	r.app.Doctor = func() []cli.Tool {
		return []cli.Tool{{Name: "git", OK: true}, {Name: "containers", TimedOut: true, Detail: "timed out", Fix: "No answer."},
			{Name: "coding tools", OK: true, Detail: "claude, codex"}}
	}
	r.code(1, "doctor", "--json")
	plain := r.out.String()
	r.app.OutTTY = true
	r.code(1, "doctor", "--json", "--verbose")
	if r.out.String() != plain {
		t.Errorf("--verbose or a terminal changed --json:\n%s\n%s", plain, r.out)
	}
	var d map[string]json.RawMessage
	if err := json.Unmarshal([]byte(plain), &d); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(d)); !slices.Equal(got, []string{"claude_token", "codex_login", "github", "ok", "tools"}) {
		t.Error(got)
	}
	const tools = `[{"name":"git","ok":true},{"name":"containers","ok":false,"timed_out":true,"detail":"timed out","fix":"No answer."},` +
		`{"name":"coding tools","ok":true,"detail":"claude, codex"}]`
	var seen []cli.Tool
	if err := json.Unmarshal(d["tools"], &seen); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(seen); string(b) != tools {
		t.Errorf("tools: %s", b)
	}
	if !strings.HasPrefix(string(d["claude_token"]), `"claude token: saved in `) || !strings.HasPrefix(string(d["codex_login"]), `"codex: your login`) {
		t.Error(plain)
	}

	r.code(0, "init", "--json")
	var in map[string]json.RawMessage
	if err := json.Unmarshal(r.out.Bytes(), &in); err != nil {
		t.Fatal(err)
	}
	want := []string{"app_imported", "github", "github_login", "install_url", "next", "profile", "profile_path", "profile_written", "tools"}
	if got := slices.Sorted(maps.Keys(in)); !slices.Equal(got, want) {
		t.Error(got)
	}
	if strings.Contains(r.out.String(), "\x1b") || !strings.HasPrefix(string(in["github"]), `"no login is chosen yet; `) {
		t.Error(r.out)
	}
}
