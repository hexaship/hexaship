package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/hexaship/hexaship/internal/cli"
)

func main() {
	// Ctrl-\ and a closed window end things the same way as Ctrl-C, so a terminal made quiet for a secret is put back.
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGQUIT}
	if !signal.Ignored(syscall.SIGHUP) { // under nohup it stays ignored
		signals = append(signals, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	app, err := cli.Wire()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := app.Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
