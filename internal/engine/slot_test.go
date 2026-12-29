package engine_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/store"
)

// limited is a harness on the real store (its locks are what is tested) with builders that run until told.
type limited struct {
	*enginetest.H
	db      *store.Store
	finish  chan struct{}
	mu      sync.Mutex
	running map[string]bool
}

func newLimited(t *testing.T, config string) *limited {
	h := enginetest.New(t)
	if err := os.WriteFile(filepath.Join(core.Home(), "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(core.Home(), "hexaship.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h.Eng.Store, h.Eng.SlotRetry = db, 5*time.Millisecond
	l := &limited{H: h, db: db, finish: make(chan struct{}), running: map[string]bool{}}
	h.Agents.On = func(ctx context.Context, r core.AgentRequest) (core.AgentResult, error) {
		l.mu.Lock()
		l.running[r.Dir] = true
		l.mu.Unlock()
		defer func() { l.mu.Lock(); delete(l.running, r.Dir); l.mu.Unlock() }()
		select {
		case <-l.finish:
			return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
		case <-ctx.Done():
			return core.AgentResult{}, ctx.Err()
		}
	}
	return l
}

func (l *limited) start(t *testing.T, n int) (ids []string) {
	t.Helper()
	for range n {
		j, err := l.Eng.Start(ctx, "/repo", "add the thing", 0, "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, j.ID)
	}
	return ids
}

func (l *limited) counts(ids []string) (running, queued int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range ids {
		if l.db.Queued(id) {
			queued++
		}
	}
	return len(l.running), queued
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never happened: " + what)
		}
	}
}

func TestJobLimit(t *testing.T) {
	l := newLimited(t, `{"jobs":{"max_running":2}}`)
	ids := l.start(t, 5)
	var wg sync.WaitGroup
	var once sync.Once
	finish := func() { once.Do(func() { close(l.finish) }) }
	// Also on a failure: the builders are let go and every Advance has returned before the temp dirs are removed, so nothing
	// outlives the test (a leftover goroutine once wrote into a removed dir and panicked).
	defer func() { finish(); wg.Wait() }()
	for _, id := range ids {
		wg.Go(func() {
			if j, err := l.Eng.Advance(ctx, id); err != nil || j.State != core.NeedsYou || j.Need != core.NeedApproval {
				t.Errorf("%s: %v %+v", id, err, j)
			}
		})
	}
	eventually(t, "two running, three queued", func() bool { r, q := l.counts(ids); return r == 2 && q == 3 })
	want := engine.WaitingFor(2)
	told := func() (n int) {
		for _, id := range ids {
			evs, _ := l.db.Events(ctx, id)
			for _, ev := range evs {
				if ev.Text == want {
					n++
				}
			}
		}
		return n
	}
	// A job behind another is told it waits only from its third round (engine.slot): on a busy machine that takes a while,
	// so wait for it rather than a fixed time.
	eventually(t, "the three queued told they wait", func() bool { return told() == 3 })
	time.Sleep(50 * time.Millisecond) // many retries later it is still so: two running, three queued, each told once
	if r, q := l.counts(ids); r != 2 || q != 3 {
		t.Fatalf("running %d, queued %d", r, q)
	}
	if n := told(); n != 3 || !strings.Contains(want, "at most 2 jobs run at once") {
		t.Fatalf("told %d times: %s", n, want)
	}
	finish()
	wg.Wait()
	if r, q := l.counts(ids); r != 0 || q != 0 {
		t.Fatalf("left over: running %d, queued %d", r, q)
	}
}

func TestStopWhileWaiting(t *testing.T) {
	for _, c := range []struct {
		name string
		stop func(l *limited, cancel func(), id string) error
		want error
	}{
		{"stop", func(l *limited, _ func(), id string) error { _, err := l.Eng.Stop(ctx, id); return err }, nil},
		{"stop all", func(l *limited, _ func(), _ string) error { return l.Eng.StopAll(ctx) }, engine.ErrHalted},
		{"interrupt", func(_ *limited, cancel func(), _ string) error { cancel(); return nil }, context.Canceled},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLimited(t, `{"jobs":{"max_running":1}}`)
			free, err := l.db.Slot(ctx, 1) // another process runs a job
			if err != nil {
				t.Fatal(err)
			}
			defer free()
			id := l.start(t, 1)[0]
			wctx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := l.Eng.Advance(wctx, id); done <- err }()
			eventually(t, "queued", func() bool { return l.db.Queued(id) })
			if err := c.stop(l, cancel, id); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if !errors.Is(err, c.want) {
					t.Fatalf("%v, want %v", err, c.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("still waiting")
			}
			if l.db.Queued(id) || l.Eng.Running(ctx, id) || len(l.Agents.Requests()) != 0 {
				t.Fatal("left behind or ran")
			}
		})
	}
}

