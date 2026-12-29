package term

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func render(color bool, f func(r *Renderer)) string {
	var b bytes.Buffer
	f(New(Options{Out: &b, Color: color}))
	return b.String()
}

func TestPlainHasNoEscapes(t *testing.T) {
	got := render(false, func(r *Renderer) {
		r.Header("Hexaship 0.1.0 · Setup", "devbox · Ubuntu 26.04")
		r.Step(1, 5, "Your computer")
		r.Item(Pass, "git 2.53", "", 0)
		r.Item(Warn, "gh", "not signed in", 0)
		r.Item(Fail, "podman", "", 0)
		r.Rule()
	})
	if strings.Contains(got, "\x1b") {
		t.Fatalf("escape codes without a terminal:\n%q", got)
	}
	for _, want := range []string{"┌", "Step 1 of 5 · Your computer", "✓ git 2.53", "! gh  not signed in", "✕ podman"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
}

func TestColourOnlyOnMarksAndSecondaryText(t *testing.T) {
	got := render(true, func(r *Renderer) {
		r.Item(Pass, "git", "2.53", 0)
		r.Item(Warn, "gh", "", 0)
		r.Item(Fail, "podman", "", 0)
	})
	for _, want := range []string{"\x1b[32m✓\x1b[0m", "\x1b[33m!\x1b[0m", "\x1b[31m✕\x1b[0m", "\x1b[2m2.53\x1b[0m"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	// With the codes removed the words and marks are the same as without colour.
	plain := render(false, func(r *Renderer) {
		r.Item(Pass, "git", "2.53", 0)
		r.Item(Warn, "gh", "", 0)
		r.Item(Fail, "podman", "", 0)
	})
	var strip strings.Builder
	in := false
	for _, c := range got {
		switch {
		case c == '\x1b':
			in = true
		case in && c == 'm':
			in = false
		case !in:
			strip.WriteRune(c)
		}
	}
	if strip.String() != plain {
		t.Fatalf("colour changes the words:\n%q\n%q", strip.String(), plain)
	}
}

func TestStepHasBlankLineBefore(t *testing.T) {
	got := render(false, func(r *Renderer) { r.Item(Pass, "a", "", 0); r.Step(2, 5, "Next") })
	if !strings.Contains(got, "a\n\n  Step 2 of 5 · Next\n") {
		t.Fatalf("%q", got)
	}
}

func TestTimeSitsAtTheRight(t *testing.T) {
	got := render(false, func(r *Renderer) {
		r.Item(Pass, "downloaded and checked", "", 6*time.Second)
		r.Item(Pass, "ready", "", 4*time.Minute+12*time.Second)
		r.Item(Pass, "quick", "", 400*time.Millisecond)
	})
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if !strings.HasSuffix(lines[0], "6 s") || !strings.HasSuffix(lines[1], "4 min 12 s") || strings.Contains(lines[2], " s") {
		t.Fatalf("%q", lines)
	}
	if utf8.RuneCountInString(lines[0]) != utf8.RuneCountInString(lines[1]) {
		t.Fatalf("times not in one column:\n%s", got)
	}
}

func TestElapsed(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "", 400 * time.Millisecond: "", time.Second: "1 s", 59 * time.Second: "59 s",
		60 * time.Second: "1 min", 100 * time.Second: "1 min 40 s", 252 * time.Second: "4 min 12 s"} {
		if got := Elapsed(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func TestFixIsIndentedAfterABlankLine(t *testing.T) {
	got := render(false, func(r *Renderer) {
		r.Item(Fail, "Can't download it", "", 0)
		r.Fix("Fix, about 1 min:  gh auth refresh -h github.com -s read:packages", "Or build it here instead, about 15 min.")
		r.Item(Pass, "next check", "", 0)
	})
	want := "     ✕ Can't download it\n\n       Fix, about 1 min:  gh auth refresh -h github.com -s read:packages\n       Or build it here instead, about 15 min.\n"
	if !strings.Contains(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestBoxLinesAreOneWidth(t *testing.T) {
	got := render(false, func(r *Renderer) {
		r.Header("Hexaship 0.1.0 · Setup", "a machine · Ubuntu · about 10 minutes", strings.Repeat("x", 200))
	})
	for _, l := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
		if n := utf8.RuneCountInString(l); n != Width+4 {
			t.Fatalf("%d wide: %q", n, l)
		}
	}
}

func TestWorkWithoutTerminalIsOneLine(t *testing.T) {
	var b bytes.Buffer
	now := time.Unix(0, 0)
	r := New(Options{Out: &b, Now: func() time.Time { return now }})
	w := r.Begin("Preparing it for your user")
	now = now.Add(3 * time.Minute)
	w.Update("still going")
	w.Done(Pass, "ready", "")
	if got := b.String(); strings.Contains(got, "\r") || strings.Contains(got, "\x1b") || strings.Count(got, "\n") != 1 || !strings.Contains(got, "✓ ready") || !strings.HasSuffix(strings.TrimSpace(got), "3 min") {
		t.Fatalf("%q", got)
	}
}

func TestWorkOnTerminalRedrawsInPlaceAndLeavesOneLine(t *testing.T) {
	var b syncBuf
	r := New(Options{Out: &b, Moving: true, Tick: 5 * time.Millisecond})
	w := r.Begin("Building Hexaship")
	time.Sleep(40 * time.Millisecond)
	w.Done(Pass, "built", "")
	got := b.String()
	if strings.Count(got, "\r\x1b[2K") < 2 || !strings.Contains(got, "Building Hexaship") {
		t.Fatalf("no redraw: %q", got)
	}
	if strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "built\n") {
		t.Fatalf("not one finished line: %q", got)
	}
}

func TestItemWhileWorkingWipesTheMovingLine(t *testing.T) {
	var b syncBuf
	r := New(Options{Out: &b, Moving: true, Tick: time.Hour})
	r.Begin("working")
	r.Item(Warn, "heads up", "", 0)
	if got := b.String(); !strings.Contains(got, "\r\x1b[2K") || !strings.Contains(got, "! heads up\n") {
		t.Fatalf("%q", got)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestLog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	l := OpenLog(dir, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))
	if l == nil || filepath.Base(l.Path) != "setup-2026-12-26.log" {
		t.Fatal(l)
	}
	var screen bytes.Buffer
	l.Writer(&screen).Write([]byte("both\n"))
	l.Only().Write([]byte("log only\n"))
	l.Close()
	b, _ := os.ReadFile(l.Path)
	if !strings.HasSuffix(string(b), " ---\nboth\nlog only\n") || screen.String() != "both\n" {
		t.Fatalf("log %q screen %q", b, screen.String())
	}
	if fi, _ := os.Stat(l.Path); fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
	var none *Log
	none.Writer(&screen).Write([]byte("x"))
	none.Only().Write([]byte("dropped"))
}

func TestStateDir(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := StateDir(env(nil), "/h"); got != "/h/.local/state/hexaship" {
		t.Fatal(got)
	}
	if got := StateDir(env(map[string]string{"XDG_STATE_HOME": "/x"}), "/h"); got != "/x/hexaship" {
		t.Fatal(got)
	}
}

// A paused line is off the screen and stays off while something else is written; resumed, it moves again and Done still ends it.
func TestWorkPauseAndResume(t *testing.T) {
	var b syncBuf
	r := New(Options{Out: &b, Moving: true, Tick: 5 * time.Millisecond})
	w := r.Begin("Downloading")
	time.Sleep(20 * time.Millisecond)
	w.Pause()
	b.Reset()
	time.Sleep(30 * time.Millisecond)
	if b.String() != "" {
		t.Fatalf("a paused line drew: %q", b.String())
	}
	w.Resume()
	time.Sleep(20 * time.Millisecond)
	if !strings.Contains(b.String(), "Downloading") {
		t.Fatalf("a resumed line did not draw: %q", b.String())
	}
	w.Pause()
	w.Done(Pass, "Done", "") // ending a paused line must not close its loop twice
	if !strings.Contains(b.String(), "✓ Done") {
		t.Fatal(b.String())
	}
}

func (s *syncBuf) Reset() { s.mu.Lock(); s.b.Reset(); s.mu.Unlock() }

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, os.ErrClosed }

// A log that cannot be written must not make the program whose output is copied to it fail.
func TestLogWriteFailureIsSwallowed(t *testing.T) {
	l := OpenLog(filepath.Join(t.TempDir(), "s"), time.Now())
	l.f.Close() // writes now fail
	var b bytes.Buffer
	if n, err := l.Writer(&b).Write([]byte("hi")); err != nil || n != 2 || b.String() != "hi" {
		t.Fatal(n, err, b.String())
	}
	if _, err := l.Only().Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
}

func TestLogKeepsPrivateRightsAndMarksRuns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "s")
	day := time.Date(2026, 12, 26, 18, 4, 5, 0, time.UTC)
	os.MkdirAll(dir, 0o700)
	p := filepath.Join(dir, "setup-2026-12-26.log")
	os.WriteFile(p, []byte("old\n"), 0o644)
	l := OpenLog(dir, day)
	l.Close()
	fi, _ := os.Stat(p)
	b, _ := os.ReadFile(p)
	if fi.Mode().Perm() != 0o600 || !strings.Contains(string(b), "old\n") || !strings.Contains(string(b), "--- setup started 2026-12-26 18:04:05 ---") {
		t.Fatalf("%v %q", fi.Mode(), b)
	}
}

func TestNarrowRendererFitsAndDropsTheMovingLine(t *testing.T) {
	var b bytes.Buffer
	r := New(Options{Out: &b, Moving: true, Cols: 50, Tick: time.Hour})
	r.Header("Hexaship 1.2.3 · Setup", "a machine · an OS")
	w := r.Begin("Downloading the box · 612 MB of 1.2 GB")
	w.Done(Pass, "done", "")
	for _, l := range strings.Split(strings.ReplaceAll(b.String(), "\r\x1b[2K", "\n"), "\n") {
		if n := utf8.RuneCountInString(l); n > 49 {
			t.Errorf("%d columns: %q", n, l)
		}
	}
	b.Reset()
	r = New(Options{Out: &b, Moving: true, Cols: 30, Tick: time.Millisecond})
	w = r.Begin("x")
	time.Sleep(10 * time.Millisecond)
	w.Done(Pass, "done", "")
	if strings.Contains(b.String(), "\r") {
		t.Errorf("a moving line on 30 columns: %q", b.String())
	}
}

// A window narrowed while the line moves: each redraw is clipped to the width now, so it never wraps.
func TestWorkLineFollowsANarrowedWindow(t *testing.T) {
	var b syncBuf
	var mu sync.Mutex
	cols := 120
	r := New(Options{Out: &b, Moving: true, Tick: 5 * time.Millisecond, Cols: 120, ColsNow: func() int { mu.Lock(); defer mu.Unlock(); return cols }})
	w := r.Begin("Downloading the box · 1.2 GB, a long line that would wrap in a narrow window")
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	cols = 50
	mu.Unlock()
	b.Reset()
	time.Sleep(30 * time.Millisecond)
	w.Done(Pass, "done", "")
	frames := strings.Split(b.String(), "\r\x1b[2K")
	if len(frames) < 3 {
		t.Fatalf("no redraws: %q", b.String())
	}
	for _, f := range frames[1 : len(frames)-1] {
		if n := utf8.RuneCountInString(f); n > 49 {
			t.Fatalf("redraw is %d wide in a 50-column window: %q", n, f)
		}
	}
}

// Squeezed below the moving line's minimum mid-step (a minute in, so the time is long): no panic, the line is cleared and
// stays off, and the finished item still comes.
func TestWorkLineSurvivesAVeryNarrowWindow(t *testing.T) {
	var b syncBuf
	var mu sync.Mutex
	cols, now := 120, time.Unix(0, 0)
	r := New(Options{Out: &b, Moving: true, Tick: 5 * time.Millisecond, Cols: 120,
		Now:     func() time.Time { mu.Lock(); defer mu.Unlock(); return now },
		ColsNow: func() int { mu.Lock(); defer mu.Unlock(); return cols }})
	w := r.Begin("Downloading the box · 1.2 GB")
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	cols, now = 10, now.Add(65*time.Second)
	mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	b.Reset()
	time.Sleep(20 * time.Millisecond)
	if got := b.String(); got != "" {
		t.Fatalf("drew in a 10-column window: %q", got)
	}
	w.Done(Pass, "done", "")
	if !strings.Contains(b.String(), "done") {
		t.Fatalf("%q", b.String())
	}
}

func TestClipToNothing(t *testing.T) {
	if clip("abc", 0) != "" || clip("abc", -3) != "" || clip("abc", 2) != "a…" {
		t.Fatal(clip("abc", 2))
	}
}
