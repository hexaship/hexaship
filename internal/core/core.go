// Package core holds the types and interfaces every other package agrees on. It imports nothing of ours.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Home is Hexaship's private folder. Agents never see it (see package agent).
func Home() string {
	if h := os.Getenv("HEXASHIP_HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".hexaship")
}

// GHConfigDir is the folder gh keeps the person's own login settings in: GH_CONFIG_DIR, else under XDG_CONFIG_HOME, else
// ~/.config/gh. It is absolute, or empty when there is no home folder to look in. No box ever sees it (see package box).
func GHConfigDir() string {
	d := os.Getenv("GH_CONFIG_DIR")
	if d == "" {
		if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
			d = filepath.Join(x, "gh")
		} else if h, err := os.UserHomeDir(); err == nil {
			d = filepath.Join(h, ".config", "gh")
		} else {
			return ""
		}
	}
	d, err := filepath.Abs(d)
	if err != nil {
		return ""
	}
	return d
}

// GitHubAccessError says, in plain words and with what to do, why the person's GitHub login cannot do the work. It counts as
// ErrNotSignedIn. Why has no full stop at the end.
type GitHubAccessError struct{ Why string }

func (e *GitHubAccessError) Error() string        { return e.Why }
func (e *GitHubAccessError) Is(target error) bool { return target == ErrNotSignedIn }

type State string

const (
	Planning State = "planning"
	Building State = "building"
	Checking State = "checking"  // in the gate
	NeedsYou State = "needs_you" // see Job.Need
	Merging  State = "merging"
	Merged   State = "merged"
	Stopped  State = "stopped"
	Failed   State = "failed"
)

// Need says what a job in NeedsYou waits for.
type Need string

const (
	NeedAnswer     Need = "answer"     // the planner asked something only the person can decide
	NeedApproval   Need = "approval"   // the PR passed everything; yes or no
	NeedHelp       Need = "help"       // the gate still blocks after the allowed tries
	NeedConnection Need = "connection" // a sign-in or access is missing
	NeedPush       Need = "push"       // the change edits the pipeline and is not pushed until a person allows it
)

type Job struct {
	ID        string // short, e.g. "h7k2"
	RepoDir   string // the person's checkout
	Remote    string // "owner/name"
	Request   string // the person's words, unchanged
	Ticket    int    // GitHub issue number, 0 when none
	Builder   string // "claude" or "codex"
	Reviewer  string // "claude", "codex", or empty: the builder's tool reviews
	Planner   string // "claude" or "codex"; empty on a job from before roles, which the builder plans
	Branch    string
	Base      string
	WorkDir   string // the separate copy
	Plan      Plan
	Answers   []string // the person's answers, in order
	State     State
	Need      Need
	Reason    string // one plain sentence for the person
	SessionID string // builder session, to resume
	Head      string // full SHA of the builder's latest work
	Passed    string // full SHA the gate passed; empty until it does, cleared by any new work
	PR        int
	PRURL     string
	Findings  []Finding // still open or accepted, shown to the person
	Created   time.Time
	Updated   time.Time
	Watch     *MergeWatch // set when Hexaship merged the pull request: the follow-up of main's CI, deploys and health

	// Set only on the copy handed to the planner when a retry's note is to rewrite the browser checks (never stored): the
	// person's note, and the checks as they stand. Empty on a first planning.
	CheckNote string `json:"-"`
	OldChecks []byte `json:"-"`
	// Set only on copies handed to the planner and the builder (never stored): the repo's CI and pull request rules, read
	// from the main branch, as text marked as the repo's data.
	Rules string `json:"-"`

	// Memory is the notes kept for this project and its owner, as they go into an agent's prompt, marked as data (package
	// memory). Read by the host for each step, never stored and never read from the change. Empty when there are none.
	Memory string `json:"-"`
}

type Plan struct {
	Title     string   `json:"title"`
	Slug      string   `json:"slug"` // kebab-case, for the branch
	Summary   string   `json:"summary"`
	Steps     []string `json:"steps"`
	Risk      string   `json:"risk"`      // "low", "medium" or "high"
	Touches   []string `json:"touches"`   // any of: payments, sign-in, customer-data, secrets, pipeline, database
	Questions []string `json:"questions"` // only what the person alone can decide; usually empty
	Today     []string `json:"today"`     // how the app is used before the change: addresses, labels, answers
}

