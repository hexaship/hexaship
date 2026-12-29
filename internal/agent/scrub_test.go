package agent

import (
	"os"
	"testing"

	"github.com/hexaship/hexaship/internal/scrub"
)

// Whatever the saved token looks like, its exact value is cut once it has been read.
func TestSavedTokenIsScrubbed(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	const value = "a-saved-value-of-no-known-shape"
	if err := os.WriteFile(ClaudeTokenPath(), []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SavedClaudeToken(); err != nil {
		t.Fatal(err)
	}
	if got := scrub.String("printed " + value); got != "printed [removed]" {
		t.Fatalf("%q", got)
	}
}
