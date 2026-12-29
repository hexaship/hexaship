package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/relay"
)

// codex stays behind the host relay: its login stays on this computer, the box gets a placeholder and the relay adds the access
// token to each model call. codex's own automation token (CODEX_ACCESS_TOKEN) is for ChatGPT Business and Enterprise workspaces
// only, and an API key (CODEX_API_KEY, for codex exec) is billed as API use, not to the ChatGPT plan: the person's choice, later.
// Hexaship never renews or changes the login: codex on this computer does that.

func codexDir() string {
	if v := os.Getenv("CODEX_HOME"); v != "" {
		return v
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".codex")
}

// ErrCodexAPIKey is what codexLogin says when codex is signed in with an API key.
var ErrCodexAPIKey = errors.New("codex is signed in with an API key, which Hexaship does not use")

// CodexSignedIn says whether codex on this computer is signed in with a ChatGPT account, the one login Hexaship uses. The
// error wraps core.ErrNotSignedIn, and also ErrCodexAPIKey for an API key. No token leaves this function.
func CodexSignedIn() error {
	_, err := codexLogin()
	return err
}

func notSignedIn(err error) error {
	return fmt.Errorf("%w: no codex login found (%v); sign in with codex on this computer", core.ErrNotSignedIn, err)
}

// codexLogin returns the person's access token, for the relay on this computer only. The refresh token is never read out.
func codexLogin() (relay.Login, error) {
	var none relay.Login
	b, err := os.ReadFile(filepath.Join(codexDir(), "auth.json"))
	if err != nil {
		return none, notSignedIn(err)
	}
	var a struct {
		Tokens *struct {
			Access  string `json:"access_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
	}
	if json.Unmarshal(b, &a) != nil {
		return none, notSignedIn(fmt.Errorf("unreadable auth.json"))
	}
	if a.Tokens == nil { // only the ChatGPT sign-in is relayed
		return none, fmt.Errorf("%w: %w; sign in with your ChatGPT account instead (codex login)", core.ErrNotSignedIn, ErrCodexAPIKey)
	}
	return relay.Login{Token: a.Tokens.Access, Account: a.Tokens.Account}, nil
}