// ReviewAsks starts the reason of a job that stopped because the reviewer has a question only the person can answer.
const ReviewAsks = "The review has a question only you can answer: "

// StepNotTested marks a finding that names a test nobody ran. It is shown before anything else.
const StepNotTested = "not tested"

// StepSettings marks a finding about the pull request's .hexaship.json. It is for the person; the builder is not sent it.
const StepSettings = "check settings"

// StepBox marks a finding that the check's box ran out of disk space, file watchers or memory, or could not be given the
// Node the repo asks for. The change cannot mend that, so the builder is never sent it, and a plain retry runs the checks
// again on the same version.
const StepBox = "box limit"

// StepPush is where a change that edits the pipeline stops until a person allows the push of that exact version.
const StepPush = "allow push"

// How a person's decision reached Hexaship. Anything that is not a terminal or the dashboard was passed on by someone else.
const (
	ViaTerminal  = "terminal"
	ViaDashboard = "dashboard"
	ViaRelayed   = "relayed" // an agent or script passed on the person's words
)

// DashboardPort is where `hexaship dashboard` listens unless told otherwise.
const DashboardPort = 7410

// StepSecret is where a change that holds one of the person's secrets stops: it cannot be fixed or retried, only rejected.
const StepSecret = "safety"

type Finding struct {
	ID, Step, Severity, File, Text string // Severity: error, warning, info
}

type Event struct {
	JobID string
	At    time.Time
	Kind  string // state, plan, gate, note, error
	Text  string
}

type Decision struct {
	JobID  string
	Head   string // the exact version decided on
	Action string // approve, allow-push or reject
	By     string // "person" or "hexaship"
	Via    string // for a person's approval: ViaTerminal, ViaDashboard or ViaRelayed
	Why    string
	At     time.Time
}

// Profile is .hexaship.json, read from the base branch, or while that has none from a file on this computer (ResolveProfile),
// so a change cannot loosen its own checks.
type Profile struct {
	Build string            `json:"build"` // shell, run in the repo copy; {out} is a private temp folder
	Start string            `json:"start"` // starts the web app on $PORT; empty when there is no page
	Test  string            `json:"test"`  // the repo's own tests
	Env   map[string]string `json:"env"`   // test-only values, never secrets
	// Migrate applies the repo's database migrations to the Postgres the check gives it (DATABASE_URL, PGHOST and the like), and
	// must do nothing when run again. Rollback undoes the latest one. Empty: the check does not look at migrations.
	Migrate  string `json:"migrate,omitempty"`
	Rollback string `json:"rollback,omitempty"`
	// Repo is "owner/name", set by the host so a check box can reach the hosts a person allowed for it (hosts.go). A
	// repo's own file cannot set it.
	Repo string `json:"-"`
}

// Proposal is a proposed Profile and where its commands were read from. Only the Profile is saved.
type Proposal struct {
	Profile
	// Sources names, for "install", "build" and "test", the file each command came from.
	Sources map[string]string
	// Packages are the parts of a repo that holds several (a monorepo): a change to any of them is built and tested.
	Packages []Package
}

// Package is one part of a monorepo.
type Package struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

// Needs is what a repository's default branch asks of the check boxes. The host reads it, never from the change.
type Needs struct {
	Node      NodeWant   `json:"node"`
	BoxMemory MemoryWant `json:"memory"`
}

// MemoryWant is the memory proposed for building and testing a repository, and what in it says so. MB is 0 when nothing does.
type MemoryWant struct {
	MB   int    `json:"mb"`
	What string `json:"what"`
}

// NodeWant is the Node version or range a repository asks for, and the file that says so. Empty when none does.
type NodeWant struct {
	Version string `json:"version"`
	From    string `json:"from"`
}

var (
	ErrNotFound    = errors.New("not found")
	ErrNotSignedIn = errors.New("not signed in")
	ErrLimit       = errors.New("usage limit reached")
	ErrMoved       = errors.New("the pull request changed since it was checked")
	ErrBehind      = errors.New("the main branch moved since the pull request was checked")
	// Merge refuses with one of these when a check on the pull request stands in the way.
	ErrChecksFailed  = errors.New("GitHub shows a check that failed on the pull request")
	ErrChecksPending = errors.New("GitHub still has checks running on the pull request")
	ErrNoSlot        = errors.New("every slot for a running job is taken")
	// The main branch gained .hexaship.json while a change was being checked with this computer's: check it again.
	ErrSettingsMoved = errors.New("the main branch now has .hexaship.json")
)

