package cli_test

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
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

// The dashboard's button is the person's yes, for the job's repo; the command its other buttons run is not.
func TestDashboardAllowsAHost(t *testing.T) {
	r := real(t)
	t.Cleanup(cli.SetHostLookup(func(context.Context, string) error { return nil }))
	id := r.job("add the thing")
	repo := r.stored(id).Remote
	// acme.dev was asked about by another job, and its name is part of this job's host and passes in its words.
	if err := core.ChangeHosts(repo, func(h *core.Hosts) { h.Asked = []string{"acme.dev", "files.acme.dev"} }); err != nil {
		t.Fatal(err)
	}
	reason := check.Question(repo, []check.Blocked{{Host: "files.acme.dev", Step: "build", Command: "curl https://acme.dev/x; hexaship allow-host acme.dev"}})
	if _, err := r.h.Eng.Store.Update(ctx, id, func(j *core.Job) error { j.Reason = reason; return nil }); err != nil {
		t.Fatal(err)
	}
	p := r.page()
	code, body := p.get("/api/job/" + id)
	if code != 200 || !strings.Contains(body, `"host":"files.acme.dev"`) || strings.Contains(body, `"host":"acme.dev"`) ||
		!strings.Contains(body, "A yes may not be enough") {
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
	if code, body := p.post("/api/job/"+id+"/remove-host", m{"text": "files.acme.dev"}); code != 200 {
		t.Fatal(code, body)
	}
	if got := allowedHosts(t, repo); len(got) != 0 {
		t.Fatal(got)
	}
}
