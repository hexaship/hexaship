package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/roadmap"
)

func init() {
	register("plan", command{
		setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
			with, said := fs.String("with", "", ""), fs.String("said", "", "")
			return func(ctx context.Context, a *App, jsonOut bool) (int, error) {
				switch {
				case len(a.pos) == 2 && a.pos[0] == "show":
					d, err := roadmap.Load(a.pos[1])
					if err != nil {
						return 1, err
					}
					a.showPlan(d, jsonOut)
					return 0, nil
				case len(a.pos) == 2 && a.pos[0] == "approve":
					return a.planApprove(ctx, a.pos[1], jsonOut, strings.TrimSpace(*said))
				}
				return a.planNew(ctx, jsonOut, *with)
			}
		},
	})
}

func (a *App) planNew(ctx context.Context, jsonOut bool, with string) (int, error) {
	goal := strings.TrimSpace(strings.Join(a.pos, " "))
	if goal == "" || goal == "show" || goal == "approve" {
		return 2, usageError("Say the goal: hexaship plan \"let people invite their team\". Or: hexaship plan show <id>, hexaship plan approve <id>.")
	}
	gh, ok := a.Eng.GitHub.(roadmap.GitHub)
	pl, ok2 := a.Eng.Planner.(roadmap.Planner)
	if !ok || !ok2 {
		return 1, errors.New("This build cannot make plans.")
	}
	if h, _ := a.Eng.Store.Halted(ctx); h {
		return 1, engine.ErrHalted
	}
	have := a.Eng.Agents.Available(ctx)
	tool := core.PlannerTool(have) // the planner role's, when it is ready
	if with != "" {
		tool = ""
		if slices.Contains(have, with) {
			tool = with
		}
	}
	if tool == "" {
		return 1, errors.New("No coding tool is ready. Run `hexaship doctor`.")
	}
	if !jsonOut {
		fmt.Fprintln(a.Err, "Reading the repo and planning. This can take a few minutes.")
	}
	d, err := roadmap.New(ctx, gh, a.Eng.Work, pl, a.Cwd, goal, tool)
	if err != nil {
		return 1, err
	}
	a.showPlan(d, jsonOut)
	return a.offerPlan(ctx, d, jsonOut)
}

// offerPlan asks for the yes to a plan that was just shown, when there is a person to ask: at a terminal the yes can be
// given right here. Otherwise it writes nothing, and `plan approve` is the way.
func (a *App) offerPlan(ctx context.Context, d *roadmap.Draft, jsonOut bool) (int, error) {
	if jsonOut || !a.atTerminal() || a.agentInside() || d.Done() {
		return 0, nil
	}
	fmt.Fprint(a.Err, "Create these on GitHub? Type yes: ")
	typed, ok := a.readYes()
	if !ok {
		fmt.Fprintf(a.Out, "Nothing was created. To create them later: hexaship plan approve %s\n", d.ID)
		return 0, nil
	}
	return a.publish(ctx, d.ID, false, typed)
}

func (a *App) planApprove(ctx context.Context, id string, jsonOut bool, said string) (int, error) {
	if a.agentInside() {
		return 1, errors.New("Saying yes to a plan is for a person. This command is running inside a Hexaship agent, so it was refused.")
	}
	d, err := roadmap.Load(id)
	if err != nil {
		return 1, err
	}
	if !a.atTerminal() && said == "" {
		return 1, fmt.Errorf("Only the person can say yes. Show them the plan (hexaship plan show %s) and ask. If they say yes, run: hexaship plan approve %s --said \"their words\" (their own words, not yours).", d.ID, d.ID)
	}
	// At a terminal the plan is always shown and asked about, whatever --said says.
	if a.atTerminal() && !d.Done() {
		shown := *a
		if jsonOut {
			shown.Out = a.Err
		}
		shown.showPlan(d, false)
		fmt.Fprint(a.Err, "Create these on GitHub? Type yes: ")
		typed, ok := a.readYes()
		if !ok {
			return 1, errors.New("Nothing was created. Run `hexaship plan approve " + d.ID + "` again when you are ready.")
		}
		if said == "" {
			said = typed
		}
	}
	return a.publish(ctx, d.ID, jsonOut, said)
}

