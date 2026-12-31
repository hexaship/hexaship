package engine

// The watch after a merge Hexaship made: for a window, main's CI runs, deploys and commit statuses for the merge commit are read,
// and a health URL is asked, so that a red main, a failed deploy or an app that stopped answering is not found by luck. It only
// reads. It never re-runs, reverts, pushes or posts anything. Package github does the reading, package health the asking.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/health"
)

const (
	watchEvery = 30 * time.Second // how often the health URL is asked, and main is read during the first minutes
	// After watchFast, main is read once a minute: the health URL is still asked every 30 seconds, but GitHub's API is not
	// asked as often, and a failed check seldom turns up late. The last read is at the end of the window, whatever the pace.
	watchFast = 5 * time.Minute
	watchSlow = time.Minute
	// healthMisses is how many probes in a row must fail before the app counts as not answering.
	healthMisses = 2
	watchEvent   = "watch"
)

func (e *Engine) watchPoll() time.Duration {
	if e.WatchEvery > 0 {
		return e.WatchEvery
	}
	return watchEvery
}

func (e *Engine) watchPause(ctx context.Context, d time.Duration) error {
	if e.Pause != nil {
		return e.Pause(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (e *Engine) probe(ctx context.Context, url string) health.Answer {
	if e.Probe != nil {
		return e.Probe(ctx, url)
	}
	return health.Probe(ctx, url)
}

// beginWatch is the watch a job that was just merged starts with, or nil when there is none to keep: the setting is 0, or
// GitHub would not say which commit the merge made (told in the job's history, so a missing watch is never silent).
func (e *Engine) beginWatch(ctx context.Context, j *core.Job) *core.MergeWatch {
	s := core.ReadSettings()
	minutes := s.WatchMinutes()
	if minutes == 0 {
		return nil
	}
	var sha string
	var err error
	for try := 0; try < 3; try++ { // GitHub may take a moment to say which commit a merge made
		if sha, err = e.GitHub.MergeCommit(ctx, j.Remote, j.PR); err == nil || e.watchPause(ctx, 2*time.Second) != nil {
			break
		}
	}
	if err != nil {
		e.note(ctx, j.ID, "info", "Merged, but the commit the merge made could not be read, so main was not watched: "+err.Error())
		return nil
	}
	now := e.now()
	return &core.MergeWatch{Commit: sha, Base: j.Base, Started: now, Ends: now.Add(time.Duration(minutes) * time.Minute), Minutes: minutes,
		Health: s.HealthURL(j.Remote)}
}

// Follow watches the merge of a job, claimed for as long as it does, until the window ends, and writes the result. A job that is
// not merged, has no watch, or whose result is written is left alone; a job another process is already watching is too, which
// is how it never has two watchers. It goes on from what was saved, so a restart within the window loses nothing.
func (e *Engine) Follow(ctx context.Context, id string) (*core.Job, error) {
	j, err := e.Store.Job(ctx, id)
	if err != nil || j.State != core.Merged || !j.Watch.Pending() {
		return j, err
	}
	release, err := e.Store.Claim(ctx, id)
	if err != nil {
		if errors.Is(err, core.ErrClaimed) {
			return j, nil
		}
		return j, err
	}
	defer release()
	if j, err = e.Store.Job(ctx, id); err != nil || !j.Watch.Pending() {
		return j, err
	}
	every := e.watchPoll()
	if now := e.now(); !now.Before(j.Watch.Ends) && j.Watch.Polled.Before(j.Watch.Ends.Add(-2*every)) {
		// The window is over and nobody was looking at its end.
		return e.watchEnd(ctx, j, true)
	}
	for {
		if e.halted(ctx) {
			return j, ErrHalted // saved as it stands; a restart within the window goes on
		}
		if j, err = e.watchRead(ctx, j); err != nil {
			return j, err
		}
		left := j.Watch.Ends.Sub(e.now())
		if left <= 0 {
			return e.watchEnd(ctx, j, false)
		}
		if err := e.watchPause(ctx, min(every, left)); err != nil {
			return j, err
		}
	}
}

// watchRead reads main and the health URL once, saves what it saw, and tells the person of anything that newly went red. What
// it saves is worked out from the job as stored right then, not from what this process last held: the person may have
// dismissed the entry meanwhile.
func (e *Engine) watchRead(ctx context.Context, j *core.Job) (*core.Job, error) {
	now := e.now()
	w0 := j.Watch
	// main is read every poll at first, then once a minute, and always at the end of the window and on the first look after a restart
	readMain := now.Sub(w0.Started) < watchFast || now.Sub(w0.ReadAt) >= watchSlow-e.watchPoll()/2 || !now.Before(w0.Ends)
	var read []core.Seen
	var rerr error
	if readMain {
		read, rerr = e.GitHub.CommitState(ctx, j.Remote, w0.Commit)
		if ctx.Err() != nil {
			return j, ctx.Err()
		}
	}
	// The repo's health URL as it is now, so that changing or removing it during the window counts from the next look.
	url := core.ReadSettings().HealthURL(j.Remote)
	var answer *health.Answer
	if url != "" {
		a := e.probe(ctx, url)
		if ctx.Err() != nil {
			return j, ctx.Err()
		}
		answer = &a
	}
	var fresh []core.Seen
	var after core.MergeWatch
	nj, err := e.Store.Update(context.WithoutCancel(ctx), j.ID, func(j *core.Job) error {
		if j.Watch == nil {
			return core.ErrNotFound
		}
		w := *j.Watch // changed as a copy: the saved one is replaced whole
		w.Polled = now
		if readMain {
			w.ReadAt = now
			if rerr == nil { // otherwise the last words stand
				w.Seen, w.Reads = carry(w.Seen, read), w.Reads+1
			}
		}
		if url != w.Health {
			w.Misses = 0
			w.Seen = withoutHealth(w.Seen)
			w.HealthGone = url == "" && w.Health != "" || url == "" && w.HealthGone
			w.Health = url
		}
		if answer != nil {
			w.Answer = fmt.Sprintf("%s at %s", answer.Words, now.Local().Format("15:04"))
			if answer.OK {
				w.Misses = 0
			} else {
				w.Misses++
			}
			h := core.Seen{Kind: core.SeenHealth, Name: "health URL", State: core.SeenOK, Link: core.HealthShown(w.Health)}
			switch {
			case answer.OK:
			case w.Misses >= healthMisses:
				h.State, h.Detail = core.SeenFailed, answer.Words
			default:
				h.State, h.Detail = core.SeenPending, answer.Words
			}
			w.Seen = append(withoutHealth(w.Seen), h)
		}
		for _, s := range w.Seen {
			if s.State == core.SeenFailed && !slices.ContainsFunc(w.Failed, func(f core.Seen) bool { return f.Key() == s.Key() }) {
				fresh = append(fresh, s)
			}
		}
		if len(fresh) > 0 {
			w.Failed = slices.Concat(w.Failed, fresh)
			w.Attention, w.Dismissed = true, false
		}
		j.Watch, after = &w, w
		return nil
	})
	if err != nil {
		return j, err
	}
	if len(fresh) > 0 { // after it is saved: what the inbox shows is what the history says
		e.note(ctx, j.ID, watchEvent, wentRed(j.ID, fresh, after))
	}
	return nj, nil
}

// carry is what a read says, with what an earlier read said about a source this one could not read. The health URL's own
// entry is kept as it was: it comes from the probe, not from GitHub.
func carry(before, now []core.Seen) []core.Seen {
	unread := map[string]bool{}
	for _, s := range now {
		if s.State == core.SeenUnread {
			unread[s.Kind] = true
		}
	}
	var out []core.Seen
	for _, s := range before {
		if s.Kind == core.SeenHealth || unread[s.Kind] && s.State != core.SeenUnread {
			out = append(out, s)
		}
	}
	for _, s := range now {
		if s.State == core.SeenUnread && slices.ContainsFunc(out, func(k core.Seen) bool { return k.Kind == s.Kind }) {
			continue // an earlier read of this source stands
		}
		out = append(out, s)
	}
	return out
}

func withoutHealth(seen []core.Seen) []core.Seen {
	return slices.DeleteFunc(slices.Clone(seen), func(s core.Seen) bool { return s.Kind == core.SeenHealth })
}

// wentRed is what a person reads when something newly failed: what, with the link, and the last health answer.
func wentRed(id string, fresh []core.Seen, w core.MergeWatch) string {
	var b strings.Builder
	b.WriteString("Main went red after the merge. ")
	for _, s := range fresh {
		b.WriteString(s.Text() + ". ")
	}
	if w.Health != "" {
		b.WriteString("Last health answer: " + w.Answer + ". ")
	}
	b.WriteString("Run `hexaship dismiss " + id + "` once you have seen it.")
	return b.String()
}

// watchEnd writes the result and stops the watch. missed says nobody was looking when the window ended.
func (e *Engine) watchEnd(ctx context.Context, j *core.Job, missed bool) (*core.Job, error) {
	var text string
	nj, err := e.Store.Update(context.WithoutCancel(ctx), j.ID, func(j *core.Job) error {
		if j.Watch == nil {
			return core.ErrNotFound
		}
		w := *j.Watch
		w.Done = true
		var attention bool
		w.Result, attention = result(w, missed)
		if attention {
			// What was already told and dismissed stays dismissed; only something new brings the job back.
			if slices.ContainsFunc(w.Seen, func(s core.Seen) bool { return notGreen(s) && find(w.Failed, s) == nil }) {
				w.Dismissed = false
			}
			w.Attention = true
		}
		j.Watch, text = &w, w.Result
		return nil
	})
	if err != nil {
		return j, err
	}
	e.note(ctx, j.ID, watchEvent, text)
	return nj, nil
}

// result is the sentence for the job page when the window is over, and whether the person is to look.
func result(w core.MergeWatch, missed bool) (string, bool) {
	var notOK []core.Seen
	for _, s := range w.Seen {
		if notGreen(s) {
			notOK = append(notOK, s)
		}
	}
	healthLine := ""
	switch {
	case w.HealthGone:
		healthLine = " The health URL was taken away during the watch, so health was not watched to the end."
	case w.Health == "":
		healthLine = " No health URL set, so only CI and deploys were watched."
	case w.Answer != "":
		healthLine = " Last health answer: " + w.Answer + "."
	}
	at := ""
	if !w.Polled.IsZero() {
		at = " at " + w.Polled.Local().Format("15:04")
	}
	if missed {
		last := "nothing, main was never read."
		switch {
		case w.Reads > 0 && len(notOK) == 0 && len(w.Failed) == 0:
			last = "all green."
		case w.Reads > 0 || len(w.Failed) > 0:
			last = strings.Join(texts(slices.Concat(w.Failed, notOKOnly(notOK, w.Failed))), " ")
		}
		return "The watch ended while Hexaship was not running; last seen" + at + ": " + last + healthLine, w.Reads == 0 || len(notOK) > 0 || len(w.Failed) > 0
	}
	if w.Reads == 0 {
		return fmt.Sprintf("Watched %d minutes, but main could not be read, so nothing was checked.", w.Minutes) + healthLine, true
	}
	if len(notOK) == 0 && len(w.Failed) == 0 {
		line := fmt.Sprintf("Watched %d minutes, all green.", w.Minutes)
		if len(w.Seen) == 0 || len(w.Seen) == 1 && w.Seen[0].Kind == core.SeenHealth {
			line += " GitHub listed no CI runs, deploys or statuses for this commit."
		}
		return line + healthLine, false
	}
	var parts []string
	for _, s := range w.Failed {
		t := s.Text() + "."
		if now := find(w.Seen, s); now != nil && now.State == core.SeenOK {
			t = strings.TrimSuffix(t, ".") + "; it was green again at the end."
		}
		parts = append(parts, t)
	}
	parts = append(parts, texts(notOKOnly(notOK, w.Failed))...)
	return fmt.Sprintf("Watched %d minutes. Not all green: ", w.Minutes) + strings.Join(parts, " ") + healthLine, true
}

// notGreen says whether a thing at the end of the watch counts against it. One missed answer of the health URL does not: only
// two in a row do, and then it is failed.
func notGreen(s core.Seen) bool {
	return s.State != core.SeenOK && !(s.Kind == core.SeenHealth && s.State == core.SeenPending)
}

func texts(v []core.Seen) []string {
	out := make([]string, 0, len(v))
	for _, s := range v {
		out = append(out, s.Text()+".")
	}
	return out
}

// notOKOnly is the ones in notOK that were not already named as failed.
func notOKOnly(notOK, failed []core.Seen) []core.Seen {
	return slices.DeleteFunc(slices.Clone(notOK), func(s core.Seen) bool {
		return slices.ContainsFunc(failed, func(f core.Seen) bool { return f.Key() == s.Key() })
	})
}

func find(seen []core.Seen, like core.Seen) *core.Seen {
	if i := slices.IndexFunc(seen, func(s core.Seen) bool { return s.Key() == like.Key() }); i >= 0 {
		return &seen[i]
	}
	return nil
}

// Dismiss is the person saying they have seen what a watch found: the job leaves the inbox. A new red thing brings it back.
func (e *Engine) Dismiss(ctx context.Context, id, by string) (*core.Job, error) {
	nothing := plain(nil, "Nothing to dismiss: job %s has no watch result waiting for you. Run `hexaship inbox`.", id)
	nj, err := e.Store.Update(ctx, id, func(j *core.Job) error {
		if !j.Watch.InInbox() { // asked inside the transaction: it may have been dismissed since it was read
			return nothing
		}
		w := *j.Watch
		w.Dismissed = true
		j.Watch = &w
		return nil
	})
	if err != nil {
		if errors.Is(err, nothing) {
			j, _ := e.Store.Job(ctx, id)
			return j, err
		}
		return nil, err
	}
	e.note(ctx, id, watchEvent, "Dismissed by "+by+".")
	return nj, nil
}

// ResumeWatches starts the watch again, by spawn (which runs the job's own process), for every merged job whose window is still
// open or whose result was never written, and that no process holds. A job already being watched is left alone: the claim
// decides, so a spawn that loses it does nothing.
func (e *Engine) ResumeWatches(ctx context.Context, spawn func(id string) error) []string {
	if e.halted(ctx) { // the stop switch is on: a watch started now would stop at once
		return nil
	}
	jobs, err := e.Store.Jobs(ctx)
	if err != nil {
		return nil
	}
	var started []string
	for _, j := range jobs {
		if j.State != core.Merged || !j.Watch.Pending() || e.Running(ctx, j.ID) {
			continue
		}
		if spawn(j.ID) == nil {
			started = append(started, j.ID)
		}
	}
	return started
}
