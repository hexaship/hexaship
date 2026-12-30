package engine

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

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

// The receipt says plainly how the reviewer stands to the builder, and Approve for me counts only a second look.
func TestReviewedBy(t *testing.T) {
	for _, c := range []struct {
		b, r, says  string
		independent bool
	}{
		{"claude (claude-sonnet-5-6)", "claude (claude-opus-5-6)", " (the same tool as the builder, on a different model)", true},
		{"claude (claude-sonnet-5-6)", "claude (claude-sonnet-5-6)", " (the same tool and model as the builder: it reviewed its own work)", false},
		{"claude (claude-sonnet-5-6)", "codex (its own default model)", "", true},
		{"not known: no builder run was recorded", "claude (claude-opus-5-6)", "", false},
		{"claude (claude-sonnet-5-6)", "", "", false},
	} {
		if got := reviewedBy(c.b, c.r); got != c.says {
			t.Errorf("%q %q: %q", c.b, c.r, got)
		}
		if got := independent(c.b, c.r); got != c.independent {
			t.Errorf("%q %q: independent %v", c.b, c.r, got)
		}
	}
}

// The builder's instructions ("soul") from the settings go at the end of its first prompt; none with no text adds nothing.
func TestBuilderPromptCarriesTheBuildersSoul(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	j := &core.Job{Request: "add it", Plan: core.Plan{Title: "Add it", Steps: []string{"do it"}}}
	if p := builderPrompt(j, "", false); !strings.HasSuffix(strings.TrimSpace(p), core.DefaultSoul("builder").Text) || !strings.Contains(p, "(Small diffs)") {
		t.Fatal(p)
	}
	r := core.DefaultRoles()
	r.Builder.Soul = &core.Soul{Name: "No extra instructions"}
	if err := core.SaveRoles(r); err != nil {
		t.Fatal(err)
	}
	if p := builderPrompt(j, "", false); strings.Contains(p, "standing instructions") {
		t.Fatal(p)
	}
}
