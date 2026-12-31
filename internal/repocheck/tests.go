package repocheck

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/prtext"
)

var scrub = prtext.Scrub

// TestRun is what one run of the build and test commands did.
type TestRun struct {
	Build, Tests string // as in check.Result: passed, failed, not_tested or none
	Log          string // the end of what the failing stage, else the tests, printed
	Reason       string // one line, when something did not pass
	Took         time.Duration
	// Start is how starting the app went: passed, failed or not_tested; empty when it was not tried. StartWhy says why
	// it did not pass.
	Start, StartWhy string
}

// TestRunner runs the build and test commands of p on the plain files in src, which are commit sha.
type TestRunner func(ctx context.Context, src, sha string, p core.Profile) TestRun

// InBox runs them exactly as a job's own change is checked (package check), without starting the app.
func InBox(self string) TestRunner {
	return func(ctx context.Context, src, sha string, p core.Profile) TestRun {
		var b [6]byte
		rand.Read(b[:])
		dir := filepath.Join(core.Home(), "checks", "repo-"+hex.EncodeToString(b[:]))
		defer os.RemoveAll(dir)
		p.Start = ""
		return inBox(ctx, self, dir, src, sha, p)
	}
}

// inBox is one check run of the plain files in src, with its logs written to dir.
func inBox(ctx context.Context, self, dir, src, sha string, p core.Profile) TestRun {
	root, err := os.OpenRoot(src) // src is the main branch's export
	if err != nil {
		return TestRun{Build: "none", Tests: "none", Reason: err.Error()}
	}
	needs := check.ReadNeeds(root.FS())
	root.Close()
	// The drive has no change and no main branch to compare, so it runs no migrations; it says so itself (drive.go). Left in, the
	// check would write a NOT TESTED line into this buffer, which nobody reads.
	p.Migrate, p.Rollback = "", ""
	if _, err := check.Prepare(dir, p, nil, self, needs); err != nil {
		return TestRun{Build: "none", Tests: "none", Reason: err.Error()}
	}
	var out bytes.Buffer
	res, _ := check.RunExport(ctx, dir, src, sha, "", io.Writer(&out))
	run := TestRun{Build: res.Build, Tests: res.Tests, Took: time.Duration(res.TestSeconds * float64(time.Second))}
	if len(res.Scenarios) > 0 { // there are no scenarios of its own here, so this is "the app starts"
		run.Start, run.StartWhy = res.Scenarios[0].Status, res.Scenarios[0].Reason
	}
	stage := "tests"
	if res.Build == "failed" {
		stage = "build"
	}
	log, _ := os.ReadFile(filepath.Join(dir, stage+".log"))
	run.Log = string(log)
	for _, l := range strings.Split(out.String(), "\n") {
		if _, why, ok := strings.Cut(l, ": "); ok && (strings.HasPrefix(l, "FAIL  ") || strings.HasPrefix(l, "NOT TESTED  ")) {
			run.Reason = why
			break
		}
	}
	if why := res.Why; why != nil {
		if where := why.Where(); where != "" { // the repo check removes the folder, and the drive names the log itself
			run.Reason = strings.ReplaceAll(run.Reason, " "+where, "")
		}
		// The box was never made: that is not the tests running out of time. An app's box comes after the tests ran.
		if why.Box && why.Stage != "app" {
			run.Tests = "none"
		}
	}
	return run
}

// What a test runner's output says about how many tests ran.
type seen int

const (
	seenNothing seen = iota // nothing that can be read either way
	seenZero                // it says there were none
	seenSome
)

var (
	ranLines = regexp.MustCompile(`(?m)^(ok[ \t]+\S+|\s*--- (PASS|FAIL):|=== RUN )`)
	ranCount = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(\d+) (?:tests? )?(?:passed|passing|failed|failing)\b`),
		regexp.MustCompile(`\bRan (\d+) tests?\b`),
		regexp.MustCompile(`(?m)^(?:#|ℹ) tests (\d+)`),
		regexp.MustCompile(`\b(\d+) examples?, \d+ failures?`),
		regexp.MustCompile(`\bOK \((\d+) tests?`),
		regexp.MustCompile(`\bTests run: (\d+)`),
		regexp.MustCompile(`\bPassed:\s*(\d+)`),
		regexp.MustCompile(`\bcollected (\d+) items?\b`),
	}
	noneRan = regexp.MustCompile(`(?im)no tests ran|no tests found|no test files|no tests to run|no tests executed|\brunning 0 tests\b|^1\.\.0\b`)
)

// testsSeen reads a test run's output. Any sign of one test that ran outweighs a package or file without any.
func testsSeen(log string) seen {
	zero := noneRan.MatchString(log)
	for _, at := range ranLines.FindAllStringIndex(log, -1) {
		line, _, _ := strings.Cut(log[at[0]:], "\n")
		if !noneRan.MatchString(line) {
			return seenSome
		}
	}
	for _, re := range ranCount {
		for _, m := range re.FindAllStringSubmatch(log, -1) {
			if n, _ := strconv.Atoi(m[1]); n > 0 {
				return seenSome
			}
			zero = true
		}
	}
	if zero {
		return seenZero
	}
	return seenNothing
}

