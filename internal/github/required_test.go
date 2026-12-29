package github

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// The checks on a real pull request as GitHub listed them: two cancelled policy runs a later one superseded, the three required
// checks green, and a preview that is not required, red.
const realRollup = `"statusCheckRollup":[
{"__typename":"CheckRun","name":"policy","status":"COMPLETED","conclusion":"CANCELLED","startedAt":"2026-12-26T19:16:53Z"},
{"__typename":"CheckRun","name":"policy","status":"COMPLETED","conclusion":"CANCELLED","startedAt":"2026-12-26T19:17:47Z"},
{"__typename":"CheckRun","name":"build","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-12-26T19:18:08Z"},
{"__typename":"CheckRun","name":"policy","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-12-26T19:19:15Z"},
{"__typename":"CheckRun","name":"security","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-12-26T19:16:54Z"},
{"__typename":"CheckRun","name":"Workers Builds: getido","status":"COMPLETED","conclusion":"FAILURE","startedAt":"2026-12-26T19:17:14Z"}]}`

const idoProtection = `{"enabled":true,"required_status_checks":{"checks":[{"app_id":15368,"context":"build"},{"app_id":15368,"context":"security"},{"app_id":null,"context":"policy"}],"contexts":["build","security","policy"],"enforcement_level":"everyone"}}`

func withRollup(t *testing.T, rollup string) (log string) {
	t.Helper()
	full := prJSON("abc1234", "OPEN")
	log, pr := fake(t, full[:strings.Index(full, `"statusCheckRollup":`)]+rollup)
	after := pr + ".merged"
	if err := os.WriteFile(after, []byte(prJSON("abc1234", "MERGED")), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AFTER", after)
	appInUse(t)
	return log
}

var personYes = core.RequiredOnly(context.Background())

// The personYes's yes goes by the required checks, each by its latest run; the rest is a note. Approve for me (no mark) still
// waits on any failure.
func TestApproveGoesByTheRequiredChecks(t *testing.T) {
	log := withRollup(t, realRollup)
	t.Setenv("FAKE_BRANCH_PROTECTION", idoProtection)
	pr, err := New().PR(personYes, "o/n", 7)
	if err != nil || !pr.ChecksPassing || pr.ChecksFailed || pr.ChecksNote != "Not required by main, and failed: Workers Builds: getido." {
		t.Fatalf("%v %+v", err, pr)
	}
	if c, err := New().Checks(personYes, "o/n", 7); err != nil || len(c.Failed) != 0 || c.Running != 0 || c.Total != 3 {
		t.Fatalf("%v %+v", err, c)
	}
	if err := New().Merge(personYes, "o/n", 7, "abc1234", "A change"); err != nil || !strings.Contains(logText(log), "pr merge") {
		t.Fatalf("%v\n%s", err, logText(log))
	}

	log = withRollup(t, realRollup)
	t.Setenv("FAKE_BRANCH_PROTECTION", idoProtection)
	if pr, _ := New().PR(context.Background(), "o/n", 7); !pr.ChecksFailed || pr.ChecksNote != "" {
		t.Fatalf("Approve for me: %+v", pr)
	}
	if err := New().Merge(context.Background(), "o/n", 7, "abc1234", "A change"); !errors.Is(err, core.ErrChecksFailed) || strings.Contains(logText(log), "pr merge") {
		t.Fatalf("Approve for me merged past a failure: %v", err)
	}
}

// A required check that is missing, running, cancelled or failed as its latest run still blocks the personYes's yes.
func TestARequiredCheckStillBlocks(t *testing.T) {
	for name, c := range map[string]struct {
		rollup string
		want   error
	}{
		"missing":   {`"statusCheckRollup":[{"__typename":"CheckRun","name":"build","status":"COMPLETED","conclusion":"SUCCESS"},{"__typename":"CheckRun","name":"security","status":"COMPLETED","conclusion":"SUCCESS"}]}`, core.ErrChecksPending},
		"running":   {strings.Replace(realRollup, `"conclusion":"SUCCESS","startedAt":"2026-12-26T19:19:15Z"`, `"status":"IN_PROGRESS","startedAt":"2026-12-26T19:19:15Z"`, 1), core.ErrChecksPending},
		"cancelled": {strings.Replace(realRollup, `"conclusion":"SUCCESS","startedAt":"2026-12-26T19:19:15Z"`, `"conclusion":"CANCELLED","startedAt":"2026-12-26T19:19:15Z"`, 1), core.ErrChecksFailed},
		"failed":    {strings.Replace(realRollup, `"name":"build","status":"COMPLETED","conclusion":"SUCCESS"`, `"name":"build","status":"COMPLETED","conclusion":"FAILURE"`, 1), core.ErrChecksFailed},
		// an older green run does not stand for a newer red one
		"older green, newer red": {strings.Replace(realRollup, `{"__typename":"CheckRun","name":"security","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-12-26T19:16:54Z"}`,
			`{"__typename":"CheckRun","name":"security","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-12-26T19:16:54Z"},{"__typename":"CheckRun","name":"security","status":"COMPLETED","conclusion":"FAILURE","startedAt":"2026-12-26T19:30:00Z"}`, 1), core.ErrChecksFailed},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(c.rollup, `]}`) {
				t.Fatal("bad fixture")
			}
			log := withRollup(t, c.rollup)
			t.Setenv("FAKE_BRANCH_PROTECTION", idoProtection)
			if err := New().Merge(personYes, "o/n", 7, "abc1234", "A change"); !errors.Is(err, c.want) || strings.Contains(logText(log), "pr merge") {
				t.Fatalf("%v, want %v", err, c.want)
			}
		})
	}
}

