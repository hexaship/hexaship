package engine_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/health"
)

// clock is the time the watch sees: it moves only when the watch pauses, so thirty minutes pass at once.
type clock struct {
	mu     sync.Mutex
	t      time.Time
	paused int
	after  func(n int) error // runs in each pause, with how many there have been; its error ends the pause
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// watched wires the engine's clock and pause to a clock and returns it. Every pause moves it by the time asked for.
func watched(h *enginetest.H) *clock {
	c := &clock{t: t0}
	h.Eng.Now = c.Now
	h.Eng.Pause = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.mu.Lock()
		c.paused++
		n, after := c.paused, c.after
		c.mu.Unlock()
		c.add(d)
		if after != nil {
			return after(n)
		}
		return nil
	}
	return c
}

// mergedJob takes a job through the person's yes. It ends Merged with its watch started.
func mergedJob(t *testing.T, h *enginetest.H) *core.Job {
	t.Helper()
	j := ready(t, h)
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "looks right")
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.Merged, "")
	return j
}

func follow(t *testing.T, h *enginetest.H, id string) *core.Job {
	t.Helper()
	j, err := h.Eng.Follow(ctx, id)
	if err != nil {
		t.Fatalf("follow: %v", err)
	}
	return j
}

func events(t *testing.T, h *enginetest.H, id, kind string) []core.Event {
	t.Helper()
	all, _ := h.Store.Events(ctx, id)
	var out []core.Event
	for _, e := range all {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func TestMergeStartsAWatchOnTheMergeCommit(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	j := mergedJob(t, h)
	w := j.Watch
	if w == nil || w.Commit != enginetest.MergeSHAOf("head1ab") || w.Minutes != 30 || !w.Started.Equal(t0) || !w.Ends.Equal(t0.Add(30*time.Minute)) || w.Base != "main" || w.Health != "" {
		t.Fatalf("%+v", w)
	}
	if !w.Pending() || w.InInbox() || c.paused != 0 || h.GH.LandedCalls != 0 {
		t.Fatal("merging starts the watch; it does not run it")
	}
	if !strings.Contains(w.Line("j1", t0), "Watching") {
		t.Fatal(w.Line("j1", t0))
	}
}

func TestWatchAllGreenForTheWholeWindow(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	if err := core.SaveHealthURL("acme/app", "https://app.example.test/health"); err != nil {
		t.Fatal(err)
	}
	var probes atomic.Int32
	h.Eng.Probe = func(_ context.Context, url string) health.Answer {
		probes.Add(1)
		if url != "https://app.example.test/health" {
			t.Errorf("asked %s", url)
		}
		return health.Answer{Status: 200, OK: true, Words: "200 OK"}
	}
	h.GH.Landed = func(int) ([]core.Seen, error) {
		return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenOK}, {Kind: core.SeenWorkflow, Name: "deploy", State: core.SeenOK},
			{Kind: core.SeenDeployment, Name: "production", State: core.SeenOK}, {Kind: core.SeenStatus, Name: "ci/lint", State: core.SeenOK}}, nil
	}
	j := follow(t, h, mergedJob(t, h).ID)
	w := j.Watch
	if !w.Done || w.Attention || w.InInbox() || !strings.HasPrefix(w.Result, "Watched 30 minutes, all green.") || !strings.Contains(w.Result, "Last health answer: 200 OK at") {
		t.Fatalf("%+v", w)
	}
	if got := w.Line("j1", c.Now()); got != w.Result {
		t.Fatalf("the job page says %q", got)
	}
	// The health URL every 30 seconds to the end of the window. Main every 30 seconds for the first 5 minutes (10 reads), then
	// every minute (25 reads, 5:30 to 29:30), and once more at the very end.
	if h.GH.LandedCalls != 36 || probes.Load() != 61 || !c.Now().Equal(t0.Add(30*time.Minute)) {
		t.Fatalf("%d reads, %d probes, ended %s", h.GH.LandedCalls, probes.Load(), c.Now())
	}
	for _, sha := range h.GH.LandedSHAs {
		if sha != enginetest.MergeSHAOf("head1ab") {
			t.Fatalf("read %s", sha)
		}
	}
	if len(events(t, h, j.ID, "watch")) != 1 {
		t.Fatalf("a green watch writes one line: %v", events(t, h, j.ID, "watch"))
	}
	if len(h.GH.Merged) != 1 || len(h.GH.Closed) != 0 { // read only: nothing was merged again, closed or reverted
		t.Fatalf("merged %v closed %v", h.GH.Merged, h.GH.Closed)
	}
	// Following a watch that is over does nothing more.
	if follow(t, h, j.ID); h.GH.LandedCalls != 36 {
		t.Fatal("read again after the end")
	}
}

