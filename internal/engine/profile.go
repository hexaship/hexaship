package engine

// Where a job's checks come from, and the .hexaship.json Hexaship adds to a pull request while the default branch has none.
// The settings are always read from outside the change being checked (core.ResolveProfile); the job's copy is only written
// to, and read to tell the person when it differs.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/hexaship/hexaship/internal/core"
)

// settingsEvent marks that Hexaship put a .hexaship.json into the job's copy; its text is that file's hash. Bookkeeping.
const settingsEvent = "settings-added"

const settingsMessage = "Add .hexaship.json, Hexaship's check settings"

// chosen is where the job's check settings come from now.
func (e *Engine) chosen(ctx context.Context, j *core.Job) (core.ProfileChoice, error) {
	raw, err := e.Work.ReadBase(ctx, j.RepoDir, j.Base, core.ProfileFile)
	if err != nil && !errors.Is(err, core.ErrNotFound) {
		return core.ProfileChoice{}, err
	}
	return core.ResolveProfile(j.Remote, raw, err == nil)
}

// profile is chosen, read. why tells the person why nothing can be checked with it.
func (e *Engine) profile(ctx context.Context, j *core.Job) (p core.Profile, c core.ProfileChoice, why string, err error) {
	again := " Fix that file, then run `hexaship resume " + j.ID + "`."
	c, err = e.chosen(ctx, j)
	var local *core.LocalProfileError
	switch {
	case errors.As(err, &local):
		return p, c, local.Error() + again, nil
	case err != nil:
		return p, c, "", err
	case c.Raw == nil:
		return p, c, noProfile, nil
	}
	if err := json.Unmarshal(c.Raw, &p); err != nil { // main's: this computer's is read before it is chosen
		return p, c, "", err
	}
	p.Repo = j.Remote                  // the check boxes get the hosts a person allowed for it
	if p.Start == "" && p.Test == "" { // nothing could show that a change works
		why = noWayToTest
		if c.Local != "" {
			why = "This repo has no web page to open and no test command, so a change cannot be checked. Add \"test\" to " +
				c.Local + ", then run `hexaship resume " + j.ID + "`."
		}
	}
	return p, c, why, nil
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// keepSettings puts the .hexaship.json of the job's change right and returns the new head, empty when nothing was written.
// While the default branch has none it is a copy of the file on this computer, written by the host over anything the agent
// put there. Once the default branch has one, a copy added earlier becomes the branch's, so the pull request adds nothing.
func (e *Engine) keepSettings(ctx context.Context, j *core.Job, c core.ProfileChoice) (head string, err error) {
	if c.Raw == nil {
		return "", nil
	}
	added := e.eventText(ctx, j.ID, settingsEvent)
	if c.Local == "" {
		if added == "" {
			return "", nil
		}
		// Only our own untouched copy: anything else is a change somebody made, and is shown to the person instead.
		cur, err := e.Work.ReadCommit(ctx, j.WorkDir, "HEAD", core.ProfileFile)
		if err != nil || digest(cur) != added {
			return "", nil
		}
	} else if added != digest(c.Raw) {
		// Before the write, so a run killed in between still knows the file is ours.
		if err := e.Store.AddEvent(ctx, core.Event{JobID: j.ID, At: e.now(), Kind: settingsEvent, Text: digest(c.Raw)}); err != nil {
			return "", err
		}
	}
	return e.Work.PutFile(ctx, j.WorkDir, core.ProfileFile, c.Raw, settingsMessage)
}

// settingsInPR looks at the version that was checked. used is what its checks ran with. adds: the pull request adds the file.
// differs: its copy is not what it was checked with, or not what is in use now. Whatever cannot be told counts as differing.
// The copy never decides how anything is checked.
func (e *Engine) settingsInPR(ctx context.Context, j *core.Job, used core.ProfileChoice, head string) (adds, differs bool) {
	if used.Local == "" && e.eventText(ctx, j.ID, settingsEvent) == "" {
		return false, false
	}
	now, err := e.chosen(ctx, j)
	if err != nil || now.Raw == nil {
		return used.Local != "", true
	}
	got, err := e.Work.ReadCommit(ctx, j.WorkDir, head, core.ProfileFile)
	if err != nil {
		return false, true
	}
	if now.Local == "" { // the default branch has one now
		return false, !bytes.Equal(got, now.Raw)
	}
	return true, !bytes.Equal(got, used.Raw) || !bytes.Equal(got, now.Raw)
}
