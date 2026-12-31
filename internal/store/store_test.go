package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "home", "hexaship.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestHelperClaim(t *testing.T) {
	// Re-exec target: claims a job, prints a line, then holds or exits.
	path := os.Getenv("STORE_HELPER_DB")
	if path == "" {
		t.Skip("helper only")
	}
	s, err := Open(path)
	if err != nil {
		fmt.Println("ERR", err)
		os.Exit(2)
	}
	rel, err := s.Claim(context.Background(), os.Getenv("STORE_HELPER_JOB"))
	if err != nil {
		fmt.Println("TAKEN")
		os.Exit(0)
	}
	fmt.Println("CLAIMED")
	if os.Getenv("STORE_HELPER_HOLD") == "1" {
		time.Sleep(time.Minute)
	}
	rel()
}

func helper(t *testing.T, path, id string, hold bool) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperClaim$")
	cmd.Env = append(os.Environ(), "STORE_HELPER_DB="+path, "STORE_HELPER_JOB="+id)
	if hold {
		cmd.Env = append(cmd.Env, "STORE_HELPER_HOLD=1")
	}
	return cmd
}

func TestPermissions(t *testing.T) {
	_, path := open(t)
	d, _ := os.Stat(filepath.Dir(path))
	f, _ := os.Stat(path)
	if d.Mode().Perm() != 0o700 || f.Mode().Perm() != 0o600 {
		t.Fatalf("dir %v file %v", d.Mode().Perm(), f.Mode().Perm())
	}
}

