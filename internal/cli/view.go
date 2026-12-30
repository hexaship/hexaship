package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/incoming"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/scrub"
	"github.com/hexaship/hexaship/internal/term"
)

// JobView is the stable shape of a job in --json output.
type JobView struct {
	ID          string   `json:"id"`
	State       string   `json:"state"`
	Need        string   `json:"need,omitempty"`
	Title       string   `json:"title"`
	Request     string   `json:"request"`
	Reason      string   `json:"reason,omitempty"`
	Builder     string   `json:"builder"`
	Branch      string   `json:"branch,omitempty"`
	PR          int      `json:"pr,omitempty"`
	PRURL       string   `json:"pr_url,omitempty"`
	Head        string   `json:"head,omitempty"`
	Risk        string   `json:"risk,omitempty"`
	Touches     []string `json:"touches"`
	Interrupted bool     `json:"interrupted"`
	Queued      bool     `json:"queued"` // waits for a free slot; Reason says why
	Next        string   `json:"next,omitempty"`
	// Checks is set while a job that waits for a yes still waits on GitHub: pending, failed, unknown or moved. No yes is
	// asked for then.
	Checks string `json:"checks,omitempty"`
	// PersonOnly names what in this job only a real person may approve (a terminal or the dashboard); empty otherwise.
	PersonOnly []string `json:"person_only,omitempty"`
}

func title(j *core.Job) string {
	t := j.Plan.Title
	if t == "" {
		t, _, _ = strings.Cut(strings.TrimSpace(j.Request), "\n")
	}
	if r := []rune(t); len(r) > 60 {
		t = string(r[:60]) + "..."
	}
	return t
}

func (a *App) view(ctx context.Context, j *core.Job) JobView {
	v := JobView{ID: j.ID, State: string(j.State), Need: string(j.Need), Title: title(j), Request: j.Request,
		Reason: j.Reason, Builder: j.Builder, Branch: j.Branch, PR: j.PR, PRURL: j.PRURL, Head: j.Head,
		Risk: j.Plan.Risk, Touches: append([]string{}, j.Plan.Touches...)}
	switch j.State {
	case core.Planning, core.Building, core.Checking, core.Merging:
		if !a.Eng.Running(ctx, j.ID) {
			v.Interrupted = true
			v.Reason = "interrupted, run hexaship resume " + j.ID
		} else if j.State != core.Merging && a.Eng.Store.Queued(j.ID) {
			v.Queued = true
			v.Reason = engine.WaitingFor(core.ReadSettings().Jobs.MaxRunning)
		}
	}
	// Ready leaves any other job's reason alone, so what was said above about an interrupted or queued one stays.
	if reason, waitsOn := a.Eng.Ready(ctx, j); j.State == core.NeedsYou && j.Need == core.NeedApproval {
		v.Reason, v.Checks = reason, waitsOn
	}
	older := false
	if j.State == core.NeedsYou && (j.Need == core.NeedApproval || j.Need == core.NeedPush) {
		v.PersonOnly = a.Eng.PersonOnly(ctx, j)
		if evs, err := a.Eng.Store.Events(ctx, j.ID); err == nil && j.Head != "" && engine.ReceiptOf(evs, j.Head) == nil {
			older = true
			v.Reason = strings.TrimSpace(v.Reason + " It was " + olderCheck + ": hexaship retry " + j.ID)
		}
	}
	v.Next = next(j, v.Interrupted, v.Checks, len(v.PersonOnly) > 0)
	if older { // no yes is asked for on what has to be checked again
		v.Next = "hexaship retry " + j.ID
	}
	return v
}

// olderCheck is said of a version that holds nothing of what a check keeps now.
const olderCheck = "checked by an older version, retry to check it again"

// waitNext is what next says while there is nothing to run.
const waitNext = "wait, then run hexaship inbox"

// next is the exact command to run for a job.
func next(j *core.Job, interrupted bool, checks string, personOnly bool) string {
	id := j.ID
	switch {
	case interrupted:
		return "hexaship resume " + id
	case j.State == core.NeedsYou && j.Need == core.NeedAnswer:
		return "hexaship answer " + id + " \"your answer\""
	case j.State == core.NeedsYou && j.Need == core.NeedApproval && checks == engine.ChecksFailed:
		return "hexaship retry " + id + " --note \"what to change\""
	case j.State == core.NeedsYou && j.Need == core.NeedApproval && checks == engine.ChecksMoved:
		return "hexaship retry " + id
	case j.State == core.NeedsYou && j.Need == core.NeedApproval && checks != "":
		return waitNext
	case j.State == core.NeedsYou && j.Need == core.NeedPush:
		return fmt.Sprintf("Only the person can allow the push. Ask them to do it in their dashboard or at their own terminal: hexaship approve %s %s",
			id, short(j.Head))
	case j.State == core.NeedsYou && j.Need == core.NeedApproval && personOnly:
		link, version := j.PRURL, j.Passed
		if link == "" {
			link = "the pull request"
		}
		if version == "" {
			version = j.Head
		}
		return fmt.Sprintf("Show the person %s. Only they can approve it, in their dashboard or at their own terminal: hexaship approve %s %s",
			link, id, short(version))
	case j.State == core.NeedsYou && j.Need == core.NeedApproval:
		// Never a command that merges: whoever reads this may be an agent, and only the person decides.
		link, version := j.PRURL, j.Passed
		if link == "" {
			link = "the pull request"
		}
		if version == "" {
			version = j.Head
		}
		return fmt.Sprintf("Show the person %s and ask. If they say yes: hexaship approve %s %s --said \"their words\"", link, id, short(version))
	case j.State == core.NeedsYou && j.Need == core.NeedConnection:
		return "hexaship resume " + id
	case j.State == core.NeedsYou && strings.Contains(j.Reason, "hexaship init"):
		return "hexaship init"
	case j.State == core.NeedsYou && strings.Contains(j.Reason, "hexaship resume"):
		return "hexaship resume " + id
	case j.State == core.NeedsYou:
		return "hexaship retry " + id + " --note \"what to change\""
	case j.State == core.Failed:
		return "hexaship retry " + id
	case j.State == core.Stopped:
		return "hexaship resume " + id
	case j.State == core.Merged:
		return ""
	}
	return "hexaship show " + id
}

