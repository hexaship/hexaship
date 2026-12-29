package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/hexaship/hexaship/internal/core"
)

// DefaultSpawn starts `hexaship run-job <id>` detached from this terminal, logging to Home/logs/<id>.log.
func DefaultSpawn(id string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Join(core.Home(), "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, id+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	c := exec.Command(self, "run-job", id)
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}
