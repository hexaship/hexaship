//go:build !linux && !darwin

package cli

import (
	"context"
	"errors"
	"os"
)

// isTerminal is only known on Linux and macOS. Elsewhere we never assume a person is typing.
func isTerminal(*os.File) bool { return false }

func hideInput(*os.File) (func(), error) {
	return nil, errors.New("typing cannot be hidden on this system")
}

func readHidden(context.Context, *os.File) (string, error) {
	return "", errors.New("typing cannot be hidden on this system")
}

func flushInput(*os.File) {}

func readKey(context.Context, *os.File) ([]byte, error) { return nil, errors.New("no terminal") }
