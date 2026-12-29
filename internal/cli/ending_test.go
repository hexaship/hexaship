//go:build linux

package cli_test

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
)

// Doctor never says Ready while something stands in the way of a job (the follow-up to #94). What does:
// a failed or timed out check; a ready claude with no usable token; an amber Repository line. The settings lines and the
// Codex allowance note do not.
func TestDoctorSaysReadyOnlyWhenNothingBlocksAJob(t *testing.T) {
	const build, init = `Ready. Next: hexaship build "what you want"`, "Ready. Next: hexaship init"
	ok := func(agents string) []cli.Tool {
		return []cli.Tool{{Name: "git", OK: true}, {Name: "GitHub sign-in", OK: true}, {Name: "containers", OK: true},
			{Name: "coding tools", OK: true, Detail: agents}}
	}
	push := cli.RepoState{Message: "Ready: the Hexaship App is installed on acme/app.", Ready: true}
	amberRepo := func(next string) cli.RepoState {
		return cli.RepoState{Message: "something about this repo", Next: next}
	}
	redImage := cli.Tool{Name: "containers", Fix: "Install podman, then run `hexaship doctor --install` once to build the image."}
	slow := cli.Tool{Name: "git", TimedOut: true, Detail: "timed out", Fix: "No answer in time, so this was not checked."}

	for name, c := range map[string]struct {
		tools    []cli.Tool
		token    bool // the claude token is saved and usable
		repo     cli.RepoState
		settings bool // the repo has check settings
		verbose  bool
		last     string
	}{
		"all ok, with settings":                          {ok("claude, codex"), true, push, true, false, build},
		"all ok, without settings":                       {ok("claude, codex"), true, push, false, false, init},
		"all ok, verbose keeps the Codex note out of it": {ok("claude, codex"), true, push, true, true, build},

		"no token, claude only":             {ok("claude"), false, push, true, false, "Not ready. Next: hexaship setup"},
		"no token, claude and codex":        {ok("claude, codex"), false, push, true, false, "Not ready. Next: hexaship setup"},
		"no token, codex only":              {ok("codex"), false, push, true, false, build},
		"no token, codex only, no settings": {ok("codex"), false, push, false, false, init},
		"no token, no coding tools line":    {[]cli.Tool{{Name: "git", OK: true}}, false, push, true, false, "Not ready. Next: hexaship setup"},
		"token beats a ready repository":    {ok("claude"), false, amberRepo("hexaship init --github own (or --github app)"), true, false, "Not ready. Next: hexaship setup"},

		"repo: no login chosen":         {ok("claude"), true, amberRepo("hexaship init --github own (or --github app)"), true, false, "Not ready. Next: hexaship init --github own (or --github app)"},
		"repo: no App yet":              {ok("claude"), true, amberRepo("hexaship init --github own (or --github app)"), true, false, "Not ready. Next: hexaship init --github own (or --github app)"},
		"repo: App not installed":       {ok("claude"), true, amberRepo("install the Hexaship App on acme/app (https://github.com/apps/x/installations/new), then run `hexaship doctor`"), true, false, "Not ready. Next: install the Hexaship App on acme/app (https://github.com/apps/x/installations/new), then run `hexaship doctor`"},
		"repo: folder not reachable":    {ok("claude"), true, cli.RepoState{Message: "no login is chosen yet; this folder is not a GitHub repo Hexaship can reach.", Unreachable: true}, true, false, "Not ready. Next: run `hexaship doctor` inside your repo's checkout"},
		"repo: own login cannot push":   {ok("claude"), true, amberRepo(""), true, false, "Not ready. Next: fix the Repository line above, then run `hexaship doctor`"},
		"repo: amber, verbose":          {ok("claude"), true, amberRepo("hexaship init --github own (or --github app)"), true, true, "Not ready. Next: hexaship init --github own (or --github app)"},
		"repo: asking GitHub timed out": {ok("claude"), true, cli.RepoState{Message: "timed out asking GitHub", Next: "hexaship doctor"}, true, false, "Not ready. Next: hexaship doctor"},

		"a timed out check":               {[]cli.Tool{slow, ok("claude")[3]}, true, push, true, false, "Not ready. Next: hexaship doctor"},
		"a red check, token and repo too": {[]cli.Tool{redImage, ok("claude")[3]}, false, amberRepo("hexaship init --github own (or --github app)"), true, false, "Not ready. Next: hexaship doctor --install"},
		"a red check":                     {[]cli.Tool{redImage, ok("claude")[3]}, true, push, true, false, "Not ready. Next: hexaship doctor --install"},
	} {
		s := newSetupRig(t)
		s.imageReady = true
		s.app.Doctor = func() []cli.Tool { return c.tools }
		s.app.GitHubStatus = func(context.Context) cli.RepoState { return c.repo }
		if c.token {
			s.saved = "x"
		}
		s.h.Work.Profile = ""
		if c.settings {
			s.h.Work.Profile = `{"test":"make test"}`
		}
		args := []string{"doctor"}
		if c.verbose {
			args = append(args, "--verbose")
		}
		s.run(args...)
		lines := strings.Split(strings.TrimSuffix(s.out.String(), "\n"), "\n")
		got := lines[len(lines)-1]
		if got != c.last {
			t.Errorf("%s: last line %q, want %q\n%s", name, got, c.last, s.out)
		}
		if strings.HasPrefix(got, "Ready.") && strings.Contains("\n"+s.out.String(), "\nx ") {
			t.Errorf("%s: Ready with a red check:\n%s", name, s.out)
		}
	}
}

