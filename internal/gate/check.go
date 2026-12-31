package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/explain"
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
	if r.Migrate == "failed" {
		what = append(what, "migrations")
	}
	if slices.ContainsFunc(r.Scenarios, func(s check.Scenario) bool { return s.Status == "failed" }) {
		what = append(what, "browser checks")
	}
	switch {
	case len(what) > 0:
		if len(what) > 2 {
			return strings.Join(what[:len(what)-1], ", ") + " and " + what[len(what)-1] + " failed"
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
	if r.Migrate == "failed" {
		out = append(out, "the migrations failed")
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

// onlyTheBox reports that everything which did not pass is a box that was never made: nothing failed, and nothing is
// untested for any other reason, such as time or an app that never answered, which may be the change's own doing.
func onlyTheBox(r check.Result) bool {
	why := r.Why
	if why == nil || !why.Box || r.Failed > 0 {
		return false
	}
	if r.Build == "not_tested" && why.Stage != "build" || r.Tests == "not_tested" && why.Stage != "tests" ||
		r.Migrate == "not_tested" && why.Stage != "migrations" {
		return false
	}
	return !slices.ContainsFunc(r.Scenarios, func(s check.Scenario) bool { return s.Status == "not_tested" && !s.NoBox })
}

// browserFailure is the first line of a failed browser check, "" when none failed. The build's and the tests' own lines
// are what the explanation is about.
func browserFailure(r check.Result, findings []core.Finding) string {
	if !slices.ContainsFunc(r.Scenarios, func(s check.Scenario) bool { return s.Status == "failed" }) {
		return ""
	}
	for _, f := range findings {
		if strings.HasPrefix(f.Text, "FAIL ") && !strings.HasPrefix(f.Text, "FAIL build: ") && !strings.HasPrefix(f.Text, "FAIL tests: ") && !strings.HasPrefix(f.Text, "FAIL migrations") {
			return sentence(f.Text)
		}
	}
	return ""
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
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_CONFIG_DIR", check.MainEnv:
			continue // the main branch's folder is the gate's to name, never a value this process was started with
		}
		c.Env = append(c.Env, kv)
	}
	c.Env = append(c.Env, "HEXASHIP_CHECK_HEAD="+head)
	// Only the migrations check runs main's files, and only a profile with a migrate command has one.
	if s.wantsMain(dir) {
		mainDir, removeMain := s.scratch("main")
		defer removeMain()
		if err := work.ExportCommit(ctx, filepath.Join(s.clean, ".git"), s.res.Base, mainDir); err != nil {
			return out, fmt.Errorf("the main branch could not be prepared for checking: %w", err)
		}
		c.Env = append(c.Env, check.MainEnv+"="+mainDir)
	}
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
	// A box that was never made says nothing about the change. Its lines are for the person, and are not asked of the builder
	// when something else did not pass.
	var ours []string
	if cr.Why != nil && cr.Why.Box {
		ours = append(ours, cr.Why.String()) // as the check prints it
	}
	for _, sc := range cr.Scenarios {
		if sc.NoBox {
			ours = append(ours, sc.Reason)
		}
	}
	for i, f := range out.findings {
		if slices.ContainsFunc(ours, func(x string) bool { return strings.HasSuffix(f.Text, ": "+oneLine(x)) }) {
			out.findings[i].Step = core.StepNotTested
		}
	}
	onlyBox := onlyTheBox(cr)
	switch {
	case cr.Why != nil && cr.Why.Box && !onlyBox: // what else did not pass first, then what could not run
		if i := slices.IndexFunc(out.findings, func(f core.Finding) bool { return f.Step != core.StepNotTested }); i >= 0 {
			out.reason += " " + sentence(out.findings[i].Text)
		}
		out.reason += " " + cr.Why.String()
	case cr.Why != nil: // Hexaship's own words for it; what the command printed stays in the findings and the log
		out.reason += " " + cr.Why.String()
	case len(out.findings) > 0:
		out.reason += " " + sentence(out.findings[0].Text)
	}
	if len(out.findings) == 0 {
		out.findings = []core.Finding{{ID: "c1", Step: "test", Severity: "error", Text: out.reason}}
	}
	// With nothing built, started or tested it is the machine or the setup, which the builder cannot mend.
	out.fixable = cr.Failed > 0 || len(cr.Scenarios) > 0
	out.failed = whatFailed(cr)
	out.lessons = lessons(cr)
	seen := string(printed.b)
	for name, state := range map[string]string{"build.log": cr.Build, "tests.log": cr.Tests, "migrations.log": cr.Migrate} {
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
	for _, x := range ours { // podman's words about a box it did not make are not a limit met inside one
		seen = strings.ReplaceAll(seen, x, "")
	}
	// The box ran out of something, or could not be made as the repo asks: the builder cannot mend that by changing the code,
	// so say what happened and stop.
	why := explain.BoxLimit(seen)
	if cr.OutOfMemory != "" { // the check saw the kernel do it: no guessing from the output
		why = cr.OutOfMemory + " This is a limit of the box the checks run in, so it was not sent back to the builder."
	}
	if cr.Blocked != "" { // nothing ran, the browser checks included, and the change has no say in it
		why = cr.Blocked + " This comes from the main branch and this computer, not from the change, so it was not sent back to the builder."
	}
	switch {
	case cr.Why == nil:
	case cr.Why.Short: // measured on this computer
		why = cr.Why.Text + " This is a limit of this computer, so it was not sent back to the builder."
		if fail := browserFailure(cr, out.findings); fail != "" { // the person must not miss that something else failed too
			why = fail + " " + why
		}
	case onlyBox: // with anything else beside it, that still goes to the builder
		why = cr.Why.Text + " This is about the box on this computer, not the change, so it was not sent back to the builder."
		if cr.Why.Used != "" {
			why = cr.Why.Text + " It was not sent back to the builder."
		}
	}
	if why != "" {
		if cr.Why != nil && cr.Why.Log != "" {
			why += " " + cr.Why.Where()
		}
		out.stopForBox(strings.Join(append([]string{why}, s.hostNotes(cr.BlockedHosts)...), " "))
	} else {
		s.blockedHosts(&out, cr.BlockedHosts)
	}
	return out, nil
}

// wantsMain says whether the check settings prepared in dir ask for the migrations check. They are the host's own file.
func (s *session) wantsMain(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "profile.json"))
	if err != nil {
		return false
	}
	var p core.Profile
	return json.Unmarshal(b, &p) == nil && p.Migrate != ""
}

