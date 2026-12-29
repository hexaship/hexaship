package work

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCurrentWithinSubjects(t *testing.T) {
	d, ctx := t.TempDir(), context.Background()
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", d, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "first")
	_, first, _, err := Current(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	run("checkout", "-q", "-b", "fix")
	run("commit", "-q", "--allow-empty", "-m", "Fix the thing")
	branch, head, dirty, err := Current(ctx, d)
	if err != nil || branch != "fix" || head == first || dirty {
		t.Fatal(branch, head, dirty, err)
	}
	if !Within(ctx, d, first, head) || Within(ctx, d, head, first) || Within(ctx, d, head, "0000000000000000000000000000000000000001") {
		t.Fatal("within")
	}
	got, err := Subjects(ctx, filepath.Join(d, ".git"), first, head)
	if err != nil || len(got) != 1 || got[0] != "Fix the thing" {
		t.Fatal(got, err)
	}
	if err := os.WriteFile(filepath.Join(d, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("checkout", "-q", "--detach")
	if branch, _, dirty, err = Current(ctx, d); err != nil || branch != "" || !dirty {
		t.Fatal(branch, dirty, err)
	}
}
