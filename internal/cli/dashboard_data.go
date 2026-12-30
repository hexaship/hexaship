package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
)

// dashJob is a job as the page shows it: what status prints, and a few more facts of the same stored job.
type dashJob struct {
	JobView
	Repo     string    `json:"repo"`
	Ticket   int       `json:"ticket,omitempty"`
	Reviewer string    `json:"reviewer,omitempty"`
	Checked  string    `json:"checked_version,omitempty"` // the version that passed and may be approved
	Created  string    `json:"created"`
	Updated  string    `json:"updated"`
	Rejected bool      `json:"rejected"`
	Yes      *dashYes  `json:"yes,omitempty"`      // the person's approval, once merged
	Asker    string    `json:"asker,omitempty"`    // "planner" or "reviewer" when the job waits for an answer
	Question string    `json:"question,omitempty"` // what it asks
	Doing    *dashStep `json:"doing,omitempty"`    // the step under way while a worker checks or merges
}

type dashStep struct {
	Step  string `json:"step"`
	Since string `json:"since"`
}

type dashYes struct {
	Words   string `json:"words"`
	Version string `json:"version"`
	At      string `json:"at"`
	Relayed bool   `json:"relayed,omitempty"` // passed on by an agent or script, not typed here or at a terminal
}

func stamp(t time.Time) string { return t.Format(time.RFC3339Nano) }

func (a *App) dashJob(ctx context.Context, j *core.Job) (dashJob, error) {
	d := dashJob{JobView: a.view(ctx, j), Repo: j.Remote, Ticket: j.Ticket, Reviewer: j.Reviewer,
		Created: stamp(j.Created), Updated: stamp(j.Updated)}
	if j.Plan.Title != "" {
		d.Title = j.Plan.Title // status cuts it to fit a terminal
	}
	if j.Passed != "" && j.Passed == j.Head {
		d.Checked = j.Passed
	}
	if (j.State == core.Checking || j.State == core.Merging) && !d.Interrupted && !d.Queued {
		evs, err := a.Eng.Store.Events(ctx, j.ID)
		if err != nil {
			return d, err
		}
		if step, since := engine.Doing(j.State, evs); step != "" {
			d.Doing = &dashStep{step, stamp(since)}
		}
	}
	ds, err := a.Eng.Store.Decisions(ctx, j.ID)
	if err != nil {
		return d, err
	}
	for _, dec := range ds {
		switch {
		case dec.Action == "reject":
			d.Rejected = true
		case dec.Action == "approve" && dec.By == "person" && j.State == core.Merged:
			d.Yes = &dashYes{dec.Why, dec.Head, stamp(dec.At), dec.Via == core.ViaRelayed}
		}
	}
	if j.State == core.NeedsYou {
		if j.Need == core.NeedAnswer {
			_, q, found := strings.Cut(j.Reason, "only you can decide: ")
			if !found {
				q = j.Reason
			}
			d.Asker, d.Question = "planner", q
		} else if _, q, found := strings.Cut(j.Reason, core.ReviewAsks); found && j.Need == core.NeedHelp {
			q, _, _ = strings.Cut(q, " Fix it by hand or run `hexaship retry ")
			d.Asker, d.Question = "reviewer", q
		}
	}
	return d, nil
}

func (d *dash) jobs(w http.ResponseWriter, r *http.Request) {
	ctx, a := r.Context(), d.app
	const unread = "Could not read the jobs. Run `hexaship status` to see why."
	jobs, err := a.Eng.Store.Jobs(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, unread)
		return
	}
	halted, err := a.Eng.Store.Halted(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, unread)
		return
	}
	out, errs := make([]dashJob, len(jobs)), make([]error, len(jobs))
	aFew(len(jobs), func(i int) { out[i], errs[i] = a.dashJob(ctx, jobs[i]) })
	if errors.Join(errs...) != nil {
		fail(w, http.StatusBadGateway, unread)
		return
	}
	reply(w, http.StatusOK, map[string]any{"jobs": out, "halted": halted})
}

// moment is one thing that happened to a job, to the nanosecond, so events and decisions fall in the right order.
type moment struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // an event's kind, or "decision"
	Text string    `json:"text"` // for a decision: its action
	Why  string    `json:"why,omitempty"`
	// Relayed marks a decision whose words an agent or script passed on.
	Relayed bool `json:"relayed,omitempty"`
}

type shot struct {
	File string `json:"file"`
	Name string `json:"name"`
}

