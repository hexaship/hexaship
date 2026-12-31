// Package relay is the only way out of an agent box to its AI provider, and it lets through nothing but a model call: one method
// and path per provider, and a body that asks the provider only to answer. An unknown path, top-level field, tool type, input item
// type or content block type is refused, so a tool version that sends something new fails here until it is looked at. Other fields
// inside an item or block are not listed one by one; the ones known to reach elsewhere are refused.
//
// The login stays on the host for both tools: the box has a stand-in made for that run, the relay refuses a call without it,
// drops it and puts the real login on, only on a call it let through. The login is never logged, written to disk or shown in a refusal.
package relay

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Login is the person's login for one tool, held by the host: claude's setup token, or codex's short-lived access token.
type Login struct {
	Token   string
	Account string // ChatGPT account id
}

// keyPrefix begins the stand-in login a box is given. The rest is made at random for one run: it opens the relay of that run
// and nothing at the provider. On macOS the relay is behind a port on loopback, which any program there can connect to, so a
// call without it is refused.
const keyPrefix = "hexaship-relay-"

// The relay runs outside the box's memory limit, so what a box can make it hold is bounded: a body is at most maxBody, a box
// has at most maxCalls running, and a body is read into a tree only after its values are counted, a few at a time.
const (
	maxBody   = 32 << 20
	maxCalls  = 8
	maxValues = 300_000 // field names and values; a long real session has some thousands
)

// parsing is shared by all relays in this process: parsed JSON takes many times the size of its text.
var parsing = make(chan struct{}, 2)

type provider struct {
	prefix   string              // what the box puts before the path
	upstream string              // where the call really goes
	paths    map[string][]string // path after the prefix -> query strings allowed with it
	keys     []string            // top-level fields a model call may have
	headers  []string            // request headers passed on; a trailing * matches the rest of the name
}

var providers = map[string]provider{
	"claude": {
		prefix:   "/anthropic",
		upstream: "https://api.anthropic.com",
		paths:    map[string][]string{"/v1/messages": {"", "beta=true"}, "/v1/messages/count_tokens": {"", "beta=true"}},
		keys: []string{"model", "messages", "system", "max_tokens", "metadata", "stream", "tools", "tool_choice", "thinking",
			"temperature", "top_p", "top_k", "stop_sequences", "context_management", "output_config", "output_format", "service_tier"},
		headers: []string{"authorization", "accept", "user-agent", "anthropic-version", "anthropic-beta", "anthropic-dangerous-direct-browser-access",
			"x-app", "x-claude-code-session-id", "x-stainless-*"},
	},
	"codex": {
		prefix:   "/codex",
		upstream: "https://chatgpt.com/backend-api/codex",
		paths:    map[string][]string{"/responses": {""}},
		keys: []string{"model", "input", "instructions", "tools", "tool_choice", "parallel_tool_calls", "reasoning", "store", "stream",
			"include", "prompt_cache_key", "text", "client_metadata", "service_tier"},
		headers: []string{"accept", "user-agent", "originator", "session-id", "session_id", "thread-id", "conversation_id",
			"openai-beta", "x-client-request-id", "x-codex-*", "x-openai-internal-codex-responses-lite"},
	},
}

// claudeBetas are the anthropic-beta features passed on, by name without the date. Others are dropped: a beta is how a request
// turns on things the provider does itself (connectors to other services, running code, reading uploaded files).
var claudeBetas = []string{"claude-code-", "oauth-", "interleaved-thinking-", "context-management-", "per-turn-control-",
	"mid-conversation-", "thinking-token-count-", "effort-", "extended-cache-ttl-", "prompt-caching-", "structured-outputs-",
	"context-1m-", "fine-grained-tool-streaming-", "token-efficient-tools-", "redact-thinking-", "advanced-tool-use-", "tool-search-tool-",
	"task-budgets-"}