func (v JobView) stateText() string {
	s := v.State
	if v.Need != "" {
		s += "/" + v.Need
	}
	if v.Interrupted {
		s = "interrupted"
	}
	return s
}

func (v JobView) riskText() string {
	if v.Risk == "" {
		return ""
	}
	s := "Risk: " + v.Risk
	if len(v.Touches) > 0 {
		s += " (touches " + strings.Join(v.Touches, ", ") + ")"
	}
	return s
}

// text is what a person reads after a build --wait or in the inbox.
func (v JobView) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  %s\n", v.ID, v.stateText(), v.Title)
	if v.Reason != "" {
		b.WriteString("  " + v.Reason + "\n")
	}
	if r := v.riskText(); r != "" && v.Need == "approval" {
		b.WriteString("  " + r + "\n")
	}
	if v.PRURL != "" && v.State == "needs_you" {
		b.WriteString("  Pull request: " + v.PRURL + "\n")
	}
	if v.Next != "" {
		if v.Need == "approval" || v.Need == string(core.NeedPush) {
			switch {
			case v.Next == waitNext:
				b.WriteString("  Next: ")
			case v.Checks != "" || strings.HasPrefix(v.Next, "hexaship "):
				b.WriteString("  Run: ")
			default:
				b.WriteString("  ")
			}
			b.WriteString(v.Next + "\n")
			b.WriteString("  Or: hexaship reject " + v.ID + " --why \"reason\"\n")
		} else {
			b.WriteString("  Run: " + v.Next + "\n")
		}
	}
	return b.String()
}

func (a *App) views(ctx context.Context) ([]JobView, error) {
	jobs, err := a.Eng.Store.Jobs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]JobView, len(jobs))
	aFew(len(jobs), func(i int) { out[i] = a.view(ctx, jobs[i]) })
	return out, nil
}

// aFew runs do for 0 to n-1, a few at a time: showing a job that waits for a yes asks GitHub, and one after another adds up.
func aFew(n int, do func(i int)) {
	var wg sync.WaitGroup
	places := make(chan struct{}, 4)
	for i := range n {
		places <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-places }()
			do(i)
		}()
	}
	wg.Wait()
}

func (a *App) status(ctx context.Context, jsonOut bool) (int, error) {
	vs, err := a.views(ctx)
	if err != nil {
		return 1, err
	}
	var approvals []incoming.ApprovalStatus
	if store, ok := a.Eng.Store.(core.Recorder); ok {
		records, err := store.Records(ctx)
		if err != nil {
			return 1, err
		}
		approvals = incoming.ApprovalStatuses(records)
	}
	if jsonOut {
		result := map[string]any{"jobs": vs}
		if len(approvals) > 0 {
			result["approvals"] = approvals
		}
		if _, path := a.savedProfile(ctx); path != "" {
			result["local_profile"] = path
		}
		a.printJSON(result)
		return 0, nil
	}
	if remote, path := a.savedProfile(ctx); path != "" {
		defer fmt.Fprintf(a.Out, "Check settings for %s are saved on this computer: %s (`hexaship doctor` says if they are in use)\n", remote, path)
	}
	if len(vs) == 0 && len(approvals) == 0 {
		fmt.Fprintln(a.Out, "No jobs yet. Start one with: hexaship build \"what you want\"")
		return 0, nil
	}
	for _, v := range vs {
		line := fmt.Sprintf("%-6s %-20s %s", v.ID, v.stateText(), v.Title)
		if v.PR > 0 {
			line += fmt.Sprintf("  (PR #%d)", v.PR)
		}
		if v.Interrupted {
			line += "  interrupted, run hexaship resume " + v.ID
		}
		if v.Queued {
			line += "  " + v.Reason
		}
		if w := map[string]string{engine.ChecksRunning: "waiting for GitHub checks", engine.ChecksFailed: "GitHub checks failed",
			engine.ChecksUnread: "GitHub checks could not be read", engine.ChecksMoved: "changed since it was checked"}[v.Checks]; w != "" {
			line += "  " + w
		}
		fmt.Fprintln(a.Out, line)
	}
	for _, approval := range approvals {
		fmt.Fprintf(a.Out, "%s#%d  approval: %s\n", oneLine(approval.Remote), approval.PR, approval.Status)
	}
	return 0, nil
}

func (a *App) inbox(ctx context.Context, jsonOut bool) (int, error) {
	vs, err := a.views(ctx)
	if err != nil {
		return 1, err
	}
	var mine []JobView
	for _, v := range vs {
		if v.State == string(core.NeedsYou) {
			mine = append(mine, v)
		}
	}
	if jsonOut {
		if mine == nil {
			mine = []JobView{}
		}
		a.printJSON(map[string]any{"jobs": mine})
		return 0, nil
	}
	if len(mine) == 0 {
		fmt.Fprintln(a.Out, "Nothing needs you right now. Run `hexaship status` to see the jobs.")
		return 0, nil
	}
	for _, v := range mine {
		fmt.Fprint(a.Out, v.text())
	}
	return 0, nil
}

