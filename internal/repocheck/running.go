package repocheck

// A repo check runs the repo's code and an agent in containers, so it is held like a job: one at a time, in one of the job
// slots, within a time limit, and stopped by `hexaship stop --all`.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// The time one check may take. It stays well under the 30 minutes an agent's call is given (package cli), so that what the
// host measured always comes back: the tests get what the other parts leave.
const (
	checkTime = 25 * time.Minute // all of it
	agentTime = 5 * time.Minute  // kept for the agent, at the end
)

// Jobs is the part of the job store a check is held by.
type Jobs interface {
	Halted(ctx context.Context) (bool, error)
	Slot(ctx context.Context, max int) (release func(), err error)
}

var errRunning = errors.New("A repo check is already running on this computer. Wait for it, or stop everything with `hexaship stop --all`.")

// alone takes the one right to run a repo check, across processes. The kernel drops it when the process dies.
func alone() (release func(), err error) {
	if err := os.MkdirAll(core.Home(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(core.Home(), "repocheck.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errRunning
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// untilStopped is ctx, cancelled with core.ErrHalted when everything is stopped. done ends the watching.
func (c Checker) untilStopped(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	every := c.HaltEvery
	if every <= 0 {
		every = time.Second
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if h, err := c.Jobs.Halted(ctx); err == nil && h {
					cancel(core.ErrHalted)
				}
			}
		}
	}()
	return ctx, func() { cancel(nil) }
}

// slot takes one of the job slots, waiting a while for one. why says, in plain words, why none was taken.
func (c Checker) slot(ctx context.Context) (release func(), why string) {
	most := core.ReadSettings().Jobs.MaxRunning
	wait, retry := c.SlotWait, c.SlotRetry
	if wait <= 0 {
		wait = 2 * time.Minute
	}
	if retry <= 0 {
		retry = 2 * time.Second
	}
	over := time.After(wait)
	for first := true; ; first = false {
		release, err := c.Jobs.Slot(ctx, most)
		switch {
		case err == nil:
			return release, ""
		case !errors.Is(err, core.ErrNoSlot):
			return nil, "a job slot could not be taken: " + err.Error()
		case first && c.Progress != nil:
			c.Progress(fmt.Sprintf("Every job slot is taken (jobs.max_running = %d). Waiting for one.", most))
		}
		select {
		case <-time.After(retry):
		case <-over:
			return nil, "every job slot is taken (jobs.max_running)"
		case <-ctx.Done():
			return nil, "there was no time left to wait for a job slot"
		}
	}
}
