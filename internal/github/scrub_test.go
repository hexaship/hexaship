package github

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hexaship/hexaship/internal/scrub"
)

func TestAppLoginTokenIsScrubbed(t *testing.T) {
	dir := t.TempDir()
	const value = "an-installation-value-of-no-known-shape"
	if err := os.WriteFile(filepath.Join(dir, "hosts.yml"), []byte("github.com:\n    oauth_token: "+value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	knowLogin(dir)
	if got := scrub.String("printed " + value); got != "printed [removed]" {
		t.Fatalf("%q", got)
	}
}
