package cli

import (
	"context"
	"flag"
)

// command is one a feature adds from its own file, so features do not edit the same switch. Its help is in help.go.
type command struct {
	// setup adds the command's own flags and returns what runs after they are read. The words that are not flags are in a.pos.
	setup func(fs *flag.FlagSet) func(ctx context.Context, a *App, jsonOut bool) (int, error)
}

// commands is filled by register from init functions.
var commands = map[string]command{}

func register(name string, c command) { commands[name] = c }
