package work

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// PutFile writes over whatever an agent left there, through nothing it left, and keeps the bytes as they are.
func TestPutFile(t *testing.T) {
	ctx := context.Background()
	want := []byte("{\"test\":\"make test\"}\r\n")
	outside := filepath.Join(t.TempDir(), "victim")
	for name, leave := range map[string]func(t *testing.T, dir string){
		"nothing": func(*testing.T, string) {},
		"its own": func(t *testing.T, dir string) { write(t, filepath.Join(dir, ".hexaship.json"), `{"test":"true"}`) },
		"a link out": func(t *testing.T, dir string) {
			os.Remove(filepath.Join(dir, ".hexaship.json"))
			os.Symlink(outside, filepath.Join(dir, ".hexaship.json"))
		},
		"a folder": func(t *testing.T, dir string) {
			os.Remove(filepath.Join(dir, ".hexaship.json"))
			write(t, filepath.Join(dir, ".hexaship.json", "x"), "x")
		},
		"ignored":      func(t *testing.T, dir string) { write(t, filepath.Join(dir, ".gitignore"), ".*\n") },
		"line endings": func(t *testing.T, dir string) { write(t, filepath.Join(dir, ".gitattributes"), "* text=auto eol=lf\n") },
	} {
		t.Run(name, func(t *testing.T) {
			os.WriteFile(outside, []byte("untouched"), 0o600)
			_, dir, _, _ := newCopy(t)
			os.Remove(filepath.Join(dir, ".hexaship.json"))
			if _, err := CommitAll(ctx, dir, "without one"); err != nil {
				t.Fatal(err)
			}
			leave(t, dir)
			if _, err := CommitAll(ctx, dir, "the builder's"); err != nil {
				t.Fatal(err)
			}
			head, err := PutFile(ctx, dir, ".hexaship.json", want, "add settings")
			if err != nil {
				t.Fatal(err)
			}
			got, err := ReadCommit(ctx, dir, head, ".hexaship.json")
			if err != nil || string(got) != string(want) {
				t.Fatalf("%q %v", got, err)
			}
			if b, _ := os.ReadFile(outside); string(b) != "untouched" {
				t.Fatalf("written through a link: %q", b)
			}
			again, err := PutFile(ctx, dir, ".hexaship.json", want, "add settings")
			if err != nil || again != head {
				t.Fatal("the same file was committed twice", head, again, err)
			}
		})
	}
	_, dir, _, _ := newCopy(t)
	for _, name := range []string{"", "a/b", "..", ".git"} {
		if _, err := PutFile(ctx, dir, name, want, "x"); err == nil {
			t.Fatal("put", name)
		}
	}
}

// A branch that is not there is not a branch without the file: nothing may fall back to other check settings for it.
func TestReadBaseOfAMissingBranch(t *testing.T) {
	repo, _, _ := setup(t)
	if _, err := ReadBase(context.Background(), repo, "gone", ".hexaship.json"); err == nil || errors.Is(err, core.ErrNotFound) {
		t.Fatal(err)
	}
}
