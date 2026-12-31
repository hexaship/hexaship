package cli

import (
	"context"
	"flag"
)

func init() {
	register("dismiss", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		said := fs.String("said", "", "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) { return a.dismiss(ctx, jsonOut, *said) }
	}})
}

// dismiss takes a merged job out of the inbox once the person has seen what its watch found.
func (a *App) dismiss(ctx context.Context, jsonOut bool, said string) (int, error) {
	id, err := a.idArg("dismiss")
	if err != nil {
		return 2, err
	}
	by := a.who(said)
	if a.page {
		by = "you, in the dashboard"
	}
	if _, err := a.Eng.Dismiss(ctx, id, by); err != nil {
		return 1, err
	}
	return a.done(jsonOut, id, "Dismissed. Job "+id+" is out of the inbox until something else goes red.", "hexaship inbox")
}