func TestWatchWithoutHealthURLSaysSo(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	j := follow(t, h, mergedJob(t, h).ID)
	if r := j.Watch.Result; r != "Watched 30 minutes, all green. No health URL set, so only CI and deploys were watched." {
		t.Fatal(r)
	}
}

func TestWatchWithNothingToWatchSaysSo(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	h.GH.Landed = func(int) ([]core.Seen, error) { return nil, nil }
	j := follow(t, h, mergedJob(t, h).ID)
	if r := j.Watch.Result; !strings.Contains(r, "all green") || !strings.Contains(r, "GitHub listed no CI runs, deploys or statuses for this commit") {
		t.Fatal(r)
	}
}

// Each of these, when it turns red at one read, is in the inbox at that read, naming what failed with its link.
func TestWatchRedThingsReachTheInboxWithinTheRead(t *testing.T) {
	for name, red := range map[string]core.Seen{
		"ci run":     {Kind: core.SeenWorkflow, Name: "ci", State: core.SeenFailed, Link: "https://github.com/acme/app/actions/runs/1", Detail: "failure"},
		"check":      {Kind: core.SeenCheck, Name: "lint", State: core.SeenFailed, Link: "https://github.com/acme/app/runs/2", Detail: "timed out"},
		"deployment": {Kind: core.SeenDeployment, Name: "production", State: core.SeenFailed, Link: "https://deploys.example.test/d/11/log", Detail: "failure: Build failed"},
		"deploy run": {Kind: core.SeenWorkflow, Name: "deploy", State: core.SeenFailed, Link: "https://github.com/acme/app/actions/runs/3", Detail: "failure"},
		"status":     {Kind: core.SeenStatus, Name: "deploy/preview", State: core.SeenFailed, Link: "https://deploy.example.test/p/2", Detail: "failure"},
	} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t)
			c := watched(h)
			const badRead = 6 // red from the sixth read, five minutes... two and a half minutes in
			h.GH.Landed = func(n int) ([]core.Seen, error) {
				seen := []core.Seen{{Kind: core.SeenWorkflow, Name: "other", State: core.SeenOK}}
				if n >= badRead {
					seen = append(seen, red)
				}
				return seen, nil
			}
			j := mergedJob(t, h)
			inboxAt := -1
			c.after = func(n int) error {
				// The pause after read n: has the inbox the entry already?
				nj, _ := h.Store.Job(ctx, j.ID)
				if nj.Watch.InInbox() && inboxAt < 0 {
					inboxAt = n
				}
				return nil
			}
			j = follow(t, h, j.ID)
			if inboxAt != badRead {
				t.Fatalf("in the inbox after read %d, red from read %d", inboxAt, badRead)
			}
			w := j.Watch
			if !w.InInbox() || !w.Attention || len(w.Failed) != 1 || w.Failed[0].Name != red.Name {
				t.Fatalf("%+v", w)
			}
			saw := events(t, h, j.ID, "watch")
			if len(saw) != 2 { // when it went red, and the result
				t.Fatalf("%v", saw)
			}
			if !saw[0].At.Equal(t0.Add(time.Duration(badRead-1)*30*time.Second)) || !strings.Contains(saw[0].Text, red.Name) ||
				!strings.Contains(saw[0].Text, red.Link) || !strings.Contains(saw[0].Text, "hexaship dismiss "+j.ID) {
				t.Fatalf("entry at %s: %s", saw[0].At, saw[0].Text)
			}
			if r := w.Result; !strings.HasPrefix(r, "Watched 30 minutes. Not all green: ") || !strings.Contains(r, red.Link) {
				t.Fatal(r)
			}
		})
	}
}

