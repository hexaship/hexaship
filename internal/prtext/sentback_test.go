package prtext

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/receipt"
)

func TestSentBackOnThePullRequest(t *testing.T) {
	for name, why := range map[string][]string{
		"sent-back-0": nil,
		"sent-back-1": {"tests failed"},
		"sent-back-3": {"tests failed", "tests failed", "review asked for changes"},
	} {
		r := receipt.Receipt{Head: head, Checks: []receipt.Check{{Name: "the repo's own tests", Status: "passed"}},
			Builder: "claude (its own default model)", Reviewer: "codex (its own default model)", Review: "passed", SentBack: why}
		body := WithReceipt("## Risk\n\nLow risk.\n", r)
		golden(t, name, body)
		if len(why) == 0 && (strings.Contains(body, "Sent back") || strings.Contains(r.Text(), "Sent back")) {
			t.Errorf("says something about no send-backs:\n%s", body)
		}
		if l := r.SentBackLine(); l != "" && !strings.Contains(r.Text(), "  - "+l+"\n") {
			t.Errorf("show lacks %q:\n%s", l, r.Text())
		}
	}
}
