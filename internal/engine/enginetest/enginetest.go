// Package enginetest holds in-memory fakes of everything the engine talks to, for tests of engine and cli.
package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/risk"
)

// H wires an Engine to fakes. Change a field or a hook before calling the engine.
type H struct {
	Eng    *engine.Engine
	Store  *Store
	Agents *Agents
	Plan   *Planner
	Work   *Work
	Check  *Check
	Gate   *Gate
	GH     *GitHub
}

func New(t testing.TB) *H {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	h := &H{Store: NewStore(), Agents: &Agents{Tools: []string{"claude", "codex"}}, Plan: &Planner{},
		Work:  &Work{Files: []string{"app.go"}, Profile: `{"build":"make","start":"make run","test":"make test"}`, Taken: map[string]bool{}},
		Check: &Check{}, Gate: &Gate{}, GH: &GitHub{Head: "head1ab", PRNum: 7}}
	h.Eng = &engine.Engine{Store: h.Store, Agents: h.Agents, Planner: h.Plan, Work: h.Work, Check: h.Check,
		Gate: h.Gate, GitHub: h.GH, Self: "/bin/hexaship", Poll: 5 * time.Millisecond, Reserved: risk.Reserved, Marked: risk.Marked,
		Settle: time.Millisecond, Look: time.Millisecond, ChecksWait: 50 * time.Millisecond,
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}
	return h
}

// ---- store

type Store struct {
	records      []core.Record
	EventsErr    error // when set, reading a job's history fails
	DecisionsErr error // when set, reading a job's decisions fails

	mu     sync.Mutex
	jobs   []*core.Job
	events map[string][]core.Event
	decs   map[string][]core.Decision
	halted bool
	claims map[string]bool
	slots  int
	line   []string // the job ids waiting for a slot, in order
}

func NewStore() *Store {
	return &Store{events: map[string][]core.Event{}, decs: map[string][]core.Decision{}, claims: map[string]bool{}}
}

func (s *Store) CreateJob(_ context.Context, j *core.Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.ID = fmt.Sprintf("j%d", len(s.jobs)+1)
	j.Created = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	j.Updated = j.Created
	c := *j
	s.jobs = append(s.jobs, &c)
	return nil
}

func (s *Store) find(id string) *core.Job {
	for _, j := range s.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

func (s *Store) Job(_ context.Context, id string) (*core.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.find(id)
	if j == nil {
		return nil, core.ErrNotFound
	}
	c := *j
	return &c, nil
}

func (s *Store) Jobs(context.Context) ([]*core.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*core.Job
	for i := len(s.jobs) - 1; i >= 0; i-- {
		c := *s.jobs[i]
		out = append(out, &c)
	}
	return out, nil
}

func (s *Store) Update(_ context.Context, id string, fn func(*core.Job) error) (*core.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.find(id)
	if j == nil {
		return nil, core.ErrNotFound
	}
	c := *j
	if err := fn(&c); err != nil {
		return nil, err
	}
	*j = c
	r := c
	return &r, nil
}

func (s *Store) AddEvent(_ context.Context, e core.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events[e.JobID] = append(s.events[e.JobID], e)
	return nil
}

func (s *Store) AddRecord(_ context.Context, r core.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, r)
	return nil
}

func (s *Store) Records(context.Context) ([]core.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]core.Record(nil), s.records...), nil
}

func (s *Store) Events(_ context.Context, id string) ([]core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.EventsErr != nil {
		return nil, s.EventsErr
	}
	return append([]core.Event(nil), s.events[id]...), nil
}

func (s *Store) AddDecision(_ context.Context, d core.Decision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decs[d.JobID] = append(s.decs[d.JobID], d)
	return nil
}

func (s *Store) Decisions(_ context.Context, id string) ([]core.Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.DecisionsErr != nil {
		return nil, s.DecisionsErr
	}
	return append([]core.Decision(nil), s.decs[id]...), nil
}

func (s *Store) Halted(context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.halted, nil
}

func (s *Store) SetHalted(_ context.Context, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.halted = on
	return nil
}

