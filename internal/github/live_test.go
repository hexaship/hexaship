package github

import (
	"context"
	"os"
	"testing"
)

// Read-only check against real GitHub. Run with HEXASHIP_LIVE=1 and HEXASHIP_LIVE_REPO=owner/name, a repo with
// pull request 7 and issue 17.
func TestLiveReadOnly(t *testing.T) {
	repo := os.Getenv("HEXASHIP_LIVE_REPO")
	if os.Getenv("HEXASHIP_LIVE") != "1" || repo == "" {
		t.Skip("set HEXASHIP_LIVE=1 and HEXASHIP_LIVE_REPO")
	}
	c := New()
	pr, err := c.PR(context.Background(), repo, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("PR %+v", pr)
	if pr.Number != 7 || len(pr.Head) != 40 {
		t.Fatalf("unexpected %+v", pr)
	}
	title, body, err := c.Issue(context.Background(), repo, 17)
	if err != nil || title == "" {
		t.Fatal(title, err)
	}
	t.Logf("issue 17: %q (%d bytes body)", title, len(body))
}
