package engine

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/store"
)

// Closes a real ticket as a merged job would: HEXASHIP_LIVE_TICKET=owner/repo HEXASHIP_LIVE_TICKET_N=12 (a throwaway one).
func TestLiveTicketMerged(t *testing.T) {
	remote := os.Getenv("HEXASHIP_LIVE_TICKET")
	n, _ := strconv.Atoi(os.Getenv("HEXASHIP_LIVE_TICKET_N"))
	if remote == "" || n <= 0 {
		t.Skip("set HEXASHIP_LIVE_TICKET and HEXASHIP_LIVE_TICKET_N to run against GitHub")
	}
	ctx := context.Background()
	db, err := store.Open(t.TempDir() + "/db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	j := &core.Job{Remote: remote, Ticket: n, State: core.Merging}
	if err := db.CreateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	e := &Engine{Store: db, GitHub: github.New()}
	if err := e.set(ctx, j.ID, core.Merged, "", "Merged.", nil); err != nil {
		t.Fatal(err)
	}
	evs, _ := db.Events(ctx, j.ID)
	for _, ev := range evs {
		if ev.Kind == "info" {
			t.Fatal(ev.Text)
		}
	}
}