// When the required list cannot be read, or nothing is required, every check's latest run counts and the note says why;
// a superseded cancelled run never does.
func TestNotKnowingWhatIsRequiredStaysStrict(t *testing.T) {
	log := withRollup(t, realRollup)
	t.Setenv("FAKE_BRANCH_ERR", "Not Found (HTTP 404)")
	pr, err := New().PR(personYes, "o/n", 7)
	if err != nil || !pr.ChecksFailed || !strings.Contains(pr.ChecksNote, "could not read which checks main requires") {
		t.Fatalf("%v %+v", err, pr)
	}
	if err := New().Merge(personYes, "o/n", 7, "abc1234", "A change"); !errors.Is(err, core.ErrChecksFailed) || strings.Contains(logText(log), "pr merge") {
		t.Fatal(err)
	}
	os.Unsetenv("FAKE_BRANCH_ERR")

	withRollup(t, realRollup) // nothing required: the red preview blocks
	if pr, _ := New().PR(personYes, "o/n", 7); !pr.ChecksFailed || pr.ChecksNote != "main requires no checks, so every check's latest run counts." {
		t.Fatalf("%+v", pr)
	}
	noPreview := strings.Replace(realRollup, `,
{"__typename":"CheckRun","name":"Workers Builds: getido","status":"COMPLETED","conclusion":"FAILURE","startedAt":"2026-12-26T19:17:14Z"}`, "", 1)
	withRollup(t, noPreview) // nothing required, and only superseded runs were cancelled: passes
	if pr, _ := New().PR(personYes, "o/n", 7); !pr.ChecksPassing || pr.ChecksFailed {
		t.Fatalf("%+v", pr)
	}
	withRollup(t, noPreview) // the same list for Approve for me: the cancelled runs still count
	if pr, _ := New().PR(context.Background(), "o/n", 7); !pr.ChecksFailed {
		t.Fatalf("%+v", pr)
	}
}

