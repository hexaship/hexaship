package models

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

const token = "sk-ant-oat01-test-token-for-the-list"

func rig(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	oldURL, oldTok, oldCodex, oldNow := ClaudeURL, claudeToken, codexRead, now
	t.Cleanup(func() { ClaudeURL, claudeToken, codexRead, now = oldURL, oldTok, oldCodex, oldNow })
	ClaudeURL = srv.URL + "/v1/models?limit=1000"
	claudeToken = func() (string, error) { return token, nil }
	return srv
}

// Claude's list: one GET to the one address, with the token; the kept choices come first and are not repeated; a name the
// roles would refuse is left out; the list is kept, and read again only when stale or asked.
func TestClaudeList(t *testing.T) {
	calls := 0
	rig(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+token ||
			r.Header.Get("anthropic-version") == "" {
			t.Errorf("request %s %s %v", r.Method, r.URL, r.Header)
		}
		w.Write([]byte(`{"data":[{"id":"claude-opus-5-6","display_name":"Claude Opus 5.6"},{"id":"claude-opus-5-5","display_name":"Claude Opus 5.5"},{"id":"bad name; rm","display_name":"x"}]}`))
	})
	l := For(context.Background(), "claude", false)
	if !l.Live || l.Why != "" || len(l.Choices) != 5 || l.Choices[0].Value != core.DefaultSonnet ||
		l.Choices[4] != (core.Choice{Value: "claude-opus-5-6", Label: "Claude Opus 5.6 (claude-opus-5-6)"}) {
		t.Fatalf("%+v", l)
	}
	b, _ := os.ReadFile(filepath.Join(core.Home(), "models.json"))
	if strings.Contains(string(b), token) || !strings.Contains(string(b), "claude-opus-5-6") {
		t.Fatalf("kept list: %s", b)
	}
	For(context.Background(), "claude", false)
	if calls != 1 {
		t.Fatalf("a fresh list was read again: %d calls", calls)
	}
	For(context.Background(), "claude", true)
	now = func() time.Time { return time.Now().Add(Fresh + time.Minute) }
	For(context.Background(), "claude", false)
	if calls != 3 {
		t.Fatalf("refresh or stale list not read again: %d calls", calls)
	}
	if c := Cached("claude"); !c.Live || len(c.Choices) != 5 {
		t.Fatalf("cached: %+v", c)
	}
}

// When the list cannot be read the person is told and gets the kept choices, or the last list read; an error never holds the
// token or the provider's answer.
func TestClaudeListFails(t *testing.T) {
	status := http.StatusUnauthorized
	rig(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(`{"error":"bad token ` + token + `"}`))
	})
	l := For(context.Background(), "claude", false)
	if l.Live || len(l.Choices) != 4 || !strings.Contains(l.Why, "answered 401") || strings.Contains(l.Why, token) {
		t.Fatalf("%+v", l)
	}
	claudeToken = func() (string, error) { return "", errors.New("no token") }
	if l := For(context.Background(), "claude", true); l.Live || !strings.Contains(l.Why, "no usable Claude token") {
		t.Fatalf("%+v", l)
	}
	// A good read, then a failing one: the last good list stays, with when it was read.
	claudeToken = func() (string, error) { return token, nil }
	status = http.StatusOK
	writeCache(map[string]cached{"claude": {At: time.Now(), Models: []core.Choice{{Value: "claude-x-1", Label: "X"}}}})
	status = http.StatusInternalServerError
	if l := For(context.Background(), "claude", true); !l.Live || len(l.Choices) != 5 || !strings.Contains(l.Why, "reading it again failed") {
		t.Fatalf("%+v", l)
	}
}

// The token goes to the one address only: a redirect is not followed.
func TestClaudeListNoRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token followed a redirect")
		}
	}))
	defer other.Close()
	rig(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	if l := For(context.Background(), "claude", false); l.Live {
		t.Fatalf("%+v", l)
	}
}

// Codex's own catalog: listed models only, in Codex's order, after whatever it printed first; a failure says so.
func TestCodexList(t *testing.T) {
	rig(t, nil)
	codexRead = func(context.Context) ([]byte, error) {
		return []byte(`note: something
{"models":[{"slug":"gpt-b","display_name":"GPT B","visibility":"list","priority":2},{"slug":"codex-auto-review","visibility":"hide","priority":0},{"slug":"gpt-a","display_name":"GPT A","visibility":"list","priority":1}]}`), nil
	}
	l := For(context.Background(), "codex", false)
	if !l.Live || len(l.Choices) != 3 || l.Choices[0].Value != "" || l.Choices[1].Value != "gpt-a" || l.Choices[2].Value != "gpt-b" {
		t.Fatalf("%+v", l)
	}
	codexRead = func(context.Context) ([]byte, error) { return nil, errors.New("podman is not installed\nmore") }
	if l := For(context.Background(), "codex", true); !l.Live || !strings.Contains(l.Why, "podman is not installed") {
		t.Fatalf("%+v", l)
	}
	os.Remove(filepath.Join(core.Home(), "models.json"))
	if l := For(context.Background(), "codex", true); l.Live || len(l.Choices) != 1 || !strings.Contains(l.Why, "only the usual choices") {
		t.Fatalf("%+v", l)
	}
}

// A caller that stops waiting for another read of the same list gets the kept one, at once.
func TestForGivesUpWithTheCaller(t *testing.T) {
	rig(t, nil)
	reading["codex"] <- struct{}{} // another read holds it
	defer func() { <-reading["codex"] }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if l := For(ctx, "codex", true); l.Live || !strings.Contains(l.Why, "stopped waiting") || len(l.Choices) != 1 {
		t.Fatalf("%+v", l)
	}
}
