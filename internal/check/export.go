package check

import (
	"context"
	"io"
)

// RunExport is Run on a plain export of one commit in cwd, somebody else's change. head names that commit and no git is run
// there, so nothing the change carries can steer git on this computer. The result is returned as well as written to dir.
func RunExport(ctx context.Context, dir, cwd, head string, out io.Writer) (Result, int) {
	ctx, cancel := context.WithTimeout(ctx, MaxRun)
	defer cancel()
	r := &runner{dir: dir, cwd: cwd, head: head, w: out, res: Result{Build: "none", Tests: "none", Scenarios: []Scenario{}}}
	code := r.run(ctx)
	return r.res, code
}
