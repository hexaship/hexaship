package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/models"
	"github.com/hexaship/hexaship/internal/store"
)

type lines chan string

func (l lines) Write(p []byte) (int, error) { l <- string(p); return len(p), nil }

// dashboard runs `hexaship dashboard` on a free port and returns its address and the one-time key of its link. It stops with
// the test.
func (r *rig) dashboard() (addr, key string) {
	r.t.Helper()
	out := make(lines, 8)
	r.app.Out = out
	ctx, cancel := context.WithCancel(context.Background())
	code := make(chan int, 1)
	go func() { code <- r.app.Run(ctx, []string{"dashboard", "--port", "0"}) }()
	r.t.Cleanup(func() {
		cancel()
		select {
		case c := <-code:
			if c != 0 {
				r.t.Errorf("dashboard ended with %d", c)
			}
		case <-time.After(10 * time.Second):
			r.t.Error("dashboard did not stop")
		}
	})
	select {
	case s := <-out:
		if m := regexp.MustCompile(`http://(127\.0\.0\.1:\d+)/#key=([0-9a-f]{64})\n`).FindStringSubmatch(s); m != nil {
			return m[1], m[2]
		}
		r.t.Fatalf("no link in %q", s)
	case <-time.After(10 * time.Second):
		r.t.Fatal("no link printed")
	}
	return "", ""
}

type page struct {
	t     *testing.T
	addr  string
	key   string
	token string
}

// page opens the dashboard as the person's browser does with the printed link: the page trades the link's key for the token.
func (r *rig) page() *page {
	r.t.Helper()
	p := &page{t: r.t}
	p.addr, p.key = r.dashboard()
	code, body := p.open(p.key)
	var got struct{ Token string }
	if json.Unmarshal([]byte(body), &got); code != 200 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(got.Token) {
		r.t.Fatalf("the link did not open the page: %d %s", code, body)
	}
	p.token = got.Token
	return p
}

// open sends a key the way the page does: our origin and JSON, no token yet.
func (p *page) open(key string) (int, string) {
	p.t.Helper()
	h := p.ours()
	h["X-Hexaship-Token"] = ""
	j, _ := json.Marshal(map[string]string{"key": key})
	return p.do("POST", "/api/open", string(j), h)
}

