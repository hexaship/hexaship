package prtext

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
)

// What was not tested is listed with the checks, however many other findings there are.
func TestNotTestedIsListedWithTheChecks(t *testing.T) {
	j := core.Job{Findings: []core.Finding{{Step: core.StepNotTested, Text: "Not tested: the wall tests"}}}
	body, _ := Body(j, check.Result{Tests: "passed"}, nil, false)
	if !strings.Contains(body, "- Passed: the repo's own tests\n- **NOT TESTED**: the wall tests\n") || strings.Contains(body, "Not tested: the wall") {
		t.Error(body)
	}
}

// A browser check that was left out is said on the pull request, and its text can do nothing there.
func TestLeftOutBrowserChecksAreListed(t *testing.T) {
	body, _ := Body(core.Job{}, check.Result{Tests: "passed"}, nil, false, "the list: @sam it could fail.")
	if !strings.Contains(body, "## Not checked / worth knowing\n\n- Browser check not run: the list: @\u200bsam it could fail.\n") {
		t.Error(body)
	}
	body, removed := Body(core.Job{}, check.Result{}, nil, false, "key: ghp_abcdefghijklmnop.")
	if !removed || strings.Contains(body, "ghp_abc") {
		t.Error(body)
	}
}
