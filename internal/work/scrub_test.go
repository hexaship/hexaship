package work

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// git repeats the remote's address in its errors, and that error is stored with the job.
func TestPushErrorHasNoToken(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := person(ctx, dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	run("init", "-q", "-b", "main")
	run("commit", "-qm", "one", "--allow-empty")
	password := strings.Repeat("0a1b2c3d", 5)
	// Git itself hides the password of an https link, so a stand-in transport prints the address as other tools do.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git-remote-hxtest"), []byte("#!/bin/sh\necho \"fatal: could not reach $2\" >&2\nexit 128\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	run("remote", "add", "origin", "hxtest://x-access-token:"+password+"@github.com/o/r")
	err := Push(ctx, dir, run("rev-parse", "HEAD"), "topic", t.TempDir())
	if err == nil || strings.Contains(err.Error(), password) || !strings.Contains(err.Error(), "hxtest://[removed]@github.com/o/r") {
		t.Fatalf("%v", err)
	}
}
