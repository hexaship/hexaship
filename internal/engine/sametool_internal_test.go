package engine

import "testing"

// The receipt says so when one agent reviewed its own work.
func TestSameTool(t *testing.T) {
	for _, c := range []struct {
		b, r string
		want bool
	}{
		{"claude (opus)", "claude (opus)", true},
		{"codex (its own default model)", "codex (its own default model)", true},
		{"claude (opus)", "codex (its own default model)", false},
		{"not known: no builder run was recorded", "not known", false},
		{"", "", false},
	} {
		if got := sameTool(c.b, c.r); got != c.want {
			t.Errorf("%q %q: %v", c.b, c.r, got)
		}
	}
}