// A job that is in line keeps its place while new builds arrive: the ones that queued first start first.
func TestQueuedJobsStartInOrder(t *testing.T) {
	l := newLimited(t, `{"jobs":{"max_running":1}}`)
	close(l.finish) // every agent answers at once, so a job is done as soon as it has had its slot
	var mu sync.Mutex
	var started []string
	l.Plan.PlanFn = func(_ context.Context, j *core.Job) (core.Plan, error) {
		mu.Lock()
		started = append(started, j.ID)
		mu.Unlock()
		return core.Plan{Title: "Add the thing", Slug: "add-the-thing", Summary: "Adds the thing.", Steps: []string{"write it"}, Risk: "low"}, nil
	}
	hold, err := l.db.Slot(ctx, 1) // another process runs a job
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	advance := func(id string) { wg.Go(func() { l.Eng.Advance(ctx, id) }) }
	first := l.start(t, 3)
	for _, id := range first { // one at a time, so the order they queued in is known
		advance(id)
		eventually(t, id+" in line", func() bool { return l.db.Queued(id) })
		eventually(t, id+" told to wait", func() bool {
			evs, _ := l.db.Events(ctx, id)
			return slices.ContainsFunc(evs, func(e core.Event) bool { return strings.HasPrefix(e.Text, "Waiting for a free slot") })
		})
	}
	hold()
	for range 12 { // new builds keep arriving as the slot frees
		advance(l.start(t, 1)[0])
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(started) != 15 || !slices.Equal(started[:3], first) {
		t.Fatalf("started %v, the first three should be %v", started, first)
	}
}

// With the slot free, a new job still waits behind a job that queued earlier. Nothing here depends on timing: the job in
// line only looks again an hour from now, so only the rule can keep the new one from taking the slot.
func TestNewJobYieldsToQueuedOne(t *testing.T) {
	l := newLimited(t, `{"jobs":{"max_running":1}}`)
	l.Eng.SlotRetry = time.Hour
	hold, err := l.db.Slot(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	ids := l.start(t, 2)
	older, newer := ids[0], ids[1]
	oldCtx, stopOld := context.WithCancel(ctx)
	defer stopOld()
	var wg sync.WaitGroup
	wg.Go(func() { l.Eng.Advance(oldCtx, older) })
	eventually(t, "older job told to wait", func() bool {
		evs, _ := l.db.Events(ctx, older)
		return slices.ContainsFunc(evs, func(e core.Event) bool { return strings.HasPrefix(e.Text, "Waiting for a free slot") })
	})
	hold() // the slot is free now
	wg.Go(func() { l.Eng.Advance(ctx, newer) })
	eventually(t, "newer job told to wait", func() bool {
		evs, _ := l.db.Events(ctx, newer)
		return slices.ContainsFunc(evs, func(e core.Event) bool { return strings.HasPrefix(e.Text, "Waiting for a free slot") })
	})
	if r, q := l.counts(ids); r != 0 || q != 2 {
		t.Fatalf("running %d, queued %d: the new job took the free slot", r, q)
	}
	stopOld() // the older job leaves the line, so the newer one is next
	eventually(t, "newer job runs", func() bool { r, _ := l.counts(ids); return r == 1 })
	close(l.finish)
	wg.Wait()
}

// A job in front of the line whose process has stopped (Ctrl-Z on build --wait) does not hold the others up for ever: after
// three rounds without a sign of life it is passed over.
func TestStoppedFrontJobIsPassedOver(t *testing.T) {
	l := newLimited(t, `{"jobs":{"max_running":1}}`)
	hold, err := l.db.Slot(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	// The stopped job asked once, and never asks again.
	if _, _, err := l.db.Enter(ctx, "stopped", 1, time.Hour); !errors.Is(err, core.ErrNoSlot) {
		t.Fatal(err)
	}
	hold()
	ids := l.start(t, 1)
	var wg sync.WaitGroup
	wg.Go(func() { l.Eng.Advance(ctx, ids[0]) })
	eventually(t, "the job runs", func() bool { r, _ := l.counts(ids); return r == 1 })
	close(l.finish)
	wg.Wait()
	if !l.db.Queued("stopped") {
		t.Fatal("the stopped job lost its place")
	}
}

// A job that gets a slot at once is never in line, so status never shows it as waiting.
func TestFreeSlotMeansNeverQueued(t *testing.T) {
	l := newLimited(t, `{"jobs":{"max_running":2}}`)
	id := l.start(t, 1)[0]
	var wg sync.WaitGroup
	wg.Go(func() { l.Eng.Advance(ctx, id) })
	eventually(t, "the job runs", func() bool { r, _ := l.counts([]string{id}); return r == 1 })
	if l.db.Queued(id) {
		t.Fatal("queued with a slot free")
	}
	if evs, _ := l.db.Events(ctx, id); slices.ContainsFunc(evs, func(e core.Event) bool { return strings.HasPrefix(e.Text, "Waiting for a free slot") }) {
		t.Fatal("told to wait")
	}
	close(l.finish)
	wg.Wait()
}
