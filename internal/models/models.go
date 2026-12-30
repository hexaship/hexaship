// Package models lists the models each tool offers, read live, for the role pickers (setup, `hexaship settings roles`, the
// dashboard's Settings page).
//
// Claude: Claude Code has no command that lists models, so Hexaship asks the provider's model list itself, from this computer,
// with the person's saved setup token: one fixed, read-only GET. No box takes part and the relay is not involved, so nothing a
// job runs can make this call or see the token; the token is never logged, kept with the list or shown in an error.
//
// Codex: the installed Codex keeps its own catalog of the models it supports (`codex debug models`). It is read in the box
// image, the Codex that runs the jobs, with no network and an empty home: no login, nothing reached.
//
// A list is kept in Hexaship's home for a day. When a list cannot be read, the pickers show the kept choices and say so.
package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
)

// List is what a picker offers for one tool.
type List struct {
	Choices []core.Choice `json:"choices"`
	// Live says the choices past the kept ones were read from the tool or its provider; false: only the kept ones.
	Live bool      `json:"live"`
	At   time.Time `json:"at,omitzero"` // when the live part was read
	Why  string    `json:"why,omitempty"`
}

// Fresh is how long a list read live is used before it is read again.
const Fresh = 24 * time.Hour

// What the reads are; tests replace them.
var (
	ClaudeURL   = "https://api.anthropic.com/v1/models?limit=1000"
	claudeToken func() (string, error)                    // set by the caller that holds the token (Wire)
	codexRead   func(ctx context.Context) ([]byte, error) // the output of `codex debug models` in the box image
	client      = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("redirect refused") // the token goes to the one address only
	}}
	now = time.Now
)

var reading = map[string]chan struct{}{"claude": make(chan struct{}, 1), "codex": make(chan struct{}, 1)}

// Stale says For would read tool's list now rather than use the kept one: the caller may say it is reading.
func Stale(tool string) bool {
	c, ok := readCache()[tool]
	return !ok || now().Sub(c.At) > Fresh || c.At.After(now())
}

// Wire gives the package its two reads: the saved Claude token, and `codex debug models` run in the box image.
func Wire(token func() (string, error), codex func(ctx context.Context) ([]byte, error)) {
	claudeToken, codexRead = token, codex
}

// For is the list for tool: the kept choices first, then every model read live that they do not already name. refresh reads
// again even when the kept list is fresh.
func For(ctx context.Context, tool string, refresh bool) List {
	// One read per tool at a time in this process: two pages, or a page and a terminal, do not each start a box. A caller that
	// stops waiting gets what is kept.
	lock := reading[tool]
	if lock == nil {
		return Cached(tool)
	}
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	case <-ctx.Done():
		l := Cached(tool)
		l.Why = "stopped waiting for another read of the list; " + l.Why
		return l
	}
	kept := core.ModelChoices(tool)
	cache := readCache()
	c, ok := cache[tool]
	if !ok || refresh || now().Sub(c.At) > Fresh || c.At.After(now()) {
		got, err := read(ctx, tool)
		if err != nil {
			why := "the list of " + core.ToolName(tool) + " models could not be read (" + err.Error() + "), so only the usual choices show"
			if ok && len(c.Models) > 0 { // the last good list is better than none
				return merge(kept, c, "the list of "+core.ToolName(tool)+" models is the one read on "+c.At.Format("2 Jan 15:04")+"; reading it again failed: "+err.Error())
			}
			return List{Choices: kept, Why: why}
		}
		c = cached{At: now(), Models: got}
		cache = readCache() // read again just before writing: another process may have kept the other tool's list meanwhile
		cache[tool] = c
		writeCache(cache)
	}
	return merge(kept, c, "")
}

// Cached is the list for tool from what is kept, reading nothing: the kept choices, with the last list read live if there is one.
func Cached(tool string) List {
	kept := core.ModelChoices(tool)
	if c, ok := readCache()[tool]; ok && len(c.Models) > 0 {
		return merge(kept, c, "")
	}
	return List{Choices: kept, Why: "the list of " + core.ToolName(tool) + " models has not been read yet"}
}

func merge(kept []core.Choice, c cached, why string) List {
	out := List{Choices: append([]core.Choice(nil), kept...), Live: true, At: c.At, Why: why}
	seen := map[string]bool{}
	for _, k := range kept {
		seen[k.Value] = true
	}
	for _, m := range c.Models {
		if !seen[m.Value] {
			seen[m.Value] = true
			out.Choices = append(out.Choices, m)
		}
	}
	return out
}

