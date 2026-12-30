package box

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFreeMemory(t *testing.T) {
	defer func(old string) { meminfo = old }(meminfo)
	defer SetGOOSForTest("linux")()
	meminfo = filepath.Join(t.TempDir(), "meminfo")
	if got := FreeMemoryMB(context.Background()); got != 0 {
		t.Fatal(got)
	}
	os.WriteFile(meminfo, []byte("MemTotal:       32000000 kB\nMemFree:         100 kB\nMemAvailable:   14680064 kB\n"), 0o600)
	if got := FreeMemoryMB(context.Background()); got != 14336 {
		t.Fatal(got)
	}
}

// On a Mac the boxes live in the podman machine, so its memory is what there is.
func TestFreeMemoryOnAMacIsTheMachines(t *testing.T) {
	defer SetGOOSForTest("darwin")()
	defer func(old string) { Podman = old }(Podman)
	Podman = filepath.Join(t.TempDir(), "podman")
	os.WriteFile(Podman, []byte("#!/bin/sh\necho 8589934592\n"), 0o755)
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	if got := FreeMemoryMB(context.Background()); got != 8192 {
		t.Fatal(got)
	}
}