func (s *Store) Claim(_ context.Context, id string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims[id] {
		return nil, core.ErrClaimed
	}
	s.claims[id] = true
	return func() { s.mu.Lock(); delete(s.claims, id); s.mu.Unlock() }, nil
}

func (s *Store) Slot(_ context.Context, max int) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slots >= max {
		return nil, core.ErrNoSlot
	}
	s.slots++
	var once sync.Once
	return func() { once.Do(func() { s.mu.Lock(); s.slots--; s.mu.Unlock() }) }, nil
}

func (s *Store) Queue(id string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.line, id) {
		s.line = append(s.line, id)
	}
	return func() { s.Leave(id) }, nil
}

func (s *Store) Leave(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.line = slices.DeleteFunc(s.line, func(x string) bool { return x == id })
}

func (s *Store) Queued(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.line, id)
}

func (s *Store) Enter(_ context.Context, id string, max int, _ time.Duration) (func(), int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ahead := len(s.line)
	if i := slices.Index(s.line, id); i >= 0 {
		ahead = i
	}
	if ahead == 0 && s.slots < max {
		s.slots++
		s.line = slices.DeleteFunc(s.line, func(x string) bool { return x == id })
		var once sync.Once
		return func() { once.Do(func() { s.mu.Lock(); s.slots--; s.mu.Unlock() }) }, 0, nil
	}
	if !slices.Contains(s.line, id) {
		s.line = append(s.line, id)
	}
	return nil, ahead, core.ErrNoSlot
}

// Hold makes the job look claimed by a process that is gone or busy; the returned func lets go.
func (s *Store) Hold(id string) func() {
	s.mu.Lock()
	s.claims[id] = true
	s.mu.Unlock()
	return func() { s.mu.Lock(); delete(s.claims, id); s.mu.Unlock() }
}

func (s *Store) Close() error { return nil }

// ---- agents and planner

type Agents struct {
	mu    sync.Mutex
	Tools []string
	On    func(ctx context.Context, r core.AgentRequest) (core.AgentResult, error)
	Reqs  []core.AgentRequest
}

func (a *Agents) Available(context.Context) []string { return a.Tools }

func (a *Agents) Run(ctx context.Context, r core.AgentRequest) (core.AgentResult, error) {
	a.mu.Lock()
	a.Reqs = append(a.Reqs, r)
	on := a.On
	a.mu.Unlock()
	if on != nil {
		return on(ctx, r)
	}
	return core.AgentResult{Text: "done", SessionID: "sess1"}, nil
}

func (a *Agents) Requests() []core.AgentRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]core.AgentRequest(nil), a.Reqs...)
}

type Planner struct {
	mu        sync.Mutex
	PlanFn    func(ctx context.Context, j *core.Job) (core.Plan, error)
	ChecksFn  func(ctx context.Context, j *core.Job) (json.RawMessage, error)
	Notes     []string   // returned with the checks, as dropped checks
	PlanJobs  []core.Job // copies of every job handed to Plan or ChecksWithNotes
	ProfileFn func(ctx context.Context, repoDir, tool string) (core.Profile, error)
	// Sources and Packages are what was read from the repo's files, shown with the proposal.
	Sources     map[string]string
	Packages    []core.Package
	ProfileBase []string // the base each Profile call was asked for
	PlanCalls   int
	ChecksCalls int
}

func (p *Planner) Plan(ctx context.Context, j *core.Job) (core.Plan, error) {
	p.mu.Lock()
	p.PlanCalls++
	p.PlanJobs = append(p.PlanJobs, *j)
	fn := p.PlanFn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, j)
	}
	return core.Plan{Title: "Add the thing", Slug: "add-the-thing", Summary: "Adds the thing.", Steps: []string{"write it", "test it"}, Risk: "low"}, nil
}

func (p *Planner) ChecksWithNotes(ctx context.Context, j *core.Job) (json.RawMessage, []string, error) {
	p.mu.Lock()
	p.ChecksCalls++
	p.PlanJobs = append(p.PlanJobs, *j)
	fn, notes := p.ChecksFn, p.Notes
	p.mu.Unlock()
	if fn != nil {
		raw, err := fn(ctx, j)
		return raw, notes, err
	}
	return json.RawMessage(`{"checks":[{"name":"the thing shows up"}]}`), notes, nil
}