// A ruleset's required checks count as well as branch protection's.
func TestRulesetRequiredChecks(t *testing.T) {
	withRollup(t, realRollup)
	t.Setenv("FAKE_BRANCH_PROTECTION", `{"enabled":true}`)
	t.Setenv("FAKE_RULES", `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"Workers Builds: getido"}]}}]`)
	pr, err := New().PR(personYes, "o/n", 7)
	if err != nil || !pr.ChecksFailed || pr.ChecksNote != "" {
		t.Fatalf("%v %+v", err, pr)
	}
}

func TestLatestRunPerName(t *testing.T) {
	cs := latest([]check{{Name: "a", Conclusion: "CANCELLED", StartedAt: "2026-01-01T00:00:02Z"}, {Context: "b", State: "FAILURE"},
		{Name: "a", Conclusion: "SUCCESS", StartedAt: "2026-01-01T00:00:03Z"}, {Name: "a", Conclusion: "FAILURE", StartedAt: "2026-01-01T00:00:01Z"},
		{Context: "b", State: "SUCCESS"}})
	if len(cs) != 2 || cs[0].Conclusion != "SUCCESS" || cs[1].State != "SUCCESS" {
		t.Fatalf("%+v", cs)
	}
}

// A job of a required name in another workflow is another check: a later green one does not hide a red one.
func TestTheSameNameInTwoWorkflows(t *testing.T) {
	rollup := strings.Replace(realRollup, `{"__typename":"CheckRun","name":"build","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-12-26T19:18:08Z"}`,
		`{"__typename":"CheckRun","name":"build","workflowName":"gates","status":"COMPLETED","conclusion":"FAILURE","startedAt":"2026-12-26T19:18:08Z"},`+
			`{"__typename":"CheckRun","name":"build","workflowName":"nightly","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-12-26T19:40:00Z"}`, 1)
	withRollup(t, rollup)
	t.Setenv("FAKE_BRANCH_PROTECTION", idoProtection)
	if pr, _ := New().PR(personYes, "o/n", 7); !pr.ChecksFailed {
		t.Fatalf("%+v", pr)
	}
}

// A run started again and not begun yet is the newest: the older green one does not pass for it.
func TestAQueuedRerunIsNewest(t *testing.T) {
	cs := latest([]check{{Name: "a", Status: "COMPLETED", Conclusion: "SUCCESS", StartedAt: "2026-01-01T00:00:02Z"}, {Typename: "CheckRun", Name: "a", Status: "QUEUED"},
		{Name: "a", Status: "COMPLETED", Conclusion: "SUCCESS", StartedAt: "2026-01-01T00:00:03Z"}})
	if len(cs) != 1 || cs[0].Status != "QUEUED" {
		t.Fatalf("%+v", cs)
	}
	cs = latest([]check{{Name: "a", Status: "COMPLETED", Conclusion: "CANCELLED", StartedAt: "2026-01-01T00:00:02Z"},
		{Typename: "CheckRun", Name: "a", Status: "QUEUED", StartedAt: "0001-01-01T00:00:00Z"}})
	if len(cs) != 1 || cs[0].Status != "QUEUED" {
		t.Fatalf("zero time: %+v", cs)
	}
}

// Rules that cannot be read keep it strict even when protection reads; a protection switched off requires nothing.
func TestRulesUnreadAndProtectionOff(t *testing.T) {
	withRollup(t, realRollup)
	t.Setenv("FAKE_BRANCH_PROTECTION", idoProtection)
	t.Setenv("FAKE_RULES", "not json")
	if pr, _ := New().PR(personYes, "o/n", 7); !pr.ChecksFailed || !strings.Contains(pr.ChecksNote, "could not read") {
		t.Fatalf("%+v", pr)
	}
	withRollup(t, realRollup)
	t.Setenv("FAKE_RULES", "[]")
	t.Setenv("FAKE_BRANCH_PROTECTION", strings.Replace(idoProtection, `"enabled":true`, `"enabled":false`, 1))
	if pr, _ := New().PR(personYes, "o/n", 7); !pr.ChecksFailed || !strings.Contains(pr.ChecksNote, "requires no checks") {
		t.Fatalf("%+v", pr)
	}
}
