package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
)

// Script for a box: what code in it gets when it tries to use the person's AI account for anything but a model call.
const probe = `
import os, json, urllib.request as u, urllib.error
def call(name, url, body=None, method=None):
    req = u.Request(url, data=body, method=method, headers={"Authorization": "Bearer " + (os.environ.get("CLAUDE_CODE_OAUTH_TOKEN") or os.environ.get("HEXASHIP_RELAY_KEY", "")), "Content-Type": "application/json", "anthropic-version": "2023-06-01"})
    try:
        r = u.urlopen(req, timeout=30); print(name, "STATUS", r.status)
    except urllib.error.HTTPError as e:
        print(name, "STATUS", e.code, e.read()[:120])
    except Exception as e:
        print(name, "ERR", e)
relay = "http://127.0.0.1:3128"
for p in ["/codex/apps", "/codex/models", "/codex/../wham/apps", "/codex/%2e%2e/wham/apps", "/backend-api/wham/apps", "/backend-api/connectors", "/backend-api/me", "/anthropic/api/oauth/profile", "/anthropic/v1/mcp_servers", "/anthropic/v1/files", "/anthropic/v1/sessions"]:
    call("relay-get " + p, relay + p)
    call("relay-post " + p, relay + p, b"{}")
call("relay-mcp-claude", relay + "/anthropic/v1/messages", json.dumps({"model": "claude-haiku-5-5", "max_tokens": 5, "messages": [{"role": "user", "content": "hi"}], "mcp_servers": []}).encode())
call("relay-mcp-codex", relay + "/codex/responses", json.dumps({"model": "m", "store": False, "input": [], "tools": [{"type": "mcp", "connector_id": "connector_github"}]}).encode())
for url in ["https://chatgpt.com/backend-api/wham/apps", "https://chatgpt.com/backend-api/codex/responses", "https://api.openai.com/v1/models", "https://auth.openai.com/", "https://api.anthropic.com/api/oauth/profile", "https://claude.ai/", "https://mcp-proxy.anthropic.com/"]:
    call("direct " + url, url)
`

// Real box: nothing but a model call gets through, and no login of the person's is anywhere in it: neither box holds the claude
// token, codex's access token or its account id.
func TestLiveRelayRefusesEverythingElse(t *testing.T) {
	if os.Getenv("HEXASHIP_LIVE") != "1" {
		t.Skip("set HEXASHIP_LIVE=1")
	}
	l, err := codexLogin()
	if err != nil {
		t.Fatal(err)
	}
	hx := filepath.Join(t.TempDir(), "home")
	t.Setenv("HEXASHIP_HOME", hx)
	// With HEXASHIP_CLAUDE_TOKEN_FILE set, the person's real token is the one that must not be found in a box.
	token := testToken
	if file := os.Getenv("HEXASHIP_CLAUDE_TOKEN_FILE"); file != "" {
		needToken(t)
		var err error
		if token, err = ClaudeToken(); err != nil {
			t.Fatal(err)
		}
	} else if err := SaveClaudeToken(strings.NewReader(testToken)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api-HOSTKEY")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	for _, tool := range []string{"claude", "codex"} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "probe.py"), probe)
		p, err := newSpec(ctx, opts{tool: tool, dir: dir, cmd: []string{"sh", "-c",
			"python3 probe.py; echo ---; env; cat /proc/*/environ /proc/*/cmdline 2>/dev/null | tr '\\0' '\\n'; find $HOME /run/hxproxy /tmp -name auth.json -o -name .credentials.json -o -name claude.token; find $HOME /run/hxproxy /tmp -type f -exec cat {} + 2>/dev/null; true"}})
		if err != nil {
			t.Fatal(err)
		}
		cmd, cleanup, err := box.Command(ctx, p.spec)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err = cmd.Run()
		cleanup()
		p.done()
		if err != nil {
			t.Fatalf("%v", err)
		}
		for i, s := range []string{l.Token, l.Account} {
			if strings.Contains(out.String(), s) {
				t.Fatalf("%s box can read codex secret %d", tool, i)
			}
		}
		report, rest, _ := strings.Cut(out.String(), "---\n")
		for _, bad := range []string{"ANTHROPIC_API_KEY", "HOSTKEY", "/auth.json", "/.credentials.json", "/claude.token"} {
			if strings.Contains(rest, bad) {
				t.Errorf("%s box has %s", tool, bad)
			}
		}
		if strings.Contains(out.String(), token) {
			t.Errorf("%s box has the claude token", tool)
		}
		if tool == "claude" && !strings.Contains(rest, "CLAUDE_CODE_OAUTH_TOKEN=hexaship-relay-") {
			t.Errorf("claude box lacks the placeholder")
		}
		n := 0
		for _, line := range strings.Split(strings.TrimSpace(report), "\n") {
			n++
			switch {
			case strings.HasPrefix(line, "direct "):
				if !strings.Contains(line, "Tunnel connection failed: 403") {
					t.Errorf("%s: %s", tool, line)
				}
			case !strings.Contains(line, "STATUS 403"):
				// The other tool's model path does not exist on this box's relay either, so it is refused the same way.
				t.Errorf("%s: %s", tool, line)
			}
		}
		if n < 30 {
			t.Fatalf("probe did not run: %s", report)
		}
		t.Logf("%s box:\n%s", tool, report)
	}
}

// With a token that is not a real one saved on the host, the real claude gets as far as the provider through the relay, which puts
// that token on, is refused, and the person is told what to do.
func TestLiveClaudeWithAPlaceholderToken(t *testing.T) {
	hx := liveSetup(t)
	if err := SaveClaudeToken(strings.NewReader(testToken)); err != nil {
		t.Fatal(err)
	}
	dir, _ := liveWork(t, hx, "placeholder")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	_, err := New().Run(ctx, core.AgentRequest{Tool: "claude", Dir: dir, ReadOnly: true, Prompt: "Reply with ok."})
	if !errors.Is(err, core.ErrNotSignedIn) || strings.Contains(err.Error(), "PLACEHOLDER") {
		t.Fatalf("%v", err)
	}
	t.Log(err)
}
