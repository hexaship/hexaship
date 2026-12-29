package cli_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/work"
)

// A commit that is not pushed says what to do by itself; anything else sends the person to doctor.
func TestNotPushedStandsAlone(t *testing.T) {
	for err, want := range map[error]bool{work.ErrNotPushed: false, errors.New("no answer"): true} {
		r := newRig(t)
		r.app.Cwd = t.TempDir()
		r.h.Plan.ProfileFn = func(context.Context, string, string) (core.Profile, error) {
			return core.Profile{}, fmt.Errorf("could not read the committed files: %w", err)
		}
		r.code(1, "init")
		if got := r.errb.String(); !strings.Contains(got, err.Error()) || strings.Contains(got, "then try again") != want {
			t.Errorf("%v: %s", err, got)
		}
	}
}
