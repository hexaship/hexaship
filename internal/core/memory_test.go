package core

import (
	"os"
	"path/filepath"
	"testing"
)

// Found in review: a memory section that cannot be read keeps notes off, never on.
func TestBadMemorySectionIsOff(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	os.WriteFile(filepath.Join(Home(), "config.json"), []byte(`{"memory":{"off":true,"where":"Repo"},"jobs":{"max_running":3}}`), 0o600)
	s := ReadSettings()
	if on, _ := s.Memory.For("acme/shop"); on || s.Jobs.MaxRunning != 3 {
		t.Fatalf("%+v", s)
	}
}
