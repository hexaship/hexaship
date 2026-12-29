package engine

// Fail closed at the ready point: a job never says it is ready for a yes while GitHub's own checks on its pull request are
// running, failed or unreadable. The words are written when the job is set to wait, and every surface asks again when it
// shows the job (Ready), because checks finish and fail after that.

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hexaship/hexaship/internal/core"
)

// What a job that waits for a yes still waits on from GitHub. Empty means nothing: its checks passed, or it has none.
const (
	ChecksRunning = "pending"
	ChecksFailed  = "failed"
	ChecksUnread  = "unknown"
	ChecksMoved   = "moved"
)

// headEvent marks when a version passed and was pushed; its text is the version. Bookkeeping, no part of a job's history.
const headEvent = "head-checked"

const (
	displayWait  = 5 * time.Second // how long showing a job waits for GitHub; after that it is not known
	workflowWait = 5               // with workflows in the repo, an empty list is waited on for this many settles
)

// settle is how long GitHub gets to start its checks on a new version. Until then an empty list says nothing.
func (e *Engine) settle() time.Duration { return or(e.Settle, time.Minute) }

// checksSilent is the state when nothing stands in the way of a yes, but the repo's workflows never reported on the version.
// It never leaves this package: a surface sees a job ready for a yes, with silentWords; Approve for me does not merge it.
const checksSilent = "silent"

const (
	unreadWords   = "Could not read GitHub's checks, so this is not ready yet."
	startingWords = "Waiting for GitHub checks to start."
	sayAgain      = "Say yes again once they start."
	silentWords   = "No GitHub checks reported on this version."
	neverReported = "its GitHub workflows never reported on this version"
)

// noChecks says what an empty list of checks on head means. GitHub may not have started them yet: that is waited on for one
// settle, and for longer when the repo has workflows there. Not for ever, because a workflow need not run on a pull request;
// after that a person may say yes, and is told that none reported.
func (e *Engine) noChecks(ctx context.Context, id, remote, head string) (state, words string) {
	evs, err := e.Store.Events(ctx, id)
	if err != nil {
		return ChecksRunning, startingWords
	}
	var at time.Time
	for _, ev := range evs {
		if ev.Kind == headEvent && ev.Text == head {
			at = ev.At
		}
	}
	age := e.now().Sub(at) // a version checked before this was kept has no time: long ago
	if !at.IsZero() && age < e.settle() {
		return ChecksRunning, startingWords
	}
	has, err := e.GitHub.HasWorkflows(ctx, remote, head)
	within := !at.IsZero() && age < workflowWait*e.settle()
	switch {
	case err != nil && (!within || ctx.Err() != nil):
		return ChecksUnread, unreadWords
	case within && (has || err != nil):
		return ChecksRunning, startingWords
	case has && !within:
		return checksSilent, silentWords
	}
	return "", ""
}

type checksSeen struct {
	job          string        // the version and the last change of the job it was asked for
	done         chan struct{} // closed once state and words are in
	at           time.Time     // when they came in; zero while GitHub is being asked
	state, words string
}

type checksCache struct {
	mu   sync.Mutex
	seen map[string]*checksSeen // by job id
}

// Ready is what a job says now, and what it still waits on from GitHub. Only a job that waits for a yes is asked about.
func (e *Engine) Ready(ctx context.Context, j *core.Job) (reason, waitsOn string) {
	if !needsYou(j, core.NeedApproval) || j.PR == 0 {
		e.forget(j.ID)
		return j.Reason, ""
	}
	state, words := e.seenChecks(ctx, j)
	if j.Reason == mergingForYou && state == ChecksRunning { // it says so itself
		return j.Reason, state
	}
	reason = withChecks(j.Reason, state, words)
	if state == checksSilent {
		state = "" // the yes is offered
	}
	return reason, state
}

