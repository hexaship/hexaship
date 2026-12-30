package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Role is one part of a job: which tool does it, on which model.
type Role struct {
	Tool string `json:"tool"` // "claude" or "codex"; the reviewer may also be "none": the builder reviews its own work, on its own tool and model
	// Model is a model's name, or for Claude "sonnet" or "opus": the newest of that kind Claude Code knows, so a newer model is
	// used as soon as Claude Code has it. Empty is the tool's own default. The receipt names the model each run really used.
	Model string `json:"model"`
	// Soul is the role's standing instructions (souls.go); nil is the role's default.
	Soul *Soul `json:"soul,omitempty"`
}

// Roles is who plans, who builds and who reviews, chosen in `hexaship setup`, `hexaship settings roles` or the dashboard.
type Roles struct {
	Planner  Role `json:"planner"`
	Builder  Role `json:"builder"`
	Reviewer Role `json:"reviewer"`
}

// The two Claude models that follow Claude Code's newest, offered beside the pinned ones.
const (
	LatestSonnet = "sonnet"
	LatestOpus   = "opus"
)

// The pinned defaults: a model changes only when a Hexaship release changes these, never by itself.
const (
	DefaultSonnet = "claude-sonnet-5-5"
	DefaultOpus   = "claude-opus-5-5"
)

// DefaultRoles is the choice before anyone made one, with Claude alone: building on Sonnet 5.5 and reviewing on Opus 5.5,
// so a second, stronger model checks the work. With Codex there too, RolesFor makes it the reviewer.
func DefaultRoles() Roles {
	return Roles{Planner: Role{Tool: "claude", Model: DefaultSonnet}, Builder: Role{Tool: "claude", Model: DefaultSonnet},
		Reviewer: Role{Tool: "claude", Model: DefaultOpus}}
}

// Check says what is wrong with the roles, nil when they are fine.
func (r Roles) Check() error {
	for _, c := range []struct {
		name string
		role Role
	}{{"planner", r.Planner}, {"builder", r.Builder}, {"reviewer", r.Reviewer}} {
		switch t := c.role.Tool; {
		case c.name == "reviewer" && t == "none":
			if c.role.Model != "" {
				return errors.New("roles.reviewer is none, so it has no model")
			}
			continue
		case t != "claude" && t != "codex":
			if c.name == "reviewer" {
				return fmt.Errorf("roles.reviewer.tool is %q, it must be claude, codex or none", t)
			}
			return fmt.Errorf("roles.%s.tool is %q, it must be claude or codex", c.name, t)
		}
		if !modelName.MatchString(c.role.Model) {
			return fmt.Errorf("roles.%s.model is not a model name: use letters, numbers and . _ : / [ ] -", c.name)
		}
		if c.role.Tool == "codex" && isLatest(c.role.Model) {
			return fmt.Errorf("roles.%s.model is %q, which only Claude has; leave it empty for Codex's own default", c.name, c.role.Model)
		}
	}
	return r.checkSouls()
}

func isLatest(model string) bool { return model == LatestSonnet || model == LatestOpus }

// Same says the two roles run the same tool on the same model: a review by it is the builder checking its own work.
func (r Role) Same(o Role) bool { return r.Tool == o.Tool && r.model() == o.model() }

// model is the model as the tool will run it: Claude with no model runs the pinned Sonnet.
func (r Role) model() string {
	if r.Tool == "claude" && r.Model == "" {
		return DefaultSonnet
	}
	return r.Model
}

// Label names the role for a person: "Claude, latest Opus".
func (r Role) Label() string {
	if r.Tool == "none" || r.Tool == "" {
		return "the builder itself"
	}
	return ToolName(r.Tool) + ", " + ModelLabel(r.Tool, r.Model)
}

// ToolName is the tool's name as people write it.
func ToolName(tool string) string {
	switch tool {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	}
	return tool
}

// ModelLabel names a model setting for a person.
func ModelLabel(tool, model string) string {
	switch {
	case model == DefaultSonnet || tool == "claude" && model == "":
		return "Sonnet 5.5"
	case model == DefaultOpus:
		return "Opus 5.5"
	case model == LatestSonnet:
		return "latest Sonnet"
	case model == LatestOpus:
		return "latest Opus"
	case model == "":
		return ToolName(tool) + "'s own default model"
	}
	return model
}

// Choice is one model a picker offers.
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ModelChoices is what a picker offers for the tool, before any model someone typed.
func ModelChoices(tool string) []Choice {
	if tool == "claude" {
		return []Choice{{DefaultSonnet, "Sonnet 5.5"}, {DefaultOpus, "Opus 5.5"},
			{LatestSonnet, "Latest Sonnet (whatever Claude Code has as newest)"}, {LatestOpus, "Latest Opus (whatever Claude Code has as newest)"}}
	}
	return []Choice{{"", "Codex's own default model"}}
}

