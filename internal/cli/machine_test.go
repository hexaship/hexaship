package cli_test

import (
	"context"
	"io"
	"strings"
	"testing"
)

// doctor offers to start a stopped podman machine (macOS), only to a person at a terminal, and starts it only on yes.
func TestDoctorOffersToStartTheMachine(t *testing.T) {
	for _, c := range []struct {
		name, in  string
		tty, asks bool
		args      []string
		started   int
	}{
		{"yes", "yes\n", true, true, []string{"doctor"}, 1},
		{"no", "\n", true, true, []string{"doctor"}, 0},
		{"no terminal", "yes\n", false, false, []string{"doctor"}, 0},
		{"json", "yes\n", true, false, []string{"doctor", "--json"}, 0},
	} {
		r, started := newRig(t), 0
		r.app.In, r.tty = strings.NewReader(c.in), c.tty
		r.app.MachineStopped = func(context.Context) bool { return true }
		r.app.StartMachine = func(context.Context, io.Writer) error { started++; return nil }
		r.run(c.args...)
		if started != c.started || strings.Contains(r.errb.String(), "Start it now?") != c.asks {
			t.Errorf("%s: started %d, %q", c.name, started, r.errb.String())
		}
	}
}
