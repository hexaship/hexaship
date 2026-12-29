package github

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ticketGH is a gh that answers for one ticket and records what it is asked to write.
func ticketGH(t *testing.T, pr bool, comments string) (log string) {
	t.Helper()
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	appInUse(t)
	d := t.TempDir()
	log = filepath.Join(d, "log")
	isPR := "false"
	if pr {
		isPR = "true"
	}
	os.WriteFile(filepath.Join(d, "comments"), []byte(comments), 0o644)
	script := `#!/bin/sh
case "$*" in
  *"-X "*) echo "$*" >> ` + log + `; cat >> ` + log + `; echo >> ` + log + `; echo '{"id":7}' ;;
  "api user"*) echo me ;;
  *"/comments"*) cat ` + filepath.Join(d, "comments") + ` ;;
  *) echo '{"state":"open","pr":` + isPR + `}' ;;
esac
`
	os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o755)
	old := ghBin
	ghBin = filepath.Join(d, "gh")
	t.Cleanup(func() { ghBin = old })
	return log
}

func read(p string) string { b, _ := os.ReadFile(p); return string(b) }

func TestTicketStatusIsOneComment(t *testing.T) {
	ctx, c := context.Background(), New()
	// someone else's comment with the same mark is left alone: a new one is added
	log := ticketGH(t, false, `{"id":1,"body":"`+statusMark+`\nfake","user":"other"}`)
	if err := c.TicketStatus(ctx, "o/n", 3, "Building it."); err != nil {
		t.Fatal(err)
	}
	if got := read(log); !strings.Contains(got, "-X POST repos/o/n/issues/3/comments") || strings.Contains(got, "comments/1") {
		t.Fatal(got)
	}
	// the next change edits that comment by its number, even before GitHub lists it
	if err := c.TicketStatus(ctx, "o/n", 3, "Checking it."); err != nil {
		t.Fatal(err)
	}
	if got := read(log); !strings.Contains(got, "-X PATCH repos/o/n/issues/comments/7") || strings.Count(got, "-X POST") != 1 {
		t.Fatal(got)
	}
	// our own comment is updated
	log = ticketGH(t, false, `{"id":9,"body":"`+statusMark+`\nold","user":"me"}`)
	if err := c.TicketStatus(ctx, "o/n", 3, "Building it."); err != nil {
		t.Fatal(err)
	}
	if got := read(log); !strings.Contains(got, "-X PATCH repos/o/n/issues/comments/9") || strings.Contains(got, "POST") {
		t.Fatal(got)
	}
}

func TestTicketRefusesPullRequest(t *testing.T) {
	ctx, c := context.Background(), New()
	log := ticketGH(t, true, "")
	if c.TicketStatus(ctx, "o/n", 3, "x") == nil || c.CloseTicket(ctx, "o/n", 3) == nil || read(log) != "" {
		t.Fatal("wrote to a pull request: " + read(log))
	}
}