// init and setup share the printer: the same blockers, the same words.
func TestInitAndSetupEndingsFollowTheSameRule(t *testing.T) {
	push := cli.RepoState{Message: "Ready: the Hexaship App is installed on acme/app.", Ready: true}
	amber := cli.RepoState{Message: "No GitHub login chosen yet.", Next: "hexaship init --github own (or --github app)"}

	r := readyRig(t)
	r.app.Cwd = t.TempDir()
	r.app.GitHubStatus = func(context.Context) cli.RepoState { return push }
	r.code(0, "init")
	if got := r.out.String(); !strings.HasSuffix(got, "\nReady. Next: git add .hexaship.json && git commit -m \"Add .hexaship.json\" && git push\n") {
		t.Errorf("init, nothing in the way:\n%s", got)
	}

	r = readyRig(t)
	r.app.Cwd = t.TempDir()
	r.app.GitHubStatus = func(context.Context) cli.RepoState { return amber }
	r.code(0, "init")
	if got := r.out.String(); !strings.HasSuffix(got, "\nNot ready. Next: hexaship init --github own (or --github app)\n") {
		t.Errorf("init, repository amber:\n%s", got)
	}

	r = readyRig(t)
	r.app.Cwd = t.TempDir()
	r.app.GitHubStatus = func(context.Context) cli.RepoState { return push }
	r.app.ClaudeToken = func() (string, error) { return "", os.ErrNotExist }
	r.code(0, "init")
	if got := r.out.String(); !strings.HasSuffix(got, "\nNot ready. Next: hexaship setup\n") {
		t.Errorf("init, no claude token:\n%s", got)
	}

	// setup: the repository line left amber (here no way to install, so no link) is the first thing under Not ready.
	s := newSetupRig(t)
	s.saved, s.login, s.imageReady = "x", "own", true
	s.app.GitHubStatus = func(context.Context) cli.RepoState { return amber }
	s.app.In = strings.NewReader("y\n")
	s.code(0, "setup")
	if got := s.out.String(); !strings.Contains(got, "\nNot ready. Next:\n  hexaship init --github own (or --github app)\n") || strings.Contains(got, "\nReady. Next") {
		t.Errorf("setup, repository amber:\n%s", got)
	}
}

// --json is what scripts read: it keeps exactly its keys, and has no second opinion on readiness.
func TestDoctorJSONHasNoNext(t *testing.T) {
	r := readyRig(t)
	r.code(0, "doctor", "--json")
	var out map[string]any
	if err := json.Unmarshal(r.out.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	got := slices.Sorted(maps.Keys(out))
	if want := []string{"claude_token", "codex_login", "github", "ok", "tools"}; !slices.Equal(got, want) {
		t.Errorf("doctor --json keys %v, want %v", got, want)
	}
}

// Inside setup the claude token is not asked for by running setup again: the token command is the step.
func TestSetupNamesTheTokenCommandNotSetup(t *testing.T) {
	s := newSetupRig(t)
	s.saved, s.login, s.imageReady = "x", "own", true
	asked := 0
	s.app.ClaudeToken = func() (string, error) { // there for setup's own step, gone by the last check
		if asked++; asked == 1 {
			return "/h/claude.token", nil
		}
		return "", os.ErrNotExist
	}
	s.app.In = strings.NewReader("y\n")
	s.code(0, "setup")
	if got := s.out.String(); !strings.Contains(got, "\nNot ready. Next:\n  hexaship init --claude-token-file -\n") || strings.Contains(got, "Next: hexaship setup") {
		t.Errorf("setup, no claude token at the end:\n%s", got)
	}
}
