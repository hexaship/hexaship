package check

import (
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// Turborepo runs loose in a box unless the check settings ask for strict, to match a CI that runs strict.
func TestTurboEnvModeLooseUnlessTheProfileSaysOtherwise(t *testing.T) {
	if got := (&runner{}).cacheEnv()["TURBO_ENV_MODE"]; got != "loose" {
		t.Errorf("default %q", got)
	}
	r := &runner{prof: core.Profile{Env: map[string]string{"TURBO_ENV_MODE": "strict"}}}
	if got := r.cacheEnv(); got["TURBO_ENV_MODE"] != "strict" || got["XDG_DATA_HOME"] != "/cache/xdg-data" {
		t.Errorf("profile %v", got)
	}
}
