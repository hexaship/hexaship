package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/agent"
)

func shortLimit(t *testing.T, d time.Duration) {
	old := checkLimit
	checkLimit = d
	t.Cleanup(func() { checkLimit = old })
}

type finder struct{ ready, slow []string }

func (f finder) Probe(context.Context) ([]string, []string) { return f.ready, f.slow }

// #84: a hung check is said to have timed out, and the ones after it are still checked.
func TestAHungCheckDoesNotFailTheNext(t *testing.T) {
	shortLimit(t, 200*time.Millisecond)
	release := make(chan struct{})
	defer close(release)
	fix := func(error) string { return "install it" }
	tools := doctor([]probe{
		{"hung", func(context.Context) (string, error) { <-release; return "", nil }, fix}, // does not even heed the limit
		{"next", func(ctx context.Context) (string, error) { return "here", ctx.Err() }, fix},
	})
	if h := tools[0]; h.OK || !h.TimedOut || h.Detail != "timed out" || strings.Contains(h.Fix, "install it") {
		t.Fatalf("hung: %+v", h)
	}
	if n := tools[1]; !n.OK || n.Detail != "here" {
		t.Fatalf("next: %+v", n)
	}
	var out strings.Builder
	(&App{Out: &out}).printTools(tools)
	if !strings.HasPrefix(out.String(), "! Hung            timed out. No answer in time") || strings.Contains(out.String(), "x ") {
		t.Fatal(out.String())
	}
}

// A coding tool that does not answer in time is not a missing one.
func TestASlowCodingToolIsNotMissing(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	list := checks(finder{slow: []string{"claude"}})
	got := list[len(list)-1].check()
	if got.Name != "coding tools" || got.OK || !got.TimedOut {
		t.Fatalf("%+v", got)
	}
	if got = checks(finder{})[len(list)-1].check(); got.TimedOut || got.Fix != "Install and sign in to Claude Code or Codex." {
		t.Fatalf("%+v", got)
	}
}

// #86 and #87, as the first user met them: `gh auth status` hangs when a token in the environment sits beside a stored
// login, though the stored login works. The sign-in is asked the way Hexaship uses it, and the coding tools are found,
// also the one in ~/.local/bin that this PATH lacks, where install.sh looks too.
func TestFirstRunSignInAndCodingTools(t *testing.T) {
	shortLimit(t, 5*time.Second)
	root := t.TempDir()
	bin, local := filepath.Join(root, "bin"), filepath.Join(root, ".local", "bin")
	for path, body := range map[string]string{
		filepath.Join(bin, "gh"): `case "$1 $2" in
"auth status") exec sleep 60 ;;
"api user") [ -z "$GH_TOKEN$GITHUB_TOKEN" ] && [ -f "$GH_CONFIG_DIR/hosts.yml" ] || { echo "run: gh auth login" >&2; exit 4; }; echo sam ;;
esac`,
		filepath.Join(local, "claude"):         "echo 2.0.0",
		filepath.Join(bin, "codex"):            "echo codex 1.0.0",
		filepath.Join(root, "gh", "hosts.yml"): "",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", root)
	t.Setenv("HEXASHIP_HOME", filepath.Join(root, "hexaship"))
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("GH_CONFIG_DIR", filepath.Join(root, "gh"))
	t.Setenv("GH_TOKEN", "not-a-real-token")

	got := map[string]Tool{}
	for _, p := range checks(agent.New()) {
		if p.name == "GitHub sign-in" || p.name == "coding tools" {
			got[p.name] = p.check()
		}
	}
	if s := got["GitHub sign-in"]; !s.OK {
		t.Fatalf("sign-in: %+v", s)
	}
	if c := got["coding tools"]; !c.OK || c.Detail != "claude, codex" {
		t.Fatalf("coding tools: %+v", c)
	}

	// Signed out, it says so and what to do, not that gh is to be installed.
	if err := os.Remove(filepath.Join(root, "gh", "hosts.yml")); err != nil {
		t.Fatal(err)
	}
	for _, p := range checks(agent.New()) {
		if p.name != "GitHub sign-in" {
			continue
		}
		if s := p.check(); s.OK || s.TimedOut || !strings.HasPrefix(s.Fix, "You are not signed in with gh") {
			t.Fatalf("signed out: %+v", s)
		}
	}
}

// The GitHub line has a limit too, and does not guess at the login when it runs out.
func TestAHungGitHubStatusSaysTimedOut(t *testing.T) {
	shortLimit(t, 50*time.Millisecond)
	status := bounded(func(ctx context.Context) RepoState {
		<-ctx.Done()
		return RepoState{Message: "the chosen login is your own", Ready: true}
	})
	if s := status(context.Background()); s.Ready || !strings.HasPrefix(s.Message, "timed out") {
		t.Fatal(s)
	}
}

// The checks run at the same time: each of these two waits for the other to have started.
func TestChecksRunTogether(t *testing.T) {
	shortLimit(t, 5*time.Second)
	a, b := make(chan struct{}), make(chan struct{})
	meet := func(mine, other chan struct{}) func(context.Context) (string, error) {
		return func(ctx context.Context) (string, error) {
			close(mine)
			select {
			case <-other:
				return "", nil
			case <-ctx.Done():
				return "", errors.New("never met") // a plain error after the limit still counts as timed out
			}
		}
	}
	for _, tool := range doctor([]probe{{"a", meet(a, b), nil}, {"b", meet(b, a), nil}}) {
		if !tool.OK {
			t.Fatalf("%+v", tool)
		}
	}
}

// A check that fails only because its limit ran out has timed out, whatever it says.
func TestAFailureAfterTheLimitIsATimeout(t *testing.T) {
	shortLimit(t, 50*time.Millisecond)
	p := probe{"git", func(ctx context.Context) (string, error) { <-ctx.Done(); return "", errors.New("git was not found") },
		func(error) string { return "Install git." }}
	for range 20 {
		if got := p.check(); !got.TimedOut {
			t.Fatalf("%+v", got)
		}
	}
}

// The sign-in's sentence ends in one full stop.
func TestSignInFixHasOneFullStop(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	fix := checks(finder{})[1].fix
	for _, said := range []string{"no network", "no network."} {
		if got := fix(errors.New(said)); got != "No network." {
			t.Fatal(got)
		}
	}
}