// Relay is the http.Handler a box's model calls arrive at.
type Relay struct {
	tool  string
	p     provider
	login func() (Login, error)
	calls chan struct{}
	key   string

	// Transport is only changed by tests.
	Transport http.RoundTripper
}

// New makes the relay for one tool. login is asked before every call, so a login renewed or replaced on the host during a run is
// picked up.
func New(tool string, login func() (Login, error)) (*Relay, error) {
	p, ok := providers[tool]
	if !ok {
		return nil, errors.New("relay: unknown tool")
	}
	if login == nil {
		return nil, errors.New("relay: no login")
	}
	b := make([]byte, 16)
	rand.Read(b)
	return &Relay{tool: tool, p: p, login: login, calls: make(chan struct{}, maxCalls), key: keyPrefix + hex.EncodeToString(b),
		Transport: http.DefaultTransport}, nil
}

// Key is the stand-in login the tool in the box sends with each call.
func (r *Relay) Key() string { return r.key }

// BaseURL is what the tool in the box is pointed at, given the address the box reaches the relay on.
func (r *Relay) BaseURL(addr string) string { return "http://" + addr + r.p.prefix }

func (r *Relay) refuse(w http.ResponseWriter, code int, why string) {
	// The path and reason only: never headers or bodies.
	if os.Getenv("HEXASHIP_BOX_DEBUG") != "" {
		log.Printf("box relay: refused: %s", why)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": "Hexaship's relay refused this: " + why}})
	w.Write(b)
}

func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	path, ok := strings.CutPrefix(req.URL.EscapedPath(), r.p.prefix)
	queries, known := r.p.paths[path]
	switch {
	case subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+r.key)) != 1:
		r.refuse(w, http.StatusUnauthorized, "not this run's box")
		return
	case !ok || !known:
		r.refuse(w, http.StatusForbidden, req.Method+" "+req.URL.EscapedPath()+" is not a model call")
		return
	case req.Method != http.MethodPost:
		r.refuse(w, http.StatusForbidden, req.Method+" is not a model call")
		return
	case !slices.Contains(queries, req.URL.RawQuery):
		r.refuse(w, http.StatusForbidden, "that query is not allowed")
		return
	case req.Header.Get("Upgrade") != "":
		r.refuse(w, http.StatusForbidden, "connection upgrades are not allowed")
		return
	case req.Header.Get("Content-Encoding") != "":
		r.refuse(w, http.StatusUnsupportedMediaType, "a compressed request cannot be checked")
		return
	}
	select {
	case r.calls <- struct{}{}:
		defer func() { <-r.calls }()
	case <-req.Context().Done():
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBody))
	if err != nil {
		r.refuse(w, http.StatusRequestEntityTooLarge, "the request is too large or cut short")
		return
	}
	select {
	case parsing <- struct{}{}:
	case <-req.Context().Done():
		return
	}
	err = r.check(body)
	<-parsing
	if err != nil {
		r.refuse(w, http.StatusForbidden, err.Error())
		return
	}
	login, err := r.login()
	if err != nil || login.Token == "" {
		r.refuse(w, http.StatusUnauthorized, "not signed in: "+r.signIn())
		return
	}
	u := r.p.upstream + path
	if req.URL.RawQuery != "" {
		u += "?" + req.URL.RawQuery
	}
	out, err := http.NewRequestWithContext(req.Context(), http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		r.refuse(w, http.StatusBadGateway, "could not make the call")
		return
	}
	for name, v := range req.Header {
		if r.passes(strings.ToLower(name)) {
			out.Header[name] = slices.Clone(v)
		}
	}
	if b := out.Header.Values("Anthropic-Beta"); len(b) > 0 {
		out.Header.Set("Anthropic-Beta", keepBetas(b))
	}
	out.Header.Set("Content-Type", "application/json")     // what was checked, whatever the box called it
	out.Header.Set("Authorization", "Bearer "+login.Token) // the box's stand-in never goes on
	if login.Account != "" {
		out.Header.Set("ChatGPT-Account-Id", login.Account)
	}
	res, err := r.Transport.RoundTrip(out) // RoundTrip never follows a redirect
	if err != nil {
		r.refuse(w, http.StatusBadGateway, "cannot reach the AI provider")
		return
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || (res.StatusCode >= 300 && res.StatusCode < 400) {
		r.refuse(w, http.StatusBadGateway, "the AI provider answered with a redirect or an upgrade")
		return
	}
	if res.Header.Get("Content-Encoding") != "" {
		r.refuse(w, http.StatusBadGateway, "the AI provider's answer is compressed and cannot be checked")
		return
	}
	// Only what the tools need to read the answer: the rest names the person's account, plan or organisation.
	for _, name := range answerHeaders {
		if v := res.Header.Values(name); len(v) > 0 {
			w.Header()[http.CanonicalHeaderKey(name)] = v
		}
	}
	w.WriteHeader(res.StatusCode)
	hide := hidden(login, res.Header)
	rc := http.NewResponseController(w)
	lines := bufio.NewReader(res.Body)
	for { // the answer is a stream of lines: hand on each as it comes
		line, err := lines.ReadBytes('\n')
		if len(line) > 0 {
			if _, werr := w.Write(scrub(line, hide)); werr != nil {
				return
			}
			if lines.Buffered() == 0 {
				rc.Flush()
			}
		}
		if err == io.EOF {
			return
		}
		if err != nil {
			panic(http.ErrAbortHandler) // a cut answer must not look complete
		}
	}
}

