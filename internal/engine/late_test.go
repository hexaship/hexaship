package engine_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

// A box that ran out of time is told as the step and the setting, never as "context deadline exceeded".
func TestAJobOutOfTimeSaysWhichStepAndWhy(t *testing.T) {
	late := &core.TimeoutError{After: 15 * time.Minute}
	ran := func(step string) []string {
		return []string{step + " ran out of time after 15 minutes (box.timeout_minutes)", "`hexaship dashboard`", "config.json"}
	}
	planning := func(err error) func(h *enginetest.H) {
		return func(h *enginetest.H) {
			h.Plan.PlanFn = func(context.Context, *core.Job) (core.Plan, error) { return core.Plan{}, err }
		}
	}
	for name, c := range map[string]struct {
		set  func(h *enginetest.H)
		want []string
	}{
		"planning": {planning(late), ran("Planning")},
		"building": {func(h *enginetest.H) {
			h.Agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) { return core.AgentResult{}, late }
		}, ran("Building")},
		"checking": {func(h *enginetest.H) {
			h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
				return core.GateResult{}, &core.AgentError{Tool: "codex", Err: late}
			}
		}, ran("Checking")},
		"making the box": {planning(&core.TimeoutError{After: 45 * time.Minute, Making: true}), []string{
			"Planning could not start: podman took more than 45 minutes to make the box", "too slow or short of memory",
			"`hexaship doctor --install`"}},
	} {
		h := enginetest.New(t)
		c.set(h)
		j := advance(t, h, start(t, h).ID)
		want(t, j, core.Failed, "")
		for _, part := range append(c.want, "hexaship retry "+j.ID) {
			if !strings.Contains(j.Reason, part) {
				t.Errorf("%s: %q is not in %q", name, part, j.Reason)
			}
		}
		if strings.Contains(j.Reason, "deadline") {
			t.Errorf("%s: %q", name, j.Reason)
		}
	}
}