func TestWatchHealthStopsAnswering(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	var status atomic.Int32
	status.Store(200)
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	if err := core.SaveHealthURL("acme/app", srv.URL+"/up"); err != nil {
		t.Fatal(err)
	}
	j := mergedJob(t, h)
	inboxAt := -1
	c.after = func(n int) error { // the pause after probe n
		switch n {
		case 3: // from the 4th probe on, the app is down
			status.Store(503)
		}
		nj, _ := h.Store.Job(ctx, j.ID)
		if nj.Watch.InInbox() && inboxAt < 0 {
			inboxAt = n
		}
		return nil
	}
	j = follow(t, h, j.ID)
	// probe 4 fails once: no entry. Probe 5 fails the second time in a row: the entry.
	if inboxAt != 5 {
		t.Fatalf("in the inbox after probe %d, want 5", inboxAt)
	}
	saw := events(t, h, j.ID, "watch")[0]
	if !strings.Contains(saw.Text, "The health URL stopped answering (503 Service Unavailable): "+srv.URL+"/up") || !strings.Contains(saw.Text, "Last health answer: 503 Service Unavailable at") {
		t.Fatal(saw.Text)
	}
	if !j.Watch.InInbox() || !strings.Contains(j.Watch.Result, "Last health answer: 503 Service Unavailable") || asked.Load() != 61 {
		t.Fatalf("%+v, asked %d", j.Watch, asked.Load())
	}
}

func TestWatchOneMissedAnswerIsNotAlarming(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	var status atomic.Int32
	status.Store(200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(int(status.Load())) }))
	defer srv.Close()
	core.SaveHealthURL("acme/app", srv.URL)
	c.after = func(n int) error {
		status.Store(map[bool]int32{true: 500, false: 200}[n == 10 || n == 20]) // alone, never two in a row
		return nil
	}
	j := follow(t, h, mergedJob(t, h).ID)
	if j.Watch.InInbox() || len(j.Watch.Failed) != 0 || !strings.HasPrefix(j.Watch.Result, "Watched 30 minutes, all green.") {
		t.Fatalf("%+v", j.Watch)
	}
}

func TestWatchRedThatTurnedGreenIsStillToldOnce(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	h.GH.Landed = func(n int) ([]core.Seen, error) {
		if n >= 3 && n < 8 {
			return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenFailed, Link: "https://x.test/r/1", Detail: "failure"}}, nil
		}
		return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenOK}}, nil
	}
	j := follow(t, h, mergedJob(t, h).ID)
	if len(events(t, h, j.ID, "watch")) != 2 || !j.Watch.InInbox() || !strings.Contains(j.Watch.Result, "it was green again at the end") {
		t.Fatalf("%v %+v", events(t, h, j.ID, "watch"), j.Watch)
	}
}

func TestWatchStillRunningAtTheEndIsNotGreen(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	h.GH.Landed = func(int) ([]core.Seen, error) {
		return []core.Seen{{Kind: core.SeenWorkflow, Name: "deploy", State: core.SeenPending, Link: "https://x.test/r/9", Detail: "in_progress"},
			{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenOK}}, nil
	}
	j := follow(t, h, mergedJob(t, h).ID)
	if len(j.Watch.Failed) != 0 || !j.Watch.InInbox() || !strings.Contains(j.Watch.Result, `Workflow "deploy" was still running when the watch ended`) || strings.Contains(j.Watch.Result, "Watched 30 minutes, all green") {
		t.Fatalf("%+v", j.Watch)
	}
}

