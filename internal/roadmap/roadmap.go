// Package roadmap turns a goal into milestones and tickets: it saves the draft in Home, and puts exactly that draft on
// GitHub after the person said yes. It never prints.
package roadmap

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/plan"
	"github.com/hexaship/hexaship/internal/prtext"
)

// GitHub is what this package needs; every call uses the person's own login.
type GitHub interface {
	Remote(ctx context.Context, repoDir string) (remote, defaultBranch string, err error)
	Private(ctx context.Context, remote string) (bool, error)
	Milestones(ctx context.Context, remote string) ([]github.Item, error)
	CreateMilestone(ctx context.Context, remote, title, description string) (int, error)
	Tickets(ctx context.Context, remote string, milestone int) ([]github.Item, error)
	CreateTicket(ctx context.Context, remote string, milestone int, title, body string) (int, error)
}

type Planner interface {
	Goal(ctx context.Context, tool, dir, goal string) ([]plan.Milestone, error)
}

type Exporter interface {
	Export(ctx context.Context, repoDir, base, dir string) (sha string, err error)
}

// Draft is one plan. ID is made from what GitHub would get, so a yes to an id is a yes to that text.
type Draft struct {
	ID         string           `json:"id"`
	Remote     string           `json:"remote"`
	Base       string           `json:"base"`
	SHA        string           `json:"sha"` // the version of the code the plan was made from
	Goal       string           `json:"goal"`
	Private    bool             `json:"private"`
	Milestones []plan.Milestone `json:"milestones"`
	Created    time.Time        `json:"created"`
	Said       string           `json:"said,omitempty"` // the person's yes
	SaidAt     time.Time        `json:"said_at,omitzero"`
	// Numbers holds what is on GitHub already: "1" is the first milestone, "1.2" its second ticket.
	Numbers map[string]int `json:"numbers,omitempty"`
	// Trying is set while something is being created. Left set, the last run stopped in between.
	Trying time.Time `json:"trying,omitzero"`
}

// Settle is how long GitHub's lists may lag behind a create. After a run that stopped in between, Hexaship waits that
// long before it looks for what is already there.
var Settle = 30 * time.Second

// Counts says how many milestones and tickets the draft holds.
func (d *Draft) Counts() (milestones, tickets int) {
	for _, m := range d.Milestones {
		tickets += len(m.Tickets)
	}
	return len(d.Milestones), tickets
}

// Done says whether all of the draft is on GitHub.
func (d *Draft) Done() bool {
	m, t := d.Counts()
	return len(d.Numbers) == m+t
}

var (
	idRe = regexp.MustCompile(`^[0-9a-f]{8}$`)
	// an at sign written as an HTML entity is still a mention on GitHub
	atEntityRe = regexp.MustCompile(`&(#0*64;|#[xX]0*40;|commat;)`)
)

const zwsp = "\u200b"

// clean makes agent-written text safe to show and to publish, before the person sees it: what is shown is what is created.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r >= 0x7f && r < 0xa0 || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2060 && r <= 0x2069 || r == 0xfeff || r >= 0xe0000 && r <= 0xe007f {
			return -1
		}
		return r
	}, s)
	s, _ = prtext.Scrub(s)
	s = strings.ReplaceAll(s, "<!--", "<! --") // nothing hidden on GitHub
	// Nobody is pinged by an agent's words. Invisible, and taken out again when a ticket is read (package engine).
	s = strings.ReplaceAll(s, "@", "@"+zwsp)
	s = atEntityRe.ReplaceAllString(s, "&"+zwsp+"$1")
	return strings.TrimSpace(s)
}

func oneLine(s string) string { return strings.Join(strings.Fields(clean(s)), " ") }

func (d *Draft) sum() string {
	b, _ := json.Marshal([]any{d.Remote, d.Goal, d.Milestones})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:4])
}

func dir() string { return filepath.Join(core.Home(), "plans") }

func (d *Draft) save() error {
	if err := os.MkdirAll(dir(), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir(), d.ID+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir(), d.ID+".json"))
}

// Load reads a saved plan.
func Load(id string) (*Draft, error) {
	missing := fmt.Errorf("There is no plan %q. Make one with: hexaship plan \"your goal\".", id)
	if !idRe.MatchString(id) {
		return nil, missing
	}
	b, err := os.ReadFile(filepath.Join(dir(), id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, missing
	}
	if err != nil {
		return nil, err
	}
	var d Draft
	if err := json.Unmarshal(b, &d); err != nil || d.ID != id || d.sum() != id {
		return nil, fmt.Errorf("The saved plan %s was changed after it was shown, so it is not used. Make a new one with `hexaship plan`.", id)
	}
	return &d, nil
}

// New plans goal from a clean export of the base branch and saves the draft. Nothing is written to GitHub.
func New(ctx context.Context, gh GitHub, ex Exporter, pl Planner, repoDir, goal, tool string) (*Draft, error) {
	remote, base, err := gh.Remote(ctx, repoDir)
	if err != nil {
		return nil, fmt.Errorf("%s (%w)", core.NotARepo(), err)
	}
	private, err := gh.Private(ctx, remote)
	if err != nil {
		return nil, err
	}
	work := filepath.Join(core.Home(), "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return nil, err
	}
	var r [6]byte
	rand.Read(r[:])
	files := filepath.Join(work, "goal-"+hex.EncodeToString(r[:]))
	defer os.RemoveAll(files)
	sha, err := ex.Export(ctx, repoDir, base, files)
	if err != nil {
		return nil, err
	}
	ms, err := pl.Goal(ctx, tool, files, goal)
	if err != nil {
		return nil, err
	}
	return Keep(Draft{Remote: remote, Base: base, SHA: sha, Goal: goal, Private: private, Milestones: ms})
}

// Keep saves a draft, whoever wrote its words, so that it is shown and said yes to like any plan. Nothing is written to
// GitHub. Only what the person can be shown is kept: the milestones and tickets are cleaned first.
func Keep(in Draft) (*Draft, error) {
	ms := in.Milestones
	for i := range ms {
		ms[i].Title, ms[i].Summary = oneLine(ms[i].Title), clean(ms[i].Summary)
		for k := range ms[i].Tickets {
			t := &ms[i].Tickets[k]
			t.Title, t.Body, t.DoneWhen = oneLine(t.Title), clean(t.Body), clean(t.DoneWhen)
		}
	}
	// Cleaning can empty a title or make two alike; GitHub would refuse halfway through creating.
	if err := plan.CheckTitles(ms); err != nil {
		return nil, fmt.Errorf("The plan cannot be used (%w). Run `hexaship plan` again.", err)
	}
	d := &Draft{Remote: in.Remote, Base: in.Base, SHA: in.SHA, Goal: in.Goal, Private: in.Private, Milestones: ms, Created: time.Now().UTC()}
	d.ID = d.sum()
	if old, err := Load(d.ID); err == nil {
		return old, nil // the same plan again: keep what is already on GitHub
	}
	return d, d.save()
}

// lock lets only one process publish a plan at a time.
func lock(id string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir(), id+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("This plan is being created right now. Wait a moment, then run `hexaship plan show " + id + "`.")
	}
	return func() { f.Close() }, nil
}

