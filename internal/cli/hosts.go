package cli

// `hexaship allow-host`: the hosts a person lets one repo's builds download from, besides the package registries. The
// rules about which may be allowed are in package box; where the answer is kept, in core.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
)

func init() {
	register("allow-host", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		remove, job, said := fs.Bool("remove", false, ""), fs.String("job", "", ""), fs.String("said", "", "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) {
			return a.allowHost(ctx, jsonOut, *remove, *job, *said)
		}
	}})
}

const allowHostHow = "Write: hexaship allow-host, hexaship allow-host <host>, or hexaship allow-host --remove <host>."

// checkHostAddresses looks the host up. Tests replace it.
var checkHostAddresses = box.CheckHostAddresses

// hostsRepo is the repo a command is about: the job's, or that of the folder.
func (a *App) hostsRepo(ctx context.Context, job string) (string, error) {
	if job != "" {
		j, err := a.Eng.Store.Job(ctx, job)
		if err != nil {
			return "", err
		}
		return j.Remote, nil
	}
	_, remote, ok := originOf(ctx, a.Cwd)
	if !ok {
		return "", usageError("This folder is not a repo with a GitHub origin. Run this in your repo's folder.")
	}
	return remote, nil
}

func (a *App) allowHost(ctx context.Context, jsonOut, remove bool, job, said string) (int, error) {
	if len(a.pos) > 1 || remove && len(a.pos) == 0 {
		return 2, usageError(allowHostHow)
	}
	repo, err := a.hostsRepo(ctx, job)
	if err != nil {
		return 1, err
	}
	have, err := core.ReadHosts(repo)
	if err != nil {
		return 1, fmt.Errorf("Nothing was changed: %w.", err)
	}
	if len(a.pos) == 0 {
		return a.listHosts(jsonOut, repo, have)
	}
	host := strings.ToLower(strings.TrimSpace(a.pos[0]))
	if remove {
		return a.removeHost(ctx, jsonOut, repo, host, said, slices.Contains(have.Allowed, host))
	}
	// Stricter than most yeses, because it stands for every build after: the person at a terminal, who types it, or at the
	// dashboard. No words passed on are enough.
	switch {
	case a.agentInside():
		return 1, errors.New("Allowing a host is for a person. This command is running inside a Hexaship agent, so it was refused.")
	case strings.TrimSpace(said) != "" || !a.page && !a.atTerminal():
		return 1, fmt.Errorf("Only you can allow a host, at a terminal or in the dashboard: words passed on with --said are not "+
			"enough. In the repo's folder, run `hexaship allow-host %s` and type yes.", oneLine(host))
	}
	if err := box.CheckHost(host); err != nil {
		return 1, fmt.Errorf("Not allowed: %w.", err)
	}
	if err := checkHostAddresses(ctx, host); err != nil {
		return 1, fmt.Errorf("Not allowed: %w.", err)
	}
	words := "pressed Allow in the dashboard"
	if !a.page {
		fmt.Fprintf(a.Err, "%s\nType yes to allow %s for %s: ", check.Meaning(repo, host), host, repo)
		typed, ok := a.readYes()
		if !ok {
			return 1, errors.New(host + " was not allowed.")
		}
		words = fmt.Sprintf("typed %q at the terminal", typed)
	}
	// Written to the decisions first: a host is never allowed without a record of it.
	if err := a.recordHost(ctx, "allow-host", "you", repo, host+": "+words); err != nil {
		return 1, fmt.Errorf("%s was not allowed: the decision could not be written: %w", host, err)
	}
	if err := core.ChangeHosts(repo, func(h *core.Hosts) { h.Allowed = append(h.Allowed, host) }); err != nil {
		return 1, fmt.Errorf("%s was not allowed: %w", host, err)
	}
	return a.done(jsonOut, "", fmt.Sprintf("Allowed %s for %s. %s Take it back with `hexaship allow-host --remove %s`.",
		host, repo, check.HowToUse(host), host), "")
}

// removeHost takes a permission away, which is anyone's.
func (a *App) removeHost(ctx context.Context, jsonOut bool, repo, host, said string, had bool) (int, error) {
	if !had {
		return 1, fmt.Errorf("%s is not allowed for %s, so nothing was changed. `hexaship allow-host` lists what is.", oneLine(host), repo)
	}
	if err := core.ChangeHosts(repo, func(h *core.Hosts) {
		h.Allowed = slices.DeleteFunc(h.Allowed, func(x string) bool { return x == host })
	}); err != nil {
		return 1, fmt.Errorf("%s was not taken back: %w", host, err)
	}
	msg := fmt.Sprintf("Taken back: boxes made from now on for %s cannot download from %s. A box that is already running keeps it until it ends.", repo, host)
	if err := a.recordHost(ctx, "remove-host", a.who(said), repo, host); err != nil {
		msg += " It could not be written to the decisions."
	}
	return a.done(jsonOut, "", msg, "")
}

func (a *App) recordHost(ctx context.Context, action, by, repo, why string) error {
	s, ok := a.Eng.Store.(core.Recorder)
	if !ok {
		return errors.New("the decisions cannot be written")
	}
	return s.AddRecord(ctx, core.Record{Remote: repo, Action: action, By: by, Why: why, At: time.Now()})
}

// notAllowed are the hosts that were asked about and are not allowed.
func notAllowed(h core.Hosts) []string {
	out := []string{}
	for _, host := range h.Asked {
		if !slices.Contains(h.Allowed, host) && box.CheckHost(host) == nil {
			out = append(out, host)
		}
	}
	return out
}

func (a *App) listHosts(jsonOut bool, repo string, h core.Hosts) (int, error) {
	if jsonOut {
		a.printJSON(map[string]any{"repo": repo, "allowed": append([]string{}, h.Allowed...), "asked": notAllowed(h)})
		return 0, nil
	}
	if len(h.Allowed) == 0 {
		fmt.Fprintf(a.Out, "No host is allowed for %s: its boxes get package files only.\n", repo)
	} else {
		fmt.Fprintf(a.Out, "Allowed for %s, besides the package registries:\n", repo)
		for _, host := range h.Allowed {
			fmt.Fprintf(a.Out, "  %s  (at %s)\n", oneLine(host), box.HostURL(oneLine(host)))
		}
	}
	if asked := notAllowed(h); len(asked) > 0 {
		fmt.Fprintf(a.Out, "Asked for by a build and not allowed: %s\n", strings.Join(asked, ", "))
	}
	return 0, nil
}
