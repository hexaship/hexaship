package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A soul has a name the receipt can show and a short plain text; anything else is refused with the field named.
func TestSoulCheck(t *testing.T) {
	ok := []Soul{{"Small diffs", "Keep it small.\nMatch the style."}, {"No extra instructions", ""}, {strings.Repeat("n", SoulNameMax), strings.Repeat("t", SoulTextMax)}}
	for _, s := range ok {
		if err := s.Check("builder"); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	bad := map[string]Soul{
		"needs a name":      {"", "x"},
		"longer than 40":    {strings.Repeat("n", SoulNameMax+1), ""},
		"spaces":            {" Pad", ""},
		"longer than 600":   {"N", strings.Repeat("t", SoulTextMax+1)},
		"line break":        {"a\nb", ""},
		"control character": {"N", "bell\a"},
		"not plain text":    {"N", "\xff"},
	}
	for want, s := range bad {
		if err := s.Check("builder"); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "roles.builder.soul") {
			t.Errorf("%+v: %v, want %q", s, err, want)
		}
	}
	none := Roles{Planner: Role{Tool: "claude"}, Builder: Role{Tool: "claude"}, Reviewer: Role{Tool: "none", Soul: &Soul{"X", ""}}}
	if err := none.Check(); err == nil || !strings.Contains(err.Error(), "no soul") {
		t.Fatal(err)
	}
}

// Each role has a default; a saved soul goes into config.json with the roles and comes back; the prompt line carries it, and
// one with no text adds nothing.
func TestSouls(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	for _, role := range []string{"planner", "builder", "reviewer"} {
		if d := DefaultSoul(role); d.Name == "" || d.Text == "" || d != PresetSouls(role)[0] || RoleSoul(role) != d {
			t.Fatalf("%s: %+v", role, d)
		}
	}
	r := DefaultRoles()
	r.Reviewer.Soul = &Soul{"Security first", "Look at secrets."}
	if err := SaveRoles(r); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(Home(), "config.json"))
	if !strings.Contains(string(b), `"name": "Security first"`) {
		t.Fatalf("%s", b)
	}
	if got := RoleSoul("reviewer"); got.Name != "Security first" || RoleSoul("builder") != DefaultSoul("builder") {
		t.Fatalf("%+v", got)
	}
	if p := SoulPrompt("reviewer", RoleSoul("reviewer")); !strings.Contains(p, "standing instructions for the reviewer (Security first)") ||
		!strings.Contains(p, "Look at secrets.") || !strings.Contains(p, "never the rules above") {
		t.Fatal(p)
	}
	if p := SoulPrompt("builder", Soul{"No extra instructions", " "}); p != "" {
		t.Fatal(p)
	}
	// The default soul and no soul are the same choice; another soul is not.
	def := DefaultSoul("builder")
	a, b2 := DefaultRoles(), DefaultRoles()
	b2.Builder.Soul = &def
	if !a.Equal(b2) {
		t.Fatal("default soul and none differ")
	}
	b2.Builder.Soul = &Soul{"Tests first", "x"}
	if a.Equal(b2) {
		t.Fatal("another soul is the same")
	}
}

// "none" as the reviewer is the builder reviewing its own work: on the builder's model, not the tool's default.
func TestReviewerNoneRunsOnBuilderModel(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	r := Roles{Planner: Role{Tool: "claude", Model: DefaultSonnet}, Builder: Role{Tool: "claude", Model: "claude-opus-5-6"}, Reviewer: Role{Tool: "none"}}
	if err := SaveRoles(r); err != nil {
		t.Fatal(err)
	}
	if m := RoleModel("reviewer", "claude"); m != "claude-opus-5-6" {
		t.Fatalf("reviewer none runs on %q", m)
	}
	if l := r.Reviewer.Label(); !strings.Contains(l, "builder") {
		t.Fatal(l)
	}
}

// A bad soul in config.json costs only itself: the tools, models and other souls stay, and the reason is said.
func TestBadSoulDropsOnlyItself(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	cfg := `{"roles":{"planner":{"tool":"claude","model":"opus","soul":{"name":"Thorough","text":"Read widely."}},` +
		`"builder":{"tool":"codex","model":"","soul":{"name":"Too long","text":"` + strings.Repeat("t", SoulTextMax+1) + `"}},` +
		`"reviewer":{"tool":"claude","model":"claude-opus-5-5"}}}`
	if err := os.WriteFile(filepath.Join(Home(), "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r, saved := ReadSettings().RolesFrom()
	if !saved || r.Builder.Tool != "codex" || r.Builder.Soul != nil || r.Planner.Model != "opus" || r.Planner.SoulOf("planner").Name != "Thorough" {
		t.Fatalf("%+v", r)
	}
	if err := CheckSettings(); err == nil || !strings.Contains(err.Error(), "roles.builder.soul.text") {
		t.Fatal(err)
	}
}
