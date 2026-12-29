package box

import "testing"

type tbRecorder struct {
	testing.TB
	skipped, failed bool
}

func (r *tbRecorder) Helper()      {}
func (r *tbRecorder) Skip(...any)  { r.skipped = true }
func (r *tbRecorder) Fatal(...any) { r.failed = true }

// This package's own helper, as boxtest.Need: with HEXASHIP_REQUIRE_BOX a missing box is a failure.
func TestNeedPodmanFailsWhenABoxIsRequired(t *testing.T) {
	old := Podman
	Podman = "/nonexistent/podman"
	t.Cleanup(func() { Podman = old })
	for _, require := range []string{"", "1"} {
		t.Setenv("HEXASHIP_REQUIRE_BOX", require)
		t.Setenv("HEXASHIP_REQUIRE_BOXES", "")
		r := &tbRecorder{TB: t}
		needPodman(r)
		if r.failed != (require != "") || r.skipped != (require == "") {
			t.Errorf("HEXASHIP_REQUIRE_BOX=%q: failed %v, skipped %v", require, r.failed, r.skipped)
		}
	}
}
