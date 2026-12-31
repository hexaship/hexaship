package incoming_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box/boxtest"
	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
)

// What tests somebody else's pull request never turns a failed or missing test run into a pass.
func TestIncomingChecksFailedOrNotRunAreNotAPass(t *testing.T) {
	if err := check.Doctor(); err != nil {
		boxtest.Skip(t, "no box: ", err)
	}
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	for name, c := range map[string]struct {
		prof core.Profile
		says string
	}{
		"tests fail":    {core.Profile{Test: "exit 1"}, "FAIL  tests"},
		"build fails":   {core.Profile{Build: "exit 1", Test: "true"}, "FAIL  build"},
		"no test named": {core.Profile{Build: "true"}, "NOT TESTED  the repo's own tests"},
		"nothing named": {core.Profile{}, "NOT TESTED"},
	} {
		lines, passed, _ := incoming.Checks{Self: "/bin/false"}.Test(context.Background(), "t", t.TempDir(), "abc1234", "", c.prof, core.Needs{})
		if passed || !strings.Contains(strings.Join(lines, "\n"), c.says) {
			t.Errorf("%s: passed %v, %q", name, passed, lines)
		}
	}
}
