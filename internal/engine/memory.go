package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/memory"
)

// memoryEvent tells the person once per job that a notes file was kept from the agents, and why.
const memoryEvent = "memory"

// mostLearned is how many findings of one send-back become lines in the notes.
const mostLearned = 3

func (e *Engine) notesPlace(j *core.Job) memory.Place {
	return memory.Locate(core.ReadSettings().Memory, j.Remote, j.RepoDir)
}

// notes reads the notes for a job as they go into a prompt, and tells the person, once per job, about a file kept out.
// The notes are read from Home or the person's checkout, never from the change.
func (e *Engine) notes(ctx context.Context, j *core.Job) string {
	text, problems := memory.Prompt(e.notesPlace(j))
	e.saidNotUsed(ctx, j, problems)
	return text
}

// reviewNotes is notes for the reviewer: only what a person wrote, no learned line (memory.ReviewPrompt).
func (e *Engine) reviewNotes(ctx context.Context, j *core.Job) string {
	text, problems := memory.ReviewPrompt(e.notesPlace(j))
	e.saidNotUsed(ctx, j, problems)
	return text
}

func (e *Engine) saidNotUsed(ctx context.Context, j *core.Job, problems []memory.Problem) {
	for _, p := range problems {
		said := fmt.Sprintf("Notes not used: %s %s.", p.Path, p.Text)
		if !slices.ContainsFunc(e.events(ctx, j.ID), func(ev core.Event) bool { return ev.Kind == memoryEvent && ev.Text == said }) {
			e.note(ctx, j.ID, memoryEvent, said)
		}
	}
}

// learn adds a line to the notes after an outcome. A line that is not kept is said in the job's history; nothing else stops.
func (e *Engine) learn(ctx context.Context, j *core.Job, kind, text string, person bool) {
	if err := memory.Learn(e.notesPlace(j), kind, j.ID, text, person, e.now()); err != nil {
		e.note(ctx, j.ID, memoryEvent, "A note was not kept: "+err.Error()+".")
	}
}

// learnRejected keeps a rejection in the project's notes. Not in the person's: a reason can be passed on by an agent (MCP), and
// only words known to be the person's own (a retry note with them) say what the person prefers.
func (e *Engine) learnRejected(ctx context.Context, j *core.Job, why string) {
	what := j.Plan.Title
	if what == "" {
		what = j.Request
	}
	what = `"` + shortLine(what, 80) + `"` // plain quotes: escaping would hide a key from the check
	if why = strings.TrimSpace(why); why == "" {
		e.learn(ctx, j, memory.Rejected, what+", no reason given", false)
		return
	}
	e.learn(ctx, j, memory.Rejected, what+": "+why, false)
}

// learnRetry keeps a retry note; for the person's notes only when it is their own words.
func (e *Engine) learnRetry(ctx context.Context, j *core.Job, note string, person bool) {
	kind := memory.RetryNote
	if !person {
		kind = memory.AgentNote // so the agents reading it later can tell it is not the person's word
	}
	e.learn(ctx, j, kind, note, person)
}

func shortLine(s string, most int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > most {
		s = string(r[:most]) + "..."
	}
	return s
}

// learnSentBack keeps what the builder was sent back with: the reviewer's findings in its own words, and for checks only the
// gate's fixed words for what failed. A check's findings carry the output of the change's own code, so their text is never
// kept.
func (e *Engine) learnSentBack(ctx context.Context, j *core.Job, findings []core.Finding, failed []string) {
	var lines []string
	for _, f := range findings {
		if f.Step != "review" || f.Text == "" {
			continue
		}
		text := "review: " + f.Text
		if f.File != "" {
			text += " (" + f.File + ")"
		}
		lines = append(lines, text)
	}
	for _, what := range failed {
		lines = append(lines, "test: "+what)
	}
	for _, text := range lines[:min(len(lines), mostLearned)] {
		e.learn(ctx, j, memory.SentBack, text, false)
	}
}

// learnRepoRule keeps which description lines a required check failed on, so the next job writes them right first time. Only the
// check's name and the keys the repo's rules know: never the check's own text, which a change's code can print.
func (e *Engine) learnRepoRule(ctx context.Context, j *core.Job, text string) {
	e.learn(ctx, j, memory.RepoRule, shortLine(text, 240), false)
}
