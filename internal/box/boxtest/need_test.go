package boxtest

import (
	"testing"

	"github.com/hexaship/hexaship/internal/box"
)

// recorder notes whether a test would have been skipped or failed.
type recorder struct {
	testing.TB
	skipped, failed bool
}

func (r *recorder) Helper()      {}
func (r *recorder) Skip(...any)  { r.skipped = true }
func (r *recorder) Fatal(...any) { r.failed = true }

func TestRequireBoxTurnsASkipIntoAFailure(t *testing.T) {
	old := box.Podman
	box.Podman = "/nonexistent/podman" // so that no box can run, whatever this machine has
	t.Cleanup(func() { box.Podman = old })
	for _, c := range []struct {
		name, value string
		fails       bool
	}{
		{"", "", false},
		{"HEXASHIP_REQUIRE_BOX", "1", true},
		{"HEXASHIP_REQUIRE_BOXES", "1", true},
	} {
		t.Setenv("HEXASHIP_REQUIRE_BOX", "")
		t.Setenv("HEXASHIP_REQUIRE_BOXES", "")
		if c.name != "" {
			t.Setenv(c.name, c.value)
		}
		r := &recorder{TB: t}
		Need(r)
		if r.failed != c.fails || r.skipped == c.fails {
			t.Errorf("%s=%q: failed %v, skipped %v", c.name, c.value, r.failed, r.skipped)
		}
	}
}