// seenChecks is checksNow for showing a job. Whoever asks while GitHub is already being asked about the same job gets that
// answer, and it is kept for ChecksFresh. Both only hold inside one process: they spare the dashboard, which reads every few
// seconds, while every command of the command line and every MCP tool call is a new process and asks GitHub again.
func (e *Engine) seenChecks(ctx context.Context, j *core.Job) (state, words string) {
	job := j.Head + "@" + j.Updated.Format(time.RFC3339Nano)
	e.checks.mu.Lock()
	got := e.checks.seen[j.ID]
	if got != nil && got.job == job && (got.at.IsZero() || e.now().Sub(got.at) < e.ChecksFresh) {
		e.checks.mu.Unlock()
		<-got.done // never longer than displayWait
		return got.state, got.words
	}
	got = &checksSeen{job: job, done: make(chan struct{})}
	if e.checks.seen == nil {
		e.checks.seen = map[string]*checksSeen{}
	}
	e.checks.seen[j.ID] = got
	e.checks.mu.Unlock()
	// Whatever happens below, those waiting are let go, and not knowing is what they hear.
	state, words = ChecksUnread, unreadWords
	defer func() {
		e.checks.mu.Lock()
		got.state, got.words, got.at = state, words, e.now()
		e.checks.mu.Unlock()
		close(got.done)
	}()
	// Not ended with this caller: others may be waiting for the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), displayWait)
	defer cancel()
	// Shown to the person, whose own yes goes by the checks the repo requires (Approve for me asks for itself, strictly).
	if j.Reason != mergingForYou { // Approve for me's own merge is shown as it judges: every failure counts
		ctx = core.RequiredOnly(ctx)
	}
	state, words = e.checksNow(ctx, j.ID, j.Remote, j.PR, j.Head)
	return state, words
}

// forget drops what was kept about a job that no longer waits for a yes.
func (e *Engine) forget(id string) {
	e.checks.mu.Lock()
	delete(e.checks.seen, id)
	e.checks.mu.Unlock()
}

// checksNow asks GitHub. Both are empty when the checks on head passed or there are none to come; not knowing is never that.
// checksSilent is the one state that does not stand in the way of a person's yes.
func (e *Engine) checksNow(ctx context.Context, id, remote string, pr int, head string) (state, words string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := e.GitHub.Checks(ctx, remote, pr)
	switch {
	case err != nil:
		return ChecksUnread, unreadWords
	case c.Head != head:
		return ChecksMoved, movedWords + " Run `hexaship retry " + id + "` to check it."
	case len(c.Failed) > 0:
		return ChecksFailed, "GitHub checks failed" + checkNames(c.Failed) +
			". Run them again on GitHub, or run `hexaship retry " + id + " --note \"what to change\"`."
	case c.Running > 0:
		return ChecksRunning, fmt.Sprintf("Waiting for GitHub checks to finish (%d running).", c.Running)
	case c.Total == 0:
		return e.noChecks(ctx, id, remote, head)
	}
	return "", ""
}

// yesWaits says, for the job, why a yes by by cannot merge it yet as far as GitHub's checks go. Empty means they allow it.
func (e *Engine) yesWaits(ctx context.Context, j *core.Job, by string) string {
	state, words := e.checksNow(ctx, j.ID, j.Remote, j.PR, j.Head)
	switch {
	case state == checksSilent && by == ByApproveForMe:
		return neverReported
	case state == checksSilent:
		return ""
	case words == startingWords && by != ByApproveForMe:
		return words + " " + sayAgain
	}
	return words
}

const movedWords = "The pull request has a newer version than the one checked."

// checkNames is ": build, test". The names come from the repo's workflows, so they are cut short and can hold nothing that
// reads as a command or as the end of our sentence.
func checkNames(names []string) string {
	var out []string
	for _, n := range names {
		n = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			switch {
			case r == '`' || r == '"':
				return -1
			case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
				return ' '
			}
			return r
		}, n)), " ")
		if r := []rune(n); len(r) > 40 {
			n = string(r[:40]) + "..."
		}
		if n != "" {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return ""
	}
	if len(out) > 3 {
		out = append(out[:3], fmt.Sprintf("and %d more", len(out)-3))
	}
	return ": " + strings.Join(out, ", ")
}

