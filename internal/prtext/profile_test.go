package prtext

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/receipt"
)

// The pull request's receipt names each role's instructions, as the terminal's does.
func TestReceiptNamesProfiles(t *testing.T) {
	r := receipt.Receipt{Builder: "claude (claude-sonnet-5-5)", BuilderProfile: "Small steps",
		Reviewer: "claude (claude-opus-5-5)", ReviewerProfile: "Strict"}
	got := WithReceipt("Body\n\n## Risk\n\nLow.\n", r)
	for _, want := range []string{"Small steps", "Strict", "claude-sonnet-5-5", "claude-opus-5-5"} {
		if !strings.Contains(got, want) {
			t.Fatalf("pull request receipt lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(WithReceipt("Body\n\n## Risk\n\nLow.\n", receipt.Receipt{Builder: "claude", Reviewer: "codex"}), "profile") {
		t.Fatal("a receipt from before profiles names one")
	}
}