var answerHeaders = []string{"content-type", "retry-after", "x-should-retry", "request-id", "x-oai-request-id"}

// identifierField is a field of an answer that names the person's account.
var identifierField = regexp.MustCompile(`("(?:safety_identifier|account_id|organization_id|workspace_id|user_id|email)"\s*:\s*)"[^"]*"`)

// hidden lists the account identifiers this answer is known to go with, wherever in the body they turn up.
func hidden(l Login, h http.Header) []string {
	var out []string
	for _, v := range []string{l.Token, l.Account, h.Get("Anthropic-Organization-Id"), h.Get("Anthropic-Workspace-Id")} {
		if len(v) >= 8 {
			out = append(out, v)
		}
	}
	return out
}

// scrub removes account identifiers from one line of an answer: the fields known to carry one, and the known values. An
// identifier under another name, or one the relay was never told, cannot be recognised and reaches the box. A quote inside the
// model's own text is escaped, so its words are not touched by the field rule.
func scrub(line []byte, hide []string) []byte {
	line = identifierField.ReplaceAll(line, []byte("${1}null"))
	for _, v := range hide {
		line = bytes.ReplaceAll(line, []byte(v), []byte("hidden"))
	}
	return line
}

func (r *Relay) signIn() string {
	if r.tool == "claude" {
		return "make a token with `claude setup-token`, then `hexaship init --claude-token-file -`"
	}
	return "sign in with codex on this computer"
}

func (r *Relay) passes(name string) bool {
	for _, h := range r.p.headers {
		if pre, ok := strings.CutSuffix(h, "*"); (ok && strings.HasPrefix(name, pre)) || h == name {
			return true
		}
	}
	return false
}

func keepBetas(values []string) string {
	var out []string
	for _, v := range values {
		for _, b := range strings.Split(v, ",") {
			b = strings.TrimSpace(b)
			if slices.ContainsFunc(claudeBetas, func(p string) bool { return strings.HasPrefix(b, p) }) {
				out = append(out, b)
			}
		}
	}
	return strings.Join(out, ",")
}

