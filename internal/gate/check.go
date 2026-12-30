package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/work"
)

// logStep marks a finding that only carries a log to the builder; the person is not shown it.
const logStep = "log"

func withoutLogs(in []core.Finding) []core.Finding {
	var out []core.Finding
	for _, f := range in {
		if f.Step != logStep {
			out = append(out, f)
		}
	}
	return out
}

type checked struct {
	passed   bool
	fixable  bool // the checks ran and something in the change failed them
	reason   string
	failed   string   // what failed, in a few fixed words
	lessons  []string // what failed, one line each, for the project's notes: fixed words and the plan's check names only
	findings []core.Finding
	logs     []core.Finding
}

// checkClean reports whether result.json in dir says: this exact head, nothing failed, nothing untested, and something really
// passed.
func checkClean(dir, head string) bool {
	r, err := check.ReadResult(dir)
	return err == nil && r.Head == head && r.Failed == 0 && r.NotTested == 0 &&
		(r.Passed > 0 || r.Build == "passed" || r.Tests == "passed") // nothing tested is never a pass
}

// tail keeps the end of what the check printed.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 64<<10 {
		t.b = t.b[len(t.b)-32<<10:]
	}
	return len(p), nil
}

// whatFailed names what did not pass, from the check results alone: never a check's own name, which an agent wrote.
func whatFailed(r check.Result) string {
	var what []string
	if r.Build == "failed" {
		what = append(what, "build")
	}
	if r.Tests == "failed" {
		what = append(what, "tests")
	}
	if slices.ContainsFunc(r.Scenarios, func(s check.Scenario) bool { return s.Status == "failed" }) {
		what = append(what, "browser checks")
	}
	switch {
	case len(what) > 0:
		if len(what) == 3 {
			return "build, tests and browser checks failed"
		}
		return strings.Join(what, " and ") + " failed"
	case r.NotTested > 0:
		return "a check could not be run"
	}
	return "checks did not pass"
}

// lessons is what failed, for the project's notes, which later prompts read: the step, and a browser check's name as the
// planner wrote it. Nothing a command or a page printed, which the change's own code controls.
func lessons(r check.Result) []string {
	var out []string
	if r.Build == "failed" {
		out = append(out, "the build failed")
	}
	if r.Tests == "failed" {
		out = append(out, "the tests failed")
	}
	for _, s := range r.Scenarios {
		if s.Status == "failed" {
			name := []rune(oneLine(s.Name))
			out = append(out, "the browser check "+strconv.Quote(string(name[:min(len(name), 80)]))+" failed")
		}
	}
	if len(out) == 0 {
		out = []string{whatFailed(r)}
	}
	return out
}

// check runs our check script on a clean export of exactly head, never in a working folder: ignored files and agent leftovers
// cannot change the outcome.
func (s *session) check(ctx context.Context, head string) (checked, error) {
	var out checked
	if s.r.CheckCmd == "" {
		out.reason = "The final version could not be checked because no check is set up."
		return out, nil
	}
	s.begin("Running the checks")
	s.say("Running the checks")
	export, remove := s.scratch("final")
	defer remove()
	if err := work.ExportCommit(ctx, filepath.Join(s.clean, ".git"), head, export); err != nil {
		return out, fmt.Errorf("the final version could not be prepared for checking: %w", err)
	}
	dir := filepath.Dir(s.r.CheckCmd)
	if err := os.Remove(filepath.Join(dir, "result.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return out, err // an old result must never count
	}
	printed := &tail{}
	c := exec.CommandContext(ctx, s.r.CheckCmd)
	c.Dir = export
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_CONFIG_DIR":
			continue
		}
		c.Env = append(c.Env, kv)
	}
	c.Env = append(c.Env, "HEXASHIP_CHECK_HEAD="+head)
	c.Stdout, c.Stderr = printed, printed
	// A stop asks first, so the check removes its containers itself.
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }
	c.WaitDelay = 40 * time.Second
	runErr := c.Run()
	if ctx.Err() != nil {
		if c.Process != nil {
			_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		}
		return out, ctx.Err()
	}
	var ee *exec.ExitError
	if runErr != nil && !errors.As(runErr, &ee) {
		return out, fmt.Errorf("the check could not run: %w", runErr)
	}
	if runErr == nil && checkClean(dir, head) {
		out.passed = true
		s.say("The checks passed")
		return out, nil
	}
	cr, err := check.ReadResult(dir)
	if err != nil || cr.Head != head {
		out.reason = "The checks did not give a result for the final version."
		return out, nil
	}
	for _, l := range strings.Split(string(printed.b), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "FAIL ") || strings.HasPrefix(l, "NOT TESTED ") {
			out.findings = append(out.findings, core.Finding{ID: fmt.Sprintf("c%d", len(out.findings)+1), Step: "test", Severity: "error", Text: oneLine(l)})
		}
	}
	out.reason = fmt.Sprintf("The final version did not pass our checks (%d failed, %d not tested).", cr.Failed, cr.NotTested)
	if len(out.findings) > 0 {
		out.reason += " " + sentence(out.findings[0].Text)
	} else {
		out.findings = []core.Finding{{ID: "c1", Step: "test", Severity: "error", Text: out.reason}}
	}
	// With nothing built, started or tested it is the machine or the setup, which the builder cannot mend.
	out.fixable = cr.Failed > 0 || len(cr.Scenarios) > 0
	out.failed = whatFailed(cr)
	out.lessons = lessons(cr)
	seen := string(printed.b)
	for name, state := range map[string]string{"build.log": cr.Build, "tests.log": cr.Tests} {
		if state != "failed" {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			seen += "\n" + string(b[max(0, len(b)-16<<10):])
			if len(b) > 4<<10 {
				b = b[len(b)-4<<10:]
			}
			out.logs = append(out.logs, core.Finding{Step: logStep, File: name, Text: strings.TrimSpace(string(b))})
		}
	}
	for _, sc := range cr.Scenarios {
		seen += "\n" + sc.Reason
	}
	// The box ran out of something, or could not be made as the repo asks: the builder cannot mend that by changing the code,
	// so say what happened and stop.
	why := boxLimit(seen)
	if cr.OutOfMemory != "" { // the check saw the kernel do it: no guessing from the output
		why = cr.OutOfMemory + " This is a limit of the box the checks run in, so it was not sent back to the builder."
	}
	if cr.Blocked != "" { // nothing ran, the browser checks included, and the change has no say in it
		why = cr.Blocked + " This comes from the main branch and this computer, not from the change, so it was not sent back to the builder."
	}
	if why != "" {
		out.fixable = false
		out.reason = why
		// The failure lines stay for the person (a wrong match must not hide the real failure), all tagged StepBox: a retry
		// sends none of them to the builder (engine RetryAs) and checks the same version again.
		box := []core.Finding{{ID: "c0", Step: core.StepBox, Severity: "error", Text: why}}
		for _, f := range out.findings {
			f.Step = core.StepBox
			box = append(box, f)
		}
		out.findings = box
		out.logs = nil
	}
	return out, nil
}

