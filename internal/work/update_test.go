package work

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A clashing file is read back through a folder an agent wrote: a folder swapped for a link must not let a host file in.
func TestSolveNeverReadsThroughALinkOutOfTheFolder(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := person(ctx, dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	put := func(s string) {
		os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
		os.WriteFile(filepath.Join(dir, "sub", "f.txt"), []byte(s), 0o644)
		run("add", "-A")
		run("commit", "-qm", s)
	}
	run("init", "-q", "-b", "main")
	put("one\n")
	run("branch", "other")
	put("mine\n")
	run("checkout", "-q", "other")
	put("theirs\n")
	other := run("rev-parse", "HEAD")[:40]
	run("checkout", "-q", "main")
	head := run("rev-parse", "HEAD")

	clash, err := Merge(ctx, dir, other)
	if err != nil || clash == nil || len(clash.Files) != 1 {
		t.Fatalf("%+v %v", clash, err)
	}
	outside, solved := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(outside, "f.txt"), []byte("SECRET\n"), 0o644)
	if err := os.Symlink(outside, filepath.Join(solved, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := Solve(ctx, dir, clash, solved); !errors.Is(err, ErrUnsolved) {
		t.Fatalf("read through a link: %v", err)
	}
	if run("rev-parse", "HEAD") != head {
		t.Fatal("the branch moved")
	}
}

// What is committed is the files as they are: a .gitattributes among them converts nothing.
func TestAttributesInTheWorkConvertNothing(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "w")
	os.Mkdir(dir, 0o700)
	if _, err := person(ctx, "", "init", "-q", "--bare", GitDir(dir)); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* text eol=lf ident\n"), 0o644)
	want := "a\r\n$Id: keep$\r\n"
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte(want), 0o644)
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if got, err := git(ctx, dir, "cat-file", "blob", ":f.txt"); err != nil || got != want {
		t.Fatalf("%q %v", got, err)
	}
}

func TestGitVersionNeeded(t *testing.T) {
	for v, ok := range map[string]bool{"git version 2.53.0": true, "git version 2.41.0": true, "git version 3.0.1": true,
		"git version 2.40.9": false, "git version 1.9": false, "nonsense": false} {
		if err := gitNewEnough(v); (err == nil) != ok {
			t.Errorf("%s: %v", v, err)
		}
	}
}
