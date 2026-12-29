package prtext

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
)

func TestSettingsAreSaidOnTop(t *testing.T) {
	if got := WithSettings("body"); got != "body" {
		t.Fatal(got)
	}
	j := core.Job{Findings: []core.Finding{{Step: core.StepSettings, Text: "Read .hexaship.json before your yes: job words."}}}
	body, _ := Body(j, check.Result{}, nil, false)
	body = WithSettings(body, SettingsAdded, SettingsDiffer)
	if !strings.HasPrefix(body, "## Check settings\n\n- "+SettingsAdded+"\n- "+SettingsDiffer+"\n\n") || strings.Contains(body, "job words") {
		t.Fatal(body)
	}
}