// waitingWords matches the sentences checksNow writes, at the start of a reason.
var waitingWords = regexp.MustCompile("^(Waiting for GitHub checks to finish \\(\\d+ running\\)\\." +
	"|Waiting for GitHub checks to start\\.( Say yes again once they start\\.)?" +
	"|GitHub checks failed.*?what to change\"`\\." +
	"|Could not read GitHub's checks, so this is not ready yet\\." +
	"|The pull request has a newer version than the one checked\\. Run `hexaship retry [^`]*` to check it\\.)")

const untestedStart, notRunStart = "NOT TESTED:", "Browser check not run:"

// settingsStart begins what a job says about its pull request's .hexaship.json.
const settingsStart = "Read .hexaship.json before your yes:"

// cutReady takes away the part of a reason that depends on GitHub's checks: the ready sentence, the words for what it waits
// on, or what an earlier approve said when the checks stood in the way. cut is false when the reason has no such part.
func cutReady(reason string) (rest string, cut bool) {
	for _, p := range []string{approvalReason, "Checked, but "} {
		if after, ok := strings.CutPrefix(reason, p); ok {
			return strings.TrimSpace(after), true
		}
	}
	if m := waitingWords.FindString(reason); m != "" {
		return strings.TrimSpace(reason[len(m):]), true
	}
	if strings.HasPrefix(reason, "GitHub still has checks running") || strings.HasPrefix(reason, "GitHub shows a check that failed") {
		for _, p := range []string{untestedStart, settingsStart, notRunStart} {
			if i := strings.Index(reason, p); i >= 0 {
				return reason[i:], true
			}
		}
		return "", true
	}
	return reason, false
}

// withChecks puts what GitHub's checks are waiting on where "ready for your yes" stood, and the other way round once they
// passed (words is empty). When none ever reported it stays ready and says so (checksSilent).
func withChecks(reason, state, words string) string {
	reason = strings.Replace(reason, " "+silentWords, "", 1) // said again below while it is so
	if state == checksSilent {
		return withChecks(reason, "", "") + " " + silentWords
	}
	rest, cut := cutReady(reason)
	switch {
	case words == "" && !cut:
		return reason
	case words == "" && strings.HasPrefix(rest, untestedStart):
		return "Checked, but " + rest
	case words == "":
		words = approvalReason
	}
	return strings.TrimSpace(words + " " + rest)
}

// NotRun is the browser checks that were left out of this job's checks, "name: why." each and each once, from its history.
func NotRun(events []core.Event) []string {
	var out []string
	for _, ev := range events {
		if ev.Kind != "note" || ev.Text == "" {
			continue
		}
		if n := strings.TrimPrefix(ev.Text, "Left out: "); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func (e *Engine) notRun(ctx context.Context, id string) ([]string, error) {
	evs, err := e.Store.Events(ctx, id)
	return NotRun(evs), err
}

// notRunList is them in one line, each cut short.
func notRunList(notRun []string) string {
	var out []string
	for _, n := range notRun {
		if r := []rune(n); len(r) > 200 {
			n = string(r[:200]) + "..."
		}
		out = append(out, strings.TrimSuffix(n, "."))
	}
	return strings.Join(out, "; ") + "."
}

// notRunSays is the sentence a job that waits says about them.
func notRunSays(notRun []string) string { return notRunStart + " " + notRunList(notRun) }

// recordNotRun puts into the record of a yes which browser checks had not run when it was given, once for a version. The
// person's words stay as they are.
func (e *Engine) recordNotRun(ctx context.Context, j *core.Job) error {
	notRun, err := e.notRun(ctx, j.ID)
	if err != nil {
		return plain(err, "The job's history could not be read, so it was not approved. Try again.")
	}
	if len(notRun) == 0 {
		return nil
	}
	ds, err := e.Store.Decisions(ctx, j.ID)
	if err != nil || slices.ContainsFunc(ds, func(d core.Decision) bool { return d.Action == "not-run" && d.Head == j.Head }) {
		return err
	}
	return e.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "not-run", By: "hexaship",
		Why: "Browser checks not run when the yes was given: " + notRunList(notRun), At: e.now()})
}
