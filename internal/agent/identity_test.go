package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/box/boxtest"
)

// A real builder box, set up exactly as for a real run (agent network included), cannot read Hexaship's key, its database,
// check results or any GitHub login, and has no way to GitHub.
func TestBuilderCannotReachHexashipsIdentity(t *testing.T) {
	boxtest.Need(t)
	for _, tool := range []string{"claude", "codex"} {
		t.Run(tool, func(t *testing.T) {
			e := realEnv(t)
			dir, _ := workCopy(t, e)
			write(t, filepath.Join(dir, "probe.py"), boxtest.Plant(t, e.hx))
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			defer cancel()
			p, err := newSpec(ctx, opts{tool: tool, dir: dir, cmd: []string{"python3", "probe.py"}})
			if err != nil {
				t.Fatal(err)
			}
			defer p.done()
			cmd, cleanup, err := box.Command(ctx, p.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			b, err := cmd.CombinedOutput()
			out := string(b)
			if err != nil || !strings.Contains(out, "\nCLEAN\n") && !strings.HasPrefix(out, "CLEAN\n") {
				t.Fatalf("%v\n%s", err, out)
			}
			// The probe's way out works: an allowed host answers, so the refusals above mean something.
			if !strings.Contains(out, "control ['HTTP/1.1 200") && os.Getenv("HEXASHIP_OFFLINE") == "" {
				t.Errorf("the control host did not answer:\n%s", out)
			}
		})
	}
}
