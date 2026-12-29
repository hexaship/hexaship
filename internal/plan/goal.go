package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// Milestone and Ticket are one goal cut into work, before any of it is on GitHub.
type Milestone struct {
	Title   string   `json:"title"`
	Summary string   `json:"summary"`
	Tickets []Ticket `json:"tickets"`
}

type Ticket struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	DoneWhen string `json:"done_when"`
}

const (
	maxMilestones = 5
	maxTickets    = 30
	maxTitle      = 120
	maxText       = 3000
)

const goalSchema = `{"type":"object","additionalProperties":false,"required":["milestones"],"properties":{
"milestones":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["title","summary","tickets"],"properties":{
"title":{"type":"string"},
"summary":{"type":"string"},
"tickets":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["title","body","done_when"],"properties":{
"title":{"type":"string"},"body":{"type":"string"},"done_when":{"type":"string"}}}}}}}}}`

const goalPrompt = `You are cutting a goal into work before anyone builds it. Read the repository in the current folder (do not change anything), then answer with JSON only.

Write plain language a non-engineer can follow. Never include passwords, keys or personal data from the repo.
- milestones: 1 to 5, in the order they should happen. Use one when the goal is small.
- title: short. summary: one or two sentences on what is true once the milestone is done.
- tickets: the work of that milestone, in order, at most 30 tickets in all. Each is one change that can be built, checked and merged on its own, and leaves the app working.
- ticket title: short, says what changes. body: two to five sentences with what the builder needs to know. done_when: one sentence a person can check by using the app.
- Only what the goal needs and the repo does not already do. No tickets for meetings, research or "clean up".

The goal:
`

// Goal asks a read-only agent to cut goal into milestones and tickets. dir is a clean export of the base branch.
func (p *Planner) Goal(ctx context.Context, t, dir, goal string) ([]Milestone, error) {
	var out []Milestone
	err := p.ask(ctx, core.AgentRequest{Tool: tool(t), Dir: dir, Prompt: goalPrompt + goal + "\n", Schema: json.RawMessage(goalSchema)},
		func(raw json.RawMessage) (err error) { out, err = validateGoal(raw); return })
	return out, err
}

func validateGoal(raw json.RawMessage) ([]Milestone, error) {
	var v struct {
		Milestones []Milestone `json:"milestones"`
	}
	if len(raw) == 0 {
		return nil, errors.New("no JSON found")
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("not valid JSON for the milestones: %w", err)
	}
	if len(v.Milestones) == 0 || len(v.Milestones) > maxMilestones {
		return nil, fmt.Errorf("give 1 to %d milestones", maxMilestones)
	}
	total := 0
	text := func(what, s string, max int) error {
		if strings.TrimSpace(s) == "" || len(s) > max {
			return fmt.Errorf("every %s must have 1 to %d characters", what, max)
		}
		return nil
	}
	for _, m := range v.Milestones {
		if err := errors.Join(text("milestone title", m.Title, maxTitle), text("milestone summary", m.Summary, 800)); err != nil {
			return nil, err
		}
		if len(m.Tickets) == 0 {
			return nil, errors.New("every milestone needs at least one ticket")
		}
		for _, t := range m.Tickets {
			if err := errors.Join(text("ticket title", t.Title, maxTitle), text("ticket body", t.Body, maxText), text("done_when", t.DoneWhen, 800)); err != nil {
				return nil, err
			}
			total++
		}
	}
	if total > maxTickets {
		return nil, fmt.Errorf("at most %d tickets in all", maxTickets)
	}
	return v.Milestones, CheckTitles(v.Milestones)
}

// CheckTitles refuses empty titles and titles GitHub or a re-run would take for one and the same.
func CheckTitles(ms []Milestone) error {
	key := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	seen := map[string]bool{}
	for _, m := range ms {
		k := key(m.Title)
		if k == "" || seen[k] {
			return errors.New("milestone titles must be there and differ")
		}
		seen[k] = true
		titles := map[string]bool{}
		for _, t := range m.Tickets {
			k := key(t.Title)
			if k == "" || titles[k] {
				return errors.New("ticket titles in one milestone must be there and differ")
			}
			titles[k] = true
		}
	}
	return nil
}
