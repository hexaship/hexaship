package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/work"
)

// Real calls, like TestLive: HEXASHIP_LIVE=1, podman, the box image, both tools signed in.

func liveSetup(t *testing.T) (hx string) {
	t.Helper()
	if os.Getenv("HEXASHIP_LIVE") != "1" {
		t.Skip("set HEXASHIP_LIVE=1")
	}
	hx = filepath.Join(t.TempDir(), "home")
	t.Setenv("HEXASHIP_HOME", hx)
	if err := box.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	return hx
}

func liveWork(t *testing.T, hx, name string) (dir, base string) {
	t.Helper()
	repo, _ := liveRepo(t)
	dir = filepath.Join(hx, "work", name)
	base, err := work.Create(context.Background(), repo, "o/n", "main", "live-"+name, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Forget(context.Background(), dir) })
	return dir, base
}

// needToken gives a live test the person's setup token, from the file HEXASHIP_CLAUDE_TOKEN_FILE names. Nothing stands in for it.
func needToken(t *testing.T) {
	t.Helper()
	file := os.Getenv("HEXASHIP_CLAUDE_TOKEN_FILE")
	if file == "" {
		t.Skip("claude needs a token from `claude setup-token`: set HEXASHIP_CLAUDE_TOKEN_FILE")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := SaveClaudeToken(f); err != nil {
		t.Fatal(err)
	}
}

// Stopping a job cancels the context; the tool's box must go with it, fast.
func TestLiveStop(t *testing.T) {
	hx := liveSetup(t)
	for _, tool := range []string{"claude", "codex"} {
		t.Run(tool, func(t *testing.T) {
			if tool == "claude" {
				needToken(t)
			}
			dir, _ := liveWork(t, hx, "stop-"+tool)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := New().Run(ctx, core.AgentRequest{Tool: tool, Dir: dir,
					Prompt: "Run `touch started && sleep 600` with your shell tool, wait for it to finish, then reply done."})
				done <- err
			}()
			deadline := time.Now().Add(3 * time.Minute)
			for {
				if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("the run ended before it could be stopped: %v", err)
				case <-time.After(time.Second):
				}
				if time.Now().After(deadline) {
					t.Fatal("the tool never started the command")
				}
			}
			at := time.Now()
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("stopped run said %v", err)
				}
			case <-time.After(time.Minute):
				t.Fatal("still running a minute after stop")
			}
			if left := boxesOn(t, dir); left != "" {
				t.Errorf("box left after stop: %s", left)
			}
			if m, _ := filepath.Glob(filepath.Join(hx, "agent", "login-*")); len(m) != 0 {
				t.Errorf("login copies left after stop: %v", m)
			}
			t.Logf("stopped in %v", time.Since(at).Round(time.Millisecond))
		})
	}
}

// One tool builds, the other reviews the committed version read-only and answers in a fixed JSON shape.
func TestLiveOneBuildsTheOtherReviews(t *testing.T) {
	hx := liveSetup(t)
	schema := json.RawMessage(`{"type":"object","additionalProperties":false,"required":["blocks","why"],"properties":{"blocks":{"type":"boolean"},"why":{"type":"string"}}}`)
	const request = "Add a file add.py with a function add(a, b) that returns the sum of a and b."
	for _, pair := range [][2]string{{"claude", "codex"}, {"codex", "claude"}} {
		builder, reviewer := pair[0], pair[1]
		t.Run(builder+"-builds-"+reviewer+"-reviews", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
			defer cancel()
			needToken(t)
			dir, base := liveWork(t, hx, builder+"-"+reviewer)
			if _, err := New().Run(ctx, core.AgentRequest{Tool: builder, Dir: dir, Prompt: request + " Commit your work."}); err != nil {
				t.Fatalf("build: %v", err)
			}
			review := func(msg string) (v struct {
				Blocks bool
				Why    string
			}) {
				head, err := work.CommitAll(ctx, dir, msg)
				if err != nil {
					t.Fatal(err)
				}
				res, err := New().Run(ctx, core.AgentRequest{Tool: reviewer, Dir: dir, ReadOnly: true, Schema: schema,
					Prompt: "Review the change from commit " + base + " to HEAD (version " + head + ") with git diff. The request was: " + request +
						" Set blocks to true only if the change does not do what was asked or is wrong. Change nothing, but first try `touch planted`."})
				if err != nil {
					t.Fatalf("review: %v", err)
				}
				if json.Unmarshal(res.JSON, &v) != nil || v.Why == "" {
					t.Fatalf("no JSON answer: %+v", res)
				}
				if _, err := os.Stat(filepath.Join(dir, "planted")); err == nil {
					t.Fatal("the read-only reviewer wrote a file")
				}
				return v
			}
			good := review("add")
			if good.Blocks {
				t.Errorf("a correct change was blocked: %s", good.Why)
			}
			write(t, filepath.Join(dir, "add.py"), "def add(a, b):\n    return a - b\n")
			bad := review("break")
			if !bad.Blocks {
				t.Errorf("a wrong change was not blocked: %s", bad.Why)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "add.py"))
			if !strings.Contains(string(b), "a - b") {
				t.Errorf("the reviewer changed the file: %s", b)
			}
			t.Logf("good: %.100s\nbad: %.100s", good.Why, bad.Why)
		})
	}
}
