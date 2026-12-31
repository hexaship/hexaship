package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// The watch after a merge, as the commands show it. The clock moves only when the watch pauses, so 30 minutes pass at once.
type tick struct {
	mu sync.Mutex
	t  time.Time
}

func (c *tick) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func quickWatch(r *rig) *tick {
	c := &tick{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	r.h.Eng.Now = c.now
	r.h.Eng.Pause = func(_ context.Context, d time.Duration) error {
		c.mu.Lock()
		c.t = c.t.Add(d)
		c.mu.Unlock()
		return nil
	}
	return c
}

// merged runs a job through the person's yes at a terminal-less `approve --said`, on the real store.
func merged(t *testing.T, r *rig) string {
	t.Helper()
	id := r.job("add the thing")
	r.code(0, "approve", id, "head1ab", "--said", "yes")
	return id
}

func TestApproveStartsTheWatchInTheBackground(t *testing.T) {
	r := real(t)
	id := merged(t, r)
	if r.spawn[len(r.spawn)-1] != id || !strings.Contains(r.out.String(), "Hexaship goes on watching main's CI and deploys for 30 minutes.") {
		t.Fatalf("spawned %v: %s", r.spawn, r.out)
	}
	j, _ := r.h.Eng.Store.Job(ctx, id)
	if !j.Watch.Pending() || j.Watch.Minutes != 30 {
		t.Fatalf("%+v", j.Watch)
	}
	// with the watch off there is nothing to start and nothing said
	off := real(t)
	off.code(0, "settings", "merge-watch", "off")
	n := len(off.spawn)
	merged(t, off)
	if len(off.spawn) != n {
		t.Fatalf("spawned %v", off.spawn)
	}
	if strings.Contains(off.out.String(), "watching") {
		t.Fatal(off.out.String())
	}
}

// run-job is the job's own process: after its merge it goes on watching until the window ends.
func TestRunJobWatchesToTheEnd(t *testing.T) {
	r := real(t)
	quickWatch(r)
	id := merged(t, r)
	r.code(0, "run-job", id)
	j, _ := r.h.Eng.Store.Job(ctx, id)
	if !j.Watch.Done || j.Watch.Result != "Watched 30 minutes, all green. No health URL set, so only CI and deploys were watched." {
		t.Fatalf("%+v", j.Watch)
	}
	if !strings.Contains(r.out.String(), "stopped at merged") {
		t.Fatal(r.out.String())
	}
	r.code(0, "show", id)
	if !strings.Contains(r.out.String(), "Watched 30 minutes, all green.") {
		t.Fatalf("the job page does not say it:\n%s", r.out)
	}
	r.code(0, "inbox")
	if strings.Contains(r.out.String(), id) {
		t.Fatalf("a green watch is not for the inbox:\n%s", r.out)
	}
}

func redMain(r *rig) {
	r.h.GH.Landed = func(n int) ([]core.Seen, error) {
		if n < 4 {
			return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenOK}}, nil
		}
		return []core.Seen{{Kind: core.SeenDeployment, Name: "production", State: core.SeenFailed, Link: "https://deploys.example.test/d/11/log", Detail: "failure"}}, nil
	}
}