// Jobs returns copies of the jobs the planner saw, in order.
func (p *Planner) Jobs() []core.Job {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]core.Job(nil), p.PlanJobs...)
}

func (p *Planner) Profile(ctx context.Context, repoDir, base, tool string) (core.Proposal, error) {
	p.mu.Lock()
	p.ProfileBase = append(p.ProfileBase, base)
	p.mu.Unlock()
	if p.ProfileFn != nil {
		pr, err := p.ProfileFn(ctx, repoDir, tool)
		return core.Proposal{Profile: pr, Sources: p.Sources, Packages: p.Packages}, err
	}
	return core.Proposal{Profile: core.Profile{Build: "make", Start: "make run", Test: "make test"}, Sources: p.Sources, Packages: p.Packages}, nil
}

// ---- workspace and checker

type Work struct {
	// Delta is what Changes finds between the main branch and the checked version; DeltaErr is its error.
	Delta    []receipt.Change
	DeltaErr error
	mu       sync.Mutex
	Files    []string // what Changed reports; set to nil for "builder changed nothing"
	Profile  string   // .hexaship.json on the base branch; "" means missing
	Rules    string   // .hexaship.rules.json on the base branch; "" means missing
	Taken    map[string]bool
	Branches []string
	Removed  []string
	Commits  int
	CreateOn func(dir string) error
	Imported []string
	Exports  []string               // dirs handed to Export
	ExportFn func(dir string) error // runs inside Export; the folder exists while the planner runs
	Changed2 []string               // when set, Changed returns these instead of Files (the work folder's own list)
	Puts     [][]byte               // what Hexaship wrote into the job's copy, in order
	Copy     string                 // .hexaship.json in the job's copy, at any commit; "" means missing
}

func (w *Work) PutFile(_ context.Context, _, _ string, data []byte, _ string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Puts = append(w.Puts, append([]byte{}, data...))
	w.Copy = string(data)
	return "commit1", nil
}

func (w *Work) ReadCommit(context.Context, string, string, string) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Copy == "" {
		return nil, core.ErrNotFound
	}
	return []byte(w.Copy), nil
}

func (w *Work) Export(_ context.Context, _, _, dir string) (string, error) {
	w.mu.Lock()
	fn := w.ExportFn
	w.Exports = append(w.Exports, dir)
	w.mu.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if fn != nil {
		if err := fn(dir); err != nil {
			return "", err
		}
	}
	return "base1", nil
}

func (w *Work) Create(_ context.Context, _, _, _, branch, dir string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Taken[branch] {
		return "", errors.New("branch exists")
	}
	w.Branches = append(w.Branches, branch)
	return "base1", nil
}

func (w *Work) Changes(_ context.Context, _, base, head string, want func(string) bool) ([]receipt.Change, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []receipt.Change
	for _, c := range w.Delta {
		if want(c.Path) {
			out = append(out, c)
		}
	}
	return out, w.DeltaErr
}

func (w *Work) Changed(context.Context, string, string) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Changed2 != nil {
		return w.Changed2, nil
	}
	return w.Files, nil
}

func (w *Work) ChangedIn(ctx context.Context, dir, base, _ string) ([]string, error) {
	return w.Changed(ctx, dir, base)
}

func (w *Work) CommitAll(context.Context, string, string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Commits++
	return "commit1", nil
}

func (w *Work) Head(context.Context, string) (string, error) { return "commit1", nil }

func (w *Work) ReadBase(_ context.Context, _, _, path string) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := w.Profile
	if path == ".hexaship.rules.json" {
		b = w.Rules
	}
	if b == "" {
		return nil, core.ErrNotFound
	}
	return []byte(b), nil
}

func (w *Work) Remove(_ context.Context, _, dir string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Removed = append(w.Removed, dir)
	return nil
}

func (w *Work) Checkout(_ context.Context, dir string) (string, error) { return dir + ".clean", nil }

func (w *Work) Import(_ context.Context, _, _, sha string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Imported = append(w.Imported, sha)
	return nil
}

func (w *Work) RemovedDirs() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.Removed...)
}

