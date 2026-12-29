package incoming_test

import (
	"os"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// Incoming pull requests are tested by the same rule as a job: main's .hexaship.json, else this computer's, never theirs.
func TestWatchUsesTheSettingsOfThisComputerWhileMainHasNone(t *testing.T) {
	r := newRig(t)
	r.src.ch.Profile = nil
	r.open(1, "ann")
	r.once()
	if v := r.verdict(1); r.tester.calls != 0 || v.Passed || !strings.Contains(strings.Join(v.Problems, " "), "none is saved on this computer") {
		t.Fatalf("%+v", v)
	}

	// Saved since: the same version is tested now, though nothing moved on GitHub.
	path, err := core.SaveLocalProfile("o/n", []byte(`{"test":"mine"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.src.ch.Files = []string{"a.go", ".hexaship.json"} // and the pull request brings its own
	r.once()
	v := r.verdict(1)
	if r.tester.calls != 1 || r.tester.profiles[0].Test != "mine" || !v.Passed || v.Recommend() != "yours" {
		t.Fatalf("%d %+v %+v", r.tester.calls, r.tester.profiles, v)
	}
	r.once()
	if r.tester.calls != 1 {
		t.Fatal("tested again with nothing changed")
	}
	os.WriteFile(path, []byte(`{"test":"stricter"}`), 0o600)
	r.once()
	if r.tester.calls != 2 || r.tester.profiles[1].Test != "stricter" {
		t.Fatalf("%d %+v", r.tester.calls, r.tester.profiles)
	}

	// Main has one: it is used, and this computer's file no longer matters.
	r.src.ch.Profile, r.gh.tip = []byte(`{"test":"main"}`), sha(101)
	r.once()
	os.WriteFile(path, []byte(`{"test":"true"}`), 0o600)
	r.once()
	if r.tester.calls != 3 || r.tester.profiles[2].Test != "main" {
		t.Fatalf("%d %+v", r.tester.calls, r.tester.profiles)
	}
}
