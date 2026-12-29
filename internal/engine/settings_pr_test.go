package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

// A pull request whose copy is not what it was checked with is said so, stays the person's, and the builder is not asked
// to mend it.
func TestADifferingCopyIsSaidAndStaysThePersons(t *testing.T) {
	h := enginetest.New(t)
	local := `{"test":"make test"}`
	if _, err := core.SaveLocalProfile("acme/app", []byte(local)); err != nil {
		t.Fatal(err)
	}
	h.Work.Profile = "" // main has none
	h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
		h.Work.Copy = `{"test":"true"}` // the version that was checked holds a looser one
		return core.GateResult{Passed: true, Head: "head1ab", PR: 7, PRURL: "u"}, nil
	}
	j, err := h.Eng.Start(context.Background(), "/repo", "add it", 0, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if j, err = h.Eng.Advance(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	if j.Need != core.NeedApproval || !strings.Contains(j.Reason, "Read .hexaship.json before your yes:") ||
		len(j.Findings) != 1 || j.Findings[0].Step != core.StepSettings {
		t.Fatalf("%s %+v", j.Reason, j.Findings)
	}
	if len(h.Check.Profiles) != 1 || h.Check.Profiles[0].Test != "make test" {
		t.Fatalf("checked with %+v", h.Check.Profiles)
	}
	if len(h.Work.Puts) != 1 || string(h.Work.Puts[0]) != local || string(h.Gate.Runs[0].Settings) != local {
		t.Fatalf("puts %q", h.Work.Puts)
	}
	n := len(h.Agents.Requests())
	if _, err := h.Eng.Retry(context.Background(), j.ID, "try again"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Eng.Advance(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.Agents.Requests()[n:] {
		if strings.Contains(r.Prompt, "before your yes") {
			t.Fatal("the builder was sent it: " + r.Prompt)
		}
	}
}

// With the file on main nothing changes: nothing is written into the job, and this computer's file is ignored.
func TestMainsSettingsWin(t *testing.T) {
	h := enginetest.New(t)
	if _, err := core.SaveLocalProfile("acme/app", []byte(`{"test":"true"}`)); err != nil {
		t.Fatal(err)
	}
	j, err := h.Eng.Start(context.Background(), "/repo", "add it", 0, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if j, err = h.Eng.Advance(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	if j.Need != core.NeedApproval || len(j.Findings) != 0 || len(h.Work.Puts) != 0 || h.Gate.Runs[0].Settings != nil ||
		h.Check.Profiles[0].Test != "make test" {
		t.Fatalf("%s %+v %+v", j.Reason, h.Work.Puts, h.Check.Profiles)
	}
}

func TestSettingsOnThisComputerThatCannotBeReadStopTheJob(t *testing.T) {
	h := enginetest.New(t)
	h.Work.Profile = ""
	path, err := core.SaveLocalProfile("acme/app", []byte(`{`))
	if err != nil {
		t.Fatal(err)
	}
	j, err := h.Eng.Start(context.Background(), "/repo", "add it", 0, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if j, err = h.Eng.Advance(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	if j.Need != core.NeedHelp || !strings.Contains(j.Reason, path) || !strings.Contains(j.Reason, "hexaship resume "+j.ID) || len(h.Agents.Requests()) != 0 {
		t.Fatal(j.Reason)
	}
}
