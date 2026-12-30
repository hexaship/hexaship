package check

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// cutOff is a run whose time is up as soon as the first browser box has answered.
type cutOff struct {
	context.Context
	marker string
}

func (c cutOff) Err() error {
	if _, err := os.Stat(c.marker); err == nil {
		return context.DeadlineExceeded
	}
	return nil
}

// A check with a restart runs in parts. When time runs out between them the rest never ran, so it is not a pass.
func TestACheckCutOffAtARestartIsNotAPass(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "first-part-ran")
	// A podman that runs nothing: it only answers "passed" for every browser box.
	fake := `#!/bin/sh
d='` + bin + `'
case "$1" in
create)
	name=; shots=; prev=
	for a in "$@"; do
		[ "$prev" = --name ] && name=$a
		case $a in *destination=/shots*) shots=${a#*source=}; shots=${shots%%,*};; esac
		prev=$a
	done
	echo "$shots" > "$d/$name" ;;
start)
	for name; do :; done
	shots=$(cat "$d/$name" 2>/dev/null)
	if [ -n "$shots" ]; then echo '{"status":"passed","reason":""}' > "$shots/result.json"; touch "$d/first-part-ran"; fi ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	image = "localhost/fake:1"
	t.Cleanup(func() { image = "" })

	dir := t.TempDir()
	checks := `{"scenarios":[{"name":"kept after a restart","steps":[{"do":"open","path":"/"},{"do":"restart"},{"do":"see","text":"saved"}]}]}`
	if _, err := Prepare(dir, core.Profile{Start: "app"}, json.RawMessage(checks), "/bin/false", core.Needs{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r := &runner{dir: dir, cwd: t.TempDir(), head: "abc1234", w: &out, res: Result{Build: "none", Tests: "none"}}
	code := r.run(cutOff{context.Background(), marker})
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the first part never ran:\n%s", out.String())
	}
	if code != 2 || r.res.Passed != 0 || r.res.NotTested != 1 || len(r.res.Scenarios) != 1 || r.res.Scenarios[0].Status != "not_tested" {
		t.Fatalf("exit %d, %d passed, %+v\n%s", code, r.res.Passed, r.res.Scenarios, out.String())
	}
}
