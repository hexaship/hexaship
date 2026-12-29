package cli

import "testing"

func TestOneLineStripsWhatCouldRedrawTheScreen(t *testing.T) {
	got := oneLine("a\x1b[2J\x1b[1;32mb\x1b]0;title\x07\nRecommendation:\rapprove\u202e\x00")
	if got != "ab Recommendation: approve" {
		t.Fatalf("%q", got)
	}
}
