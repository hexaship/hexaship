package engine

import (
	"context"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// stepEvent says what a job that is checking or merging starts on next. It feeds the job page's running step and the lines
// approve prints. Bookkeeping, no part of a job's story.
const stepEvent = "step"

type stepsKey struct{}

// WithSteps has each step the engine starts under ctx told to fn as it starts.
func WithSteps(ctx context.Context, fn func(text string)) context.Context {
	return context.WithValue(ctx, stepsKey{}, fn)
}

// step is called right before the work it names. text is one of Hexaship's own fixed sentences.
func (e *Engine) step(ctx context.Context, id, text string) {
	_ = e.Store.AddEvent(context.WithoutCancel(ctx), core.Event{JobID: id, At: e.now(), Kind: stepEvent, Text: text})
	if fn, ok := ctx.Value(stepsKey{}).(func(string)); ok {
		fn(text)
	}
}

// Doing is what a job in state is on now and since when, read from its history: the newest step since it came into that
// state, else the state itself. Only steps count: gate messages also say how things went. It is empty when the history does
// not say.
func Doing(state core.State, events []core.Event) (text string, since time.Time) {
	name := string(state)
	for _, ev := range events {
		switch {
		case ev.Kind == "state":
			text, since = "", time.Time{}
			if ev.Text == name || strings.HasPrefix(ev.Text, name+":") {
				text, since = strings.ToUpper(name[:1])+name[1:], ev.At
			}
		case ev.Kind == stepEvent:
			text, since = ev.Text, ev.At
		}
	}
	return text, since
}