// do sends one request; a header set to "" is left out.
func (p *page) do(method, path, body string, header map[string]string) (int, string) {
	p.t.Helper()
	req, err := http.NewRequest(method, "http://"+p.addr+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	for k, v := range header {
		if k == "Host" {
			req.Host = v
		} else if v != "" {
			req.Header.Set(k, v)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	for k, want := range map[string]string{"Content-Security-Policy": "default-src 'self'", "X-Content-Type-Options": "nosniff",
		"Referrer-Policy": "no-referrer", "Cache-Control": "no-store", "Cross-Origin-Resource-Policy": "same-origin"} {
		if !strings.HasPrefix(res.Header.Get(k), want) {
			p.t.Errorf("%s %s: %s is %q", method, path, k, res.Header.Get(k))
		}
	}
	if res.Header.Get("Set-Cookie") != "" || res.Header.Get("Access-Control-Allow-Origin") != "" {
		p.t.Errorf("%s %s: a cookie or a cross-origin permission was sent", method, path)
	}
	return res.StatusCode, string(b)
}

func (p *page) get(path string) (int, string) { p.t.Helper(); return p.do("GET", path, "", nil) }

// ours is what the page's own script sends.
func (p *page) ours() map[string]string {
	return map[string]string{"Origin": "http://" + p.addr, "Sec-Fetch-Site": "same-origin", "X-Hexaship-Token": p.token,
		"Content-Type": "application/json"}
}

func (p *page) post(path string, body any) (int, string) {
	p.t.Helper()
	b, ok := body.(string)
	if !ok {
		j, _ := json.Marshal(body)
		b = string(j)
	}
	return p.do("POST", path, b, p.ours())
}

type m = map[string]any

func TestDashboardRefuses(t *testing.T) {
	r := newRig(t)
	var ran [][]string
	r.app.MCPRun = func(_ context.Context, args []string) (string, int, error) {
		ran = append(ran, args)
		return `{"message":"ok"}`, 0, nil
	}
	p := r.page()
	_, port, _ := strings.Cut(p.addr, ":")

	for path, want := range map[string]string{"/": "<title>Hexaship</title>", "/app.js": "textContent", "/app.css": "--wait-f", "/mark.svg": "<svg"} {
		if code, body := p.get(path); code != 200 || !strings.Contains(body, want) {
			t.Fatalf("%s: %d %.80s", path, code, body)
		}
	}
	for _, host := range []string{"evil.example:" + port, "127.0.0.1", "127.0.0.1:1", "localhost.evil.example:" + port} {
		for _, path := range []string{"/", "/api/jobs", "/api/settings"} {
			if code, body := p.do("GET", path, "", m2("Host", host)); code != 403 || strings.Contains(body, p.token) {
				t.Fatalf("host %s %s: %d %s", host, path, code, body)
			}
		}
		h := p.ours()
		h["Host"], h["Origin"] = host, "http://"+host
		if code, _ := p.do("POST", "/api/stop-all", "{}", h); code != 403 {
			t.Fatalf("POST with host %s: %d", host, code)
		}
	}
	if code, _ := p.do("GET", "/", "", m2("Sec-Fetch-Site", "cross-site")); code != 403 {
		t.Fatalf("cross-site read: %d", code)
	}
	if code, _ := p.do("GET", "/api/jobs", "", m2("Host", "localhost:"+port)); code != 200 {
		t.Fatalf("localhost: %d", code)
	}

	// Every POST needs our origin, this run's token and JSON.
	for name, c := range map[string]struct {
		change map[string]string
		code   int
	}{
		"no token":        {m2("X-Hexaship-Token", ""), 403},
		"wrong token":     {m2("X-Hexaship-Token", strings.Repeat("0", 64)), 403},
		"part of a token": {m2("X-Hexaship-Token", p.token[:63]), 403},
		"no origin":       {m2("Origin", ""), 403},
		"null origin":     {m2("Origin", "null"), 403},
		"another site":    {m2("Origin", "https://evil.example"), 403},
		"another port":    {m2("Origin", "http://127.0.0.1:1"), 403},
		"the other name":  {m2("Origin", "http://localhost:"+port), 403},
		"https":           {m2("Origin", "https://"+p.addr), 403},
		"same site":       {m2("Sec-Fetch-Site", "same-site"), 403},
		"cross site":      {m2("Sec-Fetch-Site", "cross-site"), 403},
		"a form":          {m2("Content-Type", "application/x-www-form-urlencoded"), 415},
		"plain text":      {m2("Content-Type", "text/plain"), 415},
		"no content type": {m2("Content-Type", ""), 415},
	} {
		h := p.ours()
		for k, v := range c.change {
			h[k] = v
		}
		for _, path := range []string{"/api/job/k7m2/approve", "/api/job/k7m2/stop", "/api/stop-all", "/api/resume-all", "/api/settings", "/api/login", "/api/approve-for-me-off"} {
			if code, body := p.do("POST", path, `{"text":"yes","commit":"abcdef1"}`, h); code != c.code {
				t.Fatalf("%s %s: %d %s", name, path, code, body)
			}
		}
	}
	for _, method := range []string{"PUT", "DELETE", "PATCH", "OPTIONS", "HEAD"} {
		if code, _ := p.do(method, "/api/job/k7m2/stop", "", p.ours()); code != 405 {
			t.Fatalf("%s: %d", method, code)
		}
	}
	// An action is never a GET.
	for _, path := range []string{"/api/job/k7m2/approve", "/api/job/k7m2/stop", "/api/stop-all", "/api/", "/nope", "/index.html", "/dashboard/app.js"} {
		if code, _ := p.get(path); code != 404 && code != 400 {
			t.Fatalf("GET %s: %d", path, code)
		}
	}
	for _, id := range []string{"", "../jobs", "..%2f..", "%2e%2e", "k7m2/", "k7m2/shot", "k7%20m2", "--all", "K7M2", "k7m", "k7m22", "o0il", "k7m2%00"} {
		if code, _ := p.get("/api/job/" + id); code != 400 {
			t.Fatalf("job id %q: %d", id, code)
		}
		if code, _ := p.post("/api/job/"+id+"/stop", m{}); code != 400 && code != 404 {
			t.Fatalf("stop job id %q: %d", id, code)
		}
	}
	if len(ran) != 0 {
		t.Fatalf("a refused request ran a command: %q", ran)
	}
	// Each run has its own token.
	other := newRig(t)
	other.app.MCPRun = r.app.MCPRun
	if other.page().token == p.token {
		t.Fatal("two runs gave the same token")
	}
}

func m2(k, v string) map[string]string { return map[string]string{k: v} }

// Every action is one command, as the command line takes it, and free text can never become an option of it.
func TestDashboardCommands(t *testing.T) {
	r := newRig(t)
	var ran [][]string
	out, exit := `{"message":"done"}`, 0
	r.app.MCPRun = func(_ context.Context, args []string) (string, int, error) {
		ran = append(ran, args)
		return out, exit, nil
	}
	p := r.page()
	commit := "72154a34fee43e3bd0e5847419dda195c4821ef7"
	for _, c := range []struct {
		path string
		body m
		want []string
	}{
		{"/api/job/k7m2/answer", m{"text": "--all of them"}, []string{"answer", "k7m2", " --all of them", "--json"}},
		{"/api/job/k7m2/retry", m{"text": "--said=no"}, []string{"retry", "k7m2", "--note=--said=no", "--said=--said=no", "--json"}},
		{"/api/job/k7m2/retry", m{}, []string{"retry", "k7m2", "--json"}},
		{"/api/job/k7m2/reject", m{"text": "not wanted"}, []string{"reject", "k7m2", "--why=not wanted", "--json"}},
		{"/api/job/k7m2/reject", m{}, []string{"reject", "k7m2", "--json"}},
		{"/api/job/k7m2/stop", m{}, []string{"stop", "k7m2", "--json"}},
		{"/api/job/k7m2/resume", m{}, []string{"resume", "k7m2", "--json"}},
		{"/api/stop-all", m{}, []string{"stop", "--all", "--said=pressed Stop all in the dashboard", "--json"}},
		{"/api/stop-all", m{"text": " stop it all "}, []string{"stop", "--all", "--said=stop it all", "--json"}},
		{"/api/resume-all", m{"text": "go on"}, []string{"resume", "--said=go on", "--json"}},
	} {
		code, body := p.post(c.path, c.body)
		if code != 200 || !strings.Contains(body, `"message":"done"`) || !slices.Equal(ran[len(ran)-1], c.want) {
			t.Fatalf("%s %v: %d %s ran %q", c.path, c.body, code, body, ran[len(ran)-1])
		}
	}
	n := len(ran)
	for _, c := range []struct {
		path, body string
		code       int
	}{
		{"/api/job/k7m2/approve", `{"commit":"` + commit + `"}`, 400},
		{"/api/job/k7m2/approve", `{"commit":"` + commit + `","text":"   "}`, 400},
		{"/api/job/k7m2/approve", `{"text":"yes"}`, 400},
		{"/api/job/k7m2/approve", `{"commit":"abc","text":"yes"}`, 400},
		{"/api/job/k7m2/approve", `{"commit":"--yes-please","text":"yes"}`, 400},
		{"/api/job/k7m2/approve", `{"commit":"` + commit + `","text":"a\u0000b"}`, 400},
		{"/api/job/k7m2/approve", `{"commit":"` + commit + `","text":"yes","yes":true}`, 400},
		{"/api/job/k7m2/approve", `not json`, 400},
		{"/api/job/k7m2/approve", `{"text":"` + strings.Repeat("y", 70000) + `"}`, 400},
		{"/api/job/k7m2/answer", `{}`, 400},
		{"/api/resume-all", `{}`, 400},
		{"/api/job/k7m2/build", `{}`, 404},
		{"/api/job/k7m2/approve/now", `{}`, 404},
		{"/api/job/k7m2", `{}`, 404},
		{"/api/jobs", `{}`, 404},
	} {
		if code, body := p.post(c.path, c.body); code != c.code {
			t.Fatalf("%s %.60s: %d %s", c.path, c.body, code, body)
		}
	}
	if len(ran) != n {
		t.Fatalf("a refused request ran a command: %q", ran[n:])
	}
	// What the command says about a refusal reaches the page.
	out, exit = `{"error":"This job is not asking a question."}`, 1
	if code, body := p.post("/api/job/k7m2/answer", m{"text": "x"}); code != 409 || !strings.Contains(body, "not asking a question") {
		t.Fatalf("%d %s", code, body)
	}
	out = "garbage"
	if code, body := p.post("/api/job/k7m2/stop", m{}); code != 502 || !strings.Contains(body, "not known") {
		t.Fatalf("%d %s", code, body)
	}
}

// real is a rig with a real store (the page takes only real job ids) whose dashboard runs the real commands, without a
// terminal, as the program does.
func real(t *testing.T) *rig {
	r := newRig(t)
	db, err := store.Open(filepath.Join(core.Home(), "hexaship.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r.h.Eng.Store = db
	r.app.MCPRun = r.command
	return r
}

// command runs one command in this process the way the dashboard's child does: with no terminal.
func (r *rig) command(ctx context.Context, args []string) (string, int, error) {
	var out, errb bytes.Buffer
	cp := *r.app
	cp.Env, cp.Out, cp.Err, cp.In, cp.TTY = r.envVar, &out, &errb, strings.NewReader(""), false
	code := cp.Run(ctx, args)
	return out.String(), code, nil
}

func (r *rig) job(request string) string {
	r.t.Helper()
	j, err := r.h.Eng.Start(ctx, "/repo", request, 0, "")
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.h.Eng.Advance(ctx, j.ID); err != nil {
		r.t.Fatal(err)
	}
	return j.ID
}

func (r *rig) stored(id string) *core.Job {
	r.t.Helper()
	j, err := r.h.Eng.Store.Job(ctx, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

type shown struct {
	Job struct {
		State string `json:"state"`
	} `json:"job"`
	Extra struct {
		Checked  string `json:"checked_version"`
		Asker    string `json:"asker"`
		Question string `json:"question"`
		Rejected bool   `json:"rejected"`
		Yes      *struct {
			Words string `json:"words"`
		} `json:"yes"`
	} `json:"extra"`
	Story []struct {
		Kind, Text, Why string
	} `json:"story"`
	Shots []struct{ File, Name string } `json:"shots"`
}

func (p *page) job(id string) shown {
	p.t.Helper()
	code, body := p.get("/api/job/" + id)
	var s shown
	if err := json.Unmarshal([]byte(body), &s); code != 200 || err != nil {
		p.t.Fatalf("job %s: %d %v %s", id, code, err, body)
	}
	return s
}

// The yes goes through `approve` itself: for the checked version only, with the person's words recorded as typed.
func TestDashboardApprove(t *testing.T) {
	r := real(t)
	id := r.job("add the thing")
	p := r.page()
	version := p.job(id).Extra.Checked
	if version != "head1ab" {
		t.Fatalf("version shown: %q", version)
	}
	refused := func(commit, want string) {
		t.Helper()
		code, body := p.post("/api/job/"+id+"/approve", m{"commit": commit, "text": "yes"})
		if code != 409 || !strings.Contains(body, want) || len(r.h.GH.Merged) != 0 || len(r.h.GH.Approved) != 0 {
			t.Fatalf("%s: %d %s merged %v", commit, code, body, r.h.GH.Merged)
		}
	}
	refused("abcdef1234", "not the version that was checked")
	r.envVar, r.app.Env = []string{"HEXASHIP_AGENT=1"}, []string{"HEXASHIP_AGENT=1"} // the yes runs in the dashboard itself
	refused(version, "Approving is for a person")
	r.envVar, r.app.Env = nil, nil

	words := `yes, merge it. "the thing" is what I wanted; --yes`
	code, body := p.post("/api/job/"+id+"/approve", m{"commit": version, "text": words})
	if code != 200 || !strings.Contains(body, "Merged") || !slices.Equal(r.h.GH.Merged, []string{version}) {
		t.Fatalf("approve: %d %s %v", code, body, r.h.GH.Merged)
	}
	ds, _ := r.h.Eng.Store.Decisions(ctx, id)
	if len(ds) != 1 || ds[0].Action != "approve" || ds[0].By != "person" || ds[0].Why != words || ds[0].Head != version {
		t.Fatalf("decision: %+v", ds)
	}
	s := p.job(id)
	if s.Job.State != "merged" || s.Extra.Yes == nil || s.Extra.Yes.Words != words {
		t.Fatalf("after: %+v", s)
	}
}

// A new commit cancels a yes: the page's version is refused once the pull request has another.
func TestDashboardApproveAfterNewCommit(t *testing.T) {
	r := real(t)
	id := r.job("add the thing")
	p := r.page()
	version := p.job(id).Extra.Checked
	r.h.GH.SetHead("newer123")
	code, body := p.post("/api/job/"+id+"/approve", m{"commit": version, "text": "yes"})
	if code != 409 || !strings.Contains(body, "cancelled") || len(r.h.GH.Merged) != 0 || len(r.h.GH.Approved) != 0 {
		t.Fatalf("%d %s %v", code, body, r.h.GH.Merged)
	}
	if s := p.job(id); s.Extra.Checked != "" {
		t.Fatalf("still offered: %+v", s.Extra)
	}
}

func TestDashboardActsOnJobs(t *testing.T) {
	r := real(t)
	r.h.Plan.PlanFn = func(_ context.Context, j *core.Job) (core.Plan, error) {
		p := core.Plan{Title: "Add the thing", Slug: "add-the-thing", Risk: "low"}
		if len(j.Answers) == 0 {
			p.Questions = []string{"Which colour?"}
		}
		return p, nil
	}
	asks := r.job("add the thing")
	r.h.Plan.PlanFn = nil
	p := r.page()
	if s := p.job(asks); s.Extra.Asker != "planner" || s.Extra.Question != "Which colour?" {
		t.Fatalf("question: %+v", s.Extra)
	}
	do := func(path string, body m) {
		t.Helper()
		if code, got := p.post(path, body); code != 200 {
			t.Fatalf("%s: %d %s", path, code, got)
		}
	}
	do("/api/job/"+asks+"/answer", m{"text": "-blue, not green"})
	if j := r.stored(asks); !slices.Equal(j.Answers, []string{"-blue, not green"}) || j.State != core.Planning || !slices.Contains(r.spawn, asks) {
		t.Fatalf("answered: %+v %v", j, r.spawn)
	}

	// The reviewer's question is answered with a retry that carries the words.
	r.h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Step: "review", Reason: core.ReviewAsks + "Keep the old name?", Head: "head1ab"}, nil
	}
	helps := r.job("another thing")
	if s := p.job(helps); s.Extra.Asker != "reviewer" || s.Extra.Question != "Keep the old name?" {
		t.Fatalf("question: %+v", s.Extra)
	}
	do("/api/job/"+helps+"/retry", m{"text": "keep it"})
	// A note has the checks planned again first, then the job builds.
	if j := r.stored(helps); j.State != core.Planning {
		t.Fatalf("retried: %+v", j)
	}
	evs, _ := r.h.Eng.Store.Events(ctx, helps)
	if !slices.ContainsFunc(evs, func(e core.Event) bool { return e.Kind == "told" && e.Text == "keep it" }) {
		t.Fatalf("the note was not kept: %+v", evs)
	}

	do("/api/job/"+helps+"/stop", m{})
	if j := r.stored(helps); j.State != core.Stopped {
		t.Fatalf("stopped: %+v", j)
	}
	do("/api/job/"+helps+"/resume", m{})
	if j := r.stored(helps); j.State == core.Stopped {
		t.Fatalf("resumed: %+v", j)
	}
	do("/api/job/"+helps+"/reject", m{"text": "changed my mind"})
	if s := p.job(helps); !s.Extra.Rejected || s.Job.State != "stopped" {
		t.Fatalf("rejected: %+v", s)
	}

	halted := func() bool {
		t.Helper()
		_, body := p.get("/api/jobs")
		var got struct {
			Halted bool `json:"halted"`
			Jobs   []struct {
				ID, Repo, Updated string
			} `json:"jobs"`
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil || len(got.Jobs) != 2 || got.Jobs[0].Repo != "acme/app" || got.Jobs[0].Updated == "" {
			t.Fatalf("jobs: %v %s", err, body)
		}
		return got.Halted
	}
	do("/api/stop-all", m{})
	if !halted() {
		t.Fatal("not halted")
	}
	records, err := r.h.Eng.Store.(core.Recorder).Records(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(records, func(rec core.Record) bool { return rec.Action == "stop-all" })
	if i < 0 || records[i].By != `someone passing on your words: "pressed Stop all in the dashboard"` ||
		strings.Contains(records[i].By, "agent or script") {
		t.Fatalf("stop all recorded as: %+v", records)
	}
	do("/api/resume-all", m{"text": "go on"})
	if halted() {
		t.Fatal("still halted")
	}
}

func TestDashboardSettings(t *testing.T) {
	r := newRig(t)
	var ran [][]string
	r.app.MCPRun = func(ctx context.Context, args []string) (string, int, error) {
		ran = append(ran, args)
		return r.command(ctx, args)
	}
	// The folder the dashboard runs in: not a repo at first.
	repo := t.TempDir()
	r.app.Cwd = repo
	saved := false
	r.app.GitHubApp = func() (string, bool) { return "my-app", saved }
	var used []string
	r.app.UseGitHub = func(_ context.Context, login string) (string, error) { used = append(used, login); return "", nil }
	path := filepath.Join(core.Home(), "config.json")
	before := `{"node":"/usr/bin/node","github":{"login":"own"},"box":{"cpus":3,"extra":true}}`
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	p := r.page()

	code, body := p.get("/api/settings")
	for _, want := range []string{`"box.cpus":3`, `"box.memory_mb":4096`, `"login":"own"`, `"app_name":"my-app"`, `"approve_for_me":{"on":false,"unrecorded":false}`, `"key":"jobs.max_running","default":2,"min":1,"max":32`} {
		if code != 200 || !strings.Contains(body, want) {
			t.Fatalf("%d, no %s in %s", code, want, body)
		}
	}
	// The ranges are the ones config.json is read with; one bad value saves nothing.
	for _, l := range core.Limits() {
		for _, v := range []int{l.Low - 1, l.High + 1} {
			code, body := p.post("/api/settings", m{"numbers": m{l.Key: v, "jobs.max_running": v}, "models": m{"claude": "x"}})
			if code != 400 || !strings.Contains(body, "it must be from") {
				t.Fatalf("%s=%d: %d %s", l.Key, v, code, body)
			}
		}
	}
	for _, bad := range []string{`{"numbers":{"box.gpus":1}}`, `{"numbers":{"box.cpus":"4"}}`, `{"numbers":{"box.cpus":1.5}}`,
		`{"models":{"gemini":"x"}}`, `{"models":{"claude":"--dangerous"}}`, `{"models":{"claude":"a b"}}`, `{"github":{"login":"app"}}`} {
		if code, body := p.post("/api/settings", bad); code != 400 {
			t.Fatalf("%s: %d %s", bad, code, body)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != before {
		t.Fatalf("a refused save wrote: %s", b)
	}
	// Roles: shown with what each picker offers; a bad one saves nothing, a good one is saved with the older key in step.
	if !strings.Contains(body, `"says":"Claude plans and builds on Sonnet 5.5; Codex reviews on its own default model"`) || !strings.Contains(body, `"reviewer":{"tool":"codex","model":""}`) || !strings.Contains(body, `"souls_now":{"builder":{"name":"Small diffs"`) ||
		!strings.Contains(body, `"reviewer":["claude","codex","none"]`) || !strings.Contains(body, `{"value":"claude-opus-5-5","label":"Opus 5.5"}`) {
		t.Fatalf("roles: %s", body)
	}
	codexOpus := m{"planner": m{"tool": "claude"}, "builder": m{"tool": "codex", "model": "opus"}, "reviewer": m{"tool": "claude"}}
	if code, body := p.post("/api/settings", m{"numbers": m{"box.cpus": 6}, "roles": codexOpus}); code != 400 || !strings.Contains(body, "only Claude has") {
		t.Fatalf("%d %s", code, body)
	}
	if b, _ := os.ReadFile(path); string(b) != before {
		t.Fatalf("a refused save wrote: %s", b)
	}
	if code, body := p.post("/api/settings", m{"numbers": m{"jobs.max_running": 32, "box.memory_mb": 512}, "models": m{"claude": "claude-x-1[1m]", "codex": ""}}); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	roles := core.Roles{Planner: core.Role{Tool: "claude", Model: "sonnet"}, Builder: core.Role{Tool: "claude", Model: "sonnet"}, Reviewer: core.Role{Tool: "codex"}}
	if code, body := p.post("/api/settings", m{"roles": roles}); code != 200 {
		t.Fatalf("roles: %d %s", code, body)
	}
	if got, _ := core.ReadSettings().RolesFrom(); !got.Equal(roles) || core.ReadSettings().Agents != (core.AgentChoice{Builder: "claude", Reviewer: "codex"}) {
		t.Fatalf("roles saved %+v", got)
	}
	if _, body := p.get("/api/settings"); !strings.Contains(body, `"saved":true`) || !strings.Contains(body, "Codex reviews on its own default model") {
		t.Fatalf("roles: %s", body)
	}
	// A role's instructions: a bad one saves nothing, a good one is saved and shown.
	souled := roles
	souled.Builder.Soul = &core.Soul{Name: "Tests first", Text: "Write the test first.\x07"}
	if code, body := p.post("/api/settings", m{"roles": souled}); code != 400 || !strings.Contains(body, "control character") {
		t.Fatalf("%d %s", code, body)
	}
	souled.Builder.Soul = &core.Soul{Name: "Tests first", Text: "Write the test first."}
	if code, body := p.post("/api/settings", m{"roles": souled}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if _, body := p.get("/api/settings"); !strings.Contains(body, `"builder":{"tool":"claude","model":"sonnet","soul":{"name":"Tests first","text":"Write the test first."}}`) ||
		!strings.Contains(body, `"souls":{"builder":[{"name":"Small diffs"`) || !strings.Contains(body, `"soul_limits":{"name":40,"text":600}`) {
		t.Fatalf("souls: %s", body)
	}
	if err := core.SaveRoles(roles); err != nil {
		t.Fatal(err)
	}
	s := core.ReadSettings()
	b, _ := os.ReadFile(path)
	if s.Jobs.MaxRunning != 32 || s.Box.MemoryMB != 512 || s.Box.CPUs != 3 || s.Models.Claude != "claude-x-1[1m]" || core.CheckSettings() != nil ||
		!strings.Contains(string(b), `"node": "/usr/bin/node"`) || !strings.Contains(string(b), `"extra": true`) || !strings.Contains(string(b), `"login": "own"`) {
		t.Fatalf("saved %+v\n%s", s, b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, body := p.post("/api/settings", m{"numbers": m{"box.cpus": 4}}); code != 400 || !strings.Contains(body, "fix it first") {
		t.Fatalf("broken file: %d %s", code, body)
	}

	// The GitHub login: `init --github X --login-only`, with the person's words; no App is created from the page.
	refused := func(body m, code int, want string) {
		t.Helper()
		if got, text := p.post("/api/login", body); got != code || !strings.Contains(text, want) || len(used) != 0 {
			t.Fatalf("%v: %d %s %v", body, got, text, used)
		}
	}
	refused(m{"login": "own"}, 400, "your own words")
	refused(m{"login": "other", "text": "x"}, 400, "own or app")
	refused(m{"login": "app", "text": "use the app"}, 409, "hexaship init --github app")
	refused(m{"login": "own", "text": "use mine"}, 409, "start the dashboard from your repo")
	if len(ran) != 0 {
		t.Fatalf("ran %q", ran)
	}
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/acme/app.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	r.envVar = []string{"HEXASHIP_AGENT=1"}
	refused(m{"login": "own", "text": "use mine"}, 409, "inside a Hexaship agent")
	r.envVar = nil

	// While GitHub is being asked, other settings can still be saved: the lock is held only to write.
	asked, answer := make(chan bool), make(chan bool)
	r.app.UseGitHub = func(_ context.Context, login string) (string, error) {
		used = append(used, login)
		asked <- true
		<-answer
		return "", nil
	}
	done := make(chan string)
	go func() {
		code, body := p.post("/api/login", m{"login": "own", "text": "--use mine"})
		done <- fmt.Sprint(code, " ", body)
	}()
	<-asked
	if code, body := p.post("/api/settings", m{"numbers": m{"box.cpus": 5}}); code != 400 || !strings.Contains(body, "fix it first") {
		t.Fatalf("save during a login: %d %s", code, body)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, body := p.post("/api/settings", m{"numbers": m{"box.cpus": 5}}); code != 200 {
		t.Fatalf("save during a login: %d %s", code, body)
	}
	answer <- true
	want := []string{"init", "--github", "own", "--login-only", "--said=--use mine", "--json"}
	if got := <-done; !strings.HasPrefix(got, "200") || !slices.Equal(used, []string{"own"}) || !slices.Equal(ran[len(ran)-1], want) {
		t.Fatalf("own: %s %v %q", got, used, ran)
	}
	if _, err := os.Stat(filepath.Join(repo, ".hexaship.json")); err == nil {
		t.Fatal("a profile was written")
	}

	saved = true // with an App saved, choosing it creates nothing
	r.app.SetupApp = func(context.Context, func(string)) error { return nil }
	r.app.UseGitHub = func(_ context.Context, login string) (string, error) {
		used = append(used, login)
		return "https://github.com/apps/my-app/installations/new", nil
	}
	if code, body := p.post("/api/login", m{"login": "app", "text": "use the app"}); code != 200 ||
		!strings.Contains(body, "installations/new") || !slices.Equal(used, []string{"own", "app"}) {
		t.Fatalf("app: %d %s %v", code, body, used)
	}
}

// Pictures come only from the job's own check folder, by name, and a link there is not followed.
func TestDashboardShots(t *testing.T) {
	r := real(t)
	id := r.job("add the thing")
	dir := filepath.Join(core.Home(), "checks", id)
	if err := os.MkdirAll(filepath.Join(dir, "shots"), 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(core.Home(), "claude.token")
	for path, body := range map[string]string{
		secret:                                "secret",
		filepath.Join(dir, "shots", "01.png"): "png",
		filepath.Join(dir, "result.json"): `{"head":"head1ab","build":"passed","scenarios":[{"name":"One","status":"passed","screenshot":"shots/01.png"},` +
			`{"name":"Two","status":"passed","screenshot":"shots/../../claude.token"}]}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(secret, filepath.Join(dir, "shots", "02.png")); err != nil {
		t.Fatal(err)
	}
	p := r.page()
	if s := p.job(id); len(s.Shots) != 1 || s.Shots[0].File != "01.png" || s.Shots[0].Name != "One" {
		t.Fatalf("shots: %+v", s.Shots)
	}
	if code, body := p.get("/api/job/" + id + "/shot/01.png"); code != 200 || body != "png" {
		t.Fatalf("%d %q", code, body)
	}
	for _, name := range []string{"02.png", "03.png", "../result.json", "..%2f..%2f..%2fclaude.token", "%2e%2e", "01.png/..", "", "claude.token"} {
		if code, body := p.get("/api/job/" + id + "/shot/" + name); code == 200 || strings.Contains(body, "secret") {
			t.Fatalf("%q: %d %q", name, code, body)
		}
	}
}

// A job "Approve for me" merged, on the real database: the page never calls it the person's yes, and the engine's own
// bookkeeping is no part of the story.
func TestDashboardAfterApproveForMe(t *testing.T) {
	r := real(t)
	r.tty = true
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "settings", "approve-for-me", "on")
	r.h.Gate.On = func(_ context.Context, req core.GateRequest, _ func(string)) (core.GateResult, error) {
		result := []byte(`{"head":"head1ab","passed":1,"build":"passed","tests":"passed","scenarios":[{"name":"x","status":"passed"}]}`)
		if err := os.WriteFile(filepath.Join(filepath.Dir(req.CheckCmd), "result.json"), result, 0o600); err != nil {
			t.Error(err)
		}
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7, Builder: "claude (claude-sonnet-5-6)", Reviewer: "claude (claude-opus-5-6)", Review: "passed"}, nil
	}
	id := r.job("add the thing")
	if j := r.stored(id); j.State != core.Merged {
		t.Fatalf("%s: %s", j.State, j.Reason)
	}
	r.code(0, "show", id, "--json")
	if strings.Contains(r.out.String(), `"for-me-`) || !strings.Contains(r.out.String(), `"approve-for-me"`) {
		t.Fatal(r.out.String())
	}
	s := r.page().job(id) // the page takes over the rig's output, so show comes first
	told := false
	for _, m := range s.Story {
		told = told || m.Text == "Approve for me is merging it."
		if strings.HasPrefix(m.Kind, "for-me-") || m.Kind == "decision" && m.Text == "approve" {
			t.Fatalf("story: %+v", s.Story)
		}
	}
	if !told || s.Extra.Yes != nil {
		t.Fatalf("story: %+v yes: %+v", s.Story, s.Extra.Yes)
	}
}

// Settings shows Approve for me as it counts, and can switch it off by the command itself. It can never switch it on.
func TestDashboardApproveForMeSetting(t *testing.T) {
	r := real(t)
	var ran [][]string
	r.app.MCPRun = func(ctx context.Context, args []string) (string, int, error) {
		ran = append(ran, args)
		return r.command(ctx, args)
	}
	r.tty = true
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "settings", "approve-for-me", "on")
	config := filepath.Join(core.Home(), "config.json")
	old, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	p := r.page()
	shown := func() (got struct {
		On         bool
		Said, Date string
		Unrecorded bool
	}) {
		t.Helper()
		code, body := p.get("/api/settings")
		var all struct {
			ApproveForMe json.RawMessage `json:"approve_for_me"`
		}
		if err := json.Unmarshal([]byte(body), &all); code != 200 || err != nil || json.Unmarshal(all.ApproveForMe, &got) != nil {
			t.Fatalf("%d %v %s", code, err, body)
		}
		return got
	}
	want := core.ReadSettings().ApproveForMe
	if got := shown(); !got.On || got.Unrecorded || got.Said != `typed "yes" at the terminal` || got.Date != want.Date {
		t.Fatalf("on: %+v", got)
	}
	// There is no way to switch it on from here.
	if code, body := p.post("/api/approve-for-me-on", m{}); code != 404 {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := p.post("/api/approve-for-me-off", m{"on": true}); code != 400 || len(ran) != 0 {
		t.Fatalf("%d %s %q", code, body, ran)
	}
	code, body := p.post("/api/approve-for-me-off", m{})
	wantRan := []string{"settings", "approve-for-me", "off", "--said=pressed Switch it off in the dashboard", "--json"}
	if code != 200 || !strings.Contains(body, "Approve for me is off") || !slices.Equal(ran[len(ran)-1], wantRan) {
		t.Fatalf("off: %d %s %q", code, body, ran)
	}
	if got := shown(); got.On || got.Unrecorded || got.Said != "" || got.Date != "" || core.ReadSettings().ApproveForMe.On {
		t.Fatalf("off: %+v", got)
	}
	// The old file put back counts for nothing, and the page says so.
	if err := os.WriteFile(config, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := shown(); got.On || !got.Unrecorded || got.Said != "" {
		t.Fatalf("unrecorded: %+v", got)
	}
	// Switching off is allowed there too: it takes the "on" out of the file, and the warning goes.
	if code, body := p.post("/api/approve-for-me-off", m{}); code != 200 || !strings.Contains(body, "Approve for me is off") {
		t.Fatalf("off when unrecorded: %d %s", code, body)
	}
	b, err := os.ReadFile(config)
	if got := shown(); err != nil || got.On || got.Unrecorded || strings.Contains(string(b), "approve_for_me") {
		t.Fatalf("cleared: %+v %v %s", got, err, b)
	}
}

// The token is never in anything a program can fetch: only the printed link's key gets it, once, and only from our own page.
func TestDashboardTokenOnlyThroughTheOneTimeLink(t *testing.T) {
	r := newRig(t)
	r.app.MCPRun = func(context.Context, []string) (string, int, error) { return `{"message":"ok"}`, 0, nil }
	p := &page{t: t}
	p.addr, p.key = r.dashboard()
	for _, path := range []string{"/", "/app.js", "/api/jobs", "/api/settings"} {
		if _, body := p.get(path); strings.Contains(body, p.key) {
			t.Fatalf("%s gives the key away", path)
		}
	}
	// Another origin, or a form, cannot trade it.
	for name, change := range map[string]map[string]string{"no origin": m2("Origin", ""), "another site": m2("Origin", "https://evil.example"),
		"cross site": m2("Sec-Fetch-Site", "cross-site"), "a form": m2("Content-Type", "application/x-www-form-urlencoded")} {
		h := p.ours()
		h["X-Hexaship-Token"] = ""
		for k, v := range change {
			h[k] = v
		}
		if code, body := p.do("POST", "/api/open", `{"key":"`+p.key+`"}`, h); code == 200 || strings.Contains(body, "token") {
			t.Fatalf("%s: %d %s", name, code, body)
		}
	}
	for _, key := range []string{"", strings.Repeat("0", 64), p.key[:63], p.key + "0"} {
		if code, _ := p.open(key); code != 403 {
			t.Fatalf("key %q: %d", key, code)
		}
	}
	// Many first uses at once: exactly one gets the token.
	type answer struct {
		code int
		body string
	}
	answers := make(chan answer, 8)
	for range 8 {
		go func() {
			req, _ := http.NewRequest("POST", "http://"+p.addr+"/api/open", strings.NewReader(`{"key":"`+p.key+`"}`))
			req.Header.Set("Origin", "http://"+p.addr)
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				answers <- answer{}
				return
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(res.Body)
			answers <- answer{res.StatusCode, string(b)}
		}()
	}
	var refused []string
	for range 8 {
		switch a := <-answers; a.code {
		case 200:
			var got struct{ Token string }
			if json.Unmarshal([]byte(a.body), &got); got.Token == "" || got.Token == p.key || p.token != "" {
				t.Fatalf("a second token or none: %s", a.body)
			}
			p.token = got.Token
		case 403:
			refused = append(refused, a.body)
		default:
			t.Fatalf("%d %s", a.code, a.body)
		}
	}
	if p.token == "" || len(refused) != 7 {
		t.Fatalf("token %q, refused %d", p.token, len(refused))
	}
	for _, body := range refused {
		if strings.Contains(body, p.token) || !strings.Contains(body, "used already") {
			t.Fatalf("refused: %s", body)
		}
	}
	for _, path := range []string{"/", "/app.js", "/api/jobs", "/api/settings"} {
		if _, body := p.get(path); strings.Contains(body, p.token) {
			t.Fatalf("%s gives the token away", path)
		}
	}
	// Without the token a page is told to use the link; with it, it acts.
	h := p.ours()
	h["X-Hexaship-Token"] = ""
	if code, body := p.do("POST", "/api/stop-all", `{"text":"stop"}`, h); code != 403 || !strings.Contains(body, "link hexaship printed") {
		t.Fatalf("no token: %d %s", code, body)
	}
	if code, body := p.post("/api/stop-all", m{"text": "stop"}); code != 200 {
		t.Fatalf("with the token: %d %s", code, body)
	}
}

// POST /api/models reads the model lists for the pickers (again with refresh), through the same checks as every other write;
// a GET does not read them.
func TestDashboardModels(t *testing.T) {
	r := newRig(t)
	var asked []string
	r.app.Models = func(_ context.Context, tool string, refresh bool) models.List {
		asked = append(asked, fmt.Sprintf("%s %v", tool, refresh))
		return models.List{Choices: []core.Choice{{Value: tool + "-1", Label: "One"}}, Live: true}
	}
	p := r.page()
	if code, _ := p.get("/api/models"); code != 404 {
		t.Fatalf("GET: %d", code)
	}
	code, body := p.post("/api/models", m{"refresh": true})
	if code != 200 || !strings.Contains(body, `"claude":{"choices":[{"value":"claude-1","label":"One"}],"live":true`) ||
		strings.Join(asked, ",") != "claude true,codex true" {
		t.Fatalf("%d %s %v", code, body, asked)
	}
}