func (a *App) show(ctx context.Context, jsonOut bool) (int, error) {
	id, err := a.idArg("show")
	if err != nil {
		return 2, err
	}
	j, err := a.Eng.Store.Job(ctx, id)
	if err != nil {
		return 1, fmt.Errorf("No job %s. Run `hexaship status` to see the ids.", id)
	}
	evs, _ := a.Eng.Store.Events(ctx, id)
	ds, _ := a.Eng.Store.Decisions(ctx, id)
	v := a.view(ctx, j)
	var checked []string
	for _, e := range evs {
		if e.Kind == "state" && (strings.HasPrefix(e.Text, "building") || strings.HasPrefix(e.Text, "checking")) {
			checked = nil // what an earlier run said is not about the version this one checks
		}
		if e.Kind == "gate" {
			checked = append(checked, e.Text)
		}
	}
	var notChecked []string
	for _, e := range evs {
		if e.Kind == "note" && e.Text != "" {
			notChecked = append(notChecked, e.Text)
		}
	}
	rc := engine.ReceiptOf(evs, j.Head) // read before the history is scrubbed as one text
	shots := ""
	if a.Results != nil {
		var lines []string
		if lines, shots = a.Results(id, j.Head); lines != nil {
			checked = lines
		}
	}
	if rc != nil {
		scrub.All(rc)
	}
	scrub.All(j, &evs, &ds, &v, &checked, &notChecked) // this gets pasted into issues
	if jsonOut {
		type ev struct {
			At   string `json:"at"`
			Kind string `json:"kind"`
			Text string `json:"text"`
		}
		type dec struct {
			At     string `json:"at"`
			Head   string `json:"head"`
			Action string `json:"action"`
			By     string `json:"by"`
			Via    string `json:"via,omitempty"`
			Why    string `json:"why,omitempty"`
		}
		type fnd struct {
			ID       string `json:"id"`
			Step     string `json:"step,omitempty"`
			Severity string `json:"severity"`
			File     string `json:"file,omitempty"`
			Text     string `json:"text"`
		}
		out := struct {
			JobView
			Plan        core.Plan        `json:"plan"`
			Answers     []string         `json:"answers"`
			Receipt     *receipt.Receipt `json:"receipt,omitempty"`
			Checked     []string         `json:"checked"`
			NotChecked  []string         `json:"not_checked"`
			Open        []fnd            `json:"open_findings"`
			Screenshots string           `json:"screenshots,omitempty"`
			History     []ev             `json:"history"`
			Decisions   []dec            `json:"decisions"`
		}{JobView: v, Receipt: rc, Plan: j.Plan, Answers: append([]string{}, j.Answers...), Checked: append([]string{}, checked...),
			NotChecked: append([]string{}, notChecked...), Open: []fnd{}, Screenshots: shots, History: []ev{}, Decisions: []dec{}}
		if out.Plan.Steps == nil {
			out.Plan.Steps = []string{}
		}
		if out.Plan.Touches == nil {
			out.Plan.Touches = []string{}
		}
		if out.Plan.Today == nil {
			out.Plan.Today = []string{}
		}
		if out.Plan.Questions == nil {
			out.Plan.Questions = []string{}
		}
		for _, f := range j.Findings {
			out.Open = append(out.Open, fnd{f.ID, f.Step, f.Severity, f.File, f.Text})
		}
		for _, e := range evs {
			if !engine.Hidden(e.Kind) {
				out.History = append(out.History, ev{e.At.Format("2006-01-02 15:04"), e.Kind, e.Text})
			}
		}
		for _, d := range ds {
			out.Decisions = append(out.Decisions, dec{d.At.Format("2006-01-02 15:04"), d.Head, d.Action, d.By, d.Via, d.Why})
		}
		a.printJSON(out)
		return 0, nil
	}
	w := a.Out
	fmt.Fprintf(w, "Job %s: %s\nState: %s\n", j.ID, v.Title, v.stateText())
	if v.Reason != "" {
		fmt.Fprintf(w, "  %s\n", v.Reason)
	}
	fmt.Fprintf(w, "\nRequest:\n  %s\n", strings.ReplaceAll(j.Request, "\n", "\n  "))
	for i, ans := range j.Answers {
		fmt.Fprintf(w, "Answer %d: %s\n", i+1, ans)
	}
	if j.Plan.Title != "" {
		fmt.Fprintf(w, "\nPlan: %s\n", j.Plan.Title)
		if j.Plan.Summary != "" {
			fmt.Fprintf(w, "  %s\n", j.Plan.Summary)
		}
		for i, s := range j.Plan.Steps {
			fmt.Fprintf(w, "  %d. %s\n", i+1, s)
		}
		fmt.Fprintf(w, "  %s\n", v.riskText())
	}
	if rc != nil {
		fmt.Fprint(w, "\n"+rc.Text(notChecked...))
		if len(j.Findings) > 0 {
			fmt.Fprintln(w, "Still open:")
			for _, f := range j.Findings {
				fmt.Fprintf(w, "  - %s %s %s: %s\n", f.Severity, f.Step, f.File, f.Text)
			}
		}
	} else {
		fmt.Fprintln(w, "\nChecked:")
		if len(checked) == 0 {
			fmt.Fprintln(w, "  nothing yet")
		}
		for _, c := range checked {
			fmt.Fprintln(w, "  - "+c)
		}
		fmt.Fprintln(w, "Not checked or still open:")
		if len(j.Findings) == 0 && len(notChecked) == 0 {
			fmt.Fprintln(w, "  nothing open")
		}
		for _, f := range j.Findings {
			fmt.Fprintf(w, "  - %s %s %s: %s\n", f.Severity, f.Step, f.File, f.Text)
		}
		if len(notChecked) > 0 {
			fmt.Fprintln(w, "Not checked:")
			for _, n := range notChecked {
				fmt.Fprintln(w, "  - "+n)
			}
		}
	}
	if shots != "" {
		fmt.Fprintf(w, "Screenshots: %s\n", shots)
	}
	if j.PRURL != "" {
		fmt.Fprintf(w, "Pull request: %s\n", j.PRURL)
	}
	fmt.Fprintln(w, "\nHistory:")
	for _, e := range evs {
		if !engine.Hidden(e.Kind) {
			fmt.Fprintf(w, "  %s  %s  %s\n", e.At.Format("2006-01-02 15:04"), e.Kind, e.Text)
		}
	}
	for _, d := range ds {
		by := d.By
		if d.Via == core.ViaRelayed {
			by += " (relayed)"
		}
		fmt.Fprintf(w, "  %s  %s by %s at %s %s\n", d.At.Format("2006-01-02 15:04"), d.Action, by, short(d.Head), d.Why)
	}
	if v.Next != "" {
		fmt.Fprintf(w, "\nNext: %s\n", v.Next)
	}
	return 0, nil
}

