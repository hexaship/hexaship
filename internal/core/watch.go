package core

import (
	"fmt"
	"strings"
	"time"
)

// What one thing GitHub or the health URL says: it is fine, it is red, it has not finished, or it could not be read.
const (
	SeenOK      = "ok"
	SeenFailed  = "failed"
	SeenPending = "pending"
	SeenUnread  = "unread"
	// SeenCancelled is a run that was cancelled. It is not red at once (a newer merge cancels the older one's runs when a repo
	// asks for that), but it is not green either: it is told at the end.
	SeenCancelled = "cancelled"
)

// What a Seen is of.
const (
	SeenCheck      = "check"      // a check run (an app's, not a GitHub Actions run)
	SeenWorkflow   = "workflow"   // a GitHub Actions workflow run; deploy workflows show up here
	SeenDeployment = "deployment" // a deployment, by its latest status
	SeenStatus     = "status"     // a commit status, which many deploy services report
	SeenHealth     = "health"     // the repository's health URL
)

// Seen is one thing the watch looks at, and where it stands.
type Seen struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Link   string `json:"link,omitempty"`
	Detail string `json:"detail,omitempty"` // a few words: the conclusion, the description, the last health answer
}

// Key says which thing this is, so two reads of it can be compared.
func (s Seen) Key() string { return s.Kind + "\x00" + s.Name }

// Text is the one line a person reads for it.
func (s Seen) Text() string {
	what := map[string]string{SeenCheck: "Check", SeenWorkflow: "Workflow", SeenDeployment: "Deploy", SeenStatus: "Status", SeenHealth: "Health"}[s.Kind]
	if what == "" {
		what = "Something"
	}
	t := fmt.Sprintf("%s %q %s", what, s.Name, map[string]string{SeenFailed: "failed", SeenPending: "was still running when the watch ended", SeenUnread: "could not be read", SeenCancelled: "was cancelled"}[s.State])
	if s.Kind == SeenHealth {
		t = "The health URL stopped answering"
		if s.State == SeenPending {
			t = "The health URL missed its last answer"
		}
	}
	if s.Detail != "" {
		t += " (" + s.Detail + ")"
	}
	if s.Link != "" {
		t += ": " + s.Link
	}
	return t
}

// MergeWatch is what Hexaship keeps while it follows a merge it made, for the job. It is saved with the job, so a restart
// within the window goes on from here.
type MergeWatch struct {
	Commit  string    `json:"commit"` // the merge commit on the base branch
	Base    string    `json:"base"`
	Started time.Time `json:"started"`
	Ends    time.Time `json:"ends"`
	Minutes int       `json:"minutes"`
	Health  string    `json:"health,omitempty"` // the health URL the window started with; empty: none was set
	// Seen is what was read last, by Key. Failed is every red thing seen so far, by Key, with what it said when it turned red.
	Seen   []Seen    `json:"seen,omitempty"`
	Failed []Seen    `json:"failed,omitempty"`
	Answer string    `json:"answer,omitempty"`  // the last health answer in words, with the time
	Misses int       `json:"misses,omitempty"`  // health probes in a row that failed
	Polled time.Time `json:"polled,omitempty"`  // when the watch last looked (main or the health URL); zero until it did
	ReadAt time.Time `json:"read_at,omitempty"` // when main was last read, which is less often than the health URL is asked
	Reads  int       `json:"reads,omitempty"`   // how many reads of main worked
	// HealthGone is set when the repo's health URL was taken away during the window: health was not watched to the end.
	HealthGone bool `json:"health_gone,omitempty"`
	// Done is set once the final result is written. Result is that sentence. Attention is set when the person is to look:
	// something was red, or something was not green at the end. Dismissed is the person saying they have.
	Done      bool   `json:"done,omitempty"`
	Result    string `json:"result,omitempty"`
	Attention bool   `json:"attention,omitempty"`
	Dismissed bool   `json:"dismissed,omitempty"`
}

// Open says whether the window has not ended at now.
func (w *MergeWatch) Open(now time.Time) bool { return w != nil && !w.Done && now.Before(w.Ends) }

// Pending says whether a merged job's watch still has work to do: its window has not ended, or it ended with no result written.
func (w *MergeWatch) Pending() bool { return w != nil && !w.Done }

// InInbox says whether the person is to be shown this watch: something is red or not green and they have not dismissed it.
func (w *MergeWatch) InInbox() bool { return w != nil && w.Attention && !w.Dismissed }

// Line is the watch as one plain line for the job page: what it is doing, or what it found. A watch whose window is over with
// no result written says so and what to run, and keeps what was already red. It does not say why: the stop switch, or a
// watcher on its last read, are as likely as a stopped Hexaship.
func (w *MergeWatch) Line(id string, now time.Time) string {
	red := ""
	if w != nil && len(w.Failed) > 0 {
		red = "Already red: " + strings.Join(texts(w.Failed), " ")
	}
	switch {
	case w == nil:
		return ""
	case w.Done:
		return w.Result
	case !now.Before(w.Ends):
		line := "The watch window ended at " + w.Ends.Local().Format("15:04") + " and its result is not written yet. Run `hexaship resume " + id + "` to write it."
		if red != "" {
			line = red + " " + line
		}
		return line
	case red != "":
		return "Watching until " + w.Ends.Local().Format("15:04") + ". " + red
	}
	return "Watching main's CI, deploys and health until " + w.Ends.Local().Format("15:04") + "."
}

func texts(v []Seen) []string {
	out := make([]string, 0, len(v))
	for _, s := range v {
		out = append(out, s.Text()+".")
	}
	return out
}
