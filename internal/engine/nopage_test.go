package engine_test

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

// A repo with no web page gets no browser checks: they could only come out as not tested.
func TestNoWebPageNoBrowserChecks(t *testing.T) {
	h := enginetest.New(t)
	h.Work.Profile = `{"build":"make","start":"","test":"make test"}`
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if h.Plan.ChecksCalls != 0 || h.Plan.PlanCalls != 1 {
		t.Errorf("planner: %d plan and %d check calls", h.Plan.PlanCalls, h.Plan.ChecksCalls)
	}
}

func TestNoWebPageAndNoTestsCannotStart(t *testing.T) {
	h := enginetest.New(t)
	h.Work.Profile = `{"build":"make","start":"","test":""}`
	j := advance(t, h, start(t, h).ID)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if !strings.Contains(j.Reason, "no test command") || h.Plan.PlanCalls+h.Plan.ChecksCalls != 0 {
		t.Errorf("%q, %d planner calls", j.Reason, h.Plan.PlanCalls)
	}
}