// allowPackages is how a person at a terminal lets gh read packages, so that the ready-made image can be downloaded: the
// command is run only on their yes. nil when there is nobody to ask.
func (a *App) allowPackages(jsonOut bool) func(context.Context) bool {
	if jsonOut || !a.TTY || a.agentInside() {
		return nil
	}
	return func(ctx context.Context) bool {
		answer, err := a.ask(ctx, "Run it now? Type yes: ")
		if err != nil || !strings.EqualFold(answer, "yes") && !strings.EqualFold(answer, "y") {
			return false
		}
		c := exec.Command("gh", "auth", "refresh", "-h", "github.com", "-s", "read:packages") // no ctx: see claude setup-token
		a.attach(c)
		said := &tail{max: 8192} // what gh says is still shown; the end is kept to tell a renamed account
		c.Stderr = io.MultiWriter(c.Stderr, said)
		// The tee makes stderr a pipe, and a browser gh starts for the device code inherits it: without a limit Run would
		// wait until that browser is closed, though gh is done.
		c.WaitDelay = time.Second
		err = c.Run()
		if err == nil || errors.Is(err, exec.ErrWaitDelay) && c.ProcessState != nil && c.ProcessState.Success() {
			return true
		}
		if old, now, ok := renamedLogin(said.String()); ok {
			a.renamedOld, a.renamedNow = old, now
			if a.ui != nil { // setup says it, with the fix, when it tells what went wrong
				return false
			}
			fmt.Fprintf(a.Err, "gh's saved sign-in is for %s, but the browser signed in as %s. If %s is right (%s may be "+
				"that account's old name), sign in again, then run `hexaship setup` again:\n"+
				"  %s\nIf not, run `hexaship setup` again and sign in as %s in the browser.\n", old, now, now, old, reloginCommand, old)
			return false
		}
		if a.ui == nil {
			fmt.Fprintln(a.Err, "gh did not add the permission.")
		}
		return false
	}
}

// reloginCommand signs gh in afresh with the permission to read packages: the fix when the saved sign-in is for an
// account's old name.
const reloginCommand = "gh auth login -h github.com -s read:packages"

// ghRenamed is what gh says when the browser gave it credentials for another login than the saved one, which is what a
// GitHub account renamed since gh signed in looks like.
var ghRenamed = regexp.MustCompile(`error refreshing credentials for ([^,\s]+), received credentials for ([^,\s]+)`)

