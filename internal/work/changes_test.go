package work

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/receipt"
)

// A test file that cannot be read keeps the comparison failing safe, and the receipt says which file and why.
func TestChangesNamesAFileItCouldNotRead(t *testing.T) {
	ctx := context.Background()
	t.Run("too large", func(t *testing.T) {
		_, dir, sha, _ := newCopy(t)
		write(t, filepath.Join(dir, "big_test.go"), "package a\n"+strings.Repeat("// x\n", (maxCompared/5)+1))
		head, err := CommitAll(ctx, dir, "big")
		if err != nil {
			t.Fatal(err)
		}
		_, err = Changes(ctx, dir, sha, head, receipt.Relevant)
		var u *receipt.Unreadable
		if !errors.As(err, &u) || u.Path != "big_test.go" || !strings.Contains(err.Error(), "big_test.go is larger than 4 MiB") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("a link", func(t *testing.T) {
		_, dir, sha, _ := newCopy(t)
		write(t, filepath.Join(dir, "real.go"), "package a\n")
		if err := os.Symlink("real.go", filepath.Join(dir, "link_test.go")); err != nil {
			t.Skip(err)
		}
		head, err := CommitAll(ctx, dir, "link")
		if err != nil {
			t.Skipf("the work copy refuses links before they can be compared: %v", err)
		}
		_, err = Changes(ctx, dir, sha, head, receipt.Relevant)
		var u *receipt.Unreadable
		if !errors.As(err, &u) || u.Path != "link_test.go" || !strings.Contains(err.Error(), "link_test.go is a link") {
			t.Fatalf("%v", err)
		}
	})
}
