package check

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/box/boxtest"
)

// In a real box: podman says when the kernel ran out of memory, for the command itself and for a part of it that the command
// outlived, and a plain exit 137 is not taken for that.
func TestOutOfMemoryIsKnownFromARealBox(t *testing.T) {
	boxtest.Need(t)
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	const eat = `python3 -c 'x = b"x" * (1 << 30)'`
	for name, c := range map[string]struct {
		cmd string
		oom bool
	}{
		"the command":      {"exec " + eat, true},
		"a part of it":     {eat + "; echo went on; exit 1", true},
		"a plain exit 137": {"exit 137", false},
		"a plain failure":  {"exit 1", false},
	} {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			var out bytes.Buffer
			r := &runner{dir: t.TempDir(), src: t.TempDir(), out: t.TempDir(), vol: "hx-" + randHex(8) + "-check", w: &out, memory: 256}
			defer box.RemoveVolume(context.Background(), r.vol)
			r.stage(context.Background(), "build", &r.res.Build, c.cmd)
			if r.res.Build != "failed" || (r.res.OutOfMemory != "") != c.oom {
				t.Fatalf("%+v\n%s", r.res, out.String())
			}
			if hint := strings.Contains(out.String(), "killed (exit 137)"); hint != (c.cmd == "exit 137") {
				t.Fatal(out.String())
			}
		})
	}
}