// renamedLogin finds that message in what gh said and gives both logins.
func renamedLogin(said string) (old, now string, ok bool) {
	m := ghRenamed.FindStringSubmatch(said)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// install gets the box image. It is built here only with --build-image, or on a person's yes at a terminal.
func (a *App) install(ctx context.Context, jsonOut bool) error {
	allow := a.allowPackages(jsonOut)
	if allow != nil {
		ask := allow
		allow = func(ctx context.Context) bool { // a stop in here changed nothing, and setup says so
			a.inRefresh = true
			ok := ask(ctx)
			a.inRefresh = ctx.Err() != nil // stopped in here: it stays set until setup has said so
			return ok
		}
	}
	ask := a.askBuild(jsonOut)
	if a.ui == nil {
		return a.Install(ctx, a.logged(a.Err), allow, ask, a.buildImage)
	}
	return a.installMoving(ctx, allow, ask)
}

// installMoving is install in the layout: podman's own output goes to the setup log, and the screen has Hexaship's
// sentences and one moving line that says what is happening, with the time it has taken.
func (a *App) installMoving(ctx context.Context, allow, ask func(context.Context) bool) error {
	w := a.ui.Begin("Getting the box")
	var log io.Writer = io.Discard
	if a.uiLog != nil {
		log = &scrubbed{a.uiLog.Only()}
	}
	// A question, or gh drawing its own sign-in, needs the screen: the moving line steps aside and comes back.
	paused := func(f func(context.Context) bool) func(context.Context) bool {
		if f == nil {
			return nil
		}
		return func(ctx context.Context) bool {
			w.Pause()
			defer w.Resume()
			return f(ctx)
		}
	}
	ctx = box.WithProgress(ctx, &box.Progress{Log: log, Update: w.Update})
	if err := a.Install(ctx, &noteWriter{a: a, log: log}, paused(allow), paused(ask), a.buildImage); err != nil {
		w.Cancel()
		return err
	}
	w.Done(term.Pass, "Box ready", "")
	return nil
}

// noteWriter turns the lines Hexaship writes about the image into dimmed notes under the step, and copies them to the log.
type noteWriter struct {
	a       *App
	log     io.Writer
	partial []byte
}

func (n *noteWriter) Write(p []byte) (int, error) {
	n.log.Write(p)
	n.partial = append(n.partial, p...)
	for {
		i := bytes.IndexByte(n.partial, '\n')
		if i < 0 {
			return len(p), nil
		}
		if line := strings.TrimSpace(string(n.partial[:i])); line != "" {
			n.a.ui.Note(line)
		}
		n.partial = n.partial[i+1:]
	}
}

// askBuild asks a person at a terminal whether to build the image here. nil when there is nobody to ask.
func (a *App) askBuild(jsonOut bool) func(context.Context) bool {
	if jsonOut || !a.TTY || a.agentInside() {
		return nil
	}
	return func(ctx context.Context) bool {
		answer, err := a.ask(ctx, "Build it here instead (about 15 minutes)? [y/N] ")
		return err == nil && (strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes"))
	}
}

// notBuilt is what a person is told when there is no image and nothing was built: why, and what to run next. again is
// the command to repeat once gh may read packages, build the one that builds it here.
func notBuilt(no *box.NotBuilt, again, build string) error {
	next := ""
	if no.NoScope {
		next = fmt.Sprintf("To download it, run `%s`, then `%s` again. ", box.ScopeCommand, again)
	}
	why := error(no)
	if no.Told {
		why = errors.New("nothing was built")
	}
	return fmt.Errorf("The image was not installed: %w. %sTo build it here (about 15 minutes), run `%s`.", why, next, build)
}

// keptImage is what a person is told when no new image was got and the one from before is still there: that jobs go on
// using it, and how to update it. again and build are as in notBuilt.
func keptImage(no *box.NotBuilt, again, build string) string {
	line := "Keeping the image built here before: jobs go on using it"
	if no.Downloaded {
		line = "Keeping the image downloaded before: jobs go on using it"
	}
	if !no.Told {
		line += fmt.Sprintf(" (the ready-made image cannot be used: %v)", no.Why)
	}
	if no.NoScope {
		return line + fmt.Sprintf(". To update it, run `%s`, then `%s` again, or build it here with `%s` (about 15 minutes).",
			box.ScopeCommand, again, build)
	}
	return line + fmt.Sprintf(". To update it, run `%s` (about 15 minutes).", build)
}

// oldImageNote is what plain doctor adds when the image here is an older one.
const oldImageNote = "The box image here is older than the one this version of Hexaship uses; jobs use it as it is. " +
	"To update it, run `hexaship doctor --install`."

// prepareSlow is how long preparing takes before it is the slow, first-time kind. Tests change it.
var prepareSlow = 5 * time.Second

// prepare has the box image made ready for this user now, so the first job does not wait for it.
func (a *App) prepare(ctx context.Context) error {
	if a.Prepare == nil {
		return nil
	}
	if a.ui != nil { // one moving line while it runs, one finished line after
		// podman keeps the re-owned image, so a box already prepared answers in seconds and there is nothing to ask for check: it
		// is called prepared before only when it took under prepareSlow. The 15 minute warning shows once it has taken that long.
		start := time.Now()
		w := a.ui.Begin("Preparing the box for your user")
		late := time.AfterFunc(prepareSlow, func() { w.Update("Preparing the box for your user (once; about 15 minutes on a small machine)") })
		err := a.Prepare(ctx)
		late.Stop()
		if err != nil {
			w.Cancel()
			plain := fmt.Errorf("The image could not be prepared for your user: %w", err)
			if a.uiLog != nil {
				fmt.Fprintf(&scrubbed{a.uiLog.Only()}, "prepare failed: %v\n", err)
			}
			return a.fail(ctx, plain, problem{
				What: "The box could not be made ready for your user: " + firstSentence(err.Error()) + ".",
				Fix:  []string{"Fix:  fix what it says (often disk space, or no subuid range for your user), then run:  hexaship setup"},
				Alt:  []string{"Or see what else is off:  hexaship doctor"},
			})
		}
		if time.Since(start) < prepareSlow {
			w.Done(term.Pass, "Box already prepared for your user", "")
		} else {
			w.Done(term.Pass, "Box prepared for your user", "")
		}
		return nil
	}
	// In the column of the checks' labels, with no mark: nothing has passed or failed yet.
	fmt.Fprintf(a.Err, "  %-*s  %s\n", labelWidth, "Containers", "Preparing the image for your user (once; about 15 minutes on a small machine)...")
	if err := a.Prepare(ctx); err != nil {
		return fmt.Errorf("The image could not be prepared for your user: %w", err)
	}
	return nil
}

func (a *App) doctor(ctx context.Context, jsonOut, install, verbose bool) (int, error) {
	if install && a.Install != nil {
		if err := a.install(ctx, jsonOut); err != nil {
			var no *box.NotBuilt
			switch {
			case !errors.As(err, &no):
				return 1, err
			case !no.Kept:
				return 1, notBuilt(no, "hexaship doctor --install", "hexaship doctor --install --build-image")
			}
			kept := keptImage(no, "hexaship doctor --install", "hexaship doctor --install --build-image")
			if jsonOut {
				a.imageNote = kept // in the JSON as image_note, so a script sees the old image was kept
			} else {
				fmt.Fprintln(a.Err, kept)
			}
		}
		if err := a.prepare(ctx); err != nil {
			return 1, err
		}
	}
	if !install && !jsonOut && a.TTY && !a.agentInside() && a.MachineStopped != nil && a.MachineStopped(ctx) {
		fmt.Fprint(a.Err, "The podman machine is not running. Start it now? Type yes: ")
		if _, ok := a.readYes(); ok {
			if err := a.StartMachine(ctx, a.Err); err != nil {
				return 1, err
			}
		}
	}
	var used inUse
	var looking sync.WaitGroup
	looking.Go(func() { used = a.profileInUse(ctx) }) // beside the other checks, not after them
	tools, hub := a.look(ctx)
	looking.Wait()
	if !install && a.OldImage != nil && slices.ContainsFunc(tools, func(t Tool) bool { return t.Name == containersCheck && t.OK }) {
		limited, cancel := context.WithTimeout(ctx, checkLimit)
		defer cancel()
		if a.OldImage(limited) {
			a.imageNote = oldImageNote
		}
	}
	return a.sayDoctor(ctx, jsonOut, verbose, tools, hub, used), nil
}

// sayDoctor prints what the checks found and gives doctor's exit code.
func (a *App) sayDoctor(ctx context.Context, jsonOut, verbose bool, tools []Tool, hub RepoState, used inUse) int {
	bad := 0
	for _, t := range tools {
		if !t.OK {
			bad++
		}
	}
	if tools == nil {
		tools = []Tool{}
	}
	if jsonOut {
		out := map[string]any{"ok": bad == 0, "tools": tools, "github": hub.Message, "claude_token": a.claudeTokenNote()}
		if codexThere(tools) {
			out["codex_login"] = codexNote
		}
		if s, on := a.forMe(ctx); on {
			out["approve_for_me"] = s
		}
		if s := core.ReadSettings(); s.Agents.Builder != "" || s.Roles != nil {
			out["agents"] = s.Agents
			r, _ := s.RolesFrom()
			out["roles"] = r
		}
		if used.which != "" {
			out["profile"] = used.which
		}
		if used.note != "" {
			out["profile_note"] = used.note
		}
		if a.imageNote != "" {
			out["image_note"] = a.imageNote
		}
		a.printJSON(out)
	} else {
		a.printTools(tools)
		if r, saved := core.ReadSettings().RolesFrom(); saved {
			a.row(passed, "Agents", rolesLine(r))
		}
		if a.imageNote != "" {
			a.marked(amber, a.imageNote)
		}
		if a.ui == nil || !a.inSetup || !hub.Ready { // in setup's layout a ready repository was shown in its own step
			a.printRepo(hub, verbose)
		}
		a.printSettings(used)
		a.printSignIns(tools, verbose)
		if s, on := a.forMe(ctx); on {
			a.marked(amber, approveForMeText(s, on))
		} else if s.On {
			a.marked(amber, notRecorded)
		}
		if a.inSetup { // setup goes on, and says what is next at its own end
			a.setupStep, _ = a.blocker(tools, hub)
		} else {
			command := "hexaship init"
			if used.which != "" && !used.broken {
				command = firstBuild // the check settings are there, so init has nothing left to do
			}
			a.ending(tools, hub, command)
		}
	}
	if bad > 0 {
		return 1
	}
	return 0
}

// rolesLine says who plans, builds and reviews, and on which models, in one line: "Claude plans and builds on Sonnet 5.5,
// reviews on Opus 5.5".
func rolesLine(r core.Roles) string {
	on := func(x core.Role) string {
		m := core.ModelLabel(x.Tool, x.Model)
		if x.Tool == "codex" && x.Model == "" {
			m = "its own default model"
		}
		return " on " + m
	}
	var b strings.Builder
	if r.Planner.Same(r.Builder) {
		b.WriteString(core.ToolName(r.Builder.Tool) + " plans and builds" + on(r.Builder))
	} else {
		b.WriteString(core.ToolName(r.Planner.Tool) + " plans" + on(r.Planner) + "; " + core.ToolName(r.Builder.Tool) + " builds" + on(r.Builder))
	}
	switch {
	case r.Reviewer.Tool == "":
		b.WriteString("; the other agent reviews, if it is installed")
	case r.Reviewer.Tool == "none":
		b.WriteString("; the builder reviews its own work, no second agent")
	case r.Reviewer.Same(r.Builder):
		b.WriteString(", reviews" + on(r.Reviewer) + " too: the builder checks its own work")
	case r.Reviewer.Tool == r.Builder.Tool:
		b.WriteString(", reviews" + on(r.Reviewer))
	default:
		b.WriteString("; " + core.ToolName(r.Reviewer.Tool) + " reviews" + on(r.Reviewer))
	}
	return b.String()
}

// What doctor says about the two logins (ARCHITECTURE.md, rule 3).
const (
	claudeRevoke = "To revoke it: remove it at claude.ai, Settings, Claude Code. Anthropic does not document how fast that takes effect, " +
		"so check the old token is refused. Deleting the file does not revoke it."
	codexNote = "codex: your login stays on this computer. Hexaship reads its access token and adds it to the agent's model calls; " +
		"the agent's container never gets it, but code in it can spend your AI allowance while it runs."
)

// codexThere says whether doctor found codex installed, so its login note is shown only to someone who has it.
func codexThere(tools []Tool) bool {
	for _, t := range tools {
		if t.Name == codingTools && t.OK {
			return slices.Contains(strings.Split(t.Detail, ", "), "codex")
		}
	}
	return false
}

func (a *App) claudeTokenNote() string {
	if a.ClaudeToken == nil {
		return "claude token: not checked."
	}
	path, err := a.ClaudeToken()
	if err != nil {
		why := strings.TrimPrefix(err.Error(), core.ErrNotSignedIn.Error()+": ")
		return "claude token: missing or unusable: " + why + ". It is good for a year and stays on this computer: the relay adds it to the agent's model calls. " +
			claudeRevoke
	}
	return "claude token: saved in " + path + " (not tried: a revoked or expired token still shows as saved). " +
		"It stays on this computer: the relay adds it to the agent's model calls, so the agent's container never gets it, but code in it can spend your AI allowance while it runs. " + claudeRevoke
}

// saveClaudeToken keeps the token from a file, or from standard input for "-". It is never taken from the command line itself.
func (a *App) saveClaudeToken(jsonOut bool, file string) (int, error) {
	if a.SaveToken == nil {
		return 1, fmt.Errorf("Saving a claude token is not available in this build.")
	}
	in := a.In
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return 1, fmt.Errorf("Could not open the token file. Check the path, or paste the token with `hexaship init --claude-token-file -`.")
		}
		defer f.Close()
		in = f
	} else if !jsonOut {
		fmt.Fprintln(a.Err, "Paste the token from `claude setup-token`, press Enter, then Ctrl-D.")
	}
	path, err := a.SaveToken(in)
	if err != nil {
		return 1, fmt.Errorf("The token was not saved: %v.", err)
	}
	next := "Run `hexaship doctor` to check."
	if file != "-" {
		next = "Now delete the file you gave; " + next
	}
	if jsonOut {
		a.printJSON(map[string]any{"ok": true, "path": path, "next": next})
	} else {
		a.row(passed, "Claude sign-in", "saved in "+path+", readable by you alone")
		if file != "-" {
			fmt.Fprintln(a.Out, "Now delete the file you gave.")
		}
		fmt.Fprintln(a.Out, "Next: hexaship doctor")
	}
	return 0, nil
}