// check lets through only a request that asks the provider to answer: no tools the provider runs itself (web, code, connectors
// to other services), and no pointers to things stored in the account or elsewhere. The body is sent on byte for byte, so it must
// read one way only: a field named twice is refused.
// The types of input items (codex) and content blocks (claude) that a real run sends. Unknown means refused.
var (
	codexItems   = []string{"message", "reasoning", "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output", "agent_message", "additional_tools"}
	codexParts   = []string{"input_text", "output_text", "input_image", "encrypted_content", "summary_text", "reasoning_text", "refusal"}
	claudeBlocks = []string{"text", "image", "document", "tool_use", "tool_result", "thinking", "redacted_thinking"}
	claudeSource = []string{"base64", "text", "content"}
)

func (r *Relay) types(top map[string]any) error {
	if r.tool == "codex" {
		items, ok := top["input"].([]any)
		if !ok {
			return errors.New("input must be a list")
		}
		for _, v := range items {
			m, ok := v.(map[string]any)
			if !ok {
				return errors.New("an input item must be an object")
			}
			// A message may leave its type out. An item with neither a type nor a role is read as a pointer to something stored in
			// the account.
			if _, has := m["type"]; !has && m["role"] != nil {
			} else if t, _ := m["type"].(string); !slices.Contains(codexItems, t) {
				return errors.New("the input item type " + quote(t) + " is not allowed")
			}
			for _, k := range []string{"content", "summary", "output"} {
				switch x := m[k].(type) {
				case nil, string:
				case []any:
					for _, p := range x {
						pm, _ := p.(map[string]any)
						if t, _ := pm["type"].(string); !slices.Contains(codexParts, t) {
							return errors.New("the content type " + quote(t) + " is not allowed")
						}
					}
				default:
					return errors.New(k + " must be text or a list")
				}
			}
		}
		return nil
	}
	if err := blocks(top["system"]); err != nil {
		return err
	}
	msgs, ok := top["messages"].([]any)
	if !ok {
		return errors.New("messages must be a list")
	}
	for _, v := range msgs {
		m, ok := v.(map[string]any)
		if !ok {
			return errors.New("a message must be an object")
		}
		if err := blocks(m["content"]); err != nil {
			return err
		}
	}
	return nil
}

