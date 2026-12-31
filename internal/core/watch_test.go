package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWatchSettings(t *testing.T) {
	for _, c := range []struct {
		name, file string
		minutes    int
		health     string
		bad        bool
	}{
		{name: "no file", minutes: 30},
		{name: "off", file: `{"watch":{"minutes":0}}`, minutes: 0},
		{name: "set", file: `{"watch":{"minutes":45,"health":{"o/n":"https://app.example.test/health"}}}`, minutes: 45, health: "https://app.example.test/health"},
		{name: "highest", file: `{"watch":{"minutes":240}}`, minutes: 240},
		{name: "too high", file: `{"watch":{"minutes":241}}`, minutes: 30, bad: true},
		{name: "negative", file: `{"watch":{"minutes":-5}}`, minutes: 30, bad: true},
		{name: "not http", file: `{"watch":{"health":{"o/n":"file:///etc/passwd"}}}`, minutes: 30, bad: true},
		{name: "with a password", file: `{"watch":{"health":{"o/n":"https://u:p@app.example.test/"}}}`, minutes: 30, bad: true},
		{name: "bad repo name", file: `{"watch":{"health":{"../x":"https://app.example.test/"}}}`, minutes: 30, bad: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HEXASHIP_HOME", dir)
			if c.file != "" {
				if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(c.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s := ReadSettings()
			if s.WatchMinutes() != c.minutes || s.HealthURL("o/n") != c.health {
				t.Fatalf("%d %q", s.WatchMinutes(), s.HealthURL("o/n"))
			}
			if err := CheckSettings(); (err != nil) != c.bad {
				t.Fatalf("check: %v", err)
			}
		})
	}
}

// 0 is a value (no watch) and is told apart from a missing one, which means 30.
func TestWatchMinutesSaved(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	for _, m := range []int{0, 10, 30} {
		if err := SaveSettings(map[string]int{"watch.minutes": m}, nil); err != nil {
			t.Fatal(err)
		}
		if got := ReadSettings().WatchMinutes(); got != m || CheckSettings() != nil {
			t.Fatalf("%d: %d %v", m, got, CheckSettings())
		}
	}
	if err := SaveSettings(map[string]int{"watch.minutes": 241}, nil); err == nil {
		t.Error("out of range")
	}
}

func TestSaveHealthURL(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HEXASHIP_HOME", dir)
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"jobs":{"max_running":3},"watch":{"minutes":12}}`), 0o600)
	if err := SaveHealthURL("o/n", "https://app.example.test/health"); err != nil {
		t.Fatal(err)
	}
	if err := SaveHealthURL("o/other", "http://localhost:8080/up"); err != nil {
		t.Fatal(err)
	}
	s := ReadSettings()
	if s.HealthURL("o/n") != "https://app.example.test/health" || s.HealthURL("o/other") != "http://localhost:8080/up" || s.Jobs.MaxRunning != 3 || s.WatchMinutes() != 12 {
		t.Fatalf("%+v", s)
	}
	if err := SaveHealthURL("o/n", ""); err != nil || ReadSettings().HealthURL("o/n") != "" || ReadSettings().HealthURL("o/other") == "" {
		t.Fatal("taking one away keeps the other", err)
	}
	for _, bad := range []string{"ftp://x.test/", "https://u:p@x.test/", "x.test/health", " https://x.test/", "https://x.test/\n", "https://", strings.Repeat("a", MaxHealthURL)} {
		if err := SaveHealthURL("o/n", bad); err == nil {
			t.Errorf("%q was saved", bad)
		}
	}
	if err := SaveHealthURL("not a repo", "https://x.test/"); err == nil {
		t.Error("bad repo name")
	}
}

func TestMergeWatchLine(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	w := &MergeWatch{Started: now, Ends: now.Add(30 * time.Minute)}
	if !w.Open(now) || w.Open(now.Add(31*time.Minute)) || !w.Pending() || w.InInbox() {
		t.Fatal("open, then over")
	}
	w.Failed = []Seen{{Kind: SeenWorkflow, Name: "deploy", State: SeenFailed, Link: "https://x.test/r/1", Detail: "failure"}}
	if got := w.Line("k7m2", now); !strings.Contains(got, `Workflow "deploy" failed (failure): https://x.test/r/1.`) {
		t.Fatal(got)
	}
	w.Done, w.Result, w.Attention = true, "Watched 30 minutes: red.", true
	if w.Line("k7m2", now) != "Watched 30 minutes: red." || w.Pending() || !w.InInbox() {
		t.Fatal("done")
	}
	w.Dismissed = true
	if w.InInbox() {
		t.Fatal("dismissed")
	}
	if (*MergeWatch)(nil).Line("k7m2", now) != "" || (*MergeWatch)(nil).InInbox() || (*MergeWatch)(nil).Pending() {
		t.Fatal("no watch says nothing")
	}
	if got := (Seen{Kind: SeenHealth, Name: "url", State: SeenFailed, Link: "http://a.test/up", Detail: "no answer"}).Text(); got != "The health URL stopped answering (no answer): http://a.test/up" {
		t.Fatal(got)
	}
}

func TestHealthShown(t *testing.T) {
	for in, want := range map[string]string{
		"https://app.example.test/up":              "https://app.example.test/up",
		"https://app.example.test/up?token=s3cret": "https://app.example.test/up?...",
		"http://localhost:8080/health?a=1#top":     "http://localhost:8080/health?...",
		"https://app.example.test/up#frag":         "https://app.example.test/up?...",
		"https://app.example.test/up?":             "https://app.example.test/up",
	} {
		if got := HealthShown(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// A window that is over with no result written says so and what to run, not "Watching" for ever.
func TestMergeWatchLineAfterItsWindow(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	w := &MergeWatch{Started: now, Ends: now.Add(30 * time.Minute)}
	if got := w.Line("k7m2", now.Add(29*time.Minute)); !strings.HasPrefix(got, "Watching main's CI") {
		t.Fatal(got)
	}
	for _, late := range []time.Duration{30 * time.Minute, 5 * time.Hour} {
		got := w.Line("k7m2", now.Add(late))
		if strings.Contains(got, "Watching") || !strings.Contains(got, "window ended at") || strings.Contains(got, "not running") || !strings.Contains(got, "`hexaship resume k7m2`") {
			t.Fatalf("%v: %s", late, got)
		}
	}
	w.Failed = []Seen{{Kind: SeenWorkflow, Name: "ci", State: SeenFailed}}
	// What was red is kept in the line when the window is over with no result, and the line does not guess why.
	got := w.Line("k7m2", now.Add(time.Hour))
	if !strings.HasPrefix(got, `Already red: Workflow "ci" failed.`) || !strings.Contains(got, "hexaship resume k7m2") || strings.Contains(got, "not running") {
		t.Fatal(got)
	}
	if got := (Seen{Kind: SeenWorkflow, Name: "deploy", State: SeenCancelled, Link: "https://x.test/r/2"}).Text(); got != `Workflow "deploy" was cancelled: https://x.test/r/2` {
		t.Fatal(got)
	}
}