// chooseGitHub saves which GitHub login to use, creating the App first when asked for and none is saved.
// appThere says an App is saved already, so none is created.
func (a *App) chooseGitHub(ctx context.Context, login string, appThere bool) (installURL string, err error) {
	if a.UseGitHub == nil {
		if appThere {
			return "", nil
		}
		return "", fmt.Errorf("Choosing a GitHub login is not available in this build.")
	}
	if login == "app" && !appThere {
		if a.SetupApp == nil {
			return "", fmt.Errorf("Creating a GitHub App is not available in this build.")
		}
		err := a.SetupApp(ctx, func(url string) {
			fmt.Fprintf(a.Err, "Open this link in a browser on this computer to create the Hexaship App:\n  %s\n", url)
			if a.OpenBrowser != nil {
				_ = a.OpenBrowser(url) // the link is printed, so a browser that does not open loses nothing
			}
		})
		if err != nil {
			return "", fmt.Errorf("The GitHub App was not created: %v. Run `hexaship init --github app` again.", err)
		}
	}
	installURL, err = a.UseGitHub(ctx, login)
	if err != nil {
		return "", fmt.Errorf("The GitHub login was not saved: %v. Then run `hexaship init --github %s` again.", err, login)
	}
	return installURL, nil
}

func (a *App) init(ctx context.Context, jsonOut bool, appEnv, login, said string, loginOnly bool) (int, error) {
	if login != "" && login != "own" && login != "app" {
		return 2, usageError("--github takes own or app.")
	}
	if appEnv != "" {
		if login == "own" {
			return 2, usageError("--app-env is for the Hexaship App. Leave it out with --github own.")
		}
		login = "app"
	}
	if loginOnly && login == "" {
		return 2, usageError("--login-only goes with --github own or --github app.")
	}
	// Which GitHub identity Hexaship writes as is the person's decision, and --app-env makes it too.
	if login != "" {
		how := "hexaship init --github " + login
		if appEnv != "" {
			how = "hexaship init --app-env <file>"
		}
		if _, err := a.personOnly(said, how); err != nil {
			return 1, err
		}
	}
	imported := false
	if appEnv != "" {
		if a.ImportApp == nil {
			return 1, fmt.Errorf("Importing a GitHub App is not available in this build.")
		}
		if err := a.ImportApp(ctx, appEnv); err != nil {
			return 1, fmt.Errorf("Could not import the GitHub App from %s: %v. Check the file and run `hexaship init --app-env <file>` again.", appEnv, err)
		}
		imported = true
	}
	// --login-only is what the dashboard runs: it chooses among what is already there and never starts creating the App,
	// whatever was saved a moment ago. So the App must be there now, and chooseGitHub is told to create nothing.
	appThere := imported
	if loginOnly && login == "app" && !imported {
		if a.GitHubApp != nil {
			_, appThere = a.GitHubApp()
		}
		if !appThere {
			return 1, fmt.Errorf("No Hexaship App is saved yet. Run `hexaship init --github app` at a terminal.")
		}
	}
	installURL := ""
	if login != "" {
		var err error
		if installURL, err = a.chooseGitHub(ctx, login, appThere); err != nil {
			return 1, err
		}
	}
	if loginOnly { // no checks of the machine and no profile: only the choice that was asked for
		const msg = "The GitHub login is saved."
		if jsonOut {
			a.printJSON(map[string]any{"message": msg, "github_login": login, "install_url": installURL})
			return 0, nil
		}
		a.row(passed, "GitHub login", "saved")
		if installURL != "" {
			a.marked(amber, "Install the App on this repo: "+installURL)
		}
		return 0, nil
	}
	tools, gh := a.look(ctx)
	checks, checksErr := a.repoChecks(ctx)
	path := filepath.Join(a.Cwd, ".hexaship.json")
	existing, _ := os.ReadFile(path)
	// With no file on the default branch the settings are kept on this computer: nothing to commit before the first job.
	local := checks.remote != "" && !checks.onBase()
	if checksErr != nil { // a GitHub checkout whose main branch cannot be read: nothing is written, and nothing is asked to be committed
		return 1, cannotTell(checksErr)
	}
	var saved localSaved
	proposal, written := string(existing), false
	if local {
		var err error
		if saved, err = a.saveLocal(ctx, checks, tools, a.atTerminal() && !jsonOut && !a.agentInside()); err != nil {
			return 1, err
		}
		path, proposal, written, a.localProfile = saved.path, string(saved.raw), saved.written, true
	} else if len(existing) == 0 {
		have, err := a.readyTools(ctx, tools)
		if err != nil {
			return 1, err
		}
		p, err := a.Eng.Planner.Profile(ctx, a.Cwd, checks.base, core.PlannerTool(have)) // the default branch on GitHub; HEAD only outside a GitHub checkout
		if err != nil {
			return 1, noProposal(err)
		}
		b, _ := jsonIndent(p)
		proposal = string(b) + "\n"
		if err := os.WriteFile(path, []byte(proposal), 0o644); err != nil {
			return 1, err
		}
		written = true
	}
	if jsonOut {
		out := map[string]any{"tools": nonNil(tools), "github": gh.Message, "github_login": login, "install_url": installURL,
			"app_imported": imported,
			"profile":      json.RawMessage(strings.TrimSpace(proposal)), "profile_path": path, "profile_written": written,
			"next": "git add .hexaship.json && git commit -m \"Add .hexaship.json\""}
		if local || !a.uncommitted(ctx) { // nothing to commit: kept on this computer, or committed and unchanged
			out["next"] = firstBuild
		}
		if local {
			out["profile_source"] = "local"
			out["message"] = strings.Join(append([]string{savedLine(checks.base, !written)}, saved.notes...), " ")
		}
		a.printJSON(out)
		return 0, nil
	}
	if !a.inSetup { // setup has shown these rows in its own steps already
		a.printTools(tools)
		a.printRepo(gh, false)
	}
	if imported {
		a.row(passed, "GitHub App", "imported")
	}
	if installURL != "" {
		a.marked(amber, "Install the App on this repo: "+installURL)
	}
	if local {
		title := "Your check settings, left as they are"
		switch {
		case saved.fromDraft:
			title = "Your check settings, from the file in this folder"
		case written:
			title = "Proposed check settings"
		}
		if a.ui != nil && a.inSetup {
			a.showSettings(title, proposal, path, written)
		} else {
			a.showProposal("\n"+title+":", proposal)
		}
		a.row(passed, "Check settings", savedLine(checks.base, !written))
		if a.ui == nil || !a.inSetup {
			a.noteLine("  File: "+path+" (test values only in env, never secrets: it goes into your repo).", "File: "+path+" (test values only in env, never secrets: it goes into your repo).")
		}
		for _, n := range saved.notes {
			a.marked(amber, n)
		}
		if !a.inSetup {
			a.ending(tools, gh, firstBuild)
		}
		return 0, nil
	}
	if written && a.ui != nil && a.inSetup {
		a.showSettings("Proposed check settings", proposal, path, true)
	} else if written {
		a.showProposal("\nProposed .hexaship.json, written to "+path+":", proposal)
	} else {
		a.showProposal("\n.hexaship.json already exists, left as it is:", proposal)
	}
	if !a.inSetup {
		a.initNext(ctx, tools, gh)
	}
	return 0, nil
}

// initNext ends init for a profile that is in the folder: commit it, else build.
func (a *App) initNext(ctx context.Context, tools []Tool, hub RepoState) {
	command := firstBuild
	if a.uncommitted(ctx) {
		fmt.Fprintln(a.Out, "Commit .hexaship.json to your main branch. Hexaship reads it from there, so a change cannot loosen its own checks.")
		command = commitProfile
	}
	a.ending(tools, hub, command)
}

const firstBuild = `hexaship build "what you want"`

// commitProfile is what gets .hexaship.json to where Hexaship reads it.
const commitProfile = `git add .hexaship.json && git commit -m "Add .hexaship.json" && git push`

// uncommitted says .hexaship.json may still have to be committed: it has changes, or git cannot say.
func (a *App) uncommitted(ctx context.Context) bool {
	changed, err := gitOutput(ctx, a.Cwd, "status", "--porcelain", "--", ".hexaship.json")
	return err != nil || changed != ""
}
