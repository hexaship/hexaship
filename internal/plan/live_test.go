package plan

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/agent"
	"github.com/hexaship/hexaship/internal/core"
)

// Real checks call. Run with HEXASHIP_LIVE=1.
func TestLiveChecks(t *testing.T) {
	if os.Getenv("HEXASHIP_LIVE") != "1" {
		t.Skip("set HEXASHIP_LIVE=1")
	}
	if token := os.Getenv("HEXASHIP_CLAUDE_TOKEN_FILE"); token == "" {
		t.Skip("claude needs a token from `claude setup-token`: set HEXASHIP_CLAUDE_TOKEN_FILE")
	} else {
		t.Setenv("HEXASHIP_HOME", t.TempDir())
		f, err := os.Open(token)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := agent.SaveClaudeToken(f); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	out, err := New(agent.New()).Checks(ctx, &core.Job{Request: "A page with a text box and an Add button. Added texts show in a list, newest first. Empty text is not added. Text longer than 200 characters is refused."})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s", out)
}
