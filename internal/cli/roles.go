package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/models"
)

// chooseRoles asks for the tool, the model and the instructions of each role in turn, starting from cur, and returns the
// roles chosen.
func (a *App) chooseRoles(ctx context.Context, cur core.Roles) (core.Roles, error) {
	out := cur
	for _, role := range []struct {
		name, question string
		to             *core.Role
		none           bool
	}{
		{"planner", "Who plans each job (reads the repo and writes the plan)?", &out.Planner, false},
		{"builder", "Who builds (writes the change)?", &out.Builder, false},
		{"reviewer", "Who reviews the change before you see it?", &out.Reviewer, true},
	} {
		r, err := a.chooseRole(ctx, role.question, *role.to, role.none)
		if err != nil {
			return cur, err
		}
		if r.Tool != "none" {
			soul, err := a.chooseSoul(ctx, role.name, r.SoulOf(role.name))
			if err != nil {
				return cur, err
			}
			r.Soul = &soul
		}
		*role.to = r
	}
	return out, nil
}

// modelList is what the model picker offers for tool: read live when it can be, else the kept choices.
func (a *App) modelList(ctx context.Context, tool string) models.List {
	if a.Models == nil {
		return models.List{Choices: core.ModelChoices(tool)}
	}
	if models.Stale(tool) {
		fmt.Fprintln(a.Err, "  Reading the list of "+core.ToolName(tool)+" models (up to a minute the first time)...")
	}
	return a.Models(ctx, tool, false)
}

// chooseRole asks for one role's tool, then its model.
func (a *App) chooseRole(ctx context.Context, question string, cur core.Role, none bool) (core.Role, error) {
	tools := []string{"claude", "codex"}
	opts := []option{{"claude", "Claude"}, {"codex", "Codex"}}
	if none {
		tools = append(tools, "none")
		opts = append(opts, option{"none", "The builder reviews its own work (same tool and model; Approve for me never merges it)"})
	}
	def := max(slices.Index(tools, cur.Tool), 0)
	i, err := a.pick(ctx, question, opts, def)
	if err != nil {
		return cur, err
	}
	tool := tools[i]
	if tool == "none" {
		return core.Role{Tool: "none"}, nil
	}
	list := a.modelList(ctx, tool)
	if list.Why != "" {
		a.marked(amber, "Note: "+list.Why+".")
	}
	var values []string
	opts = nil
	for _, c := range list.Choices {
		values = append(values, c.Value)
		opts = append(opts, option{c.Value, c.Label})
	}
	if cur.Tool == tool && !slices.Contains(values, cur.Model) {
		values = append(values, cur.Model)
		opts = append(opts, option{"", "Keep " + core.ModelLabel(tool, cur.Model)})
	}
	opts = append(opts, option{"other", "Another model: type its name"})
	def = 0
	if cur.Tool == tool {
		def = slices.Index(values, cur.Model)
	}
	i, err = a.pick(ctx, "Which "+core.ToolName(tool)+" model?", opts, max(def, 0))
	if err != nil {
		return cur, err
	}
	keep := cur.Soul
	if i < len(values) {
		return core.Role{Tool: tool, Model: values[i], Soul: keep}, nil
	}
	for range 3 {
		name, err := a.ask(ctx, "Model name, as "+core.ToolName(tool)+" writes it: ")
		if err != nil {
			return cur, err
		}
		r := core.Role{Tool: tool, Model: strings.TrimSpace(name)}
		check := core.Roles{Planner: r, Builder: r, Reviewer: r}
		err = check.Check()
		if r.Model != "" && err == nil {
			r.Soul = keep
			return r, nil
		}
		if r.Model == "" {
			err = errors.New("type a model name")
		}
		a.marked(amber, "Not that one: "+err.Error()+".")
	}
	return cur, errors.New("No model chosen.")
}

// chooseSoul asks how the role should work: one of the ready-made instructions, the ones it has, or the person's own.
func (a *App) chooseSoul(ctx context.Context, role string, cur core.Soul) (core.Soul, error) {
	souls := core.PresetSouls(role)
	if !slices.Contains(souls, cur) {
		souls = append(souls, cur)
	}
	var opts []option
	for _, s := range souls {
		label := s.Name
		if s.Text != "" {
			label += ": " + s.Text
		}
		opts = append(opts, option{s.Name, label})
	}
	opts = append(opts, option{"own", "Write your own: a name and a few lines"})
	i, err := a.pick(ctx, "How should the "+role+" work? This is sent with every one of its prompts.", opts, max(slices.Index(souls, cur), 0))
	if err != nil {
		return cur, err
	}
	if i < len(souls) {
		return souls[i], nil
	}
	for range 3 {
		name, err := a.ask(ctx, "Name, shown on the receipt: ")
		if err != nil {
			return cur, err
		}
		text, err := a.ask(ctx, fmt.Sprintf("Instructions, one line, up to %d characters: ", core.SoulTextMax))
		if err != nil {
			return cur, err
		}
		s := core.Soul{Name: strings.TrimSpace(name), Text: strings.TrimSpace(text)}
		if err := s.Check(role); err != nil {
			a.marked(amber, "Not that one: "+err.Error()+".")
			continue
		}
		return s, nil
	}
	return cur, errors.New("No instructions chosen.")
}