func TestWatchUnreadAtTheEndIsNotGreen(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	h.GH.Landed = func(int) ([]core.Seen, error) {
		return []core.Seen{{Kind: core.SeenDeployment, Name: "deployments", State: core.SeenUnread, Detail: "Not Found"}}, nil
	}
	j := follow(t, h, mergedJob(t, h).ID)
	if !j.Watch.InInbox() || !strings.Contains(j.Watch.Result, `Deploy "deployments" could not be read`) {
		t.Fatalf("%+v", j.Watch)
	}
	// ... but a source that worked before and fails at one read keeps what it last said.
	h2 := enginetest.New(t)
	watched(h2)
	h2.GH.Landed = func(n int) ([]core.Seen, error) {
		if n%2 == 0 {
			return []core.Seen{{Kind: core.SeenDeployment, Name: "deployments", State: core.SeenUnread, Detail: "Not Found"}}, nil
		}
		return []core.Seen{{Kind: core.SeenDeployment, Name: "production", State: core.SeenOK}}, nil
	}
	if j := follow(t, h2, mergedJob(t, h2).ID); j.Watch.InInbox() || !strings.HasPrefix(j.Watch.Result, "Watched 30 minutes, all green.") {
		t.Fatalf("%+v", j.Watch)
	}
}

func TestWatchGitHubDownTheWholeTime(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	h.GH.Landed = func(int) ([]core.Seen, error) { return nil, errors.New("no network") }
	j := follow(t, h, mergedJob(t, h).ID)
	if !j.Watch.InInbox() || !strings.Contains(j.Watch.Result, "main could not be read, so nothing was checked") {
		t.Fatalf("%+v", j.Watch)
	}
}

func TestWatchSurvivesARestartWithinTheWindow(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	h.GH.Landed = func(n int) ([]core.Seen, error) {
		if n == 20 { // red after the restart
			return []core.Seen{{Kind: core.SeenDeployment, Name: "production", State: core.SeenFailed, Link: "https://x.test/d/1"}}, nil
		}
		return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenOK}}, nil
	}
	j := mergedJob(t, h)
	stop := errors.New("killed")
	c.after = func(n int) error {
		if n == 20 {
			return stop // the process dies after 10 minutes
		}
		return nil
	}
	if _, err := h.Eng.Follow(ctx, j.ID); !errors.Is(err, stop) {
		t.Fatalf("%v", err)
	}
	saved, _ := h.Store.Job(ctx, j.ID)
	if !saved.Watch.Pending() || saved.Watch.Reads != 15 || saved.Watch.Polled.IsZero() || saved.Watch.Result != "" {
		t.Fatalf("saved: %+v", saved.Watch)
	}
	release, err := h.Store.Claim(ctx, j.ID)
	if err != nil {
		t.Fatal("the dead process still holds the job:", err)
	}
	release()
	c.after = nil
	// A new process, the same saved state: it goes on, it does not start over.
	c.add(time.Minute) // a minute passes while nothing runs
	j = follow(t, h, j.ID)
	if !j.Watch.Done || !j.Watch.Ends.Equal(t0.Add(30*time.Minute)) || !j.Watch.InInbox() || len(j.Watch.Failed) != 1 || !strings.Contains(j.Watch.Result, "https://x.test/d/1") {
		t.Fatalf("%+v", j.Watch)
	}
	if h.GH.LandedCalls > 36 || h.GH.LandedCalls < 34 {
		t.Fatalf("%d reads: the window is one window", h.GH.LandedCalls)
	}
}

func TestWatchNeverHasTwoWatchers(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	j := mergedJob(t, h)
	inPause, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.after = func(int) error { once.Do(func() { close(inPause) }); <-release; return nil }
	done := make(chan *core.Job)
	go func() { j, _ := h.Eng.Follow(ctx, j.ID); done <- j }()
	<-inPause
	reads := h.GH.LandedCalls
	// A second one (run-job started again, the dashboard, `hexaship watch`) finds the job held and leaves it alone.
	other, err := h.Eng.Follow(ctx, j.ID)
	if err != nil || other.Watch.Done || h.GH.LandedCalls != reads {
		t.Fatalf("a second watcher read: %v %d/%d", err, h.GH.LandedCalls, reads)
	}
	if h.Eng.ResumeWatches(ctx, func(string) error { t.Error("spawned a watcher for a job being watched"); return nil }) != nil {
		t.Fatal("started one")
	}
	c.after = nil
	close(release)
	if d := <-done; !d.Watch.Done {
		t.Fatal("the first one did not finish")
	}
}

