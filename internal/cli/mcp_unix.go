//go:build unix

package cli

import (
	"os/exec"
	"syscall"
)

// stopGently puts the command in its own process group and, when its call is cut off, asks the whole group to stop (SIGTERM),
// so hexaship can finish or undo what it started (gh, git, a box) instead of leaving it running. WaitDelay is the hard backstop.
func stopGently(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}