// blocks checks claude content: text, or a list of blocks, which may hold more content.
func blocks(v any) error {
	switch x := v.(type) {
	case nil, string:
		return nil
	case []any:
		for _, e := range x {
			b, _ := e.(map[string]any)
			t, _ := b["type"].(string)
			if !slices.Contains(claudeBlocks, t) {
				return errors.New("the content type " + quote(t) + " is not allowed")
			}
			if t == "tool_result" {
				if err := blocks(b["content"]); err != nil {
					return err
				}
			}
			if t == "image" || t == "document" {
				src, _ := b["source"].(map[string]any)
				st, _ := src["type"].(string)
				if !slices.Contains(claudeSource, st) {
					return errors.New("sources must be part of the request")
				}
				if err := blocks(src["content"]); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return errors.New("content must be text or a list")
}

func (r *Relay) check(body []byte) error {
	if err := noDoubles(body); err != nil {
		return err
	}
	var top map[string]any
	if err := json.Unmarshal(body, &top); err != nil || top == nil {
		return errors.New("the request is not a JSON object")
	}
	for k := range top {
		if !slices.Contains(r.p.keys, k) {
			return errors.New("the field " + quote(k) + " is not part of a model call")
		}
	}
	if r.tool == "codex" {
		if s, ok := top["store"].(bool); !ok || s {
			return errors.New("the answer must not be stored in the account")
		}
		if inc, ok := top["include"].([]any); ok {
			for _, v := range inc {
				if v != "reasoning.encrypted_content" {
					return errors.New("that include is not allowed")
				}
			}
		}
	}
	if err := r.types(top); err != nil {
		return err
	}
	return r.walk(top)
}

// serverTools start the names of the tool types Anthropic runs itself.
var serverTools = []string{"web_search_2", "web_fetch_2", "code_execution_2", "mcp_toolset", "mcp_tool", "advisor_"}

func (r *Relay) walk(v any) error {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if err := r.walk(e); err != nil {
				return err
			}
		}
	case map[string]any:
		typ, _ := x["type"].(string)
		if slices.ContainsFunc(serverTools, func(p string) bool { return strings.HasPrefix(typ, p) }) || typ == "item_reference" {
			return errors.New("the type " + quote(typ) + " is not allowed")
		}
		if typ == "url" || typ == "file" { // a source the provider would fetch, or read from the account
			return errors.New("sources must be part of the request")
		}
		for k, e := range x {
			switch k {
			case "input_schema", "parameters", "schema", "format": // describes data, asks for nothing
				continue
			case "input":
				if typ == "tool_use" || typ == "custom_tool_call" { // what a tool of the box was called with
					continue
				}
			case "file_id", "container", "mcp_servers", "connector_id", "server_url":
				return errors.New("the field " + quote(k) + " is not allowed")
			case "image_url", "file_url":
				s, ok := e.(string)
				if m, isMap := e.(map[string]any); isMap {
					s, ok = m["url"].(string)
				}
				if e != nil && (!ok || !strings.HasPrefix(s, "data:")) {
					return errors.New("sources must be part of the request")
				}
			case "tools":
				if err := r.tools(e); err != nil {
					return err
				}
			}
			if err := r.walk(e); err != nil {
				return err
			}
		}
	}
	return nil
}

// tools refuses any tool that is not run by the tool in the box.
func (r *Relay) tools(v any) error {
	list, ok := v.([]any)
	if !ok {
		if v == nil {
			return nil
		}
		return errors.New("tools must be a list")
	}
	for _, e := range list {
		t, ok := e.(map[string]any)
		if !ok {
			return errors.New("a tool must be an object")
		}
		typ, has := t["type"].(string)
		if _, present := t["type"]; present && !has {
			return errors.New("a tool type must be text")
		}
		var fine bool
		if r.tool == "codex" {
			fine = typ == "function" || typ == "custom" || typ == "namespace" || typ == "local_shell"
		} else {
			fine = typ == "" || typ == "custom" || strings.HasPrefix(typ, "bash_") || strings.HasPrefix(typ, "text_editor_") || strings.HasPrefix(typ, "memory_")
		}
		if !fine {
			return errors.New("the tool type " + quote(typ) + " is not allowed")
		}
	}
	return nil
}

func quote(s string) string {
	if len(s) > 60 {
		s = s[:60]
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// noDoubles refuses an object that names a field twice: two readers may then disagree about what was asked.
func noDoubles(body []byte) error {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	type level struct {
		keys    map[string]bool // nil for a list
		wantKey bool
	}
	var st []*level
	done, count := false, 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil || done {
			return errors.New("the request is not one JSON value")
		}
		if count++; count > maxValues {
			return errors.New("the request has too many values")
		}
		var top *level
		if len(st) > 0 {
			top = st[len(st)-1]
		}
		if delim, ok := t.(json.Delim); ok && (delim == '}' || delim == ']') {
			st = st[:len(st)-1]
			done = len(st) == 0
			continue
		}
		if top != nil && top.keys != nil {
			if top.wantKey {
				k, _ := t.(string)
				if top.keys[k] {
					return errors.New("the field " + quote(k) + " is named twice")
				}
				top.keys[k], top.wantKey = true, false
				continue
			}
			top.wantKey = true // this token is, or starts, the value
		}
		switch t {
		case json.Delim('{'):
			if len(st) > 200 {
				return errors.New("the request is nested too deeply")
			}
			st = append(st, &level{keys: map[string]bool{}, wantKey: true})
		case json.Delim('['):
			if len(st) > 200 {
				return errors.New("the request is nested too deeply")
			}
			st = append(st, &level{})
		default:
			done = len(st) == 0
		}
	}
}