func TestWatchFoundAfterItsWindowWritesWhatItLastSaw(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	j := mergedJob(t, h)
	stop := errors.New("killed")
	c.after = func(n int) error {
		if n == 6 {
			return stop
		}
		return nil
	}
	h.Eng.Follow(ctx, j.ID)
	c.after = nil
	reads := h.GH.LandedCalls
	c.add(2 * time.Hour) // Hexaship was not running; the window is long over
	j = follow(t, h, j.ID)
	r := j.Watch.Result
	if !j.Watch.Done || h.GH.LandedCalls != reads || !strings.HasPrefix(r, "The watch ended while Hexaship was not running; last seen at ") || !strings.Contains(r, ": all green.") {
		t.Fatalf("%d/%d reads: %q", h.GH.LandedCalls, reads, r)
	}
	if j.Watch.InInbox() {
		t.Fatal("a green last sight is not for the inbox")
	}
	// One that never got a read at all says so, and is for the inbox.
	h2 := enginetest.New(t)
	c2 := watched(h2)
	j2 := mergedJob(t, h2)
	c2.add(time.Hour)
	j2 = follow(t, h2, j2.ID)
	if r := j2.Watch.Result; !strings.Contains(r, "last seen: nothing, main was never read.") || !j2.Watch.InInbox() || h2.GH.LandedCalls != 0 {
		t.Fatalf("%q", r)
	}
}

func TestResumeWatchesStartsOnlyWhatIsOpenAndFree(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	open := mergedJob2(t, h, 8)
	over := mergedJob2(t, h, 9)
	follow(t, h, over.ID) // over, and finished
	held := mergedJob2(t, h, 10)
	release := h.Store.Hold(held.ID)
	defer release()
	nowhere := mergedJob2(t, h, 11)
	if _, err := h.Store.Update(ctx, nowhere.ID, func(j *core.Job) error { j.Watch = nil; return nil }); err != nil { // from before watches
		t.Fatal(err)
	}
	var started []string
	got := h.Eng.ResumeWatches(ctx, func(id string) error { started = append(started, id); return nil })
	if len(got) != 1 || got[0] != open.ID || len(started) != 1 || started[0] != open.ID {
		t.Fatalf("started %v, want only %s", got, open.ID)
	}
}

func contains(v []string, s string) bool {
	for _, x := range v {
		if x == s {
			return true
		}
	}
	return false
}