// ErrClaimed is what Store.Claim says when another process already holds the job.
var ErrClaimed = errors.New("this job is already being worked on by another process")

type Store interface {
	CreateJob(ctx context.Context, j *Job) error // fills ID and times
	Job(ctx context.Context, id string) (*Job, error)
	Jobs(ctx context.Context) ([]*Job, error) // newest first
	// Update runs fn on the current row in one transaction and saves the result.
	Update(ctx context.Context, id string, fn func(*Job) error) (*Job, error)
	AddEvent(ctx context.Context, e Event) error
	Events(ctx context.Context, jobID string) ([]Event, error)
	AddDecision(ctx context.Context, d Decision) error
	Decisions(ctx context.Context, jobID string) ([]Decision, error)
	// Halted is the one stop switch for all jobs.
	Halted(ctx context.Context) (bool, error)
	SetHalted(ctx context.Context, on bool) error
	// Claim gives one process the job until release or the process dies.
	Claim(ctx context.Context, id string) (release func(), err error)
	// Slot takes one of max places for a running job until release or the process dies; ErrNoSlot when all are taken.
	Slot(ctx context.Context, max int) (release func(), err error)
	// Enter asks for a slot for a claimed job in the order jobs asked: at once when nobody is in line and a slot is free, else
	// the job is put in line and ErrNoSlot says how many jobs are ahead. Ask again later; a job whose last ask is older than
	// stale is passed over. Leave takes the job out of line. Queue puts one in line without asking, Queued reads the line.
	Enter(ctx context.Context, id string, max int, stale time.Duration) (release func(), ahead int, err error)
	Leave(id string)
	Queue(id string) (release func(), err error)
	Queued(id string) bool
	Close() error
}

type AgentRequest struct {
	Tool     string // "claude" or "codex"
	Model    string // the role's model: a name, or for Claude also "sonnet" or "opus" (its newest); empty is the tool's model in settings, else its default
	Dir      string
	Prompt   string
	Schema   json.RawMessage // when set, the answer must match and lands in JSON
	Resume   string
	ReadOnly bool
	NoRun    bool // the material is untrusted: take away the tool's means to run commands or fetch pages, where it has a switch
}

type AgentResult struct {
	Text      string
	JSON      json.RawMessage
	SessionID string
	// Model is the model the run used, by name: the one the tool reported, else the one it was told to use; empty when the tool
	// chose its own and did not say.
	Model string
	// Blocked are the hosts the run's box asked for and was not given.
	Blocked []string
}

// Agents runs the person's own signed-in tools, walled off from Home and from GitHub logins.
type Agents interface {
	Available(ctx context.Context) []string
	Run(ctx context.Context, r AgentRequest) (AgentResult, error)
}

type Planner interface {
	Plan(ctx context.Context, j *Job) (Plan, error)
	// ChecksWithNotes writes browser checks from the request alone, before any code exists. Returned JSON is what package check runs.
	// The notes say, one plain sentence each, what could not be turned into a check.
	ChecksWithNotes(ctx context.Context, j *Job) (checks json.RawMessage, notes []string, err error)
	// Profile proposes a .hexaship.json for a repo that has none, from the committed files of the base branch on GitHub;
	// with no base, from those of the checkout's HEAD.
	Profile(ctx context.Context, repoDir, base, tool string) (Proposal, error)
}

type GateRequest struct {
	Job      *Job   // WorkDir is the clean copy the host made of the built change
	WorkDir  string // the job's own working copy, where the builder fixes what the gate finds
	Intent   string // request plus answers
	CheckCmd string // absolute path of an executable script; non-zero blocks
	// Settings is the .hexaship.json Hexaship itself put into the change, from this computer; nil when it put none. While the
	// version under review holds exactly that, the reviewer and the pull request are told. Once the main branch has its own,
	// the gate stops with ErrSettingsMoved.
	Settings []byte
	// Tidy, when set, runs after the builder has changed the working copy and before that is committed: what only Hexaship may
	// write is put back.
	Tidy func(context.Context) error
	// AskPush, when set, is asked right before head is pushed. A reason means a person has to allow it first: the gate
	// stops at StepPush and pushes nothing. base is the main branch commit head contains.
	AskPush func(ctx context.Context, base, head string) (why string, err error)
	// SentBack, when set, is told each time head failed the review or the checks, went back to the builder and was changed,
	// with what failed in a few fixed words. It is kept for the receipt; an error ends the run.
	SentBack func(ctx context.Context, head, why string) error
	// Lesson, when set, is told each time the builder was sent back and changed the work, for the notes kept for the project
	// (package memory): the findings (of which only the reviewer's words are kept), and for checks that failed the gate's own
	// fixed words for what did, never their output.
	Lesson func(ctx context.Context, findings []Finding, failed []string)
	// Rules is what the repo's CI and pull request checks ask, read from its main branch, for the reviewer. Repo text: data.
	Rules RepoRules
	// Step, when set, is told in fixed words each piece of work the gate starts: what a job page shows as running. The
	// gate's progress messages also say how things went, so they do not do for that.
	Step func(text string)
}

