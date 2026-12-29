package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
	"github.com/hexaship/hexaship/internal/core"
)

// mcpSession runs `hexaship mcp` on the rig with lines as its input. Each tool runs the rig's own commands, with no terminal,
// as the real server runs this program; it returns each tool result's text and whether it was an error.
func (r *rig) mcpSession(lines ...string) (texts []string, errs []bool) {
	r.t.Helper()
	r.app.MCPRun = func(ctx context.Context, args []string) (string, int, error) {
		var out bytes.Buffer
		inner := &cli.App{Eng: r.app.Eng, Out: &out, Err: &bytes.Buffer{}, In: strings.NewReader(""), Cwd: r.app.Cwd,
			Env: r.app.Env, TTY: false, Spawn: r.app.Spawn, Doctor: r.app.Doctor, GitHubStatus: r.app.GitHubStatus, GitHubLogin: r.app.GitHubLogin}
		code := inner.Run(ctx, args)
		return out.String(), code, nil
	}
	r.app.In = strings.NewReader(strings.Join(lines, "\n") + "\n")
	r.code(0, "mcp")
	dec := json.NewDecoder(strings.NewReader(r.out.String()))
	for dec.More() {
		var m struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if err := dec.Decode(&m); err != nil {
			r.t.Fatal(err)
		}
		if len(m.Result.Content) > 0 {
			texts, errs = append(texts, m.Result.Content[0].Text), append(errs, m.Result.IsError)
		}
	}
	return texts, errs
}

func tool(name string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	return string(b)
}

// An agent drives a job over MCP: build, status, show, then approve with the person's words on the checked version only.
func TestMCPDrivesAJob(t *testing.T) {
	r := newRig(t)
	texts, errs := r.mcpSession(tool("build", map[string]any{"request": "add the thing"}))
	if errs[0] || !strings.Contains(texts[0], `"id": "j1"`) {
		t.Fatalf("%v %v", texts, errs)
	}
	texts, errs = r.mcpSession(tool("status", nil))
	if errs[0] || !strings.Contains(texts[0], "j1") {
		t.Fatalf("%v %v", texts, errs)
	}
	id := r.spawn[len(r.spawn)-1]
	if _, err := r.h.Eng.Advance(ctx, id); err != nil {
		t.Fatal(err)
	}
	r.h.GH.Store, r.h.GH.JobID = r.h.Store, id
	for _, c := range []struct {
		call    string
		isErr   bool
		message string
	}{
		{tool("show", map[string]any{"id": id}), false, "head1ab"},
		{tool("approve", map[string]any{"id": id, "commit": "abcdef0", "said": "yes"}), true, "not the version that was checked"},
		{tool("approve", map[string]any{"id": id, "commit": "head1ab"}), true, "needs said"},
	} {
		texts, errs = r.mcpSession(c.call)
		if errs[0] != c.isErr || !strings.Contains(texts[0], c.message) {
			t.Fatalf("%v %v", texts, errs)
		}
	}
	if len(r.h.GH.Merged) != 0 {
		t.Fatal("merged early")
	}
	r.envVar = []string{"HEXASHIP_AGENT=1"} // the server runs inside a Hexaship agent
	r.app.Env = r.envVar
	texts, errs = r.mcpSession(tool("approve", map[string]any{"id": id, "commit": "head1ab", "said": "yes"}))
	if !errs[0] || !strings.Contains(texts[0], "Approving is for a person") || len(r.h.GH.Merged) != 0 {
		t.Fatalf("%v %v", texts, errs)
	}
	r.envVar, r.app.Env = nil, nil
	texts, errs = r.mcpSession(tool("approve", map[string]any{"id": id, "commit": "head1ab", "said": "Yes, ship it"}))
	if errs[0] || !strings.Contains(texts[0], "Merged") {
		t.Fatalf("%v %v", texts, errs)
	}
	j, _ := r.h.Store.Job(ctx, id)
	if j.State != core.Merged {
		t.Fatal(j.State)
	}
	ds, _ := r.h.Store.Decisions(ctx, id)
	if len(ds) == 0 || !strings.Contains(ds[len(ds)-1].Why, "Yes, ship it") {
		t.Fatalf("%+v", ds)
	}
}

// With no GitHub login chosen, build stops before planning, over MCP too.
func TestMCPBuildNeedsALogin(t *testing.T) {
	r := newRig(t)
	r.app.GitHubLogin = func() (string, error) { return "", nil }
	texts, errs := r.mcpSession(tool("build", map[string]any{"request": "add the thing"}))
	if !errs[0] || !strings.Contains(texts[0], "hexaship init --github own") || !strings.Contains(texts[0], "hexaship init --github app") {
		t.Fatalf("%v %v", texts, errs)
	}
	if jobs, _ := r.h.Store.Jobs(ctx); len(jobs) != 0 || len(r.spawn) != 0 || r.h.Plan.PlanCalls != 0 {
		t.Fatalf("a job was started: %d jobs, spawned %v", len(jobs), r.spawn)
	}
	r.app.GitHubLogin = func() (string, error) { return "own", nil }
	texts, errs = r.mcpSession(tool("build", map[string]any{"request": "add the thing"}))
	if errs[0] || !strings.Contains(texts[0], `"id": "j1"`) {
		t.Fatalf("%v %v", texts, errs)
	}
}