func TestRoundTripAndOrder(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	j := &core.Job{Request: "add a button", Plan: core.Plan{Title: "T", Steps: []string{"a", "b"}}, Answers: []string{"yes"},
		Findings: []core.Finding{{ID: "f1", Text: "x"}}, Remote: "o/n"}
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(j.ID) != 4 || strings.ContainsAny(j.ID, "il01o") || j.Created.IsZero() {
		t.Fatalf("bad job %+v", j)
	}
	got, err := s.Job(ctx, j.ID)
	if err != nil || got.Plan.Steps[1] != "b" || got.Answers[0] != "yes" || got.Findings[0].ID != "f1" || got.State != core.Planning {
		t.Fatalf("%+v %v", got, err)
	}
	j2 := &core.Job{Request: "second"}
	s.CreateJob(ctx, j2)
	jobs, _ := s.Jobs(ctx)
	if len(jobs) != 2 || jobs[0].ID != j2.ID {
		t.Fatal("not newest first")
	}
	if _, err := s.Job(ctx, "zzzz"); !errors.Is(err, core.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "zzzz", func(*core.Job) error { return nil }); !errors.Is(err, core.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestUpdate(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	j := &core.Job{Request: "r"}
	s.CreateJob(ctx, j)
	before := j.Updated
	time.Sleep(2 * time.Millisecond)
	out, err := s.Update(ctx, j.ID, func(j *core.Job) error {
		j.State, j.Need, j.PR = core.NeedsYou, core.NeedApproval, 7
		j.Answers = append(j.Answers, "a")
		return nil
	})
	if err != nil || !out.Updated.After(before) {
		t.Fatal(err)
	}
	got, _ := s.Job(ctx, j.ID)
	if got.State != core.NeedsYou || got.PR != 7 || got.Request != "r" {
		t.Fatalf("%+v", got)
	}
	boom := errors.New("boom")
	_, err = s.Update(ctx, j.ID, func(j *core.Job) error { j.PR = 99; j.State = core.Failed; return boom })
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	got, _ = s.Job(ctx, j.ID)
	if got.PR != 7 || got.State != core.NeedsYou {
		t.Fatalf("failed update saved something: %+v", got)
	}
}

func TestConcurrentUpdates(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	j := &core.Job{}
	s.CreateJob(ctx, j)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Update(ctx, j.ID, func(j *core.Job) error { j.Ticket++; return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, _ := s.Job(ctx, j.ID)
	if got.Ticket != 20 {
		t.Fatalf("lost updates: %d", got.Ticket)
	}
}

func TestEventsDecisionsHalt(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	s.AddEvent(ctx, core.Event{JobID: "a", Kind: "note", Text: "one"})
	s.AddEvent(ctx, core.Event{JobID: "a", Kind: "note", Text: "two"})
	s.AddEvent(ctx, core.Event{JobID: "b", Kind: "note", Text: "other"})
	ev, _ := s.Events(ctx, "a")
	if len(ev) != 2 || ev[1].Text != "two" || ev[0].At.IsZero() {
		t.Fatalf("%+v", ev)
	}
	s.AddDecision(ctx, core.Decision{JobID: "a", Head: "abc", Action: "approve", By: "person"})
	d, _ := s.Decisions(ctx, "a")
	if len(d) != 1 || d[0].Head != "abc" {
		t.Fatalf("%+v", d)
	}
	if h, _ := s.Halted(ctx); h {
		t.Fatal("halted by default")
	}
	s.SetHalted(ctx, true)
	if h, _ := s.Halted(ctx); !h {
		t.Fatal("not halted")
	}
	s.SetHalted(ctx, false)
	if h, _ := s.Halted(ctx); h {
		t.Fatal("still halted")
	}
}

func TestClaimGoroutines(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	j := &core.Job{}
	s.CreateJob(ctx, j)
	rel, err := s.Claim(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, j.ID); !errors.Is(err, ErrClaimed) {
		t.Fatalf("want ErrClaimed, got %v", err)
	}
	rel()
	rel() // twice is fine
	rel2, err := s.Claim(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	rel2()
	if _, err := s.Claim(ctx, "zzzz"); !errors.Is(err, core.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, "../x"); !errors.Is(err, core.ErrNotFound) {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r, err := s.Claim(ctx, j.ID); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
				time.Sleep(50 * time.Millisecond)
				r()
			}
		}()
	}
	wg.Wait()
	if won < 1 {
		t.Fatal("nobody won")
	}
}

func TestClaimTwoProcessesAndKill(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	j := &core.Job{}
	s.CreateJob(ctx, j)

	holder := helper(t, path, j.ID, true)
	stdout, _ := holder.StdoutPipe()
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, _ := stdout.Read(buf)
	if !strings.Contains(string(buf[:n]), "CLAIMED") {
		holder.Process.Kill()
		t.Fatalf("holder: %q", buf[:n])
	}
	// Another process and this one must both be refused.
	out, _ := helper(t, path, j.ID, false).Output()
	if !strings.Contains(string(out), "TAKEN") {
		t.Fatalf("second process: %q", out)
	}
	if _, err := s.Claim(ctx, j.ID); !errors.Is(err, ErrClaimed) {
		t.Fatalf("parent: %v", err)
	}
	// Kill the holder: the claim frees itself.
	holder.Process.Kill()
	holder.Wait()
	rel, err := s.Claim(ctx, j.ID)
	if err != nil {
		t.Fatalf("claim not freed after kill: %v", err)
	}
	rel()
}

func TestValidID(t *testing.T) {
	for i := 0; i < 200; i++ {
		if id := newID(); !ValidID(id) {
			t.Fatalf("%q was made but is not valid", id)
		}
	}
}

func TestWatchRoundTrip(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	j := &core.Job{Remote: "o/n", State: core.Merged}
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Job(ctx, j.ID); got.Watch != nil {
		t.Fatalf("no watch yet: %+v", got.Watch)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	w := &core.MergeWatch{Commit: strings.Repeat("a", 40), Started: at, Ends: at.Add(time.Hour), Minutes: 60, Attention: true,
		Failed: []core.Seen{{Kind: core.SeenDeployment, Name: "production", State: core.SeenFailed, Link: "https://x.test/1"}}}
	if _, err := s.Update(ctx, j.ID, func(j *core.Job) error { j.Watch = w; return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := s.Job(ctx, j.ID)
	if err != nil || got.Watch == nil || got.Watch.Commit != w.Commit || !got.Watch.Ends.Equal(w.Ends) || got.Watch.Minutes != 60 || len(got.Watch.Failed) != 1 || !got.Watch.Attention {
		t.Fatalf("%+v %v", got.Watch, err)
	}
	all, _ := s.Jobs(ctx)
	if len(all) != 1 || all[0].Watch == nil {
		t.Fatal("the list carries it too")
	}
}

func TestCorruptWatchDoesNotHideTheJobs(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	good, bad := &core.Job{Remote: "o/n", State: core.Merged}, &core.Job{Remote: "o/n", State: core.Merged}
	for _, j := range []*core.Job{good, bad} {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE jobs SET watch = '{"commit": [oops' WHERE id = ?`, bad.ID); err != nil {
		t.Fatal(err)
	}
	all, err := s.Jobs(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("%d jobs: %v", len(all), err)
	}
	got, err := s.Job(ctx, bad.ID)
	if err != nil || got.Watch == nil || !got.Watch.Done || got.Watch.Pending() || got.Watch.InInbox() || !strings.Contains(got.Watch.Result, "could not be read") {
		t.Fatalf("%+v %v", got.Watch, err)
	}
	if other, _ := s.Job(ctx, good.ID); other.Watch != nil {
		t.Fatal("the other job has a watch")
	}
}
