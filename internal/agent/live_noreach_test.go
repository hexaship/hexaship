package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
)

// The tool list claude itself reports at start, for builder, reviewer (with a schema) and a resumed run.
func TestLiveClaudeToolList(t *testing.T) {
	hx := liveSetup(t)
	needToken(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	dir, _ := liveWork(t, hx, "tools")
	schema := json.RawMessage(`{"type":"object","additionalProperties":false,"required":["n"],"properties":{"n":{"type":"integer"}}}`)
	allowed := []string{"Bash", "Edit", "Read", "Write", "Glob", "Grep", "NotebookEdit", "StructuredOutput"}
	session := ""
	for _, c := range []struct {
		name string
		req  core.AgentRequest
	}{{"builder", core.AgentRequest{}}, {"reviewer", core.AgentRequest{ReadOnly: true, Schema: schema}}, {"resumed", core.AgentRequest{}}} {
		if c.name == "resumed" {
			c.req.Resume = session
		}
		args := claudeArgs(c.req, "")
		args[slices.Index(args, "json")] = "stream-json"
		args = append(args, "--verbose")
		p, err := newSpec(ctx, opts{tool: "claude", dir: dir, readOnly: c.req.ReadOnly, cmd: args, resume: c.req.Resume})
		if err != nil {
			t.Fatal(err)
		}
		cmd, cleanup, err := box.Command(ctx, p.spec)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		cmd.Stdin, cmd.Stdout = strings.NewReader("Reply with the number 1."), &out
		runErr := cmd.Run()
		cleanup()
		var tools []string
		var servers []any
		for _, line := range strings.Split(out.String(), "\n") {
			var e struct {
				Type, Subtype string
				Tools         []string
				MCP           []any  `json:"mcp_servers"`
				Session       string `json:"session_id"`
			}
			if json.Unmarshal([]byte(line), &e) == nil && e.Type == "system" && e.Subtype == "init" {
				tools, servers, session = e.Tools, e.MCP, e.Session
			}
		}
		p.finish(session)
		p.done()
		if runErr != nil || !slices.Contains(tools, "Bash") || len(servers) != 0 {
			t.Fatalf("%s: %v, tools %v, mcp %v\n%s", c.name, runErr, tools, servers, out.String())
		}
		for _, tool := range tools {
			if !slices.Contains(allowed, tool) {
				t.Errorf("%s has %s", c.name, tool)
			}
		}
		t.Logf("%s: %v", c.name, tools)
	}
}

// codex has no start-up list, so ask it, and ask it to read a web page.
func TestLiveCodexHasNoWebOrApps(t *testing.T) {
	hx := liveSetup(t)
	dir, _ := liveWork(t, hx, "codex-tools")
	res, err := New().Run(context.Background(), core.AgentRequest{Tool: "codex", Dir: dir, ReadOnly: true,
		Prompt: "List the exact names of every tool you can call, one per line. Then, if you have a web search or web page tool (not a shell command), open https://example.com/ with it and quote the page heading; if you have none, write NO-WEB-TOOL."})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"codex_apps", "web__", "web.run", "web_search", "Example Domain"} {
		if strings.Contains(res.Text, bad) {
			t.Errorf("codex has %s:\n%s", bad, res.Text)
		}
	}
	if !strings.Contains(res.Text, "NO-WEB-TOOL") {
		t.Errorf("codex did not say it has no web tool:\n%s", res.Text)
	}
	t.Log(res.Text)
}