type GateResult struct {
	Passed    bool
	Step      string // where it stopped, when not passed
	Reason    string
	Findings  []Finding
	Head      string // the version the gate ended on; pushed when Passed
	Repo      string // the git folder of the clean copy, which holds Head
	Base      string // the main branch commit Head contains, when the gate looked
	SessionID string // the builder's session now; set even when Run fails
	PR        int
	PRURL     string
	// Builder and Reviewer are the tool and model of the last builder and reviewer runs of this gate run, as the receipt says
	// them; empty when none ran. Review is how the review of Head ended: "passed", "failed", or empty when none ran on it.
	Builder, Reviewer, Review string
	// BuilderProfile and ReviewerProfile name the soul (souls.go) each of those runs had; empty when none ran.
	BuilderProfile, ReviewerProfile string
	// AskedHosts are the hosts the last check of this run asked for and was not given: what the person may be offered to
	// allow. Set by the gate from the box proxy's own record, never from anything an agent or a command wrote.
	AskedHosts []string
}

// TimeoutError is a box that ran out of time: its own, box.timeout_minutes, or with Making the longer one podman has to
// make it.
type TimeoutError struct {
	After  time.Duration
	Making bool
}

func (e *TimeoutError) Error() string {
	if e.Making {
		return "podman took more than " + e.minutes() + " to make the box"
	}
	return "the box ran out of time after " + e.minutes() + " (box.timeout_minutes)"
}

func (e *TimeoutError) minutes() string {
	if n := int(e.After.Round(time.Minute) / time.Minute); n != 1 {
		return strconv.Itoa(n) + " minutes"
	}
	return "1 minute"
}

func (e *TimeoutError) Unwrap() error { return context.DeadlineExceeded }

// Ran says it in plain words for a job that was doing the step named.
func (e *TimeoutError) Ran(step, id string) string {
	if e.Making {
		return step + " could not start: " + e.Error() + ". This computer looks too slow or short of memory for it. Run " +
			"`hexaship doctor --install` to prepare the image, then `hexaship retry " + id + "`."
	}
	return step + " ran out of time after " + e.minutes() + " (box.timeout_minutes). On a small machine raise it, in the settings of " +
		"`hexaship dashboard` or as timeout_minutes under \"box\" in " + filepath.Join(Home(), "config.json") + ", then run `hexaship retry " + id + "`."
}

// AgentError names the coding tool whose run failed, so the person is told which one to sign in to.
type AgentError struct {
	Tool string
	Err  error
}

func (e *AgentError) Error() string { return e.Tool + ": " + e.Err.Error() }
func (e *AgentError) Unwrap() error { return e.Err }

// Gate updates, reviews, checks, pushes and opens the PR. It never accepts a failed check on anyone's behalf. On an error the
// result still carries Base and SessionID as far as it got.
type Gate interface {
	Run(ctx context.Context, r GateRequest, progress func(string)) (GateResult, error)
	Stop(ctx context.Context, j *Job) error
}

type PR struct {
	Number         int
	URL, Head      string
	Author         string
	State          string // OPEN, MERGED, CLOSED
	Mergeable      string
	ReviewDecision string
	ChecksPassing  bool     // no failing or pending checks; true when there are none
	ChecksFailed   bool     // at least one check finished and did not succeed
	ChecksNote     string   // with core.RequiredOnly: how the checks were judged, or which ones failed but are not required
	Files          []string // every changed file, not only the first page
	Body           string   // the description as written on GitHub
	Base           string   // the branch the PR merges into
	Behind         int      // commits on the base branch that the PR does not contain
	Private        bool     // the repo is private
}

