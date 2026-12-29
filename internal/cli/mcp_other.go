//go:build !unix

package cli

import "os/exec"

func stopGently(*exec.Cmd) {}
