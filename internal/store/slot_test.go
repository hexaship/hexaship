package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

func TestSlot(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hexaship.db")
	// Two stores on one file stand for two processes: flock is per open file, not per process.
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	take := func(s *Store, max int) func() {
		t.Helper()
		release, err := s.Slot(ctx, max)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	full := func(s *Store, max int) {
		t.Helper()
		if _, err := s.Slot(ctx, max); !errors.Is(err, core.ErrNoSlot) {
			t.Fatalf("limit %d: %v", max, err)
		}
	}
	one, two := take(a, 2), take(b, 2)
	full(a, 2)
	full(b, 2)
	one()
	one() // letting go twice is harmless
	three := take(b, 2)
	full(a, 2)

	// A raised limit, then a lowered one: what still runs counts, wherever it sits.
	four := take(a, 3)
	three()
	two()
	full(a, 1)
	four() // closing the file is all a dying process does
	take(b, 1)()

	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.Slot(done, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestQueued(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hexaship.db")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Queued("h7k2") || b.Queued("../x") {
		t.Fatal("queued before any mark")
	}
	release, err := a.Queue("h7k2")
	if err != nil {
		t.Fatal(err)
	}
	if !b.Queued("h7k2") || !a.Queued("h7k2") || b.Queued("h7k3") {
		t.Fatal("mark not seen")
	}
	release()
	if b.Queued("h7k2") {
		t.Fatal("mark left behind")
	}
}

func openTwo(t *testing.T) (a, b *Store, locks string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hexaship.db")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	b, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return a, b, filepath.Join(filepath.Dir(path), "locks")
}

func TestEnterOrder(t *testing.T) {
	ctx := context.Background()
	a, b, locks := openTwo(t)
	const long = time.Hour
	hold, err := a.Slot(ctx, 1) // another job runs
	if err != nil {
		t.Fatal(err)
	}
	enter := func(s *Store, id string, wantAhead int, wantSlot bool) {
		t.Helper()
		release, ahead, err := s.Enter(ctx, id, 1, long)
		if wantSlot {
			if err != nil || ahead != 0 {
				t.Fatalf("%s: %v %d", id, err, ahead)
			}
			release()
			return
		}
		if !errors.Is(err, core.ErrNoSlot) || ahead != wantAhead || release != nil {
			t.Fatalf("%s: %v ahead %d, want %d", id, err, ahead, wantAhead)
		}
	}
	enter(a, "h7k2", 0, false)
	enter(b, "h7k3", 1, false)
	enter(a, "h7k4", 2, false)
	enter(b, "h7k3", 1, false) // asking again keeps the place
	if !a.Queued("h7k3") || !b.Queued("h7k2") {
		t.Fatal("not in line")
	}
	hold()
	enter(b, "h7k3", 1, false) // a free slot is only for the front
	enter(a, "h7k5", 3, false) // a new job yields to the line
	enter(a, "h7k2", 0, true)  // the front takes it, and is out of line
	if a.Queued("h7k2") || exists(locks, "h7k2.queued") {
		t.Fatal("still marked after getting the slot")
	}
	enter(b, "h7k3", 0, true)
	enter(a, "h7k4", 0, true)
	enter(a, "h7k5", 0, true)
	// Nobody in line and a slot free: taken at once, and the job was never marked.
	enter(a, "h7k6", 0, true)
	if exists(locks, "h7k6.queued") {
		t.Fatal("flashed into line")
	}
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func TestLeaveAndDeadMarks(t *testing.T) {
	ctx := context.Background()
	a, b, locks := openTwo(t)
	hold, _ := a.Slot(ctx, 1)
	defer hold()
	a.Enter(ctx, "h7k2", 1, time.Hour)
	b.Enter(ctx, "h7k3", 1, time.Hour)
	a.Leave("h7k2")
	a.Leave("h7k2") // twice is harmless
	if b.Queued("h7k2") || exists(locks, "h7k2.queued") {
		t.Fatal("mark left behind")
	}
	if _, ahead, _ := b.Enter(ctx, "h7k3", 1, time.Hour); ahead != 0 {
		t.Fatalf("ahead %d", ahead)
	}
	// A process that died leaves its file but not its lock: the file is not counted, and is cleaned up.
	if err := os.WriteFile(filepath.Join(locks, "dead.queued"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ahead, _ := a.Enter(ctx, "h7k4", 1, time.Hour); ahead != 1 {
		t.Fatalf("a dead mark counted: %d", ahead)
	}
	if exists(locks, "dead.queued") {
		t.Fatal("dead mark kept")
	}
	// Queue and its release are the same as Enter's and Leave.
	release, err := a.Queue("h7k5")
	if err != nil || !b.Queued("h7k5") {
		t.Fatal(err)
	}
	release()
	release()
	if b.Queued("h7k5") || exists(locks, "h7k5.queued") {
		t.Fatal("queue mark left behind")
	}
}

// A job at the front that stops asking (stopped with Ctrl-Z, or stuck) is passed over; one that keeps asking is not.
func TestEnterPassesOverAStuckFront(t *testing.T) {
	ctx := context.Background()
	a, b, locks := openTwo(t)
	stale := 3 * time.Second
	hold, _ := a.Slot(ctx, 1)
	a.Enter(ctx, "h7k2", 1, stale) // the front, which then stops
	b.Enter(ctx, "h7k3", 1, stale)
	hold()
	if _, ahead, err := b.Enter(ctx, "h7k3", 1, stale); ahead != 1 || !errors.Is(err, core.ErrNoSlot) {
		t.Fatalf("the front is alive: %d %v", ahead, err)
	}
	old := time.Now().Add(-2 * stale)
	if err := os.Chtimes(filepath.Join(locks, "h7k2.queued"), old, old); err != nil {
		t.Fatal(err)
	}
	release, ahead, err := b.Enter(ctx, "h7k3", 1, stale)
	if err != nil || ahead != 0 {
		t.Fatalf("not passed over: %d %v", ahead, err)
	}
	// It wakes up and asks again: its place is its old one, ahead of anyone who came later.
	if _, ahead, _ := a.Enter(ctx, "h7k2", 1, stale); ahead != 0 {
		t.Fatalf("a job back from a stop lost its place: %d", ahead)
	}
	release()
	// A job whose own sign of life is old is still counted at its own place when it asks again.
	if err := os.Chtimes(filepath.Join(locks, "h7k2.queued"), old, old); err != nil {
		t.Fatal(err)
	}
	if _, ahead, _ := a.Enter(ctx, "h7k2", 1, stale); ahead != 0 {
		t.Fatalf("ahead %d", ahead)
	}
}