// RolesFrom says who does what from the settings: the roles saved, else the older choice of agents and models as it ran
// before roles existed, else the defaults. saved is false when nobody chose.
func (s Settings) RolesFrom() (r Roles, saved bool) {
	if s.Roles != nil {
		return *s.Roles, true
	}
	if s.Agents.Builder == "" {
		r = DefaultRoles()
		if m := s.Models.Claude; m != "" { // a model set in settings is the one to use: the pinned ones are for when none is
			r.Planner.Model, r.Builder.Model, r.Reviewer.Model = m, m, m
		}
		return r, false
	}
	model := func(tool string) string {
		switch tool {
		case "claude":
			return s.Models.Claude
		case "codex":
			return s.Models.Codex
		}
		return ""
	}
	b := Role{Tool: s.Agents.Builder, Model: model(s.Agents.Builder)}
	// An older choice with no reviewer named meant the other tool, if there is one: the engine fills that in.
	return Roles{Planner: b, Builder: b, Reviewer: Role{Tool: s.Agents.Reviewer, Model: model(s.Agents.Reviewer)}}, true
}

// RolesFor is RolesFrom with the tools that are there taken into account: when nobody chose and Claude and Codex both are,
// the other tool reviews, as it did before there were roles.
func (s Settings) RolesFor(have []string) (r Roles, saved bool) {
	r, saved = s.RolesFrom()
	if !saved && slices.Contains(have, "claude") && slices.Contains(have, "codex") {
		r.Reviewer = Role{Tool: "codex", Model: s.Models.Codex}
	}
	return r, saved
}

// ModelFor is the model a role runs on when the job gave it this tool: the role's own when the tools match, else the tool's
// model from the older settings, else the tool's default.
func (s Settings) ModelFor(role Role, tool string) string {
	if role.Tool == tool {
		return role.Model
	}
	switch tool {
	case "claude":
		return s.Models.Claude
	case "codex":
		return s.Models.Codex
	}
	return ""
}

// SaveRoles writes who plans, builds and reviews, and keeps every other setting. The older agents key is written to match,
// so a Hexaship from before roles keeps the nearest choice. Nothing is written unless the roles are good.
func SaveRoles(r Roles) error {
	if err := r.Check(); err != nil {
		return err
	}
	release, err := LockSettings()
	if err != nil {
		return err
	}
	defer release()
	path := filepath.Join(Home(), "config.json")
	all := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("could not read %s", path)
	case json.Unmarshal(b, &all) != nil || all == nil:
		return fmt.Errorf("%s is not a JSON object; fix it first, so nothing in it is lost", path)
	}
	for k := range all { // JSON keys are read whatever their case, so every spelling goes
		if strings.EqualFold(k, "roles") || strings.EqualFold(k, "agents") {
			delete(all, k)
		}
	}
	// The older key cannot say "the same tool on another model": empty, its "the other tool if there is one", is the nearest
	// that still has a second look. "none" only when no reviewer was chosen.
	old := AgentChoice{Builder: r.Builder.Tool, Reviewer: r.Reviewer.Tool}
	if old.Reviewer == old.Builder {
		old.Reviewer = ""
	}
	if all["roles"], err = json.Marshal(r); err != nil {
		return errors.New("could not write the settings")
	}
	if all["agents"], err = json.Marshal(old); err != nil {
		return errors.New("could not write the settings")
	}
	return writeConfig(all)
}

// writeConfig replaces config.json with all, readable by the person alone. The caller holds the settings lock.
func writeConfig(all map[string]json.RawMessage) error {
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return errors.New("could not write the settings")
	}
	tmp, err := os.CreateTemp(Home(), "config.json.*")
	if err != nil {
		return errors.New("could not write the settings")
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(append(out, '\n'))
	if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), filepath.Join(Home(), "config.json")) != nil {
		return errors.New("could not write the settings")
	}
	return nil
}

// RoleModel is the model for a run of role ("planner", "builder" or "reviewer") on tool, from the settings as they are now.
func RoleModel(role, tool string) string {
	s := ReadSettings()
	r, _ := s.RolesFrom()
	pick := map[string]Role{"planner": r.Planner, "builder": r.Builder, "reviewer": r.Reviewer}[role]
	if role == "reviewer" && pick.Tool == "none" { // the builder reviews its own work: on its own model too
		pick = r.Builder
	}
	return s.ModelFor(pick, tool)
}

// Uses says some role runs on tool.
func (r Roles) Uses(tool string) bool {
	return r.Planner.Tool == tool || r.Builder.Tool == tool || r.Reviewer.Tool == tool
}

// PlannerTool is the tool that plans outside a job (a goal, a repo's check settings): the planner role's when it is ready,
// else claude when it is, else the first ready one. Empty when none is.
func PlannerTool(have []string) string {
	r, _ := ReadSettings().RolesFrom()
	pick := ""
	for _, t := range have {
		switch {
		case t == r.Planner.Tool:
			return t
		case pick == "" || t == "claude":
			pick = t
		}
	}
	return pick
}

// IsAlias says a Claude model setting is a short name Claude Code resolves (sonnet, opus, haiku, sonnet[1m] ...), not a
// model's full name: the receipt must not show it bare.
func IsAlias(model string) bool { return model != "" && !strings.HasPrefix(model, "claude-") }