var (
	// Error-shaped only: a passing test named after ENOSPC, a file called ENOSPC.ts or a missing watched path is not the box.
	watchersOut = regexp.MustCompile(`(?i)file watchers reached|(?:OS file|inotify) watch limit reached|inotify_add_watch[^\n]*(?:ENOSPC|no space left)|(?:ENOSPC|no space left)[^\n]*inotify_add_watch`)
	diskOut     = regexp.MustCompile(`(?i:no space left on device)|code: ?['"]ENOSPC['"]|errno:? ?-28\b|os error 28\b`)
	// A write refused on a folder the box mounts, the folder itself (rmdir or rename of /out, say): no change to the code mends
	// that. A read-only write anywhere else (the root, a file under /work while the app runs) the builder can move to /tmp,
	// the home folder or $OUT, so it still goes back to the builder. Node, coreutils, Go, Python and Rust spell the error
	// differently; the mount point must be the whole path, quoted or ending the line, on the same line as the error.
	readOnlyOut = regexp.MustCompile(`(?i)(?:EROFS: read-only file system|code: ?['"]EROFS['"]|[:\]] read-only file system|read-only file system \(os error 30\))`)
	mountRoot   = regexp.MustCompile(`(?:^|[\s'"(:=])(/work|/cache|/out)(?:['"),:]|\s|$)`)
	// the folders of a box, the only paths named back to the person: never text the build printed
	boxFolder = regexp.MustCompile(`(?:^|[\s'"(:=])(/home/hexaship|/tmp|/cache|/work|/out)(?:/|\b)`)
)

// boxLimit says in plain words what the check's box ran out of, or returns "" when the output shows no such thing. It is only
// asked about a check that already failed. What is named comes from this list, not from the build's own words.
func boxLimit(out string) string {
	const note = " This is a limit of the box the checks run in, not a mistake in the change, so it was not sent back to the builder."
	if watchersOut.MatchString(out) {
		return "The checks stopped because the box ran out of file watchers: a tool in the build tried to watch more files than this " +
			"computer allows (fs.inotify.max_user_watches; a retry hits the same limit until it is raised)." + note
	}
	for _, loc := range readOnlyOut.FindAllStringIndex(out, -1) {
		if m := mountRoot.FindStringSubmatch(lineAt(out, loc[0])); m != nil {
			what := map[string]string{"/work": "project folder", "/cache": "package cache", "/out": "build output folder"}[m[1]]
			return "The checks stopped because the build tried to remove or replace the " + what + " (" + m[1] + ") itself. The box " +
				"mounts that folder, so it can be written into but not removed or replaced. This is a limit of the box the checks run " +
				"in, not a mistake in the change, so it was not sent back to the builder."
		}
	}
	loc := diskOut.FindStringIndex(out)
	if loc == nil {
		return ""
	}
	line := lineAt(out, loc[0])
	where := "its temporary folders (the home folder and /tmp hold 512 MB each, and are emptied after every run)"
	if m := boxFolder.FindStringSubmatch(line); m != nil {
		switch m[1] {
		case "/home/hexaship":
			where = "its home folder (512 MB, emptied after every run)"
		case "/tmp":
			where = "its /tmp folder (512 MB, emptied after every run)"
		case "/cache":
			where = "its package cache"
		default:
			where = "the project folder of the check on this machine"
		}
	}
	return "The checks stopped because the box ran out of disk space in " + where + "." + note
}

// lineAt is the whole line of out that holds byte i.
func lineAt(out string, i int) string {
	line := out[strings.LastIndex(out[:i], "\n")+1:]
	if j := strings.Index(line, "\n"); j >= 0 {
		line = line[:j]
	}
	return line
}