func read(ctx context.Context, tool string) ([]core.Choice, error) {
	switch tool {
	case "claude":
		return readClaude(ctx)
	case "codex":
		return readCodex(ctx)
	}
	return nil, fmt.Errorf("no list for %q", tool)
}

func readClaude(ctx context.Context) ([]core.Choice, error) {
	if claudeToken == nil {
		return nil, errors.New("there is no Claude token here")
	}
	token, err := claudeToken()
	if err != nil || token == "" {
		return nil, errors.New("there is no usable Claude token; `hexaship doctor` says why")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ClaudeURL, nil)
	if err != nil {
		return nil, errors.New("the request could not be made")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("the provider could not be reached")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the provider answered %d", res.StatusCode) // the status only: never the body, which could echo the token
	}
	var v struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v); err != nil {
		return nil, errors.New("the provider's answer could not be read")
	}
	var out []core.Choice
	for _, m := range v.Data {
		if usable(m.ID) {
			out = append(out, core.Choice{Value: m.ID, Label: label(m.DisplayName, m.ID)})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the provider listed no models")
	}
	return out, nil
}

func readCodex(ctx context.Context) ([]core.Choice, error) {
	if codexRead == nil {
		return nil, errors.New("Codex cannot be asked here")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	b, err := codexRead(ctx)
	if err != nil {
		return nil, errors.New("Codex could not be asked: " + firstLine(err.Error()))
	}
	var v struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Visibility  string `json:"visibility"`
			Priority    int    `json:"priority"`
		} `json:"models"`
	}
	// Codex may print a line or two before the JSON.
	if i := bytes.IndexByte(b, '{'); i > 0 {
		b = b[i:]
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, errors.New("Codex's list could not be read")
	}
	sort.SliceStable(v.Models, func(i, j int) bool { return v.Models[i].Priority < v.Models[j].Priority })
	var out []core.Choice
	for _, m := range v.Models {
		if m.Visibility == "list" && usable(m.Slug) { // hidden ones are Codex's own (its reviewer, retired models)
			out = append(out, core.Choice{Value: m.Slug, Label: label(m.DisplayName, m.Slug)})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("Codex listed no models")
	}
	return out, nil
}

// usable is a name the roles accept as a model (core.Roles.Check): anything else from a list is left out, not passed on.
func usable(id string) bool {
	r := core.Role{Tool: "codex", Model: id}
	return id != "" && (core.Roles{Planner: r, Builder: r, Reviewer: r}).Check() == nil
}

func label(display, id string) string {
	display = strings.Join(strings.Fields(display), " ")
	if display == "" || len(display) > 60 {
		return id
	}
	return display + " (" + id + ")"
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// The kept lists, in Hexaship's home: model names and labels only, never a token.

type cached struct {
	At     time.Time     `json:"at"`
	Models []core.Choice `json:"models"`
}

func cachePath() string { return filepath.Join(core.Home(), "models.json") }

func readCache() map[string]cached {
	out := map[string]cached{}
	if b, err := os.ReadFile(cachePath()); err == nil {
		json.Unmarshal(b, &out)
	}
	if out == nil {
		out = map[string]cached{}
	}
	return out
}

func writeCache(c map[string]cached) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil || os.MkdirAll(core.Home(), 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(core.Home(), "models.json.*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(append(b, '\n'))
	if tmp.Close() == nil && werr == nil {
		os.Rename(tmp.Name(), cachePath())
	}
}

// CodexInBox runs `codex debug models` in the box image: the Codex that runs the jobs, with no network and an empty home of
// its own, so it reads nothing of the person's and reaches nothing.
func CodexInBox(ctx context.Context) ([]byte, error) {
	cmd, done, err := box.Command(ctx, box.Spec{Net: box.NetNone, MemoryMB: 512, CPUs: 1, Timeout: 90 * time.Second,
		Cmd: []string{"sh", "-c", `d=$(mktemp -d) && CODEX_HOME="$d" exec codex debug models`}})
	if err != nil {
		return nil, err
	}
	defer done()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &limited{b: &out, n: 4 << 20}, &limited{b: &errb, n: 4096}
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%v: %s", err, firstLine(errb.String()))
	}
	return out.Bytes(), nil
}

// limited keeps at most n bytes of what is written to it.
type limited struct {
	b *bytes.Buffer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.n - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
