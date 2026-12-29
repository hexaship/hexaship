package github

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

func TestPostReceiptKeepsOneComment(t *testing.T) {
	d := t.TempDir()
	log := filepath.Join(d, "log")
	script := `#!/bin/sh
echo "$*" >> "` + log + `"
case "$*" in
*"api user"*) echo me ;;
*permissions.push*) echo true ;;
*"-X "*) cat >> "` + log + `"; echo '{"html_url":"u"}' ;;
*comments*) printf '%s\n' "$COMMENTS" ;;
esac
`
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	ctx := context.Background()

	var ge *core.GitHubAccessError
	if _, err := New().PostReceipt(ctx, "o/n", 7, "r"); !errors.As(err, &ge) {
		t.Fatal("posted with no login chosen:", err)
	}
	if err := SaveLoginChoice(LoginOwn); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ comments, want string }{
		{``, "-X POST repos/o/n/issues/7/comments"},
		// someone else's comment with the same mark is left alone
		{`{"id":4,"user":"ann","body":"<!-- hexaship:receipt -->"}`, "-X POST repos/o/n/issues/7/comments"},
		{`{"id":5,"user":"me","body":"<!-- hexaship:receipt -->\nold"}`, "-X PATCH repos/o/n/issues/comments/5"},
	} {
		os.Remove(log)
		t.Setenv("COMMENTS", c.comments)
		url, err := New().PostReceipt(ctx, "o/n", 7, "the receipt")
		b, _ := os.ReadFile(log)
		if err != nil || url != "u" || !strings.Contains(string(b), c.want) || !strings.Contains(string(b), "the receipt") {
			t.Errorf("%q: %v %q\n%s", c.comments, err, url, b)
		}
	}
	os.Remove(log)
	halted := &Client{Halted: func(context.Context) (bool, error) { return true, nil }}
	if _, err := halted.PostReceipt(ctx, "o/n", 7, "r"); !errors.Is(err, core.ErrHalted) {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(log); strings.Contains(string(b), "-X ") {
		t.Fatal("wrote while stopped")
	}
}
