package cli

// `hexaship check`: the receipt for your branch or a teammate's pull request. The work is package incoming's; this parses,
// prints and posts.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/agent"
	"github.com/hexaship/hexaship/internal/incoming"
	"github.com/hexaship/hexaship/internal/scrub"
)

func init() {
	register("check", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		branch, noPost := fs.String("branch", "", ""), fs.Bool("no-post", false, "")
		var since *string // set only when --since was given, even as ""
		fs.Func("since", "", func(s string) error { since = &s; return nil })
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) {
			return a.check(ctx, jsonOut, *branch, since, *noPost)
		}
	}})
}

// sinceTime reads --since: a date, which starts at midnight here, or a time with its zone.
func sinceTime(s string) (time.Time, error) {
	if t, err := time.ParseInLocation(time.DateOnly, s, time.Local); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, s)
}

func (a *App) check(ctx context.Context, jsonOut bool, branch string, since *string, noPost bool) (int, error) {
	const how = "Write: hexaship check [<pr-number>] [--branch <name>] [--no-post], or hexaship check --since <YYYY-MM-DD>"
	t := incoming.Target{Branch: strings.TrimSpace(branch)}
	if len(a.pos) > 0 {
		n, err := a.prNumber("hexaship check <number>")
		if err != nil || len(a.pos) > 1 || t.Branch != "" {
			return 2, usageError("Give one pull request number or --branch, not both. " + how)
		}
		t.PR = n
	}
	if strings.HasPrefix(t.Branch, "-") {
		return 2, usageError(how)
	}
	var from time.Time
	var label string
	if since != nil {
		if len(a.pos) > 0 || t.Branch != "" {
			return 2, usageError("--since checks everything merged from that date; leave out the number and --branch. " + how)
		}
		label = strings.TrimSpace(*since)
		var err error
		if from, err = sinceTime(label); err != nil {
			return 2, usageError("--since takes a date like 2026-12-01, or a time like 2026-12-01T09:00:00+08:00. " + how)
		}
	}
	w, err := a.watcher()
	if err != nil {
		return 1, err
	}
	progress := a.Out
	if jsonOut {
		progress = a.Err
	}
	w.Say = func(s string) { fmt.Fprintln(progress, oneLine(s)) }
	if a.NewWatcher == nil {
		if err := agent.Startup(ctx); err != nil {
			fmt.Fprintln(a.Err, "Cleaning up after earlier runs did not fully work:", scrub.String(err.Error()))
		}
	}
	var r incoming.Receipt
	if since != nil {
		r, err = w.CheckSince(ctx, a.Cwd, from, label)
		var nothing incoming.Nothing
		if errors.As(err, &nothing) {
			if jsonOut {
				a.printJSON(map[string]any{"nothing_to_check": nothing.Error(), "posted": false})
			} else {
				fmt.Fprintln(a.Out, oneLine(nothing.Error()))
			}
			return 0, nil
		}
	} else {
		r, err = w.Check(ctx, a.Cwd, t)
	}
	if err != nil {
		return 1, err
	}
	r = cleanReceipt(r)

	// The receipt is shown first, so a comment that cannot be posted loses nothing.
	if !jsonOut {
		a.printReceipt(r)
	}
	url, why := "", ""
	switch poster, ok := w.GH.(incoming.Poster); {
	case r.Since != "":
		why = "a check of everything since a date is only printed, never posted"
	case r.PR == 0:
		why = "there is no pull request for this version"
	case noPost:
		why = "--no-post"
	case a.agentInside():
		why = "this is running inside a Hexaship agent"
	case !r.Complete:
		why = "the check could not finish"
	case r.BehindMain:
		why = "the pull request must be updated with the newest main first; a receipt for an old base would be misleading"
	case !ok:
		why = "this build cannot post"
	default:
		if url, err = poster.PostReceipt(ctx, r.Repo, r.PR, receiptComment(r)); err != nil {
			why = scrub.String(oneLine(err.Error()))
		}
	}
	code := 0
	if !r.Complete || !r.Passed {
		code = 1
	}
	if jsonOut {
		out := map[string]any{"receipt": r, "posted": why == ""}
		if why == "" {
			out["comment_url"] = url
		} else {
			out["not_posted"] = why
		}
		a.printJSON(out)
		return code, nil
	}
	if why == "" {
		fmt.Fprintf(a.Out, "Posted on #%d: %s\n", r.PR, oneLine(url))
	} else {
		fmt.Fprintf(a.Out, "Not posted to GitHub: %s.\n", strings.TrimSuffix(why, "."))
	}
	return code, nil
}

// cleanReceipt makes every line that authors, tests or a reviewer wrote safe to print and publish.
func cleanReceipt(r incoming.Receipt) incoming.Receipt {
	clean := func(in []string) []string {
		out := []string{}
		for _, s := range in {
			out = append(out, scrub.String(oneLine(s)))
		}
		return out
	}
	r.Checks, r.Problems, r.Person, r.TestDelta = clean(r.Checks), clean(r.Problems), clean(r.Person), clean(r.TestDelta)
	r.NotChecked, r.Notes = clean(r.NotChecked), clean(r.Notes)
	r.Review, r.Branch = scrub.String(oneLine(r.Review)), oneLine(r.Branch)
	for i, p := range r.PullRequests {
		p.Title, p.Into = scrub.String(oneLine(p.Title)), oneLine(p.Into)
		if len(p.Risk) > 0 {
			p.Risk = clean(p.Risk)
		}
		r.PullRequests[i] = p
	}
	return r
}

func (a *App) printReceipt(r incoming.Receipt) {
	fmt.Fprintf(a.Out, "\n%s\n", r.Heading())
	for _, s := range r.Sections() {
		fmt.Fprintf(a.Out, "%s:\n", s.Title)
		for _, l := range s.Lines {
			fmt.Fprintf(a.Out, "  %s\n", l)
		}
	}
	fmt.Fprintf(a.Out, "Took %dm%02ds. Nothing was approved or merged.\n", r.Seconds/60, r.Seconds%60)
}

// receiptComment is the receipt as a pull request comment. All of it is inside a fence, so nothing an author or a test
// wrote can link, mention anyone or show an image.
func receiptComment(r incoming.Receipt) string {
	var b strings.Builder
	b.WriteString(r.Heading() + "\n")
	for _, s := range r.Sections() {
		b.WriteString("\n" + s.Title + ":\n")
		for _, l := range s.Lines {
			b.WriteString("  " + l + "\n")
		}
	}
	text := b.String()
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fmt.Sprintf("**Hexaship receipt for %s**\n\n%stext\n%s%s\n\nAdvice only: Hexaship did not approve or merge anything.\n", short(r.Head), fence, text, fence)
}
