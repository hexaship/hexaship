package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hexaship/hexaship/internal/agent"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/incoming"
)

func init() {
	register("watch", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		once, every := fs.Bool("once", false, ""), fs.Duration("every", time.Minute, "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) {
			return a.watch(ctx, jsonOut, *once, *every)
		}
	}})
	register("prs", command{setup: func(*flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) { return a.prs(ctx, jsonOut) }
	}})
	register("decide", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		why, said := fs.String("why", "", ""), fs.String("said", "", "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) {
			return a.decide(ctx, jsonOut, *why, *said)
		}
	}})
	register("approvals", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		said := fs.String("said", "", "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) { return a.approvals(ctx, jsonOut, *said) }
	}})
	register("decisions", command{setup: func(*flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) { return a.decisions(ctx, jsonOut) }
	}})
}

func (a *App) watcher() (*incoming.Watcher, error) {
	if a.NewWatcher != nil {
		return a.NewWatcher()
	}
	gh, ok := a.Eng.GitHub.(incoming.GitHub)
	store, ok2 := a.Eng.Store.(core.IncomingStore)
	if !ok || !ok2 {
		return nil, errors.New("This build cannot watch pull requests.")
	}
	return &incoming.Watcher{GH: gh, Store: store, Source: incoming.Git{}, Tester: incoming.Checks{Self: a.Eng.Self}, Agents: a.Eng.Agents}, nil
}

// personOnly refuses anything that is not the person, and says how their choice reached us.
func (a *App) personOnly(said, how string) (string, error) {
	said = strings.TrimSpace(said)
	switch {
	case a.agentInside():
		return "", errors.New("This is for a person. This command is running inside a Hexaship agent, so it was refused.")
	case said != "":
		return fmt.Sprintf("you (your words: %q)", said), nil
	case !a.atTerminal():
		return "", fmt.Errorf("Only the person can do this. Ask them. If they say yes, run: %s --said \"their words\" (their own words, not yours).", how)
	}
	return incoming.TypedCall, nil
}

// who says how a command that anyone may run reached us.
func (a *App) who(said string) string {
	switch {
	case a.agentInside():
		return "an agent inside Hexaship"
	case strings.TrimSpace(said) != "":
		return fmt.Sprintf("someone passing on your words: %q", strings.TrimSpace(said))
	case a.atTerminal():
		return incoming.TypedCall
	}
	return "an agent or script (no terminal)"
}

func (a *App) watch(ctx context.Context, jsonOut bool, once bool, every time.Duration) (int, error) {
	w, err := a.watcher()
	if err != nil {
		return 1, err
	}
	if every < 10*time.Second {
		return 2, usageError("--every takes at least 10s.")
	}
	progress := a.Out
	if jsonOut {
		progress = a.Err
	}
	w.Say = func(s string) { fmt.Fprintln(progress, oneLine(s)) }
	if err := agent.Startup(ctx); err != nil {
		fmt.Fprintln(a.Err, "Cleaning up after earlier runs did not fully work:", err)
	}
	last := ""
	for {
		a.resumeWatches(ctx) // a merge's watch that a restart cut off, while its window is open
		list, err := w.Once(ctx, a.Cwd)
		if once {
			if err != nil {
				return 1, err
			}
			return a.printStatus(jsonOut, list)
		}
		if err != nil { // keep watching; say each new trouble once
			if err.Error() != last {
				fmt.Fprintln(a.Err, err.Error())
			}
			last = err.Error()
		} else {
			last = ""
		}
		select {
		case <-ctx.Done():
			return 0, nil
		case <-time.After(every):
		}
	}
}

