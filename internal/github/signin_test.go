package github

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// With the App, a token in the environment can be an app's own, which may not ask who it is: said in plain words.
func TestSignInWithAnAppsOwnToken(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	fake := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho 'gh: Resource not accessible by integration (HTTP 403)' >&2; exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := ghBin
	ghBin = fake
	t.Cleanup(func() { ghBin = old })
	if err := SaveLoginChoice(LoginApp); err != nil {
		t.Fatal(err)
	}
	err := SignIn(context.Background())
	var ge *core.GitHubAccessError
	if !errors.As(err, &ge) || !strings.Contains(ge.Why, "app's own token") {
		t.Fatalf("app: %v", err)
	}
	// With the person's own login the token is not used, so this is not the answer.
	if err := SaveLoginChoice(LoginOwn); err != nil {
		t.Fatal(err)
	}
	if err := SignIn(context.Background()); err == nil || strings.Contains(err.Error(), "app's own token") {
		t.Fatalf("own: %v", err)
	}
}
