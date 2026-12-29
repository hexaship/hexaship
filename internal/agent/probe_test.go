package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A tool that does not answer in time is told apart from one that is not there, and does not hide the other.
func TestProbeTellsSlowFromMissing(t *testing.T) {
	old := toolLimit
	toolLimit = 500 * time.Millisecond
	t.Cleanup(func() { toolLimit = old })
	dir := t.TempDir()
	for name, body := range map[string]string{"claude": "exec sleep 30", "codex": "echo 1.0.0"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	ready, slow := New().Probe(context.Background())
	if !slices.Equal(ready, []string{"codex"}) || !slices.Equal(slow, []string{"claude"}) {
		t.Fatalf("ready %v, slow %v", ready, slow)
	}
}

// Both are asked at once: a hung claude does not use up the time a ready codex has.
func TestProbeAsksTheToolsTogether(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"claude": "exec sleep 30", "codex": "sleep 0.5; echo 1.0.0"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ready, slow := New().Probe(ctx)
	if !slices.Equal(ready, []string{"codex"}) || !slices.Equal(slow, []string{"claude"}) {
		t.Fatalf("ready %v, slow %v", ready, slow)
	}
}