// mergedJob2 is another job through its yes: the fake gate gives each the same pull request, which is merged again.
func mergedJob2(t *testing.T, h *enginetest.H, _ int) *core.Job {
	t.Helper()
	h.GH.State = ""
	j := start(t, h)
	j = advance(t, h, j.ID)
	j, err := h.Eng.Approve(ctx, j.ID, "head1ab", "person", "")
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestWatchOff(t *testing.T) {
	h := enginetest.New(t)
	if err := core.SaveSettings(map[string]int{"watch.minutes": 0}, nil); err != nil {
		t.Fatal(err)
	}
	j := mergedJob(t, h)
	if j.Watch != nil || h.GH.LandedCalls != 0 {
		t.Fatalf("%+v", j.Watch)
	}
	if got, err := h.Eng.Follow(ctx, j.ID); err != nil || got.Watch != nil {
		t.Fatal(err)
	}
}

func TestWatchWindowIsTheSetting(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	if err := core.SaveSettings(map[string]int{"watch.minutes": 10}, nil); err != nil {
		t.Fatal(err)
	}
	j := follow(t, h, mergedJob(t, h).ID)
	if !strings.HasPrefix(j.Watch.Result, "Watched 10 minutes, all green.") || !c.Now().Equal(t0.Add(10*time.Minute)) || h.GH.LandedCalls != 16 {
		t.Fatalf("%q %s %d", j.Watch.Result, c.Now(), h.GH.LandedCalls)
	}
}

func TestMergeCommitIsReadAgainWhenGitHubIsALittleLate(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	h.GH.MergeCommitMisses = 2
	if j := mergedJob(t, h); j.Watch == nil || j.Watch.Commit != enginetest.MergeSHAOf("head1ab") {
		t.Fatalf("%+v", j.Watch)
	}
}

func TestWatchedHealthURLShowsNoQuery(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	secret := "https://app.example.test/up?token=s3cret&x=1#frag"
	if err := core.SaveHealthURL("acme/app", secret); err != nil {
		t.Fatal(err)
	}
	h.Eng.Probe = func(_ context.Context, url string) health.Answer {
		if url != secret {
			t.Errorf("asked %q: the whole address is what is asked", url)
		}
		return health.Answer{Status: 503, Words: "503 Service Unavailable"}
	}
	j := follow(t, h, mergedJob(t, h).ID)
	all, _ := h.Store.Events(ctx, j.ID)
	said := false
	for _, e := range all {
		if strings.Contains(e.Text, "s3cret") || strings.Contains(e.Text, "frag") {
			t.Fatalf("the secret reached the history: %q", e.Text)
		}
		said = said || strings.Contains(e.Text, "https://app.example.test/up?...")
	}
	if !said || strings.Contains(j.Watch.Line("j1", t0), "s3cret") || strings.Contains(j.Watch.Result, "s3cret") {
		t.Fatalf("%+v", j.Watch)
	}
	for _, s := range j.Watch.Failed {
		if strings.Contains(s.Link, "s3cret") {
			t.Fatal(s.Link)
		}
	}
}

func TestMergeWithoutAReadableCommitIsNotWatchedAndSaysSo(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	h.GH.MergeCommitErr = errors.New("GitHub did not say")
	j := mergedJob(t, h)
	if j.Watch != nil {
		t.Fatal("a watch with no commit")
	}
	saw := false
	evs, _ := h.Store.Events(ctx, j.ID)
	for _, e := range evs {
		saw = saw || strings.Contains(e.Text, "main was not watched")
	}
	if !saw {
		t.Fatal("a merge that is not watched says so")
	}
}

func TestWatchStopsWithTheStopSwitchAndGoesOnAfter(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	j := mergedJob(t, h)
	c.after = func(n int) error {
		if n == 5 {
			return h.Store.SetHalted(ctx, true)
		}
		return nil
	}
	if _, err := h.Eng.Follow(ctx, j.ID); !errors.Is(err, engine.ErrHalted) {
		t.Fatalf("%v", err)
	}
	if saved, _ := h.Store.Job(ctx, j.ID); saved.Watch.Done {
		t.Fatal("ended by the switch")
	}
	h.Store.SetHalted(ctx, false)
	c.after = nil
	if j := follow(t, h, j.ID); !j.Watch.Done || !strings.HasPrefix(j.Watch.Result, "Watched 30 minutes, all green.") {
		t.Fatalf("%+v", j.Watch)
	}
}

func TestDismissTakesItOutOfTheInboxUntilSomethingNewGoesRed(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	h.GH.Landed = func(n int) ([]core.Seen, error) {
		seen := []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenFailed, Link: "https://x.test/r/1"}}
		if n >= 10 {
			seen = append(seen, core.Seen{Kind: core.SeenDeployment, Name: "production", State: core.SeenFailed, Link: "https://x.test/d/2"})
		}
		return seen, nil
	}
	j := mergedJob(t, h)
	c.after = func(n int) error {
		if n == 5 {
			nj, err := h.Eng.Dismiss(ctx, j.ID, "you")
			if err != nil || nj.Watch.InInbox() || !nj.Watch.Dismissed {
				t.Errorf("%v %+v", err, nj.Watch)
			}
		}
		if n == 9 { // quiet since the dismissal: the same red thing does not ask again
			if nj, _ := h.Store.Job(ctx, j.ID); nj.Watch.InInbox() {
				t.Error("back in the inbox for the same failure")
			}
		}
		return nil
	}
	j = follow(t, h, j.ID)
	if !j.Watch.InInbox() || len(j.Watch.Failed) != 2 {
		t.Fatalf("a new failure brings it back: %+v", j.Watch)
	}
	if _, err := h.Eng.Dismiss(ctx, j.ID, "you"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Eng.Dismiss(ctx, j.ID, "you"); err == nil {
		t.Fatal("dismissed twice")
	}
	if _, err := h.Eng.Dismiss(ctx, "nope", "you"); err == nil {
		t.Fatal("no such job")
	}
}