func (a *App) printStatus(jsonOut bool, list []incoming.Status) (int, error) {
	if jsonOut {
		a.printJSON(map[string]any{"pull_requests": slices.Concat([]incoming.Status{}, list)})
		return 0, nil
	}
	if len(list) == 0 {
		fmt.Fprintln(a.Out, "No open pull requests.")
	}
	for _, s := range list {
		ver := ""
		if s.Verdict != nil {
			ver = " at " + short(s.PR.Head)
		}
		fmt.Fprintf(a.Out, "#%d  %s  (%s)%s\n    %s: %s\n", s.PR.Number, oneLine(s.PR.Title), oneLine(s.PR.Author), ver, s.State, oneLine(s.Note))
	}
	return 0, nil
}

var escapes = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|.)?")

// oneLine makes text written by an author, their tests or a reviewer safe to print: no escape codes, no control or
// direction characters, no new lines that could pass for Hexaship's own.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, escapes.ReplaceAllString(s, ""))
	return strings.Join(strings.Fields(s), " ")
}

func (a *App) prNumber(how string) (int, error) {
	if len(a.pos) > 0 {
		if n, err := strconv.Atoi(strings.TrimPrefix(a.pos[0], "#")); err == nil && n > 0 {
			return n, nil
		}
	}
	return 0, usageError("Say which pull request: " + how)
}

func (a *App) prs(ctx context.Context, jsonOut bool) (int, error) {
	w, err := a.watcher()
	if err != nil {
		return 1, err
	}
	if len(a.pos) == 0 {
		_, list, err := w.List(ctx, a.Cwd)
		if err != nil {
			return 1, err
		}
		return a.printStatus(jsonOut, list)
	}
	n, err := a.prNumber("hexaship prs <number>")
	if err != nil {
		return 2, err
	}
	remote, _, err := w.GH.Remote(ctx, a.Cwd)
	if err != nil {
		return 1, err
	}
	vs, err := w.Store.Verdicts(ctx, remote)
	if err != nil {
		return 1, err
	}
	for i := len(vs) - 1; i >= 0; i-- {
		v := vs[i]
		if v.PR != n {
			continue
		}
		if jsonOut {
			a.printJSON(map[string]any{"verdict": v, "recommendation": recommendation(v)})
			return 0, nil
		}
		fmt.Fprintf(a.Out, "#%d  %s  (%s)\nVersion %s, tested on base %s\nRecommendation: %s\n", v.PR, oneLine(v.Title), v.Author, v.Head, short(v.Base), recommendation(v))
		for _, l := range []struct {
			title string
			lines []string
		}{{"Why not", v.Problems}, {"Only you can decide because", v.Person}, {"Checks", v.Checks}} {
			if len(l.lines) > 0 {
				fmt.Fprintf(a.Out, "%s:\n", l.title)
				for _, x := range l.lines {
					fmt.Fprintf(a.Out, "  %s\n", oneLine(x))
				}
			}
		}
		if v.Review != "" {
			fmt.Fprintf(a.Out, "Review: %s\n", oneLine(v.Review))
		}
		if incoming.Outdated(v) {
			fmt.Fprintln(a.Out, "Check it again: hexaship watch --once")
		} else {
			fmt.Fprintf(a.Out, "Your call: hexaship decide %d %s yes|no\n", v.PR, short(v.Head))
		}
		return 0, nil
	}
	return 1, fmt.Errorf("Hexaship has not tested #%d yet. Run `hexaship watch --once`.", n)
}

func recommendation(v core.Verdict) string {
	if incoming.Outdated(v) {
		return "none, it was " + olderCheck
	}
	return v.Recommend()
}