// Checks is where GitHub's own checks on a pull request stand now.
type Checks struct {
	Head    string   // the version they are of
	Total   int      // how many GitHub lists; none may also mean it has not started them yet
	Running int      // not finished yet
	Failed  []string // the names of those that finished without succeeding
}

type GitHub interface {
	Remote(ctx context.Context, repoDir string) (remote, defaultBranch string, err error)
	Issue(ctx context.Context, remote string, n int) (title, body string, err error)
	// Login returns the gh config folder Hexaship writes to one repo with. With the Hexaship App it writes a fresh short-lived
	// login there; with the person's own login it is their gh folder, after checking that they can push. Host side only.
	Login(ctx context.Context, remote string) (dir string, err error)
	// Opened says whether a pull request by author was opened by the identity Login writes with.
	Opened(ctx context.Context, remote, author string) (bool, error)
	PR(ctx context.Context, remote string, n int) (PR, error)
	// Checks reads only the checks on the pull request; PR reads much more.
	Checks(ctx context.Context, remote string, n int) (Checks, error)
	// HasWorkflows says whether the repo has GitHub Actions workflows at ref.
	HasWorkflows(ctx context.Context, remote, ref string) (bool, error)
	// Approve and Merge use the person's own login and refuse with ErrMoved unless head is still the PR's version.
	// Merge refuses with ErrBehind when the base branch has commits the PR does not contain.
	Approve(ctx context.Context, remote string, n int, head, note string) error
	// subject is the merge commit's first line, already cleaned; GitHub adds " (#n)".
	Merge(ctx context.Context, remote string, n int, head, subject string) error
	ClosePR(ctx context.Context, remote string, n int, note string) error
	// HeadBranch names the branch pull request n is made from and the repo that holds it ("" when that repo is gone or the
	// pull request comes from a fork).
	HeadBranch(ctx context.Context, remote string, n int) (branch, repo string, err error)
	// BranchTip is the commit a branch ends at, read with the login in asDir; ok is false when the branch does not exist.
	BranchTip(ctx context.Context, remote, branch, asDir string) (sha string, ok bool, err error)
	// DeleteBranch deletes one branch of the repo with the login in asDir.
	DeleteBranch(ctx context.Context, remote, branch, asDir string) error
	// SetPR replaces the pull request's description (and its title when title is not empty) with the login in asDir.
	SetPR(ctx context.Context, remote string, n int, title, body string, asDir string) error
	// Pictures stores PNG files on Hexaship's own branch in the repo (never a checkout, never another branch),
	// as <prefix>/NN.png, and returns one link per file in order. asDir is what Login returned.
	Pictures(ctx context.Context, remote, asDir, prefix string, files []string) ([]string, error)
	// RequiredChecks is the checks branch requires, and whether its rules and protection could be read.
	RequiredChecks(ctx context.Context, remote, branch string) ([]string, bool)
	// FailedCheckText is what the failed check name said on head (its summary, the error part of its log). Untrusted text.
	FailedCheckText(ctx context.Context, remote, head, name string) (string, error)
	// MergeCommit is the commit a merged pull request made on its base branch, read from GitHub after the merge.
	MergeCommit(ctx context.Context, remote string, n int) (string, error)
	// CommitState reads, and only reads, where everything GitHub runs for the commit sha stands: check runs, GitHub Actions
	// workflow runs, deployments with their latest status, and commit statuses. A source GitHub would not show comes back as one
	// Seen in state SeenUnread; the error is for when nothing could be read.
	CommitState(ctx context.Context, remote, sha string) ([]Seen, error)
}

// NotARepo is what a command says when it is run outside a repo Hexaship can reach: where to run it, and the checkout setup
// chose when one was saved.
func NotARepo() string {
	msg := "This folder is not a GitHub repo Hexaship can reach. Run it inside a repo, for example `cd ~/code/<repo>`."
	if b, err := os.ReadFile(filepath.Join(Home(), "last-repo")); err == nil {
		if dir := strings.TrimSpace(string(b)); dir != "" {
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				msg = fmt.Sprintf("This folder is not a GitHub repo Hexaship can reach. Run it inside a repo: `cd %s` (the one setup chose).", dir)
			}
		}
	}
	return msg
}

// SaveLastRepo remembers the checkout setup chose, for NotARepo. A failure to save is not worth stopping setup for.
func SaveLastRepo(dir string) {
	if err := os.MkdirAll(Home(), 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(Home(), "last-repo"), []byte(dir+"\n"), 0o600)
	}
}
