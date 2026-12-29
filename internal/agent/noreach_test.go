package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// Builders and reviewers never get the tools that act in other services through the person's AI account.
func TestNoToolsThatReachThroughTheAIAccount(t *testing.T) {
	codex, err := codexArgs(core.AgentRequest{Resume: "s"}, "", "/o")
	if err != nil {
		t.Fatal(err)
	}
	readOnly, err := codexArgs(core.AgentRequest{ReadOnly: true}, "", "/o")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{codex, readOnly} {
		if s := strings.Join(args, " "); !strings.Contains(s, `--disable apps --disable plugins --disable remote_plugin -c web_search="disabled"`) {
			t.Errorf("codex: %s", s)
		}
	}
	for _, args := range [][]string{claudeArgs(core.AgentRequest{}, ""), claudeArgs(core.AgentRequest{ReadOnly: true}, "")} {
		for _, want := range claudeNoReach {
			if !slices.Contains(args, want) {
				t.Errorf("claude lacks %s: %v", want, args)
			}
		}
	}
}
