package cli

import (
	"context"
	"errors"
	"flag"

	"github.com/hexaship/hexaship/internal/mcp"
)

func init() {
	register("mcp", command{setup: func(*flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		return func(ctx context.Context, a *App, _ bool) (int, error) { return a.serveMCP(ctx) }
	}})
}

// serveMCP answers MCP on stdin and stdout. Each tool runs this same program as a separate command, with no terminal, so it is
// held to every rule the command line holds an agent to.
func (a *App) serveMCP(ctx context.Context) (int, error) {
	run, err := a.childRunner()
	if err != nil {
		return 1, err
	}
	s := &mcp.Server{Run: run, Version: a.Version}
	if err := s.Serve(ctx, a.In, a.Out); err != nil && !errors.Is(err, context.Canceled) {
		return 1, err
	}
	return 0, nil
}
