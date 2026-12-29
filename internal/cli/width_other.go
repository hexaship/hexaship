//go:build !linux && !darwin

package cli

import "os"

func terminalColumns(*os.File) int { return 0 }
