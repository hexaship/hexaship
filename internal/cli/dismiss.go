package cli

import (
	"context"
	"errors"
	"flag"

	"github.com/hexaship/hexaship/internal/incoming"
)

func init() {
	register("dismiss", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) { return a.dismiss(ctx, jsonOut) }
	}})
}

// personHere refuses anything but the person at a terminal or the dashboard's own button: not an agent inside Hexaship, not an
// agent's shell, not words passed on with --said. what is what it was asked to do.
func (a *App) personHere(what string) (by string, err error) {
	switch {
	case a.agentInside():
		return "", errors.New(what + " is for a person. This command is running inside a Hexaship agent, so it was refused.")
	case a.page:
		return "you, in the dashboard", nil
	case !a.atTerminal():
		return "", errors.New(what + " is for a person, at a terminal or in the dashboard. It was refused here: no terminal, or an agent's shell.")
	}
	return incoming.TypedCall, nil
}

// dismiss takes a merged job out of the inbox once the person has seen what its watch found. Only the person: an agent
// could otherwise quiet a red main.
func (a *App) dismiss(ctx context.Context, jsonOut bool) (int, error) {
	id, err := a.idArg("dismiss")
	if err != nil {
		return 2, err
	}
	by, err := a.personHere("Dismissing what a watch found")
	if err != nil {
		return 1, err
	}
	if _, err := a.Eng.Dismiss(ctx, id, by); err != nil {
		return 1, err
	}
	return a.done(jsonOut, id, "Dismissed. Job "+id+" is out of the inbox until something else goes red.", "hexaship inbox")
}
