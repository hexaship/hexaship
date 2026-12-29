//go:build !linux && !darwin

package cli

import (
	"context"
	"io"
	"os"
)

func captureToken(context.Context, string, *os.File, io.Writer) (string, error) {
	return "", errCannotCapture
}
