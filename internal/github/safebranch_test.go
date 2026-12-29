package github

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSafeBranch(t *testing.T) {
	for _, ok := range []string{"main", "hexaship/add-it-k7mq", "incoming-proof-help", "v1.2/x"} {
		if !safeBranch(ok) {
			t.Errorf("%q should be fine", ok)
		}
	}
	for _, bad := range []string{"../pull/5/head", "a/../b", "a@{1}", "/a", "a/", "a//b", "-x", "x.lock", "x.", ""} {
		if safeBranch(bad) {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestLoginUserReadsHostsFile(t *testing.T) {
	d := t.TempDir()
	if loginUser(d) != "" {
		t.Fatal("no file, no user")
	}
	os.WriteFile(filepath.Join(d, "hosts.yml"), []byte("github.com:\n    users:\n        other[bot]:\n            oauth_token: x\n    user: hexaship-app[bot]\n    oauth_token: x\n"), 0o600)
	if got := loginUser(d); got != "hexaship-app[bot]" {
		t.Fatal(got)
	}
}