func (a *App) publish(ctx context.Context, id string, jsonOut bool, said string) (int, error) {
	gh, ok := a.Eng.GitHub.(roadmap.GitHub)
	if !ok {
		return 1, errors.New("This build cannot make plans.")
	}
	if h, _ := a.Eng.Store.Halted(ctx); h {
		return 1, engine.ErrHalted
	}
	d, notes, err := roadmap.Publish(ctx, gh, id, said)
	if err != nil {
		if d != nil && len(d.Numbers) > 0 {
			return 1, fmt.Errorf("%w\nSome of the plan is on GitHub. Run `hexaship plan approve %s` to finish; nothing is made twice.", err, id)
		}
		return 1, err
	}
	if jsonOut {
		a.printJSON(map[string]any{"id": d.ID, "repo": d.Remote, "numbers": d.Numbers, "notes": notes, "next": "hexaship build --ticket <number>"})
		return 0, nil
	}
	for _, n := range notes {
		fmt.Fprintln(a.Out, n)
	}
	fmt.Fprintf(a.Out, "On GitHub, in %s:\n", d.Remote)
	first := 0
	for i, m := range d.Milestones {
		fmt.Fprintf(a.Out, "  milestone %d  %s\n", d.Numbers[fmt.Sprint(i+1)], m.Title)
		for k, t := range m.Tickets {
			n := d.Numbers[fmt.Sprintf("%d.%d", i+1, k+1)]
			if first == 0 {
				first = n
			}
			fmt.Fprintf(a.Out, "    #%d  %s\n", n, t.Title)
		}
	}
	fmt.Fprintf(a.Out, "Next: hexaship build \"#%d\"\n", first)
	return 0, nil
}

func (a *App) approveCommand(d *roadmap.Draft) string {
	next := fmt.Sprintf(`hexaship plan approve %s`, d.ID)
	if !a.atTerminal() {
		next += ` --said "their words"`
	}
	return next
}

func (a *App) planJSON(d *roadmap.Draft) map[string]any {
	return map[string]any{"id": d.ID, "repo": d.Remote, "private": d.Private, "goal": d.Goal,
		"milestones": d.Milestones, "on_github": d.Done(), "next": a.approveCommand(d)}
}

// showPlan prints every word that would go to GitHub.
func (a *App) showPlan(d *roadmap.Draft, jsonOut bool) {
	next := a.approveCommand(d)
	if jsonOut {
		a.printJSON(a.planJSON(d))
		return
	}
	who := "private repo"
	if !d.Private {
		who = "PUBLIC repo: anyone can read these"
	}
	state := "Nothing is on GitHub yet."
	switch {
	case d.Done():
		state = "It is on GitHub."
	case len(d.Numbers) > 0:
		state = "Part of it is on GitHub."
	}
	fmt.Fprintf(a.Out, "Plan %s for %s (%s). %s\nGoal: %s\n", d.ID, d.Remote, who, state, d.Goal)
	indent := func(s, by string) string { return by + strings.ReplaceAll(s, "\n", "\n"+by) }
	for i, m := range d.Milestones {
		fmt.Fprintf(a.Out, "\nMilestone %d: %s\n%s\n", i+1, m.Title, indent(m.Summary, "  "))
		for k, t := range m.Tickets {
			fmt.Fprintf(a.Out, "\n  %d.%d  %s\n%s\n", i+1, k+1, t.Title, indent(roadmap.Body(t), "       "))
		}
	}
	m, t := d.Counts()
	fmt.Fprintf(a.Out, "\n%d milestone(s), %d issue(s).\n", m, t)
	if !d.Done() {
		fmt.Fprintf(a.Out, "To create them: %s\n", next)
	}
}