// Red at minute 1 and dismissed at minute 5: the end of the window, with nothing new, does not ask again.
func TestWatchEndDoesNotReRaiseWhatWasDismissed(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	h.GH.Landed = func(n int) ([]core.Seen, error) {
		return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenFailed, Link: "https://x.test/r/1", Detail: "failure"}}, nil
	}
	j := mergedJob(t, h)
	c.after = func(n int) error {
		if n == 10 { // 5 minutes in; red since read 3
			if _, err := h.Eng.Dismiss(ctx, j.ID, "you"); err != nil {
				t.Error(err)
			}
		}
		return nil
	}
	j = follow(t, h, j.ID)
	if !j.Watch.Done || !strings.Contains(j.Watch.Result, "https://x.test/r/1") || j.Watch.InInbox() || !j.Watch.Dismissed {
		t.Fatalf("%+v", j.Watch)
	}
	// Something not seen before at the end does bring it back.
	h2 := enginetest.New(t)
	c2 := watched(h2)
	h2.GH.Landed = func(n int) ([]core.Seen, error) {
		seen := []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenFailed, Link: "https://x.test/r/1"}}
		if n > 30 {
			seen = append(seen, core.Seen{Kind: core.SeenWorkflow, Name: "deploy", State: core.SeenPending, Link: "https://x.test/r/2"})
		}
		return seen, nil
	}
	j2 := mergedJob(t, h2)
	c2.after = func(n int) error {
		if n == 10 {
			h2.Eng.Dismiss(ctx, j2.ID, "you")
		}
		return nil
	}
	if j2 = follow(t, h2, j2.ID); !j2.Watch.InInbox() || !strings.Contains(j2.Watch.Result, `"deploy" was still running`) {
		t.Fatalf("%+v", j2.Watch)
	}
}

// A run that was cancelled (a newer merge cancels the older one's runs) is no alarm of its own, but it is not green at the end.
func TestWatchCancelledIsNoAlarmButNotGreenAtTheEnd(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	h.GH.Landed = func(int) ([]core.Seen, error) {
		return []core.Seen{{Kind: core.SeenWorkflow, Name: "deploy", State: core.SeenCancelled, Link: "https://x.test/r/5", Detail: "cancelled"}}, nil
	}
	j := mergedJob(t, h)
	c.after = func(int) error {
		if nj, _ := h.Store.Job(ctx, j.ID); nj.Watch.InInbox() {
			t.Error("in the inbox for a cancelled run before the end")
		}
		return nil
	}
	j = follow(t, h, j.ID)
	if len(j.Watch.Failed) != 0 || len(events(t, h, j.ID, "watch")) != 1 || !j.Watch.InInbox() ||
		!strings.Contains(j.Watch.Result, `Workflow "deploy" was cancelled (cancelled): https://x.test/r/5`) || strings.Contains(j.Watch.Result, "all green.") {
		t.Fatalf("%+v", j.Watch)
	}
}

