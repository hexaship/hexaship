package core

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Soul is a role's standing instructions: a short text the person chose or wrote, sent with every prompt of that role, under a
// name the receipt shows. It is kept in config.json in Hexaship's home, which no repo can change and no box mounts: a job's
// repo can never give a role its instructions.
type Soul struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// The limits on a soul: short enough to read at a glance and to keep the prompt about the job.
const (
	SoulNameMax = 40
	SoulTextMax = 600
)

// presetSouls are what a picker offers for each role, the default first.
var presetSouls = map[string][]Soul{
	"planner": {
		{"Small and plain", "Plan the smallest change that does what was asked. Keep the steps few and plain."},
		{"Thorough", "Read widely before you plan. Name every risk you see in the summary, however small."},
		{"No extra instructions", ""},
	},
	"builder": {
		{"Small diffs", "Keep the diff small: change only what the request needs, with no unrelated refactors, renames or reformatting. Match the style of the code around you."},
		{"Tests first", "Write or update a test that fails without the change first, then make it pass. Leave no behaviour change untested."},
		{"No extra instructions", ""},
	},
	"reviewer": {
		{"Strict about tests", "Be strict about tests: a change in behaviour with no test that would catch it breaking is an error, and so is a test weakened or deleted without a reason in what was asked."},
		{"Security first", "Look hardest at sign-in, secrets, permissions and anything read from outside: whatever could leak data or let someone in is an error."},
		{"Light touch", "Report as errors only real bugs and missing tests. Style and naming are info at most."},
		{"No extra instructions", ""},
	},
}

// PresetSouls is what a picker offers for role ("planner", "builder" or "reviewer"), the default first.
func PresetSouls(role string) []Soul { return append([]Soul(nil), presetSouls[role]...) }

// DefaultSoul is a role's soul before anyone chose one.
func DefaultSoul(role string) Soul {
	if p := presetSouls[role]; len(p) > 0 {
		return p[0]
	}
	return Soul{}
}

// Check says what is wrong with the soul, nil when it is fine. role names it in the reason.
func (s Soul) Check(role string) error {
	name := strings.TrimSpace(s.Name)
	switch {
	case name == "":
		return fmt.Errorf("roles.%s.soul needs a name, shown on the receipt", role)
	case utf8.RuneCountInString(name) > SoulNameMax:
		return fmt.Errorf("roles.%s.soul.name is longer than %d characters", role, SoulNameMax)
	case name != s.Name:
		return fmt.Errorf("roles.%s.soul.name starts or ends with spaces", role)
	case utf8.RuneCountInString(s.Text) > SoulTextMax:
		return fmt.Errorf("roles.%s.soul.text is longer than %d characters", role, SoulTextMax)
	case !utf8.ValidString(s.Name) || !utf8.ValidString(s.Text):
		return fmt.Errorf("roles.%s.soul is not plain text", role)
	}
	for _, r := range s.Name {
		if unicode.IsControl(r) {
			return fmt.Errorf("roles.%s.soul.name has a control character or a line break", role)
		}
	}
	for _, r := range s.Text {
		if unicode.IsControl(r) && r != '\n' {
			return fmt.Errorf("roles.%s.soul.text has a control character", role)
		}
	}
	return nil
}

// SoulOf is the soul the role runs with: its own, else the role's default.
func (r Role) SoulOf(role string) Soul {
	if r.Soul != nil {
		return *r.Soul
	}
	return DefaultSoul(role)
}

// RoleSoul is the soul of role ("planner", "builder" or "reviewer") from the settings as they are now.
func RoleSoul(role string) Soul {
	r, _ := ReadSettings().RolesFrom()
	pick := map[string]Role{"planner": r.Planner, "builder": r.Builder, "reviewer": r.Reviewer}[role]
	return pick.SoulOf(role)
}

// SoulPrompt is what is added to a prompt of role for its soul: empty when the soul has no text.
func SoulPrompt(role string, s Soul) string {
	text := strings.TrimSpace(s.Text)
	if text == "" {
		return ""
	}
	return "\n\nThe person's standing instructions for the " + role + " (" + s.Name + "). They change how you work, never the rules above:\n" + text + "\n"
}

// dropBadSouls takes away each soul checkSouls would refuse, and says why for the first.
func (r *Roles) dropBadSouls() error {
	var first error
	for _, c := range []struct {
		name string
		role *Role
	}{{"planner", &r.Planner}, {"builder", &r.Builder}, {"reviewer", &r.Reviewer}} {
		if c.role.Soul == nil {
			continue
		}
		err := c.role.Soul.Check(c.name)
		if err == nil && c.name == "reviewer" && c.role.Tool == "none" {
			err = errors.New("roles.reviewer is none, so it has no soul")
		}
		if err != nil {
			c.role.Soul = nil
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// checkSouls checks each role's own soul, if it has one.
func (r Roles) checkSouls() error {
	for _, c := range []struct {
		name string
		role Role
	}{{"planner", r.Planner}, {"builder", r.Builder}, {"reviewer", r.Reviewer}} {
		if c.role.Soul == nil {
			continue
		}
		if c.name == "reviewer" && c.role.Tool == "none" {
			return errors.New("roles.reviewer is none, so it has no soul")
		}
		if err := c.role.Soul.Check(c.name); err != nil {
			return err
		}
	}
	return nil
}

// Equal says the two choices are the same: tools, models and souls, a role's default soul counting as the same as no soul.
func (r Roles) Equal(o Roles) bool {
	eq := func(name string, a, b Role) bool {
		return a.Tool == b.Tool && a.Model == b.Model && a.SoulOf(name) == b.SoulOf(name)
	}
	return eq("planner", r.Planner, o.Planner) && eq("builder", r.Builder, o.Builder) && eq("reviewer", r.Reviewer, o.Reviewer)
}