type Check struct {
	mu       sync.Mutex // parallel jobs prepare at the same time (TestJobLimit)
	Err      error
	Profiles []core.Profile // the settings each check was prepared with; read once the jobs are done
	Needs    []core.Needs   // what each was told the boxes need
}

func (c *Check) Prepare(dir string, p core.Profile, _ json.RawMessage, _ string, needs core.Needs) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Profiles = append(c.Profiles, p)
	c.Needs = append(c.Needs, needs)
	return dir + "/check.sh", c.Err
}

// ---- gate

type Gate struct {
	mu      sync.Mutex
	On      func(ctx context.Context, r core.GateRequest, progress func(string)) (core.GateResult, error)
	Runs    []core.GateRequest
	Stopped int
	OnStop  func()
}

func (g *Gate) Run(ctx context.Context, r core.GateRequest, progress func(string)) (core.GateResult, error) {
	g.mu.Lock()
	g.Runs = append(g.Runs, r)
	on := g.On
	g.mu.Unlock()
	if on != nil {
		return on(ctx, r, progress)
	}
	progress("review passed")
	progress("browser checks passed")
	if r.AskPush != nil {
		why, err := r.AskPush(ctx, "base1", "head1ab")
		if err != nil {
			return core.GateResult{}, err
		}
		if why != "" {
			return core.GateResult{Step: core.StepPush, Reason: why, Head: "head1ab", Review: "passed", Reviewer: "codex (its own default model)"}, nil
		}
	}
	return core.GateResult{Passed: true, Head: "head1ab", PR: 7, PRURL: "https://github.com/acme/app/pull/7", Review: "passed",
		Reviewer: "codex (its own default model)"}, nil
}

func (g *Gate) Stop(context.Context, *core.Job) error {
	g.mu.Lock()
	g.Stopped++
	on := g.OnStop
	g.mu.Unlock()
	if on != nil {
		on()
	}
	return nil
}

func (g *Gate) RunCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.Runs)
}

// ---- github

type GitHub struct {
	mu           sync.Mutex
	Head         string // the PR's head right now
	PRNum        int
	Author       string // default "app/hexaship"
	State        string // default OPEN
	Files        []string
	Base         string // default "main"
	Behind       int
	Private      bool
	Subjects     []string // merge subjects
	Titles       []string // titles written by SetPR
	NotPassing   bool
	Failed       bool // with NotPassing: a check failed, not just unfinished
	ChecksErr    error
	ChecksCalls  int
	OnChecks     func() // runs inside Checks
	NoChecks     bool   // GitHub lists no check at all
	Workflows    bool   // the repo has GitHub Actions workflows
	Mergeable    string
	LoginErr     error
	ApproveErr   error
	MergeErr     error
	OnApprove    func() // runs inside Approve, to simulate a push meanwhile
	OnMerge      func()
	Approved     []string // heads
	Merged       []string
	RequiredOnly []bool // for each merge: whether it judged GitHub's checks by the required ones (core.RequiredOnly)
	Closed       []int
	// The branches on GitHub: name to the commit it ends at. HeadRef and HeadRepo say where the pull request is made from.
	Tips          map[string]string
	HeadRef       string
	HeadRepo      string
	Deleted       []string
	CloseErr      error  // when set, closing the pull request fails
	OnDelete      func() // runs inside DeleteBranch, before it deletes
	DeleteErr     error
	BranchTipErr  error
	HeadBranchErr error
	Body          string // the description now
	Title         string
	SetPRErr      error
	OnSetPR       func() // runs inside SetPR, to simulate a push meanwhile
	SetPRCalls    int
	PicturesErr   error
	PicFiles      []string // files handed to Pictures, last call
	PicPrefix     string
	IssueTitle    string
	IssueBody     string
	MergeSawDec   int // decisions seen by the store when Merge was called; set by SawDecisions
	Store         *Store
	JobID         string

	ReviewDecision string
	Reviews        []core.Review // the person's own
	ReviewsErr     error
	OnPR           func()          // runs before PR answers
	NeedsReview    bool            // the branch's rules ask for a review
	RulesUnknown   bool            // GitHub would not show the rules
	NoWrite        map[string]bool // logins that cannot write to the repo; everyone else can
	CanWriteErr    error

	Required    []string          // the checks the main branch requires (RequiredChecks)
	FailedNames []string          // with NotPassing and Failed: the names that failed (default "test")
	CheckText   map[string]string // what each failed check said (FailedCheckText)
	OnCheckText func()            // runs inside FailedCheckText

	// After a merge: the commit it made (default MergeSHAOf the head), and what main's CI and deploys say at each read. Landed is
	// asked with the number of the read, from 1; with none, every read is green.
	MergeSHA          string
	MergeCommitErr    error
	MergeCommitMisses int // the first reads of the merge commit that fail, as when GitHub is a moment late
	Landed            func(call int) ([]core.Seen, error)
	LandedCalls       int
	LandedSHAs        []string
}