// Publish creates the milestones and tickets of plan id after the person's yes (said). Run again, it creates only what is
// missing. notes says, in plain words, what was found on GitHub and left as it was.
func Publish(ctx context.Context, gh GitHub, id, said string) (d *Draft, notes []string, err error) {
	if _, err := Load(id); err != nil {
		return nil, nil, err
	}
	release, err := lock(id)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	if d, err = Load(id); err != nil {
		return nil, nil, err
	}
	if d.Done() {
		return d, []string{"This plan is already on GitHub. Nothing new was created."}, nil
	}
	if d.Private { // the yes was for a private repo: look again before anything is written
		private, err := gh.Private(ctx, d.Remote)
		if err != nil {
			return d, nil, err
		}
		if !private {
			d.Private, d.Said, d.SaidAt = false, "", time.Time{}
			if err := d.save(); err != nil {
				return d, nil, err
			}
			return d, nil, fmt.Errorf("%s is public now, so anyone could read this plan. Nothing more was created. Show it again (hexaship plan show %s) and ask before running approve again.", d.Remote, d.ID)
		}
	}
	if d.Said == "" {
		d.Said, d.SaidAt = said, time.Now().UTC()
	}
	if d.Numbers == nil {
		d.Numbers = map[string]int{}
	}
	if err := d.save(); err != nil { // the yes is on record before anything happens on GitHub
		return d, nil, err
	}
	if !d.Trying.IsZero() {
		select {
		case <-ctx.Done():
			return d, nil, ctx.Err()
		case <-time.After(time.Until(d.Trying.Add(Settle))):
		}
	}
	record := func(key string, n int) error {
		d.Numbers[key], d.Trying = n, time.Time{}
		return d.save()
	}
	trying := func() error {
		d.Trying = time.Now().UTC()
		return d.save()
	}
	var have []github.Item
	if have, err = gh.Milestones(ctx, d.Remote); err != nil {
		return d, nil, err
	}
	for i, m := range d.Milestones {
		mk := fmt.Sprint(i + 1)
		num := d.Numbers[mk]
		if num == 0 {
			mark := marker(d.ID, mk)
			for _, h := range have {
				if strings.Contains(h.Body, mark) {
					num = h.Number
				}
			}
			for _, h := range have {
				if num == 0 && strings.EqualFold(h.Title, m.Title) {
					num = h.Number
					notes = append(notes, fmt.Sprintf("Milestone %q was already on GitHub and was left as it is.", m.Title))
				}
			}
			if num == 0 {
				if err := trying(); err != nil {
					return d, notes, err
				}
				if num, err = gh.CreateMilestone(ctx, d.Remote, m.Title, m.Summary+"\n\n"+mark); err != nil {
					return d, notes, err
				}
			}
			if err := record(mk, num); err != nil {
				return d, notes, err
			}
		}
		var tickets []github.Item
		listed := false
		for k, t := range m.Tickets {
			tk := fmt.Sprintf("%d.%d", i+1, k+1)
			if d.Numbers[tk] != 0 {
				continue
			}
			if !listed {
				if tickets, err = gh.Tickets(ctx, d.Remote, num); err != nil {
					return d, notes, err
				}
				listed = true
			}
			mark, n := marker(d.ID, tk), 0
			for _, h := range tickets {
				if strings.Contains(h.Body, mark) {
					n = h.Number
				}
			}
			for _, h := range tickets {
				if n == 0 && strings.EqualFold(h.Title, t.Title) {
					n = h.Number
					notes = append(notes, fmt.Sprintf("Ticket #%d %q was already there and was left as it is.", n, t.Title))
				}
			}
			if n == 0 {
				if err := trying(); err != nil {
					return d, notes, err
				}
				if n, err = gh.CreateTicket(ctx, d.Remote, num, t.Title, Body(t)+"\n\n"+mark); err != nil {
					return d, notes, err
				}
			}
			if err := record(tk, n); err != nil {
				return d, notes, err
			}
		}
	}
	return d, notes, nil
}

// Body is a ticket's text as it goes to GitHub, without the hidden line that stops it being made twice.
func Body(t plan.Ticket) string { return t.Body + "\n\nDone when: " + t.DoneWhen }

func marker(id, key string) string { return "<!-- hexaship:plan:" + id + ":" + key + " -->" }