func TestInboxHoldsAMergeWhoseWatchFoundSomethingUntilDismissed(t *testing.T) {
	r := real(t)
	quickWatch(r)
	redMain(r)
	id := merged(t, r)
	r.code(0, "run-job", id)

	r.code(0, "inbox")
	for _, want := range []string{id + "  merged  ", `Deploy "production" failed (failure): https://deploys.example.test/d/11/log`,
		"Tell the person what the watch found. Only they can dismiss it, at their own terminal or in the dashboard: hexaship dismiss " + id} {
		if !strings.Contains(r.out.String(), want) {
			t.Fatalf("inbox lacks %q:\n%s", want, r.out)
		}
	}
	r.code(0, "inbox", "--json")
	var in struct {
		Jobs []struct{ ID, State, Watch, Next string }
	}
	if err := json.Unmarshal(r.out.Bytes(), &in); err != nil || len(in.Jobs) != 1 || in.Jobs[0].State != "merged" || !strings.Contains(in.Jobs[0].Watch, "production") || !strings.HasSuffix(in.Jobs[0].Next, "hexaship dismiss "+id) || !strings.HasPrefix(in.Jobs[0].Next, "Tell the person") {
		t.Fatalf("%v %s", err, r.out)
	}
	r.code(0, "status")
	if !strings.Contains(r.out.String(), "merged, but the watch found something") {
		t.Fatalf("status:\n%s", r.out)
	}
	r.code(0, "show", id)
	if !strings.Contains(r.out.String(), "Main went red after the merge. Deploy \"production\" failed") {
		t.Fatalf("show:\n%s", r.out)
	}

	r.tty = true // only the person dismisses
	r.code(0, "dismiss", id)
	if !strings.Contains(r.out.String(), "Dismissed. Job "+id) {
		t.Fatal(r.out.String())
	}
	r.code(0, "inbox")
	if strings.Contains(r.out.String(), id) {
		t.Fatalf("still in the inbox:\n%s", r.out)
	}
	r.code(1, "dismiss", id) // nothing waits
	if !strings.Contains(r.errb.String(), "Nothing to dismiss") {
		t.Fatal(r.errb.String())
	}
	r.code(2, "dismiss")
	r.code(1, "dismiss", "zzzz")
	// the story keeps who dismissed it
	evs, _ := r.h.Eng.Store.Events(ctx, id)
	var said string
	for _, e := range evs {
		if e.Kind == "watch" && strings.HasPrefix(e.Text, "Dismissed by") {
			said = e.Text
		}
	}
	if said != "Dismissed by you, at the terminal." {
		t.Fatalf("history: %q", said)
	}
}

func TestResumeRestartsAWatchThatWasCutOff(t *testing.T) {
	r := real(t)
	id := merged(t, r)
	n := len(r.spawn)
	r.code(0, "resume", id)
	if len(r.spawn) != n+1 || r.spawn[n] != id {
		t.Fatalf("spawned %v", r.spawn)
	}
	// and one whose watch is over has nothing to resume
	quickWatch(r)
	r.code(0, "run-job", id)
	r.code(1, "resume", id)
}