// MergeSHAOf is the merge commit the fake makes for a pull request head.
func MergeSHAOf(head string) string { return fmt.Sprintf("%040x", []byte("merge-of-"+head)) }

func (g *GitHub) MergeCommit(context.Context, string, int) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.MergeCommitMisses > 0 {
		g.MergeCommitMisses--
		return "", errors.New("GitHub has not said yet")
	}
	if g.MergeCommitErr != nil {
		return "", g.MergeCommitErr
	}
	if g.MergeSHA != "" {
		return g.MergeSHA, nil
	}
	return MergeSHAOf(g.Head), nil
}

func (g *GitHub) CommitState(_ context.Context, _, sha string) ([]core.Seen, error) {
	g.mu.Lock()
	g.LandedCalls++
	n, fn := g.LandedCalls, g.Landed
	g.LandedSHAs = append(g.LandedSHAs, sha)
	g.mu.Unlock()
	if fn == nil {
		return []core.Seen{{Kind: core.SeenWorkflow, Name: "ci", State: core.SeenOK}}, nil
	}
	return fn(n)
}

func (g *GitHub) RequiredChecks(context.Context, string, string) ([]string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Required, true
}

func (g *GitHub) FailedCheckText(_ context.Context, _, _, name string) (string, error) {
	g.mu.Lock()
	on := g.OnCheckText
	g.mu.Unlock()
	if on != nil {
		on()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.CheckText[name], nil
}

func (g *GitHub) CanWrite(_ context.Context, _, login string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.NoWrite[login], g.CanWriteErr
}

func (g *GitHub) ReviewRequired(context.Context, string, string) (bool, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.NeedsReview, !g.RulesUnknown
}

func (g *GitHub) AllReviews(context.Context, string, int) ([]core.Review, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Reviews, g.ReviewsErr
}

func (g *GitHub) Remote(context.Context, string) (string, string, error) {
	return "acme/app", "main", nil
}

func (g *GitHub) Issue(context.Context, string, int) (string, string, error) {
	return g.IssueTitle, g.IssueBody, nil
}

func (g *GitHub) Login(context.Context, string) (string, error) { return "/gh", g.LoginErr }

func (g *GitHub) Opened(_ context.Context, _, author string) (bool, error) {
	return strings.HasPrefix(author, "app/"), nil
}

func (g *GitHub) PR(context.Context, string, int) (core.PR, error) {
	g.mu.Lock()
	on := g.OnPR
	g.mu.Unlock()
	if on != nil {
		on()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	a, st, base := g.Author, g.State, g.Base
	if base == "" {
		base = "main"
	}
	if a == "" {
		a = "app/hexaship"
	}
	if st == "" {
		st = "OPEN"
	}
	return core.PR{Number: g.PRNum, Head: g.Head, Author: a, State: st, ChecksPassing: !g.NotPassing, ChecksFailed: g.NotPassing && g.Failed, Mergeable: g.Mergeable, Body: g.Body, Files: g.Files,
		Base: base, Behind: g.Behind, Private: g.Private, ReviewDecision: g.ReviewDecision}, nil
}

// Checks follows NotPassing and Failed, as PR does. It lists one check unless NoChecks.
func (g *GitHub) Checks(context.Context, string, int) (core.Checks, error) {
	g.mu.Lock()
	g.ChecksCalls++
	on := g.OnChecks
	g.mu.Unlock()
	if on != nil {
		on()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c := core.Checks{Head: g.Head, Total: 1}
	if g.NoChecks {
		c.Total = 0
	}
	switch {
	case g.NotPassing && g.Failed && len(g.FailedNames) > 0:
		c.Failed = append([]string(nil), g.FailedNames...)
	case g.NotPassing && g.Failed:
		c.Failed = []string{"test"}
	case g.NotPassing:
		c.Running = 2
	}
	return c, g.ChecksErr
}

func (g *GitHub) HasWorkflows(context.Context, string, string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Workflows, nil
}

func (g *GitHub) SetBehind(n int) { g.mu.Lock(); g.Behind = n; g.mu.Unlock() }

func (g *GitHub) SetHead(h string) { g.mu.Lock(); g.Head = h; g.mu.Unlock() }

func (g *GitHub) Approve(ctx context.Context, _ string, _ int, head, _ string) error {
	g.mu.Lock()
	fn, err := g.OnApprove, g.ApproveErr
	g.mu.Unlock()
	if fn != nil {
		fn()
	}
	if err != nil {
		return err
	}
	if err := core.Guarded(ctx); err != nil { // the real client asks right before it posts
		return err
	}
	g.mu.Lock()
	g.Approved = append(g.Approved, head)
	g.mu.Unlock()
	return nil
}

func (g *GitHub) Merge(ctx context.Context, _ string, _ int, head, subject string) error {
	g.mu.Lock()
	g.Subjects = append(g.Subjects, subject)
	g.RequiredOnly = append(g.RequiredOnly, core.IsRequiredOnly(ctx))
	fn, err, st, id := g.OnMerge, g.MergeErr, g.Store, g.JobID
	g.mu.Unlock()
	if st != nil {
		ds, _ := st.Decisions(ctx, id)
		g.mu.Lock()
		g.MergeSawDec = len(ds)
		g.mu.Unlock()
	}
	if fn != nil {
		fn()
	}
	if err != nil {
		return err
	}
	if err := core.Guarded(ctx); err != nil { // the real client asks right before it merges
		return err
	}
	g.mu.Lock()
	g.Merged = append(g.Merged, head)
	g.State = "MERGED"
	g.mu.Unlock()
	return nil
}

func (g *GitHub) ClosePR(_ context.Context, _ string, n int, _ string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.CloseErr != nil {
		return g.CloseErr
	}
	g.Closed = append(g.Closed, n)
	return nil
}

func (g *GitHub) HeadBranch(context.Context, string, int) (string, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.HeadRef, g.HeadRepo, g.HeadBranchErr
}

func (g *GitHub) BranchTip(_ context.Context, _, branch, _ string) (string, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	sha, ok := g.Tips[branch]
	return sha, ok, g.BranchTipErr
}

func (g *GitHub) DeleteBranch(_ context.Context, _, branch, _ string) error {
	g.mu.Lock()
	on := g.OnDelete
	g.mu.Unlock()
	if on != nil {
		on()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.DeleteErr != nil {
		return g.DeleteErr
	}
	g.Deleted = append(g.Deleted, branch)
	delete(g.Tips, branch)
	return nil
}

func (g *GitHub) SetPR(_ context.Context, _ string, _ int, title, body, _ string) error {
	g.mu.Lock()
	fn, err := g.OnSetPR, g.SetPRErr
	g.SetPRCalls++
	g.mu.Unlock()
	if fn != nil {
		fn()
	}
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.Body = body
	if title != "" {
		g.Title = title
		g.Titles = append(g.Titles, title)
	}
	g.mu.Unlock()
	return nil
}

func (g *GitHub) Pictures(_ context.Context, remote, _, prefix string, files []string) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.PicFiles, g.PicPrefix = files, prefix
	if g.PicturesErr != nil {
		return nil, g.PicturesErr
	}
	var urls []string
	for i := range files {
		urls = append(urls, fmt.Sprintf("https://github.com/%s/raw/%s/%s/%02d.png", remote, "c0ffee0123456789012345678901234567890123", prefix, i+1))
	}
	return urls, nil
}