// After the first five minutes main is read once a minute; the health URL is still asked every 30 seconds.
func TestWatchReadsMainLessOftenAfterTheFirstMinutes(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	var readAt []time.Time
	redFrom := t0.Add(12 * time.Minute)
	h.GH.Landed = func(int) ([]core.Seen, error) {
		readAt = append(readAt, c.Now())
		if !c.Now().Before(redFrom) {
			return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenFailed, Link: "https://x.test/r/1"}}, nil
		}
		return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenOK}}, nil
	}
	var seenAt time.Time
	j := mergedJob(t, h)
	c.after = func(int) error {
		if nj, _ := h.Store.Job(ctx, j.ID); nj.Watch.InInbox() && seenAt.IsZero() {
			seenAt = c.Now().Add(-30 * time.Second) // the pause moved the clock after the read
		}
		return nil
	}
	follow(t, h, j.ID)
	for i := 1; i < len(readAt); i++ {
		gap := readAt[i].Sub(readAt[i-1])
		at := readAt[i].Sub(t0)
		switch {
		case at <= 5*time.Minute && gap != 30*time.Second:
			t.Fatalf("read %d at %s, %s after the one before: every 30s at first", i, at, gap)
		case at > 5*time.Minute && at < 30*time.Minute && gap != time.Minute:
			t.Fatalf("read %d at %s, %s after the one before: once a minute after 5 minutes", i, at, gap)
		}
	}
	if len(readAt) != 36 {
		t.Fatalf("%d reads, want 36 (10 at 30s, 25 at 1m, 1 at the end)", len(readAt))
	}
	if gap := readAt[len(readAt)-1].Sub(t0); gap != 30*time.Minute {
		t.Fatalf("the last read is at the end of the window, not %s", gap)
	}
	if late := seenAt.Sub(redFrom); late < 0 || late > time.Minute {
		t.Fatalf("a failure that began at 12:00 was seen %s later", late)
	}
}

// Taking the health URL away, or changing it, during the window counts from the next look.
func TestWatchFollowsTheHealthURLAsItIsNow(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	core.SaveHealthURL("acme/app", "https://one.example.test/up")
	var asked []string
	h.Eng.Probe = func(_ context.Context, url string) health.Answer {
		asked = append(asked, url)
		return health.Answer{Status: 200, OK: true, Words: "200 OK"}
	}
	c.after = func(n int) error {
		switch n {
		case 5:
			core.SaveHealthURL("acme/app", "https://two.example.test/up")
		case 20:
			core.SaveHealthURL("acme/app", "")
		}
		return nil
	}
	j := follow(t, h, mergedJob(t, h).ID)
	if asked[0] != "https://one.example.test/up" || asked[5] != "https://two.example.test/up" || len(asked) != 20 {
		t.Fatalf("%d asked: %v", len(asked), asked)
	}
	if r := j.Watch.Result; !strings.Contains(r, "The health URL was taken away during the watch, so health was not watched to the end.") ||
		strings.Contains(r, "No health URL set") || j.Watch.Health != "" {
		t.Fatal(r)
	}
	for _, s := range j.Watch.Seen {
		if s.Kind == core.SeenHealth {
			t.Fatal("a health entry for a URL that was taken away")
		}
	}
}

func TestWatchHealthURLAddedDuringTheWindowIsAsked(t *testing.T) {
	h := enginetest.New(t)
	c := watched(h)
	var asked int
	h.Eng.Probe = func(context.Context, string) health.Answer {
		asked++
		return health.Answer{Status: 200, OK: true, Words: "200 OK"}
	}
	c.after = func(n int) error {
		if n == 10 {
			core.SaveHealthURL("acme/app", "https://app.example.test/up")
		}
		return nil
	}
	j := follow(t, h, mergedJob(t, h).ID)
	if asked != 51 || !strings.Contains(j.Watch.Result, "Last health answer: 200 OK") {
		t.Fatalf("%d %s", asked, j.Watch.Result)
	}
}

// Only two misses in a row count: one at the very last look leaves the result green.
func TestWatchOneMissedHealthAnswerAtTheLastReadIsStillGreen(t *testing.T) {
	h := enginetest.New(t)
	watched(h)
	core.SaveHealthURL("acme/app", "https://app.example.test/up")
	var n int
	h.Eng.Probe = func(context.Context, string) health.Answer {
		if n++; n == 61 {
			return health.Answer{Status: 502, Words: "502 Bad Gateway"}
		}
		return health.Answer{Status: 200, OK: true, Words: "200 OK"}
	}
	j := follow(t, h, mergedJob(t, h).ID)
	if j.Watch.InInbox() || !strings.HasPrefix(j.Watch.Result, "Watched 30 minutes, all green.") {
		t.Fatalf("%+v", j.Watch)
	}
}
