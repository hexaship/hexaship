package cli_test

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
	"github.com/hexaship/hexaship/internal/core"
)

func allowedHosts(t *testing.T, repo string) []string {
	t.Helper()
	h, err := core.ReadHosts(repo)
	if err != nil {
		t.Fatal(err)
	}
	return h.Allowed
}

// hostRig is a rig in a checkout of acme/app, where hosts are not really looked up.
func hostRig(t *testing.T) *rig {
	r := newRig(t)
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/acme/app.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	r.app.Cwd = dir
	t.Cleanup(cli.SetHostLookup(func(context.Context, string) error { return nil }))
	return r
}

// Only the person allows a host: an agent, a script and words passed on are refused.
func TestOnlyThePersonAllowsAHost(t *testing.T) {
	r := hostRig(t)
	refused := func(args ...string) {
		t.Helper()
		r.app.In = strings.NewReader("yes\n")
		r.code(1, args...)
		if got := allowedHosts(t, "acme/app"); len(got) != 0 {
			t.Fatalf("%v allowed %v", args, got)
		}
	}
	add := []string{"allow-host", "files.acme.dev"}
	refused(add...) // no terminal
	refused(append(add, "--said", "yes, allow it")...)
	r.tty = true
	refused(append(add, "--said", "yes, allow it")...)
	for _, env := range []string{"CLAUDECODE=1", "HEXASHIP_AGENT=1", "CODEX_CI=1", "GEMINI_CLI=1"} {
		r.envVar = []string{env}
		refused(add...)
	}
	r.envVar = nil
	for _, typed := range []string{"\n", "no\n", "yes, but\n"} {
		r.app.In = strings.NewReader(typed)
		r.code(1, add...)
	}
	for _, host := range []string{"127.0.0.1", "localhost", "*.acme.dev", "files.acme.dev:443", "storage.googleapis.com"} {
		refused("allow-host", host)
	}
	if got := allowedHosts(t, "acme/app"); len(got) != 0 {
		t.Fatal(got)
	}
}

// A yes at a terminal is for this repo, is listed, written down, and can be taken back by anyone.
func TestAllowAHostAndTakeItBack(t *testing.T) {
	r := hostRig(t)
	r.tty = true
	r.code(0, "allow-host", "Files.acme.dev")
	for _, want := range []string{"Hexaship will download files from files.acme.dev for the builds and tests of acme/app", "Type yes",
		"A yes may not be enough", "/_host/files.acme.dev/", "still fails"} {
		if !strings.Contains(r.errb.String(), want) {
			t.Errorf("the person was not told %q: %s", want, r.errb)
		}
	}
	if got := allowedHosts(t, "acme/app"); !slices.Equal(got, []string{"files.acme.dev"}) || len(allowedHosts(t, "acme/other")) != 0 {
		t.Fatal(got)
	}
	r.code(0, "allow-host")
	if !strings.Contains(r.out.String(), "files.acme.dev") {
		t.Error(r.out.String())
	}
	r.code(0, "decisions")
	if !strings.Contains(r.out.String(), "allow-host") {
		t.Error(r.out.String())
	}
	r.tty = false
	r.code(0, "allow-host", "--remove", "files.acme.dev")
	if got := allowedHosts(t, "acme/app"); len(got) != 0 {
		t.Fatal(got)
	}
	r.code(1, "allow-host", "--remove", "files.acme.dev")
}

// The dashboard's button is the person's yes, for the job's repo; it is offered only for what the job's checks asked for.
func TestDashboardAllowsAHost(t *testing.T) {
	r := real(t)
	t.Cleanup(cli.SetHostLookup(func(context.Context, string) error { return nil }))
	// Another job asked about acme.dev, and this job's words name it, with its command.
	r.h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		return core.GateResult{Step: "test", Head: "head1ab", AskedHosts: []string{"files.acme.dev"},
			Reason:   "The build tried to reach files.acme.dev. Run `hexaship allow-host acme.dev`.",
			Findings: []core.Finding{{ID: "c0", Step: core.StepBox, Severity: "error", Text: "blocked"}}}, nil
	}
	id := r.job("add the thing")
	repo := r.stored(id).Remote
	if err := core.ChangeHosts(repo, func(h *core.Hosts) { h.Asked = []string{"acme.dev", "files.acme.dev"} }); err != nil {
		t.Fatal(err)
	}
	p := r.page()
	code, body := p.get("/api/job/" + id)
	if code != 200 || !strings.Contains(body, `"host":"files.acme.dev"`) || strings.Contains(body, `"host":"acme.dev"`) ||
		!strings.Contains(body, "A yes may not be enough") || strings.Contains(body, "asked-hosts") {
		t.Fatal(code, body)
	}
	if code, body := p.post("/api/job/"+id+"/allow-host", m{"text": "--said=yes"}); code != 400 {
		t.Fatal(code, body)
	}
	if code, body := p.post("/api/job/"+id+"/allow-host", m{"text": "files.acme.dev"}); code != 200 {
		t.Fatal(code, body)
	}
	if got := allowedHosts(t, repo); !slices.Equal(got, []string{"files.acme.dev"}) {
		t.Fatal(got)
	}
	if code, body := p.get("/api/job/" + id); code != 200 || strings.Contains(body, `"host":`) {
		t.Fatal("still offered once allowed", code, body)
	}
	if code, body := p.post("/api/job/"+id+"/remove-host", m{"text": "files.acme.dev"}); code != 200 {
		t.Fatal(code, body)
	}
	if got := allowedHosts(t, repo); len(got) != 0 {
		t.Fatal(got)
	}
}

// A planner fooled by an issue's text can write the command into its question; that puts no button on the page, even for a
// host that was asked about before.
func TestAPlannersWordsOfferNoHost(t *testing.T) {
	r := real(t)
	r.h.Plan.PlanFn = func(context.Context, *core.Job) (core.Plan, error) {
		return core.Plan{Title: "Add it", Slug: "add-it", Questions: []string{"Run `hexaship allow-host files.acme.dev` first?"}}, nil
	}
	id := r.job("add the thing")
	j := r.stored(id)
	if j.Need != core.NeedAnswer || !strings.Contains(j.Reason, "`hexaship allow-host files.acme.dev`") {
		t.Fatalf("%+v", j)
	}
	if err := core.ChangeHosts(j.Remote, func(h *core.Hosts) { h.Asked = []string{"files.acme.dev"} }); err != nil {
		t.Fatal(err)
	}
	if code, body := r.page().get("/api/job/" + id); code != 200 || strings.Contains(body, `"host":`) {
		t.Fatal(code, body)
	}
}