func testCommand(s inUse, base string) Finding {
	f := Finding{ID: IDNoTests, Status: Fail, Why: "Without a test command no change can be shown to keep the app working.",
		Fix: "Add \"test\" to " + s.name(base) + "."}
	switch {
	case s.source == "unreadable":
		f.Status, f.Fact = Unknown, "the check settings could not be read ("+s.name(base)+": "+s.why+")"
		f.Fix = "Check " + s.name(base) + " is valid JSON, then run this again."
		f.Evidence = []string{s.path()}
	case s.source == "none":
		f.Fact = "no " + core.ProfileFile + " on " + base + " and no check settings on this computer, so no test command is set"
		f.Fix = "Run `hexaship init`, then check the test command it proposes."
	case s.Test == "":
		f.Fact = s.name(base) + " sets no test command"
		f.Evidence = []string{s.path()}
	default:
		f.Status, f.Fact, f.Why, f.Fix = OK, "`"+s.Test+"` ("+s.name(base)+")", "", ""
		f.Evidence = []string{s.path()}
	}
	return f
}

// tests runs the test command and says whether it proves anything, whether it is slow and, with --twice, flaky.
func (c Checker) tests(ctx context.Context, src, sha string, set inUse, base string, limit time.Duration, noSlot string, o Options) []Finding {
	p, file := set.Profile, set.path()
	f := Finding{ID: IDTests, Why: "A change is only proven when the tests really run and pass.", Evidence: []string{file}}
	unknown := func(fact, fix string) []Finding {
		f.Status, f.Fact, f.Fix = Unknown, fact, fix
		return []Finding{f}
	}
	switch {
	case o.Quick:
		return unknown("not run (--quick)", "Run `hexaship doctor --repo` without --quick.")
	case c.Tests == nil:
		return unknown("could not be run here", "Run `hexaship doctor`.")
	case noSlot != "":
		return unknown("not run: "+noSlot, "Run `hexaship doctor --repo` again when a job has finished, or raise jobs.max_running.")
	case ctx.Err() != nil:
		return unknown("there was no time left to run them", "Run `hexaship doctor --repo` again.")
	}
	run := c.Tests(ctx, src, sha, p)
	found := testsSeen(run.Log)
	cmd := "`" + p.Test + "`"
	switch {
	case run.Build == "failed":
		f.Status, f.Fact, f.Fix = Fail, "the build command fails, so no test ran: "+run.Reason, "Make `"+p.Build+"` pass on "+base+"."
	case run.Tests == "not_tested":
		f.Status, f.Fact = Fail, cmd+" did not finish within its time limit"
		f.Fix = "Make the test command faster, or run a smaller set of tests in it."
	case run.Tests == "none":
		return unknown("could not run them: "+run.Reason, "Run `hexaship doctor`, then run this again.")
	case run.Tests == "failed": // before the count: a package that does not build, beside one with no tests, is not "0 tests"
		f.Status, f.Fact, f.Fix = Fail, cmd+" fails on "+base+": "+run.Reason, "Make "+cmd+" pass on "+base+"."
	case found == seenZero:
		f.Status, f.Fact, f.Fix = Fail, "the test command found 0 tests", "Add tests, or point \"test\" at the command that runs them."
	case found == seenNothing:
		f.Status, f.Fact = Warn, cmd+" passed, but its output does not show that any test ran"
		f.Fix = "Check that " + cmd + " runs tests and prints how many."
	default:
		f.Status, f.Fact, f.Why = OK, cmd+" passed in "+took(run.Took), ""
	}
	out := []Finding{f}
	if run.Tests != "passed" || found == seenZero {
		return out
	}
	slow := Finding{ID: IDSlow, Status: OK, Fact: "the tests take " + took(run.Took), Evidence: []string{file}}
	if run.Took > limit/2 {
		slow.Status, slow.Fact = Warn, fmt.Sprintf("the tests take %s, over half of the %s a check run allows", took(run.Took), took(limit))
		slow.Why, slow.Fix = "A slow test run leaves little time to build and fix within one job.", "Make the tests faster, or split off the slow ones."
	}
	out = append(out, slow)
	if !o.Twice {
		return out
	}
	flaky := Finding{ID: IDFlaky, Status: OK, Fact: "the tests passed twice in a row", Evidence: []string{file}}
	switch again := c.Tests(ctx, src, sha, p); {
	case again.Tests == "passed":
	case again.Tests == "failed":
		flaky.Status, flaky.Fact = Warn, "the tests passed, then failed on a second run: "+again.Reason
		flaky.Why, flaky.Fix = "A flaky test blocks good changes and hides bad ones.", "Find the test that fails only sometimes and make it steady."
	default:
		flaky.Status, flaky.Fact, flaky.Fix = Unknown, "the second test run did not finish", "Run `hexaship doctor --repo --twice` again."
	}
	return append(out, flaky)
}

func took(d time.Duration) string {
	if d < 2*time.Minute {
		return fmt.Sprintf("%ds", int(d.Round(time.Second).Seconds()))
	}
	return fmt.Sprintf("%d minutes", int(d.Round(time.Minute).Minutes()))
}