var shotFile = regexp.MustCompile(`^[0-9]{2}\.png$`)

const shotMax = 8 << 20

// job is exactly what `show <id> --json` prints, with the story and the pictures of the last check run beside it.
func (d *dash) job(w http.ResponseWriter, r *http.Request, id string) {
	ctx, a := r.Context(), d.app
	j, err := a.Eng.Store.Job(ctx, id)
	if err != nil {
		fail(w, http.StatusNotFound, "No job "+id+". Run `hexaship status` to see the ids.")
		return
	}
	var out bytes.Buffer
	view := *a
	view.Out, view.Err, view.pos = &out, io.Discard, []string{id}
	if _, err := view.show(ctx, true); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	extra, err := a.dashJob(ctx, j)
	evs, eerr := a.Eng.Store.Events(ctx, id)
	ds, derr := a.Eng.Store.Decisions(ctx, id)
	halted, herr := a.Eng.Store.Halted(ctx)
	if err != nil || eerr != nil || derr != nil || herr != nil {
		fail(w, http.StatusBadGateway, "Could not read job "+id+". Run `hexaship show "+id+"` to see why.")
		return
	}
	story := []moment{}
	for _, e := range evs {
		if !engine.Bookkeeping(e.Kind) && !slices.Contains([]string{"base", "planbase", "reviewed", "note"}, e.Kind) {
			story = append(story, moment{At: e.At, Kind: e.Kind, Text: e.Text})
		}
	}
	for _, dec := range ds {
		// The page calls an approval the person's yes. The setting's is told by its own event, "Approve for me is merging it".
		if dec.By == engine.ByApproveForMe && dec.Action == "approve" {
			continue
		}
		story = append(story, moment{At: dec.At, Kind: "decision", Text: dec.Action, Why: dec.Why, Relayed: dec.Via == core.ViaRelayed})
	}
	sort.SliceStable(story, func(i, k int) bool { return story[i].At.Before(story[k].At) })
	shots, checkedHead := []shot{}, ""
	if res, err := check.ReadResult(filepath.Join(core.Home(), "checks", id)); err == nil {
		checkedHead = res.Head
		for _, s := range res.Scenarios {
			if file, ok := strings.CutPrefix(s.Screenshot, "shots/"); ok && shotFile.MatchString(file) {
				shots = append(shots, shot{file, s.Name})
			}
		}
	}
	reply(w, http.StatusOK, map[string]any{"job": json.RawMessage(bytes.TrimSpace(out.Bytes())), "extra": extra,
		"story": story, "shots": shots, "checks_head": checkedHead, "halted": halted, "hosts": hostsShown(j, engine.AskedHosts(evs))})
}

// hostsShown is what the job's page offers about hosts: while the job waits because of its checks, those they asked for
// (asked, written by the host) that its repo still does not allow; and those the repo allows, to take back. Empty when there
// is neither. The job's reason is never read for this: agents write parts of it.
func hostsShown(j *core.Job, asked []string) map[string]any {
	h, err := core.ReadHosts(j.Remote)
	if err != nil {
		return nil
	}
	offered := []map[string]string{}
	if j.State == core.NeedsYou && j.Need == core.NeedHelp {
		for _, host := range notAllowed(core.Hosts{Allowed: h.Allowed, Asked: asked}) {
			offered = append(offered, map[string]string{"host": host, "means": check.Meaning(j.Remote, host)})
		}
	}
	if len(offered) == 0 && len(h.Allowed) == 0 {
		return nil
	}
	return map[string]any{"repo": j.Remote, "asked": offered, "allowed": append([]string{}, h.Allowed...)}
}

// shot sends one picture of the last check run. Both parts of the path are checked, and a link is not followed: the folder
// holds what an untrusted app drew. What is opened is what is checked and read. The shots folder itself is written by the
// host only: a box draws into a temporary folder, and package check copies each picture from there.
func (d *dash) shot(w http.ResponseWriter, id, file string) {
	if !shotFile.MatchString(file) {
		fail(w, http.StatusNotFound, "No such picture.")
		return
	}
	dir := filepath.Join(core.Home(), "checks", id, "shots")
	if di, err := os.Lstat(dir); err != nil || !di.IsDir() {
		fail(w, http.StatusNotFound, "No such picture.")
		return
	}
	b, err := box.ReadFile(filepath.Join(dir, file), shotMax) // O_NOFOLLOW; a regular file, no larger than this
	if err != nil {
		fail(w, http.StatusNotFound, "No such picture.")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(b)
}
