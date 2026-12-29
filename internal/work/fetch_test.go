package work

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

func TestReadingSomeoneElsesCommits(t *testing.T) {
	ctx, d := context.Background(), t.TempDir()
	src := filepath.Join(d, "src")
	run := func(args ...string) string {
		c := exec.Command("git", append([]string{"-C", src, "-c", "user.name=a", "-c", "user.email=a@b", "-c", "commit.gpgsign=false"}, args...)...)
		b, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", args, b)
		}
		return strings.TrimSpace(string(b))
	}
	write := func(n, s string) { os.WriteFile(filepath.Join(src, n), []byte(s), 0o644) }
	os.MkdirAll(src, 0o755)
	run("init", "-q", "-b", "main")
	write("auth.go", "package a\n\nfunc A() {}\n")
	write("gone", "x")
	write(".hexaship.json", "{}")
	run("add", "-A")
	run("commit", "-qm", "1")
	base := run("rev-parse", "HEAD")
	run("mv", "auth.go", "plain.go")
	os.Remove(filepath.Join(src, "gone"))
	write("blob", "a\x00b")
	os.Symlink("plain.go", filepath.Join(src, "link"))
	os.Symlink(".hexaship.json", filepath.Join(src, ".hexaship.rules.json"))
	run("add", "-A")
	run("commit", "-qm", "2")
	head := run("rev-parse", "HEAD")

	own := filepath.Join(d, "own.git")
	if err := FetchCommits(ctx, own, src, base, head); err != nil {
		t.Fatal(err)
	}
	if err := FetchCommits(ctx, own, src, "main"); err == nil {
		t.Fatal("fetched by name, not by exact commit")
	}
	files, unreadable, err := DiffFiles(ctx, own, base, head)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"auth.go", "plain.go", "gone", "blob", "link"} { // both names of a rename, and what was removed
		if !slices.Contains(files, f) {
			t.Fatalf("%s missing from %v", f, files)
		}
	}
	if !slices.Contains(unreadable, "blob") || !slices.Contains(unreadable, "link") || slices.Contains(unreadable, "plain.go") {
		t.Fatalf("unreadable %v", unreadable)
	}
	if up, err := IsAncestor(ctx, own, base, head); err != nil || !up {
		t.Fatal(up, err)
	}
	if up, err := IsAncestor(ctx, own, head, base); err != nil || up {
		t.Fatal(up, err)
	}
	if p, whole, err := Patch(ctx, own, base, head, 1<<20); err != nil || !whole || !strings.Contains(string(p), "func A") {
		t.Fatal(whole, err)
	}
	if p, whole, err := Patch(ctx, own, base, head, 20); err != nil || whole || len(p) != 20 {
		t.Fatal(len(p), whole, err)
	}
	if b, err := ReadAt(ctx, own, base, ".hexaship.json"); err != nil || string(b) != "{}" {
		t.Fatal(string(b), err)
	}
	if _, err := ReadAt(ctx, own, base, "nothing"); !errors.Is(err, core.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := ReadAt(ctx, own, head, ".hexaship.rules.json"); err == nil || errors.Is(err, core.ErrNotFound) {
		t.Fatal("a link was read as the rules file", err)
	}
}

// A branch that is behind main changes only what it changed itself: measured from the newest main, main's later work would read as
// the branch undoing it.
func TestChangeIsMeasuredFromWhereTheBranchStarted(t *testing.T) {
	ctx, d := context.Background(), t.TempDir()
	src := filepath.Join(d, "src")
	run := func(args ...string) string {
		c := exec.Command("git", append([]string{"-C", src, "-c", "user.name=a", "-c", "user.email=a@b", "-c", "commit.gpgsign=false"}, args...)...)
		b, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", args, b)
		}
		return strings.TrimSpace(string(b))
	}
	write := func(n, s string) { os.WriteFile(filepath.Join(src, n), []byte(s), 0o644) }
	os.MkdirAll(src, 0o755)
	run("init", "-q", "-b", "main")
	write("a.go", "package a\n")
	run("add", "-A")
	run("commit", "-qm", "1")
	start := run("rev-parse", "HEAD")
	run("checkout", "-q", "-b", "branch")
	write("small.go", "package a\n")
	run("add", "-A")
	run("commit", "-qm", "branch")
	head := run("rev-parse", "HEAD")
	run("checkout", "-q", "main")
	write("big.go", "package a\n\nfunc Big() {}\n")
	write("big_test.go", "package a\n")
	run("add", "-A")
	run("commit", "-qm", "main moved")
	tip := run("rev-parse", "HEAD")

	own := filepath.Join(d, "own.git")
	if err := FetchCommits(ctx, own, src, tip, head); err != nil {
		t.Fatal(err)
	}
	mb, err := MergeBase(ctx, own, tip, head)
	if err != nil || mb != start {
		t.Fatalf("%q %v", mb, err)
	}
	files, _, err := DiffFiles(ctx, own, mb, head)
	if err != nil || !slices.Equal(files, []string{"small.go"}) {
		t.Fatalf("%v %v", files, err)
	}
	patch, _, err := Patch(ctx, own, mb, head, 1<<20)
	if err != nil || strings.Contains(string(patch), "big") || !strings.Contains(string(patch), "small.go") {
		t.Fatalf("%v\n%s", err, patch)
	}
	// Measured from the newest main, main's own files would show up: the old, false reading.
	if files, _, _ := DiffFiles(ctx, own, tip, head); !slices.Contains(files, "big.go") {
		t.Fatal(files)
	}
}
