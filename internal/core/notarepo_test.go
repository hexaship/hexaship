package core

import (
	"strings"
	"testing"
)

func TestNotARepoNamesTheSavedCheckout(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	if got := NotARepo(); !strings.Contains(got, "cd ~/code/<repo>") || strings.Contains(got, "setup chose") {
		t.Fatal(got)
	}
	repo := t.TempDir()
	SaveLastRepo(repo)
	if got := NotARepo(); !strings.Contains(got, "`cd "+repo+"`") || !strings.Contains(got, "setup chose") {
		t.Fatal(got)
	}
	SaveLastRepo(repo + "/gone") // a folder that is no more is not named
	if got := NotARepo(); strings.Contains(got, "setup chose") {
		t.Fatal(got)
	}
}