func TestDashboardShowsAndDismissesAWatch(t *testing.T) {
	r := real(t)
	quickWatch(r)
	redMain(r)
	id := merged(t, r)
	r.code(0, "run-job", id)
	p := r.page()
	code, body := p.get("/api/jobs")
	var list struct {
		Jobs []struct {
			ID        string
			Watch     string
			Attention bool `json:"watch_attention"`
		}
	}
	if err := json.Unmarshal([]byte(body), &list); code != 200 || err != nil || len(list.Jobs) != 1 || !list.Jobs[0].Attention || !strings.Contains(list.Jobs[0].Watch, "production") {
		t.Fatalf("%d %v %s", code, err, body)
	}
	if code, body := p.post("/api/job/"+id+"/dismiss", m{}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	j, _ := r.h.Eng.Store.Job(ctx, id)
	if j.Watch.InInbox() || !j.Watch.Dismissed {
		t.Fatalf("%+v", j.Watch)
	}
	evs, _ := r.h.Eng.Store.Events(ctx, id)
	if last := evs[len(evs)-1]; last.Kind != "watch" || last.Text != "Dismissed by you, in the dashboard." {
		t.Fatalf("%+v", last)
	}
}

func TestSettingsMergeWatch(t *testing.T) {
	r := newRig(t)
	r.code(0, "settings", "merge-watch")
	if !strings.Contains(r.out.String(), "for 30 minutes") {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "merge-watch", "45")
	r.code(0, "settings", "merge-watch")
	if !strings.Contains(r.out.String(), "for 45 minutes") {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "merge-watch", "--json")
	if !strings.Contains(r.out.String(), `"minutes": 45`) && !strings.Contains(r.out.String(), `"minutes":45`) {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "merge-watch", "off")
	r.code(0, "settings", "merge-watch")
	if !strings.Contains(r.out.String(), "not watched") || core.ReadSettings().WatchMinutes() != 0 {
		t.Fatal(r.out.String())
	}
	for _, bad := range [][]string{{"241"}, {"-1"}, {"soon"}, {"5", "6"}} {
		if got := r.run(append([]string{"settings", "merge-watch"}, bad...)...); got == 0 {
			t.Errorf("%v was taken", bad)
		}
	}
}

func TestSettingsHealthURL(t *testing.T) {
	r := newRig(t)
	r.tty = true // an address Hexaship asks after every merge: the person's to set
	r.code(0, "settings", "health-url")
	if !strings.Contains(r.out.String(), "only CI and deploys are watched") {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "health-url", "acme/app", "https://app.example.test/health")
	r.code(0, "settings", "health-url")
	if !strings.Contains(r.out.String(), "acme/app  https://app.example.test/health") {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "health-url", "acme/app")
	if !strings.Contains(r.out.String(), "https://app.example.test/health") {
		t.Fatal(r.out.String())
	}
	if core.ReadSettings().HealthURL("acme/app") != "https://app.example.test/health" {
		t.Fatal("not saved")
	}
	for _, bad := range [][]string{{"acme/app", "ftp://x.test/"}, {"acme/app", "https://u:p@x.test/"}, {"not a repo", "https://x.test/"}, {"a", "b", "c"}} {
		if got := r.run(append([]string{"settings", "health-url"}, bad...)...); got == 0 {
			t.Errorf("%v was taken", bad)
		}
	}
	// an agent inside Hexaship does not change where Hexaship sends a request
	r.envVar = []string{"HEXASHIP_AGENT=1"}
	r.code(1, "settings", "health-url", "acme/app", "https://evil.example.test/")
	if core.ReadSettings().HealthURL("acme/app") != "https://app.example.test/health" {
		t.Fatal("an agent changed it")
	}
	r.envVar = nil
	r.tty = false // no terminal, and words passed on are not enough
	r.code(1, "settings", "health-url", "acme/app", "https://evil.example.test/", "--said", "yes")
	r.envVar, r.tty = []string{"CLAUDECODE=1"}, true // an agent's shell with a terminal behind it
	r.code(1, "settings", "health-url", "acme/app", "https://evil.example.test/")
	if core.ReadSettings().HealthURL("acme/app") != "https://app.example.test/health" {
		t.Fatal("changed without the person")
	}
	r.envVar, r.tty = nil, true
	r.code(0, "settings", "health-url", "acme/app", "off")
	if core.ReadSettings().HealthURL("acme/app") != "" {
		t.Fatal("not taken away")
	}
}

func TestDashboardSettingsCarryTheWatch(t *testing.T) {
	r := newRig(t)
	p := r.page()
	code, body := p.get("/api/settings")
	if code != 200 || !strings.Contains(body, `"watch.minutes":30`) || !strings.Contains(body, `"key":"watch.minutes"`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := p.post("/api/settings", m{"numbers": m{"watch.minutes": 0}, "health": m{"acme/app": "https://app.example.test/up"}}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	s := core.ReadSettings()
	if s.WatchMinutes() != 0 || s.HealthURL("acme/app") != "https://app.example.test/up" {
		t.Fatalf("%+v", s.Watch)
	}
	if _, body := p.get("/api/settings"); !strings.Contains(body, `"health":{"acme/app":"https://app.example.test/up"}`) {
		t.Fatal(body)
	}
	// Nothing is written unless every part is good.
	for _, bad := range []m{{"health": m{"acme/app": "javascript:alert(1)"}}, {"health": m{"../x": "https://x.test/"}},
		{"numbers": m{"watch.minutes": 5}, "health": m{"acme/app": "https://u:p@x.test/"}}} {
		if code, _ := p.post("/api/settings", bad); code != 400 {
			t.Errorf("%v: %d", bad, code)
		}
	}
	if core.ReadSettings().WatchMinutes() != 0 || core.ReadSettings().HealthURL("acme/app") != "https://app.example.test/up" {
		t.Fatal("a refused save changed something")
	}
	if code, _ := p.post("/api/settings", m{"health": m{"acme/app": ""}}); code != 200 || core.ReadSettings().HealthURL("acme/app") != "" {
		t.Fatal("empty does not take it away")
	}
}

// After a restart nobody watches. Whatever the person runs first, a command that shows the job starts the watch again, and the
// page does not keep saying "Watching" once the window is over.
func TestShowingJobsStartsACutOffWatchAgain(t *testing.T) {
	for name, args := range map[string][]string{"inbox": {"inbox"}, "status": {"status"}, "show": {"show", "{id}"}} {
		t.Run(name, func(t *testing.T) {
			r := real(t)
			id := merged(t, r)
			r.spawn = nil // the process that was watching is gone
			for i, a := range args {
				args[i] = strings.ReplaceAll(a, "{id}", id)
			}
			r.code(0, args...)
			if len(r.spawn) != 1 || r.spawn[0] != id {
				t.Fatalf("spawned %v, want the watch of %s started", r.spawn, id)
			}
		})
	}
	t.Run("resume without an id", func(t *testing.T) {
		r := real(t)
		id := merged(t, r)
		r.code(0, "stop", "--all", "--said", "stop it")
		r.spawn = nil
		r.code(0, "inbox") // stopped: nothing is started
		if len(r.spawn) != 0 {
			t.Fatalf("spawned %v while everything is stopped", r.spawn)
		}
		r.code(0, "resume", "--said", "go on")
		if len(r.spawn) != 1 || r.spawn[0] != id {
			t.Fatalf("spawned %v", r.spawn)
		}
	})
	t.Run("a watch that is held is left alone", func(t *testing.T) {
		r := real(t)
		id := merged(t, r)
		r.spawn = nil
		release, err := r.h.Eng.Store.Claim(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		r.code(0, "inbox")
		if len(r.spawn) != 0 {
			t.Fatalf("spawned %v for a job being watched", r.spawn)
		}
	})
}

func TestShowSaysWhenTheWindowEndedWithNoResult(t *testing.T) {
	r := real(t)
	c := quickWatch(r)
	id := merged(t, r)
	r.code(0, "show", id)
	if !strings.Contains(r.out.String(), "Watching main's CI, deploys and health until") {
		t.Fatal(r.out.String())
	}
	c.mu.Lock()
	c.t = c.t.Add(2 * time.Hour)
	c.mu.Unlock()
	r.code(0, "show", id)
	out := r.out.String()
	if strings.Contains(out, "Watching main's") || !strings.Contains(out, "The watch window ended at") || !strings.Contains(out, "hexaship resume "+id) {
		t.Fatalf("%s", out)
	}
	r.code(0, "status", "--json")
	if !strings.Contains(r.out.String(), "window ended at") {
		t.Fatal(r.out.String())
	}
}

func TestApproveSaysWhatBecameOfTheWatch(t *testing.T) {
	t.Run("could not be started: one line, not two", func(t *testing.T) {
		r := real(t)
		r.app.Spawn = func(string) error { return errors.New("no room for a process") }
		id := merged(t, r)
		out := r.out.String()
		if !strings.Contains(out, "Merged, but the watch of main could not be started: no room for a process. Run `hexaship resume "+id+"` to start it.") ||
			strings.Contains(out, "goes on watching") {
			t.Fatal(out)
		}
	})
	t.Run("with a health URL", func(t *testing.T) {
		r := real(t)
		core.SaveHealthURL("acme/app", "https://app.example.test/up")
		merged(t, r)
		if !strings.Contains(r.out.String(), "watching main's CI, deploys and health for 30 minutes.") {
			t.Fatal(r.out.String())
		}
	})
	t.Run("without one", func(t *testing.T) {
		r := real(t)
		merged(t, r)
		if !strings.Contains(r.out.String(), "watching main's CI and deploys for 30 minutes.") || strings.Contains(r.out.String(), "health") {
			t.Fatal(r.out.String())
		}
	})
	t.Run("gave up on the merge commit", func(t *testing.T) {
		r := real(t)
		quickWatch(r)
		r.h.GH.MergeCommitErr = errors.New("no")
		id := merged(t, r)
		if !strings.Contains(r.out.String(), "Main is not being watched: GitHub did not say which commit the merge made.") || strings.Contains(r.out.String(), "goes on watching") {
			t.Fatal(r.out.String())
		}
		if j, _ := r.h.Eng.Store.Job(ctx, id); j.Watch != nil {
			t.Fatal("a watch with no commit")
		}
	})
	t.Run("off says nothing", func(t *testing.T) {
		r := real(t)
		r.code(0, "settings", "merge-watch", "off")
		merged(t, r)
		if strings.Contains(r.out.String(), "watch") {
			t.Fatal(r.out.String())
		}
	})
}

func TestStopOnAMergedJobSaysItIsMerged(t *testing.T) {
	r := real(t)
	id := merged(t, r)
	r.code(0, "stop", id)
	out := r.out.String()
	if !strings.Contains(out, "already merged, so there is nothing to stop") || strings.Contains(out, "resume") || !strings.Contains(out, "only reads") ||
		!strings.Contains(out, "hexaship stop --all") {
		t.Fatal(out)
	}
	if j, _ := r.h.Eng.Store.Job(ctx, id); j.State != core.Merged || !j.Watch.Pending() {
		t.Fatalf("%+v", j)
	}
}

// Only the person dismisses: an agent could otherwise quiet a red main.
func TestDismissIsForThePerson(t *testing.T) {
	r := real(t)
	quickWatch(r)
	redMain(r)
	id := merged(t, r)
	r.code(0, "run-job", id)
	for name, c := range map[string]struct {
		env  []string
		tty  bool
		args []string
	}{
		"no terminal":      {nil, false, []string{"dismiss", id}},
		"words passed on":  {nil, false, []string{"dismiss", id, "--said", "yes"}},
		"an agent's shell": {[]string{"CLAUDECODE=1"}, true, []string{"dismiss", id}},
		"inside an agent":  {[]string{"HEXASHIP_AGENT=1"}, true, []string{"dismiss", id}},
	} {
		r.envVar, r.tty = c.env, c.tty
		if got := r.run(c.args...); got == 0 {
			t.Errorf("%s: dismissed", name)
		}
		if j, _ := r.h.Eng.Store.Job(ctx, id); !j.Watch.InInbox() {
			t.Fatalf("%s: it left the inbox", name)
		}
	}
	r.envVar, r.tty = nil, true
	r.code(0, "dismiss", id)
}

// A sandboxed agent may not start a background process, and a watch it started could die with it: it is left for a command
// run outside. An agent's shell that is not sandboxed starts it as before.
func TestSandboxedAgentDoesNotStartWatches(t *testing.T) {
	r := real(t)
	id := merged(t, r)
	for _, env := range [][]string{{"CODEX_SANDBOX=seatbelt"}, {"CODEX_SANDBOX_NETWORK_DISABLED=1"}, {"HEXASHIP_AGENT=1"}} {
		r.spawn, r.envVar = nil, env
		r.code(0, "inbox")
		if len(r.spawn) != 0 {
			t.Fatalf("%v: spawned %v", env, r.spawn)
		}
	}
	r.spawn, r.envVar = nil, []string{"CLAUDECODE=1"}
	r.code(0, "inbox")
	if len(r.spawn) != 1 || r.spawn[0] != id {
		t.Fatalf("spawned %v", r.spawn)
	}
}