// stopForBox leaves the failure to the person: why is what only they can change.
func (c *checked) stopForBox(why string) {
	c.fixable = false
	c.reason = why
	// The failure lines stay for the person (a wrong match must not hide the real failure), all tagged StepBox: a retry
	// sends none of them to the builder (engine RetryAs) and checks the same version again.
	box := []core.Finding{{ID: "c0", Step: core.StepBox, Severity: "error", Text: why}}
	for _, f := range c.findings {
		f.Step = core.StepBox
		box = append(box, f)
	}
	c.findings = box
	c.logs = nil
}

// offerHosts reads what was decided about hosts for the job's repo, and offers on the job's page each host in list that is
// not allowed.
func (s *session) offerHosts(list []check.Blocked) (core.Hosts, error) {
	known, err := core.ReadHosts(s.r.Job.Remote)
	for _, b := range list {
		if !slices.Contains(known.Allowed, b.Host) {
			s.res.AskedHosts = append(s.res.AskedHosts, b.Host)
		}
	}
	return known, err
}

// hostNotes is the word on each refused host when the job stops for the box. That stop wins, but it may repeat, so the person
// hears of the host now. None is recorded as asked: the question still comes on a later run.
func (s *session) hostNotes(list []check.Blocked) (notes []string) {
	if len(list) == 0 {
		return nil
	}
	known, err := s.offerHosts(list)
	if err != nil {
		notes = append(notes, sentence(err.Error()))
	}
	for _, b := range list {
		notes = append(notes, check.Note(s.r.Job.Remote, b, slices.Contains(known.Allowed, b.Host)))
	}
	return notes
}

// blockedHosts handles hosts a failed build or test asked for and was not given. Only a person can allow one, so the first
// time a host comes up for a repo the job stops and asks. After that it is only mentioned, and the failure goes to the
// builder as any other: a tool that reaches for a host it can do without must not stop every job.
func (s *session) blockedHosts(out *checked, list []check.Blocked) {
	if len(list) == 0 {
		return
	}
	repo := s.r.Job.Remote
	known, err := s.offerHosts(list)
	if err != nil {
		out.reason += " " + sentence(err.Error())
	}
	var ask []check.Blocked
	var notes []string
	for _, b := range list {
		allowed := slices.Contains(known.Allowed, b.Host)
		if err == nil && !allowed && !slices.Contains(known.Asked, b.Host) {
			ask = append(ask, b)
			continue
		}
		notes = append(notes, check.Note(repo, b, allowed))
	}
	if len(ask) == 0 {
		out.reason = strings.Join(append([]string{out.reason}, notes...), " ")
		return
	}
	// Should this fail, the question is only asked once more.
	_ = core.ChangeHosts(repo, func(h *core.Hosts) {
		for _, b := range ask {
			h.Asked = append(h.Asked, b.Host)
		}
	})
	out.stopForBox(strings.Join(append([]string{check.Question(repo, ask)}, notes...), " "))
}
