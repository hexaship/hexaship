package engine

// What only a real person may approve (ARCHITECTURE.md, rule 5): a change to payments, sign-in, customer data or the
// pipeline is approved at a terminal or in the dashboard, never by words someone else passes on. A change to the pipeline is
// also not pushed until a person has allowed the push of that exact commit.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// sensitiveEvent holds, for the latest checked version, the categories only a person may approve; bookkeeping.
const sensitiveEvent = "sensitive"

// ErrPersonOnly is an approval passed on by someone else for a change only the person may approve.
var ErrPersonOnly = errors.New("only a person at a terminal or in the dashboard can approve this")

var personOnly = []string{"payments", "sign-in", "customer-data", "secrets", "pipeline"}

const rulesUnread = "whatever .hexaship.rules.json on the main branch lists (it cannot be read)"

// notChecked is a version checked by an older Hexaship that kept no note of what it touches: what cannot be read counts.
const notChecked = "something not yet known (an older Hexaship checked this version without noting what it touches; `hexaship retry` checks it again)"

// marks returns, for each category only a person may approve, the changed files in it: by their names, and by the repo's
// rules on the main branch. unread means those rules may have named more than is known.
func (e *Engine) marks(ctx context.Context, j *core.Job, files []string) (found map[string][]string, unread bool, err error) {
	found = map[string][]string{}
	add := func(what, file string) {
		if slices.Contains(personOnly, what) && !slices.Contains(found[what], file) {
			found[what] = append(found[what], file)
		}
	}
	for _, f := range files {
		for _, t := range fileRisk(f) {
			add(t, f)
		}
	}
	rules, err := e.Work.ReadBase(ctx, j.RepoDir, j.Base, ".hexaship.rules.json")
	if errors.Is(err, core.ErrNotFound) || err == nil && e.Marked == nil {
		return found, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	marked, err := e.Marked(append([]byte{}, rules...), files)
	if err != nil {
		return found, true, nil
	}
	for what, fs := range marked {
		for _, f := range fs {
			add(what, f)
		}
	}
	return found, false, nil
}

// sensitiveNote is what the sensitive event holds: the changed files in each category, and whether the rules were unreadable.
type sensitiveNote struct {
	Files  map[string][]string `json:"files,omitempty"`
	Unread bool                `json:"unread,omitempty"`
}

// readNote reads the event's text: JSON, or the older plain list of categories.
func readNote(text string) sensitiveNote {
	var n sensitiveNote
	if strings.HasPrefix(text, "{") && json.Unmarshal([]byte(text), &n) == nil {
		return n
	}
	n.Files = map[string][]string{}
	for _, t := range strings.Split(text, ", ") {
		switch {
		case t == rulesUnread:
			n.Unread = true
		case t != "":
			n.Files[t] = nil
		}
	}
	return n
}

// noteSensitive keeps what the repo's rules and the file names say about the version just checked.
func (e *Engine) noteSensitive(ctx context.Context, j *core.Job, files []string) error {
	found, unread, err := e.marks(ctx, j, files)
	if err != nil {
		return err
	}
	n := sensitiveNote{Files: map[string][]string{}, Unread: unread}
	for _, t := range personOnly {
		if len(found[t]) > 0 {
			n.Files[t] = found[t]
		}
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return e.Store.AddEvent(ctx, core.Event{JobID: j.ID, At: e.now(), Kind: sensitiveEvent, Text: string(b)})
}

// lastNote is what the latest checked version of the job was found to touch. found is false when no check kept a note.
func (e *Engine) lastNote(ctx context.Context, j *core.Job) (n sensitiveNote, found bool, err error) {
	evs, err := e.Store.Events(ctx, j.ID)
	if err != nil {
		return sensitiveNote{}, false, err
	}
	last := ""
	for _, ev := range evs {
		if ev.Kind == sensitiveEvent {
			last, found = ev.Text, true
		}
	}
	return readNote(last), found, nil
}

// PersonOnly says what in this job only a real person may approve; empty for an ordinary change. What cannot be read counts.
func (e *Engine) PersonOnly(ctx context.Context, j *core.Job) []string {
	set := map[string]bool{}
	for _, t := range j.Plan.Touches {
		set[t] = slices.Contains(personOnly, t)
	}
	if needsYou(j, core.NeedPush) {
		set["pipeline"] = true
	}
	n, found, err := e.lastNote(ctx, j)
	if err != nil {
		return []string{"something that could not be read"}
	}
	for t := range n.Files {
		set[t] = true
	}
	set[rulesUnread] = n.Unread
	// A built version with no note was checked before the note existed (an update over a waiting job): fail closed.
	set[notChecked] = !found && j.Head != ""
	var out []string
	for _, t := range append(slices.Clone(personOnly), rulesUnread, notChecked) {
		if set[t] {
			out = append(out, t)
		}
	}
	return out
}

// PersonOnlyNamed is PersonOnly with the changed files that caused each category, for a refusal the person will read:
// "pipeline (.hexaship.json)". A category that came from the plan alone has no file to name.
func (e *Engine) PersonOnlyNamed(ctx context.Context, j *core.Job) []string {
	what := e.PersonOnly(ctx, j)
	n, _, err := e.lastNote(ctx, j)
	if err != nil {
		return what
	}
	out := make([]string, 0, len(what))
	for _, t := range what {
		files := n.Files[t]
		if t == "customer-data" {
			t = "customer data" // in words for the person; the category keeps its name elsewhere
		}
		switch {
		case len(files) > 3:
			t += fmt.Sprintf(" (%s and %d more)", strings.Join(files[:3], ", "), len(files)-3)
		case len(files) > 0:
			t += " (" + strings.Join(files, ", ") + ")"
		}
		out = append(out, t)
	}
	return out
}

// RefuseRelayed is the answer to an approval passed on for a change only the person may approve.
func RefuseRelayed(j *core.Job, what []string) error {
	version := j.Head
	if len(version) > 8 {
		version = version[:8]
	}
	return plain(ErrPersonOnly, "Job %s touches %s, so an approval passed on by an agent or script is not accepted. Only the person can approve it, "+
		"at their own terminal (hexaship approve %s %s) or in their dashboard: ask them to.",
		j.ID, strings.Join(what, ", "), j.ID, version)
}

// askPush is the gate's question before it pushes head: a reason when the change edits the pipeline and no person has allowed
// this commit. The check settings Hexaship itself wrote into the change, the person's own from this computer, are not asked
// about: nothing in them runs on a push.
func (e *Engine) askPush(ctx context.Context, j *core.Job, settings []byte, base, head string) (string, error) {
	ds, err := e.Store.Decisions(ctx, j.ID)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(ds, func(d core.Decision) bool { return d.Action == "allow-push" && d.Head == head }) {
		return "", nil
	}
	files, err := e.Work.ChangedIn(ctx, j.WorkDir, base, head) // the commit being pushed, not what the work folder holds now
	if err != nil {
		return "", err
	}
	if settings != nil {
		if b, err := e.Work.ReadCommit(ctx, j.WorkDir, head, core.ProfileFile); err == nil && bytes.Equal(b, settings) {
			files = slices.DeleteFunc(slices.Clone(files), func(f string) bool { return f == core.ProfileFile })
		}
	}
	found, unread, err := e.marks(ctx, j, files)
	if err != nil {
		return "", err
	}
	paths := found["pipeline"]
	if len(paths) == 0 && !unread {
		return "", nil
	}
	what := "it changes how things are built, tested or shipped"
	switch {
	case len(paths) > 3:
		what += fmt.Sprintf(" (%s and %d more)", strings.Join(paths[:3], ", "), len(paths)-3)
	case len(paths) > 0:
		what += " (" + strings.Join(paths, ", ") + ")"
	default:
		what = "it may change " + rulesUnread
	}
	return what, nil
}

// allowPush records the person's yes to pushing exactly this commit and sends the job back to the gate, which checks it again
// and pushes it. It approves nothing: the merge is asked for afterwards.
func (e *Engine) allowPush(ctx context.Context, j *core.Job, commit, by, via, why string) (*core.Job, error) {
	if len(commit) < 7 || j.Head == "" || !strings.HasPrefix(j.Head, strings.ToLower(commit)) {
		return j, plain(nil, "That is not the version that waits to be pushed. Job %s is at version %s.", j.ID, j.Head[:min(8, len(j.Head))])
	}
	if err := e.Store.AddDecision(ctx, core.Decision{JobID: j.ID, Head: j.Head, Action: "allow-push", By: by, Via: via, Why: why, At: e.now()}); err != nil {
		return j, err
	}
	nj, err := e.setRaw(ctx, j.ID, core.Checking, "", "", nil)
	if err != nil {
		return j, err
	}
	return nj, nil
}
