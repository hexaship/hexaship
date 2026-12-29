package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/work"
)

// checkLimit is how long one of doctor's checks may take. Each has its own, so a hung one cannot fail the next.
var checkLimit = 60 * time.Second

// The checks init and setup read the result of.
const (
	containersCheck = "containers"
	codingTools     = "coding tools"
)

// probe is one check of doctor. run gives what to show when it passes; fix says what to do when it does not.
type probe struct {
	name string
	run  func(context.Context) (detail string, err error)
	fix  func(err error) string
}

// toolFinder is the part of agent.Runner doctor needs.
type toolFinder interface {
	Probe(ctx context.Context) (ready, slow []string)
}

func checks(agents toolFinder) []probe {
	say := func(fix string) func(error) string { return func(error) string { return fix } }
	list := []probe{
		{"git", func(ctx context.Context) (string, error) { return "", work.GitUsable(ctx) }, say("Install git 2.41 or newer.")},
		// Asked the way Hexaship uses the sign-in, not with `gh auth status`: that tries every account gh knows, and
		// one of those can hang or fail while the login in use works.
		{"GitHub sign-in", func(ctx context.Context) (string, error) { return "", github.SignIn(ctx) },
			func(err error) string {
				s := err.Error()
				return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "."
			}},
		{containersCheck, func(ctx context.Context) (string, error) { return "", box.Ready(ctx) },
			func(err error) string {
				if box.OnMac() {
					return err.Error() // on macOS the error names the machine step to take
				}
				if errors.Is(err, box.ErrNoImage) { // podman is there; only the image is not
					return "The box image is not here yet. Run `hexaship doctor --install` once to get it."
				}
				return "Install podman, then run `hexaship doctor --install` once to get the image."
			}},
	}
	if err := core.CheckSettings(); err != nil { // only listed when wrong: the defaults are in use meanwhile
		list = append(list, probe{"settings", func(context.Context) (string, error) { return "", err },
			say("Fix ~/.hexaship/config.json (" + err.Error() + "); defaults are used for what is wrong.")})
	}
	return append(list, probe{codingTools, func(ctx context.Context) (string, error) {
		ready, slow := agents.Probe(ctx)
		switch {
		case len(ready) > 0:
			return strings.Join(ready, ", "), nil
		case len(slow) > 0:
			return "", fmt.Errorf("%s --version: %w", strings.Join(slow, ", "), context.DeadlineExceeded)
		}
		return "", errors.New("")
	}, say("Install and sign in to Claude Code or Codex.")})
}

// doctor runs the checks at the same time: none needs another, and together they take as long as the slowest.
func doctor(list []probe) []Tool {
	out := make([]Tool, len(list))
	var wg sync.WaitGroup
	for i, p := range list {
		wg.Go(func() { out[i] = p.check() })
	}
	wg.Wait()
	return out
}

// look runs doctor's checks and asks what the GitHub login can do here, also at the same time.
func (a *App) look(ctx context.Context) (tools []Tool, hub RepoState) {
	var wg sync.WaitGroup
	if a.GitHubStatus != nil {
		wg.Go(func() { hub = a.GitHubStatus(ctx) })
	}
	if a.Doctor != nil {
		tools = a.Doctor()
	}
	wg.Wait()
	return tools, hub
}

// readyTools is the coding tools doctor found ready. They are not asked again: a second, slower answer would contradict the
// first. With no such line in doctor, the agents are asked.
func (a *App) readyTools(ctx context.Context, tools []Tool) ([]string, error) {
	const none = "No coding tool is ready, so there is nothing to propose a profile with. Run `hexaship doctor`."
	for _, t := range tools {
		switch {
		case t.Name != codingTools:
		case t.OK:
			return strings.Split(t.Detail, ", "), nil
		case t.TimedOut:
			return nil, errors.New("Your coding tool did not answer in time, so no profile was proposed. Run `hexaship init` again.")
		default:
			return nil, errors.New(none)
		}
	}
	if have := a.Eng.Agents.Available(ctx); len(have) > 0 {
		return have, nil
	}
	return nil, errors.New(none)
}

// check runs one probe under its own limit. A probe that runs out of time was not checked, which is not "missing".
func (p probe) check() Tool {
	ctx, cancel := context.WithTimeout(context.Background(), checkLimit)
	defer cancel()
	type result struct {
		detail string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		detail, err := p.run(ctx)
		if err != nil && ctx.Err() != nil {
			err = errors.Join(ctx.Err(), err) // what failed after the limit failed because of it
		}
		done <- result{detail, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done(): // even if something it started will not let go
		r.err = ctx.Err()
	}
	switch {
	case r.err == nil:
		return Tool{Name: p.name, OK: true, Detail: r.detail}
	case errors.Is(r.err, context.DeadlineExceeded):
		return Tool{Name: p.name, TimedOut: true, Detail: "timed out",
			Fix: "No answer in time, so this was not checked. It may well be there: run `hexaship doctor` again."}
	}
	return Tool{Name: p.name, Detail: r.err.Error(), Fix: p.fix(r.err)}
}

// bounded gives the GitHub line a limit of its own too.
func bounded(status func(context.Context) RepoState) func(context.Context) RepoState {
	return func(ctx context.Context) RepoState {
		ctx, cancel := context.WithTimeout(ctx, checkLimit)
		defer cancel()
		s := status(ctx)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return RepoState{Message: "timed out asking GitHub what your login can do here. Run `hexaship doctor` again.", Next: "hexaship doctor"}
		}
		return s
	}
}