func (a *App) decide(ctx context.Context, jsonOut bool, why, said string) (int, error) {
	const how = "hexaship decide <number> <commit> yes|no"
	n, err := a.prNumber(how)
	if err != nil {
		return 2, err
	}
	if len(a.pos) != 3 || (a.pos[2] != "yes" && a.pos[2] != "no") {
		return 2, usageError("Write it as: " + how)
	}
	by, err := a.personOnly(said, fmt.Sprintf("hexaship decide %d %s %s", n, a.pos[1], a.pos[2]))
	if err != nil {
		return 1, err
	}
	w, err := a.watcher()
	if err != nil {
		return 1, err
	}
	remote, _, err := w.GH.Remote(ctx, a.Cwd)
	if err != nil {
		return 1, err
	}
	v, err := incoming.Call(ctx, w.Store, remote, n, a.pos[1], a.pos[2] == "yes", by, why)
	if err != nil {
		return 1, err
	}
	said, next := "Hexaship recommended: "+v.Recommend()+".", "hexaship settings approvals"
	if incoming.Outdated(v) {
		said, next = "It was checked by an older version; `hexaship watch --once` checks it again.", "hexaship watch --once"
	}
	return a.done(jsonOut, "", fmt.Sprintf("Noted your %s on #%d at %s. %s Nothing changed on GitHub; approve or merge there as you like.",
		a.pos[2], n, short(v.Head), said), next)
}

func (a *App) approvals(ctx context.Context, jsonOut bool, said string) (int, error) {
	// Refused before anything else is looked at.
	if len(a.pos) == 1 && a.pos[0] == "on" {
		if a.agentInside() {
			_, err := a.personOnly(said, "hexaship settings approvals on")
			return 1, err
		}
		// Stricter than other yeses, as for Approve for me: it goes on for every pull request after. A person at a terminal,
		// who types it; words passed on with --said are not enough.
		if !a.atTerminal() {
			return 1, errors.New("Approving can only be switched on at a terminal, by you: run `hexaship settings approvals on` there and type yes. --said is not enough.")
		}
	}
	w, err := a.watcher()
	if err != nil {
		return 1, err
	}
	remote, branch, err := w.GH.Remote(ctx, a.Cwd)
	if err != nil {
		return 1, err
	}
	records, err := w.Store.Records(ctx)
	if err != nil {
		return 1, err
	}
	vs, err := w.Store.Verdicts(ctx, remote)
	if err != nil {
		return 1, err
	}
	same := incoming.Compared(records, vs, remote)
	n, agreed := len(same), incoming.Agreed(same)
	on, by := incoming.ApprovalOn(records, remote)
	if len(a.pos) == 0 {
		msg := fmt.Sprintf("Approving is off for %s: Hexaship only recommends.", remote)
		if on {
			msg = fmt.Sprintf("Approving is on for %s, switched on by %s.", remote, by)
		}
		if incoming.OnByPassedOnWords(records, remote) {
			msg += " It was switched on with words passed on, which no longer counts: the next `hexaship watch` takes back what it approved. Switch it on again at a terminal with `hexaship settings approvals on`."
		}
		msg += fmt.Sprintf(" Compared with your calls: %d pull requests (%d needed), agreed on %d.", n, incoming.MinCompared, agreed)
		return a.done(jsonOut, "", msg, "hexaship prs")
	}
	if len(a.pos) != 1 || (a.pos[0] != "on" && a.pos[0] != "off") {
		return 2, usageError("Write: hexaship settings approvals on, or hexaship settings approvals off.")
	}
	turnOn := a.pos[0] == "on"
	// Switching off only removes a permission, so anyone may.
	by = a.who(said)
	if turnOn {
		by = "" // never TypedCall without the yes below: SetApproval then refuses, with the reason
		if incoming.CanSwitchOn(same) {
			fmt.Fprintf(a.Err, "Hexaship will approve from your account in %s when a pull request passes and nothing in it is reserved for you.\nYou and Hexaship agreed on %d of %d. Type yes to switch it on: ", remote, agreed, n)
			if _, ok := a.readYes(); !ok {
				return 1, errors.New("Approving stays off.")
			}
			by = incoming.TypedCall
		}
	}
	if err := incoming.SetApproval(ctx, w.Store, w.GH, remote, branch, turnOn, by); err != nil {
		return 1, err
	}
	if turnOn {
		return a.done(jsonOut, "", "Approving is on for "+remote+". Hexaship never merges these, but once it has approved one, anyone who may merge can. Stop it with `hexaship settings approvals off` or `hexaship stop --all`.", "hexaship watch")
	}
	taken, left, err := w.Withdraw(ctx, remote, "approving was switched off")
	if err != nil {
		return 1, fmt.Errorf("Approving is off, but Hexaship's earlier approvals could not be looked up and may still stand: %w", err)
	}
	return a.done(jsonOut, "", "Approving is off for "+remote+". Hexaship only recommends."+withdrawn(taken, left), "hexaship prs")
}

