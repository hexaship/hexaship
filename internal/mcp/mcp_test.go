package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type call struct{ args []string }

func serve(t *testing.T, code int, lines ...string) ([]map[string]any, []call) {
	t.Helper()
	var calls []call
	var mu sync.Mutex
	s := &Server{Version: "test", Run: func(_ context.Context, args []string) (string, int, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, call{args})
		return `{"message":"ran"}`, code, nil
	}}
	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	dec := json.NewDecoder(&out)
	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		got = append(got, m)
	}
	sort.SliceStable(got, func(i, j int) bool { // answers come as they finish; put them in id order
		a, _ := got[i]["id"].(float64)
		b, _ := got[j]["id"].(float64)
		return a < b
	})
	return got, calls
}

func callLine(name string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	return string(b)
}

func TestHandshakeAndList(t *testing.T) {
	got, calls := serve(t, 0,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"nope"}`,
	)
	if len(got) != 3 || len(calls) != 0 {
		t.Fatalf("%d answers, %d runs: %v", len(got), len(calls), got)
	}
	init := got[0]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-03-26" || init["instructions"] == "" {
		t.Errorf("%v", init)
	}
	var names []string
	for _, tl := range got[1]["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	want := []string{"build", "status", "inbox", "show", "answer", "approve", "reject", "retry", "stop", "resume", "doctor"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("tools %v", names)
	}
	if got[2]["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Errorf("%v", got[2])
	}
}

// Each tool is the command of the same name with --json; text an agent writes can never become an option.
func TestToolsAreTheCommands(t *testing.T) {
	for _, c := range []struct {
		tool string
		in   map[string]any
		want []string
	}{
		{"build", map[string]any{"request": "add a --help page", "with": "codex"}, []string{"build", "add a --help page", "--with=codex", "--json"}},
		{"build", map[string]any{"ticket": 12.0}, []string{"build", "--ticket=12", "--json"}},
		{"status", nil, []string{"status", "--json"}},
		{"show", map[string]any{"id": "j1"}, []string{"show", "j1", "--json"}},
		{"answer", map[string]any{"id": "j1", "answer": "the blue one"}, []string{"answer", "j1", "the blue one", "--json"}},
		{"approve", map[string]any{"id": "j1", "commit": "abc1234", "said": "yes --all, ship it"}, []string{"approve", "j1", "abc1234", "--said=yes --all, ship it", "--json"}},
		{"reject", map[string]any{"id": "j1", "why": "-- wrong"}, []string{"reject", "j1", "--why=-- wrong", "--json"}},
		{"stop", map[string]any{"all": true}, []string{"stop", "--all", "--json"}},
		{"resume", map[string]any{"said": "go on"}, []string{"resume", "--said=go on", "--json"}},
		{"doctor", map[string]any{}, []string{"doctor", "--json"}},
		{"doctor", map[string]any{"repo": true, "quick": true, "suggest": 2.0}, []string{"doctor", "--repo", "--quick", "--suggest=2", "--json"}},
		{"doctor", map[string]any{"repo": true, "suggest": 3.0, "suggest_extras": true}, []string{"doctor", "--repo", "--suggest=3", "--suggest-extras", "--json"}},
	} {
		got, calls := serve(t, 0, callLine(c.tool, c.in))
		if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, c.want) {
			t.Errorf("%s %v: ran %v", c.tool, c.in, calls)
			continue
		}
		res := got[0]["result"].(map[string]any)
		if res["isError"] != false || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "ran") {
			t.Errorf("%s: %v", c.tool, res)
		}
	}
}

// What would be refused, or could be read as an option, never runs.
func TestRefusedBeforeRunning(t *testing.T) {
	for _, c := range []struct {
		tool string
		in   map[string]any
	}{
		{"approve", map[string]any{"id": "j1", "commit": "abc1234"}},                           // no words from the person
		{"approve", map[string]any{"id": "j1", "commit": "abc1234", "said": "  "}},             // empty words
		{"approve", map[string]any{"id": "--yes", "commit": "abc1234", "said": "yes"}},         // an option as the id
		{"approve", map[string]any{"id": "j1", "commit": "abc1234 --yes", "said": "yes"}},      // two words as the commit
		{"approve", map[string]any{"id": "j1", "commit": "abc1234", "said": "y", "yes": true}}, // an argument it does not take
		{"answer", map[string]any{"id": "j1", "answer": "--note=x"}},
		{"build", map[string]any{}},
		{"build", map[string]any{"request": "x", "ticket": 3.0}},
		{"build", map[string]any{"ticket": 1.5}},
		{"build", map[string]any{"request": "x", "with": "gpt"}},
		{"stop", map[string]any{}},
		{"stop", map[string]any{"id": "j1", "all": true}},
		{"show", map[string]any{}},
		{"doctor", map[string]any{"quick": true}},
		{"doctor", map[string]any{"no_scorecard": true}},
		{"doctor", map[string]any{"suggest": 3.0}},
		{"doctor", map[string]any{"repo": true, "suggest_extras": true}},
		{"doctor", map[string]any{"repo": true, "said": "yes"}},
	} {
		got, calls := serve(t, 0, callLine(c.tool, c.in))
		res := got[0]["result"].(map[string]any)
		if len(calls) != 0 || res["isError"] != true {
			t.Errorf("%s %v: ran %v, %v", c.tool, c.in, calls, res)
		}
	}
}

// The command's exit code decides isError; a job that waits for the person (3) is not an error.
func TestExitCodes(t *testing.T) {
	for code, isErr := range map[int]bool{0: false, 1: true, 2: true} {
		got, _ := serve(t, code, callLine("status", nil))
		res := got[0]["result"].(map[string]any)
		if res["isError"] != isErr {
			t.Errorf("exit %d: %v", code, res)
		}
	}
}

// A slow call does not hold up a ping, and a cancelled call is cut off and says its outcome is unknown.
func TestSlowCallsDoNotBlockAndCanBeCancelled(t *testing.T) {
	started := make(chan struct{})
	s := &Server{Version: "test", Run: func(ctx context.Context, args []string) (string, int, error) {
		close(started)
		<-ctx.Done()
		return "", 1, ErrUnknown
	}}
	pr, pw := io.Pipe()
	var out syncBuf
	done := make(chan error)
	go func() { done <- s.Serve(context.Background(), pr, &out) }()
	io.WriteString(pw, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"doctor","arguments":{}}}`+"\n")
	<-started
	io.WriteString(pw, `{"jsonrpc":"2.0","id":8,"method":"ping"}`+"\n")
	for !strings.Contains(out.String(), `"id":8`) {
		time.Sleep(time.Millisecond)
	}
	if strings.Contains(out.String(), `"id":7`) {
		t.Fatal("the slow call answered early")
	}
	io.WriteString(pw, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`+"\n")
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "is not known") {
		t.Fatal(out.String())
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }
