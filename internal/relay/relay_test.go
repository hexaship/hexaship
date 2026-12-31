package relay

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

// realToken stands for the person's claude setup token, held on the host.
const realToken = "sk-ant-oat01-never-in-a-log"

// provided stands in for the AI provider. No network: CI's runner cannot connect to itself.
type provided func(*http.Request) (*http.Response, error)

func (f provided) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixture(t *testing.T, tool string) (*Relay, *[]*http.Request, *[]string) {
	t.Helper()
	var seen []*http.Request
	var bodies []string
	up := provided(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		seen, bodies = append(seen, r), append(bodies, string(b))
		res := &http.Response{StatusCode: 200, Header: http.Header{"Set-Cookie": {"s=1"}, "Content-Type": {"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader("data: ok\n\n"))}
		if strings.Contains(string(b), "redirect-me") {
			res.StatusCode, res.Header = http.StatusTemporaryRedirect, http.Header{"Location": {"/elsewhere"}}
		}
		return res, nil
	})
	login := func() (Login, error) { return Login{Token: realToken}, nil }
	if tool == "codex" {
		login = func() (Login, error) { return Login{Token: "REAL-TOKEN", Account: "acct-0001"}, nil }
	}
	r, err := New(tool, login)
	if err != nil {
		t.Fatal(err)
	}
	r.Transport = up
	return r, &seen, &bodies
}

func send(r *Relay, method, target, body string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/", strings.NewReader(body))
	req.URL.Path, req.URL.RawQuery, _ = strings.Cut(target, "?")
	req.Header.Set("Authorization", "Bearer "+r.Key())
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestModelCallsGetTheRealLogin(t *testing.T) {
	r, seen, bodies := fixture(t, "claude")
	body := `{"model":"m","messages":[{"role":"assistant","content":[{"type":"tool_use","name":"Read","input":{"file_id":"x","type":"url"}}]}],"tools":[{"name":"Read","input_schema":{"type":"object","properties":{"file_id":{"type":"file"}}}}]}`
	w := send(r, "POST", "/anthropic/v1/messages?beta=true", body, "anthropic-beta", "oauth-2025-04-20,mcp-client-2025-04-04,files-api-2025-04-14",
		"cookie", "c=1", "x-api-key", "k", "content-type", "application/json")
	if w.Code != 200 || w.Body.String() != "data: ok\n\n" || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("%d %q %v", w.Code, w.Body.String(), w.Header())
	}
	got := (*seen)[0]
	if got.Header.Get("Authorization") != "Bearer "+realToken || got.Header.Get("Anthropic-Beta") != "oauth-2025-04-20" ||
		got.Header.Get("Cookie") != "" || got.Header.Get("X-Api-Key") != "" || got.URL.Host != "api.anthropic.com" || got.URL.Path != "/v1/messages" || got.URL.RawQuery != "beta=true" || (*bodies)[0] != body {
		t.Errorf("sent %v %v", got.URL, got.Header)
	}

	r, seen, _ = fixture(t, "codex")
	w = send(r, "POST", "/codex/responses", `{"model":"m","store":false,"include":["reasoning.encrypted_content"],"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"f","tools":[{"type":"custom"},{"type":"function"}]}]}]}`,
		"chatgpt-account-id", "other")
	if w.Code != 200 || (*seen)[0].Header.Get("Chatgpt-Account-Id") != "acct-0001" || (*seen)[0].Header.Get("Authorization") != "Bearer REAL-TOKEN" || (*seen)[0].URL.String() != "https://chatgpt.com/backend-api/codex/responses" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestEverythingElseIsRefused(t *testing.T) {
	ok := map[string]string{"claude": `{"model":"m","messages":[]}`, "codex": `{"model":"m","store":false,"input":[]}`}
	path := map[string]string{"claude": "/anthropic/v1/messages", "codex": "/codex/responses"}
	for tool, paths := range map[string][]string{
		"claude": {"/anthropic/api/oauth/profile", "/anthropic/v1/files", "/anthropic/v1/mcp_servers", "/anthropic/v1/messages/batches", "/anthropic/v1/messages/../files", "/v1/messages", "/codex/responses", "/anthropic/v1/messages?x=1"},
		"codex":  {"/codex/models", "/codex/responses/compact", "/backend-api/wham/apps", "/codex/../wham/apps", "/anthropic/v1/messages", "/codex/responses?x=1"},
	} {
		r, seen, _ := fixture(t, tool)
		for _, p := range paths {
			if w := send(r, "POST", p, ok[tool]); w.Code != 403 {
				t.Errorf("%s %s: %d", tool, p, w.Code)
			}
		}
		if w := send(r, "GET", path[tool], ""); w.Code != 403 {
			t.Errorf("%s GET: %d", tool, w.Code)
		}
		if w := send(r, "POST", path[tool], ok[tool], "Upgrade", "websocket"); w.Code != 403 {
			t.Errorf("%s upgrade: %d", tool, w.Code)
		}
		if w := send(r, "POST", path[tool], ok[tool], "Content-Encoding", "zstd"); w.Code != 415 {
			t.Errorf("%s compressed: %d", tool, w.Code)
		}
		if len(*seen) != 0 {
			t.Errorf("%s: %d refused calls reached the provider", tool, len(*seen))
		}
	}
	for tool, bodies := range map[string][]string{
		"claude": {
			`{"model":"m","mcp_servers":[{"url":"https://x"}]}`,
			`{"model":"m","container":"c"}`,
			`{"model":"m","tools":[{"type":"web_search_20250305","name":"web_search"}]}`,
			`{"model":"m","tools":[{"type":"web_fetch_20250910"}]}`,
			`{"model":"m","tools":[{"type":"code_execution_20250825"}]}`,
			`{"model":"m","tools":[{"type":"mcp_toolset"}]}`,
			`{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"web_search_20250305"}}]}]}`,
			`{"model":"m","messages":[{"role":"user","content":[{"type":"document","source":{"type":"url","url":"https://x"}}]}]}`,
			`{"model":"m","messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":"f"}}]}]}`,
			`{"model":"m","tools":[],"tools":[{"type":"web_search_20250305"}]}`,
			`{"model":"m"}{"model":"m"}`,
			`[1]`, `null`, ``,
			`{"model":"m","messages":[{"role":"user","content":[{"type":"zzz"}]}]}`,
			`{"model":"m","messages":[{"role":"user","content":[{"type":"tool_result","content":[{"type":"zzz"}]}]}]}`,
			`{"model":"m","messages":[{"role":"user","content":[{"type":"document","source":{"type":"content","content":[{"type":"zzz"}]}}]}]}`,
			`{"model":"m","messages":[],"system":[{"type":"zzz"}]}`,
		},
		"codex": {
			`{"model":"m","input":[]}`,
			`{"model":"m","store":true,"input":[]}`,
			`{"model":"m","store":false,"previous_response_id":"r"}`,
			`{"model":"m","store":false,"prompt":{"id":"p"}}`,
			`{"model":"m","store":false,"background":true}`,
			`{"model":"m","store":false,"include":["file_search_call.results"]}`,
			`{"model":"m","store":false,"tools":[{"type":"mcp","connector_id":"connector_github"}]}`,
			`{"model":"m","store":false,"tools":[{"type":"web_search"}]}`,
			`{"model":"m","store":false,"input":[{"type":"additional_tools","tools":[{"type":"namespace","tools":[{"type":"code_interpreter"}]}]}]}`,
			`{"model":"m","store":false,"input":[{"type":"item_reference","id":"x"}]}`,
			`{"model":"m","store":false,"input":[{"type":"message","content":[{"type":"input_image","image_url":"https://x"}]}]}`,
			`{"model":"m","store":false,"input":[{"type":"message","content":[{"type":"input_file","file_id":"f"}]}]}`,
			`{"model":"m","store":false,"store":true}`,
			`{"model":"m","store":false,"input":[{"id":"msg_1"}]}`,
			`{"model":"m","store":false,"input":[{"type":"zzz"}]}`,
			`{"model":"m","store":false,"input":[{"type":"message","content":[{"type":"zzz"}]}]}`,
			`{"model":"m","store":false,"input":[{"type":"function_call_output","output":{"type":"zzz"}}]}`,
		},
	} {
		r, seen, _ := fixture(t, tool)
		for _, b := range bodies {
			if w := send(r, "POST", path[tool], b); w.Code != 403 {
				t.Errorf("%s %s: %d", tool, b, w.Code)
			}
		}
		if len(*seen) != 0 {
			t.Errorf("%s: %d refused calls reached the provider", tool, len(*seen))
		}
	}
}

func TestRedirectsAreNotFollowedOrPassedOn(t *testing.T) {
	r, seen, _ := fixture(t, "claude")
	w := send(r, "POST", "/anthropic/v1/messages", `{"model":"redirect-me","messages":[]}`)
	if w.Code != 502 || w.Header().Get("Location") != "" || len(*seen) != 1 {
		t.Errorf("%d %v %d", w.Code, w.Header(), len(*seen))
	}
}

// Millions of tiny objects grow to many times their size once parsed. They are counted and refused before that happens.
func TestABodyOfManyValuesIsRefusedBeforeItIsParsed(t *testing.T) {
	r, seen, _ := fixture(t, "claude")
	body := []byte(`{"model":"m","messages":[` + strings.Repeat(`{},`, (maxBody-100)/3) + `{}]}`)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := r.check(body)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "too many values") {
		t.Fatalf("%v", err)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 100<<20 {
		t.Errorf("refusing it took %d MB", used>>20)
	}
	if w := send(r, "POST", "/anthropic/v1/messages", string(body)); w.Code != 403 || len(*seen) != 0 {
		t.Errorf("%d, %d calls", w.Code, len(*seen))
	}
}

func TestAnswersDoNotNameTheAccount(t *testing.T) {
	r, _, _ := fixture(t, "codex")
	r.Transport = provided(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content type %q", req.Header.Get("Content-Type"))
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "Anthropic-Organization-Id": {"org-12345678"},
			"X-Codex-Plan-Type": {"pro"}, "X-Request-Id": {"x"}},
			Body: io.NopCloser(strings.NewReader("data: {\"safety_identifier\":\"user-abc\",\"note\":\"acct-0001 org-12345678\",\"delta\":\"\\\"email\\\":\\\"a\\\"\"}\n\ndata: end"))}, nil
	})
	w := send(r, "POST", "/codex/responses", `{"model":"m","store":false,"input":[]}`, "content-type", "text/plain")
	want := "data: {\"safety_identifier\":null,\"note\":\"hidden hidden\",\"delta\":\"\\\"email\\\":\\\"a\\\"\"}\n\ndata: end"
	if w.Body.String() != want {
		t.Errorf("%q", w.Body.String())
	}
	if len(w.Header()) != 1 || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Errorf("headers %v", w.Header())
	}
}

// claude's token is put on by the relay and written nowhere: not in a refusal, not in an error, not in the log.
func TestTheLoginIsNeverShownOrLogged(t *testing.T) {
	t.Setenv("HEXASHIP_BOX_DEBUG", "1")
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	r, _, _ := fixture(t, "claude")
	said := ""
	for _, w := range []*httptest.ResponseRecorder{
		send(r, "POST", "/anthropic/v1/files", `{}`),
		send(r, "POST", "/anthropic/v1/messages", `{"mcp_servers":[]}`),
		send(r, "GET", "/anthropic/v1/messages", ``),
	} {
		said += w.Body.String()
	}
	r.Transport = provided(func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("broken: %v", req.Header)
	})
	w := send(r, "POST", "/anthropic/v1/messages", `{"model":"m","messages":[]}`)
	said += w.Body.String()
	if w.Code != 502 || strings.Contains(said, realToken) || strings.Contains(logged.String(), realToken) || logged.Len() == 0 {
		t.Errorf("%d answers %q log %q", w.Code, said, logged.String())
	}
}

// A claude box's call goes on with the host's login only, and no other key it sends; with no login on the host the
// call stops at the relay, and the token never comes back in an answer.
func TestClaudeGetsTheHostsTokenOnly(t *testing.T) {
	r, seen, _ := fixture(t, "claude")
	w := send(r, "POST", "/anthropic/v1/messages", `{"model":"m","messages":[]}`, "x-api-key", "sk-ant-api03-k")
	if w.Code != 200 || len(*seen) != 1 || (*seen)[0].Header.Get("Authorization") != "Bearer "+realToken || (*seen)[0].Header.Get("X-Api-Key") != "" {
		t.Fatalf("%d %v", w.Code, *seen)
	}
	r.Transport = provided(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("data: echo " + realToken + "\n"))}, nil
	})
	if w := send(r, "POST", "/anthropic/v1/messages", `{"model":"m","messages":[]}`); strings.Contains(w.Body.String(), realToken) {
		t.Errorf("token came back: %q", w.Body.String())
	}
	for _, l := range []func() (Login, error){
		func() (Login, error) { return Login{}, nil },
		func() (Login, error) { return Login{}, fmt.Errorf("no token") },
	} {
		r, seen, _ := fixture(t, "claude")
		r.login = l
		w := send(r, "POST", "/anthropic/v1/messages", `{"model":"m","messages":[]}`)
		if w.Code != 401 || len(*seen) != 0 || !strings.Contains(w.Body.String(), "claude setup-token") {
			t.Errorf("%d %q", w.Code, w.Body.String())
		}
	}
	if _, err := New("claude", nil); err == nil {
		t.Error("a relay with no login was made")
	}
}

// On macOS any program there can reach the relay's port: only a call with this run's stand-in login gets the person's.
func TestRelayRefusesACallWithoutThisRunsKey(t *testing.T) {
	r, _, _ := fixture(t, "claude")
	other, _, _ := fixture(t, "claude")
	for _, auth := range []string{"", "Bearer ", "Bearer hexaship-relay-placeholder", "Bearer " + other.Key(), r.Key()} {
		if w := send(r, "POST", "/anthropic/v1/messages", `{"model":"m","messages":[]}`, "Authorization", auth); w.Code != http.StatusUnauthorized {
			t.Errorf("%q: %d", auth, w.Code)
		}
	}
	if w := send(r, "POST", "/anthropic/v1/messages", `{"model":"m","messages":[]}`); w.Code != http.StatusOK {
		t.Errorf("this run's box: %d %s", w.Code, w.Body)
	}
}
