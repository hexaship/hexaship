package cli

import (
	"context"
	"io"
	"strings"
	"testing"
)

// A terminal left in bracketed paste mode wraps a pasted answer in markers; ask returns the answer without them, so a
// pasted repo name is not refused once and taken on the retry.
func TestAskDropsPasteMarkers(t *testing.T) {
	a := &App{In: strings.NewReader("\x1b[200~owner/widget\x1b[201~\n"), Err: io.Discard, Out: io.Discard}
	got, err := a.ask(context.Background(), "? ")
	if err != nil || got != "owner/widget" {
		t.Fatalf("got %q, %v", got, err)
	}
}