func withdrawn(taken int, left []string) string {
	s := ""
	if taken > 0 {
		s += fmt.Sprintf(" Took Hexaship's approval back on %d pull request(s).", taken)
	}
	if len(left) > 0 {
		s += " These approvals by Hexaship still stand, dismiss them on GitHub: " + strings.Join(left, ", ") + "."
	}
	return s
}

// withdrawAll takes back what Hexaship approved in every repo, after the stop switch is already on. It says what is left.
func (a *App) withdrawAll(ctx context.Context) string {
	const unknown = " Approvals Hexaship left earlier may still stand: check your open pull requests on GitHub."
	s, ok := a.Eng.Store.(core.Recorder)
	if !ok {
		return ""
	}
	records, err := s.Records(ctx)
	if err != nil {
		return unknown
	}
	var remotes []string
	for _, r := range records {
		if r.Action == "approve" && !slices.Contains(remotes, r.Remote) {
			remotes = append(remotes, r.Remote)
		}
	}
	if len(remotes) == 0 {
		return ""
	}
	w, err := a.watcher()
	if err != nil {
		return unknown
	}
	taken, left := 0, []string(nil)
	for _, remote := range remotes {
		n, l, err := w.Withdraw(ctx, remote, "everything was stopped")
		if err != nil {
			return unknown
		}
		taken, left = taken+n, append(left, l...)
	}
	return withdrawn(taken, left)
}

// decisions lists what was decided, from the watch records and from every job.
func (a *App) decisions(ctx context.Context, jsonOut bool) (int, error) {
	all := []core.Record{}
	if s, ok := a.Eng.Store.(core.Recorder); ok {
		rs, err := s.Records(ctx)
		if err != nil {
			return 1, err
		}
		all = append(all, rs...)
	}
	jobs, err := a.Eng.Store.Jobs(ctx)
	if err != nil {
		return 1, err
	}
	for _, j := range jobs {
		ds, err := a.Eng.Store.Decisions(ctx, j.ID)
		if err != nil {
			return 1, err
		}
		for _, d := range ds {
			by := d.By
			switch by {
			case "person":
				by = "you"
				if d.Via == core.ViaRelayed {
					by = "you, relayed by an agent or script"
				}
			case engine.ByApproveForMe:
				by = "your setting, Approve for me"
			}
			why := d.Why
			if why == "" {
				why = "no reason given"
			}
			all = append(all, core.Record{Remote: j.Remote, PR: j.PR, JobID: j.ID, Head: d.Head, Action: d.Action, By: by, Why: why, At: d.At})
		}
	}
	slices.SortStableFunc(all, func(x, y core.Record) int { return x.At.Compare(y.At) })
	if jsonOut {
		a.printJSON(map[string]any{"decisions": all})
		return 0, nil
	}
	if len(all) == 0 {
		fmt.Fprintln(a.Out, "No decisions yet.")
	}
	for _, r := range all {
		about := r.Remote
		if r.PR > 0 {
			about += "#" + strconv.Itoa(r.PR)
		}
		if r.JobID != "" {
			about += " (job " + r.JobID + ")"
		}
		if about == "" {
			about = "everything"
		}
		ver := ""
		if r.Head != "" {
			ver = " at " + short(r.Head)
		}
		fmt.Fprintf(a.Out, "%s  %s  %s%s\n    by: %s\n    why: %s\n", r.At.Format("2006-01-02 15:04"), r.Action, about, ver, oneLine(r.By), oneLine(r.Why))
	}
	return 0, nil
}
