package core

import (
	"os"
	"path/filepath"
	"testing"
)

// A memory section that cannot be read keeps notes off, never on.
func TestBadMemorySectionIsOff(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	os.WriteFile(filepath.Join(Home(), "config.json"), []byte(`{"memory":{"off":true,"where":"Repo"},"jobs":{"max_running":3}}`), 0o600)
	s := ReadSettings()
	if on, _ := s.Memory.For("acme/shop"); on || s.Jobs.MaxRunning != 3 {
		t.Fatalf("%+v", s)
	}
}

// The person may have switched notes off in a file that no longer reads: off wins. A mistake elsewhere changes nothing.
func TestUnreadableSettingsKeepNotesOff(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	for name, c := range map[string]struct {
		file string
		on   bool
	}{
		"not JSON":                    {`{"memory":{"off":true},`, false},
		"not an object":               {`[1]`, false},
		"off is not true or false":    {`{"memory":{"off":"yes"}}`, false},
		"memory is not an object":     {`{"memory":"off"}`, false},
		"a repo's on of a wrong type": {`{"memory":{"repos":{"acme/app":{"on":"no"}}}}`, false},
		"a mistake elsewhere":         {`{"box":{"cpus":"two"}}`, true},
		"nothing wrong":               {`{}`, true},
	} {
		if err := os.WriteFile(filepath.Join(Home(), "config.json"), []byte(c.file), 0o600); err != nil {
			t.Fatal(err)
		}
		if on, _ := ReadSettings().Memory.For("acme/app"); on != c.on {
			t.Errorf("%s: notes on %v, want %v", name, on, c.on)
		}
	}
}
