package core

import (
	"context"
	"errors"
	"time"
)

// ErrHalted is what every approve and merge path answers while the stop switch is on.
var ErrHalted = errors.New("Everything is paused by the stop switch. Only the person can lift it; ask them.")

// ErrWithdrawn means an approval no longer stands at the moment it was to be used.
var ErrWithdrawn = errors.New("the approval no longer stands")

type guardKey struct{}

// WithGuard adds a last question to ctx, asked right before anything approves or merges on GitHub.
func WithGuard(ctx context.Context, ask func(context.Context) error) context.Context {
	return context.WithValue(ctx, guardKey{}, ask)
}

// Guarded asks it; nil when there is none or it allows.
func Guarded(ctx context.Context) error {
	if ask, ok := ctx.Value(guardKey{}).(func(context.Context) error); ok {
		return ask(ctx)
	}
	return nil
}

// IncomingPR is a pull request somebody else opened, as GitHub describes it.
type IncomingPR struct {
	Number   int    `json:"number"`
	Title    string `json:"title"`
	Author   string `json:"author"`
	Head     string `json:"head"`             // full commit id
	HeadRepo string `json:"head_repo"`        // "owner/name" the commits live in; differs for a fork
	Branch   string `json:"branch,omitempty"` // the head branch's name
	Base     string `json:"base"`             // branch it merges into
	State    string `json:"state"`            // open or closed
	Draft    bool   `json:"draft"`
	// AutoMerge means GitHub will merge by itself as soon as the pull request is approved.
	AutoMerge bool   `json:"auto_merge"`
	URL       string `json:"url"`
	// CI is where GitHub's checks on Head stand: CIPassed, CIFailed, CIPending or CINone; empty when not read. Only PullRequest reads it.
	CI string `json:"ci,omitempty"`
}

// MergedPull is a pull request GitHub says was merged, into any branch.
type MergedPull struct {
	Number   int
	Title    string
	Body     string
	Base     string // the branch it was merged into
	Head     string // the name of the branch it came from
	Commit   string // the commit its merge made there; empty when GitHub names none
	URL      string
	MergedAt time.Time
}

const (
	CIPassed  = "passed"
	CIFailed  = "failed"
	CIPending = "pending"
	CINone    = "none" // GitHub reports no checks at all on this version: nothing passed, so nothing is taken as passed
)

// Review is one review by the person's account. State is GitHub's: APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED.
type Review struct {
	ID     int64
	State  string
	Commit string
	Body   string
	User   string // who wrote it; empty when the account is gone
}

// Verdict is the written judgement on one exact version of an incoming pull request, tested against one exact base commit.
type Verdict struct {
	Remote   string   `json:"remote"`
	PR       int      `json:"pr"`
	Head     string   `json:"head"`
	Base     string   `json:"base"`
	Author   string   `json:"author"`
	Title    string   `json:"title"`
	Complete bool     `json:"complete"` // false: something could not run, so it is tried again
	Passed   bool     `json:"passed"`
	Tested   bool     `json:"tested"`             // the checks and the review both really ran
	Waiting  bool     `json:"waiting,omitempty"`  // a usage limit stopped it; not counted as a try
	Person   []string `json:"person,omitempty"`   // why only the person may decide
	Problems []string `json:"problems,omitempty"` // why it did not pass
	Checks   []string `json:"checks,omitempty"`
	// TestDelta is what the version did to the repo's tests, in the receipt's words; TestsNotCompared says why it could not be told.
	TestDelta        []string  `json:"test_delta,omitempty"`
	TestsNotCompared string    `json:"tests_not_compared,omitempty"`
	Review           string    `json:"review,omitempty"` // the reviewer's summary
	At               time.Time `json:"at"`
	// Settings is LocalFingerprint at the test, when the base had no .hexaship.json; empty when the base's was used. A verdict
	// whose value no longer holds is tested again.
	Settings string `json:"settings,omitempty"`
	// CheckVersion is the rules the version was checked by (incoming.CheckVersion); 0 is from before they were numbered.
	CheckVersion int `json:"check_version,omitempty"`
	// MigrationsAware says the version was checked by rules that know a migrate command in the settings. An older verdict with no
	// migrations line is tested again when the main branch's settings have one (incoming.staleForMigrations).
	MigrationsAware bool `json:"migrations_aware,omitempty"`
}

// Recommend is "approve", "yours" (passed, but only the person may decide) or "do not approve".
func (v Verdict) Recommend() string {
	switch {
	case !v.Complete || !v.Passed:
		return "do not approve"
	case len(v.Person) > 0:
		return "yours"
	}
	return "approve"
}

// Record is one decision: what, why, which version and on whose authority. Records are only ever added.
type Record struct {
	Remote string    `json:"remote,omitempty"`
	PR     int       `json:"pr,omitempty"`
	JobID  string    `json:"job,omitempty"`
	Head   string    `json:"head,omitempty"`
	Base   string    `json:"base,omitempty"`
	Action string    `json:"action"`
	By     string    `json:"by"`
	Why    string    `json:"why"`
	At     time.Time `json:"at"`
}

type Recorder interface {
	AddRecord(ctx context.Context, r Record) error
	Records(ctx context.Context) ([]Record, error) // oldest first
}

type IncomingStore interface {
	Recorder
	SaveVerdict(ctx context.Context, v Verdict) error
	Verdicts(ctx context.Context, remote string) ([]Verdict, error) // oldest first
	Halted(ctx context.Context) (bool, error)
}

type requiredKey struct{}

// RequiredOnly marks ctx as a person's own yes: GitHub's checks are judged by the ones the repo requires, each by its latest
// run. Without it every check's latest run counts, as Approve for me needs.
func RequiredOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, requiredKey{}, true)
}

// IsRequiredOnly says ctx was marked by RequiredOnly.
func IsRequiredOnly(ctx context.Context) bool { b, _ := ctx.Value(requiredKey{}).(bool); return b }
