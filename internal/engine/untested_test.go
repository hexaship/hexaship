package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
	"github.com/hexaship/hexaship/internal/risk"
)

const untestedRules = `{"not_tested":{"the wall tests":["/internal/box"]}}`

// A change to paths the check box cannot test is never a clean pass: it says so to the person, at high risk.
func TestUntestablePathsAreNamedNotTested(t *testing.T) {
	for name, c := range map[string]struct {
		rules string
		files []string
		want  string
	}{
		"touched":    {untestedRules, []string{"internal/box/box.go"}, "NOT TESTED: the wall tests"},
		"elsewhere":  {untestedRules, []string{"app.go"}, ""},
		"unreadable": {`{"nonsense":1}`, []string{"app.go"}, "cannot be read"},
	} {
		h := enginetest.New(t)
		h.Eng.Untested = risk.UntestedBy
		h.Work.Files, h.Work.Rules = c.files, c.rules
		h.GH.Files = c.files
		j := advance(t, h, start(t, h).ID)
		if j.Need == core.NeedPush { // rules that cannot be read may name the pipeline
			j = allowPush(t, h, j)
		}
		want(t, j, core.NeedsYou, core.NeedApproval)
		named := len(j.Findings) > 0 && j.Findings[0].Step == core.StepNotTested
		if c.want == "" {
			if named || strings.Contains(j.Reason, "NOT TESTED") {
				t.Errorf("%s: %q %v", name, j.Reason, j.Findings)
			}
			continue
		}
		if !named || !strings.Contains(j.Reason, c.want) || j.Plan.Risk != "high" {
			t.Errorf("%s: %q risk %q %v", name, j.Reason, j.Plan.Risk, j.Findings)
		}
	}
}

// Main may lose its test command after planning; the check must not pass on the build alone.
func TestNoWayToTestIsCheckedAgainBeforeTheGate(t *testing.T) {
	h := enginetest.New(t)
	h.Work.Profile = `{"build":"make","start":"","test":"make test"}`
	h.Agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) {
		h.Work.Profile = `{"build":"make","start":"","test":""}`
		return core.AgentResult{SessionID: "s"}, nil
	}
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if h.Gate.RunCount() != 0 || !strings.Contains(j.Reason, "no test command") {
		t.Errorf("gate ran %d times: %q", h.Gate.RunCount(), j.Reason)
	}
}

// What was not tested stays in the reason after a stop and a resume, is on the pull request with a high risk, and is not handed
// to the builder to fix.
func TestNotTestedSurvivesStopResumeAndRetry(t *testing.T) {
	h := enginetest.New(t)
	h.Eng.Untested = risk.UntestedBy
	h.Work.Files, h.Work.Rules = []string{"internal/box/box.go"}, untestedRules
	h.GH.Files = h.Work.Files
	h.GH.Head = sha
	gateWithResult(h, sha, nil)
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if !strings.Contains(h.GH.Body, "**NOT TESTED**: the wall tests") || !strings.Contains(h.GH.Body, "High risk.") {
		t.Errorf("pull request:\n%s", h.GH.Body)
	}
	said := j.Reason
	if _, err := h.Eng.Stop(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	j, err := h.Eng.Resume(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	want(t, j, core.NeedsYou, core.NeedApproval)
	if j.Reason != said || !strings.Contains(j.Reason, "NOT TESTED: the wall tests") {
		t.Errorf("after resume: %q, before: %q", j.Reason, said)
	}
	if _, err := h.Eng.Retry(ctx, j.ID, "use blue"); err != nil {
		t.Fatal(err)
	}
	evs, _ := h.Store.Events(ctx, j.ID)
	told := ""
	for _, ev := range evs {
		if ev.Kind == "retry" {
			told = ev.Text
		}
	}
	if !strings.Contains(told, "use blue") || strings.Contains(told, "wall tests") {
		t.Errorf("the builder is told: %q", told)
	}
}
