package incoming_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// approvedOne approves #1 by ann and checks it stands.
func approvedOne(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.on()
	r.open(1, "ann")
	r.once()
	if len(r.gh.approved) != 1 || len(r.gh.reviews) != 1 {
		t.Fatalf("approved %v", r.gh.approved)
	}
	return r
}

// An approval Hexaship gave is taken back when the pull request is no longer one it would test or approve, and is not given
// again while that lasts.
func TestApprovalTakenBackWhenNoLongerEligible(t *testing.T) {
	cases := map[string]struct {
		set  func(r *rig)
		says string
	}{
		"lost write access": {func(r *rig) { r.gh.writers["ann"] = false }, "does not have write access"},
		"access unknown":    {func(r *rig) { r.gh.writeErr = errors.New("rate limited") }, "could not say whether ann may write"},
		"back to draft":     {func(r *rig) { p := r.gh.prs[1]; p.Draft = true; r.gh.prs[1] = p }, "went back to draft"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := approvedOne(t)
			c.set(r)
			r.once()
			if len(r.gh.dismissed) != 1 || len(r.gh.reviews) != 0 {
				t.Fatalf("dismissed %v standing %v", r.gh.dismissed, r.gh.reviews)
			}
			if got := r.lastCancel(); got.PR != 1 || !strings.Contains(got.Why, c.says) {
				t.Fatalf("%+v", got)
			}
			r.once()
			if len(r.gh.approved) != 1 || len(r.gh.reviews) != 0 {
				t.Fatalf("approved again: %v", r.gh.approved)
			}
		})
	}
}

// Draft is also caught on the read of each approved pull request, when the list did not show it yet.
func TestDraftOnTheFreshReadTakesTheApprovalBack(t *testing.T) {
	r := approvedOne(t)
	listed := r.gh.prs[1]
	fresh := listed
	fresh.Draft = true
	r.w.GH = &freshGH{gh: r.gh, fresh: map[int]core.IncomingPR{1: fresh}}
	r.once()
	if len(r.gh.dismissed) != 1 || !strings.Contains(r.lastCancel().Why, "went back to draft") {
		t.Fatalf("dismissed %v", r.gh.dismissed)
	}
}

// freshGH lists one thing and answers a read of a single pull request with another, as GitHub's list can lag.
type freshGH struct {
	*gh
	fresh map[int]core.IncomingPR
}

func (f *freshGH) PullRequest(_ context.Context, _ string, n int) (core.IncomingPR, error) {
	if p, ok := f.fresh[n]; ok {
		return p, nil
	}
	return f.gh.prs[n], nil
}

// flakyStore fails to read verdicts while broken.
type flakyStore struct {
	core.IncomingStore
	broken bool
}

func (s *flakyStore) Verdicts(ctx context.Context, remote string) ([]core.Verdict, error) {
	if s.broken {
		return nil, errors.New("disk I/O error")
	}
	return s.IncomingStore.Verdicts(ctx, remote)
}

// Test results that cannot be read take the approval back, and once they can be read again the version is tested again before
// it is approved: the old results are not trusted just because the next read worked.
func TestUnreadableResultsAreNotTrustedAgainWithoutATest(t *testing.T) {
	r := approvedOne(t)
	fs := &flakyStore{IncomingStore: r.store, broken: true}
	r.w.Store = fs
	if _, err := r.w.Once(ctx, "/repo"); err == nil {
		t.Fatal("a pass that cannot read the verdicts must say so")
	}
	if len(r.gh.dismissed) != 1 || !strings.Contains(r.lastCancel().Why, "could not be read") {
		t.Fatalf("dismissed %v", r.gh.dismissed)
	}
	fs.broken = false
	before := r.tester.calls
	r.tester.passed = false // the new test is what decides
	r.once()
	if r.tester.calls != before+1 {
		t.Fatal("the version was not tested again")
	}
	if len(r.gh.approved) != 1 || len(r.gh.reviews) != 0 {
		t.Fatalf("approved again on the old results: %v", r.gh.approved)
	}
}

// When the new test passes, the version is approved again, once.
func TestUnreadableResultsApprovedAgainAfterANewPass(t *testing.T) {
	r := approvedOne(t)
	fs := &flakyStore{IncomingStore: r.store, broken: true}
	r.w.Store = fs
	_, _ = r.w.Once(ctx, "/repo")
	fs.broken = false
	before := r.tester.calls
	r.once()
	if r.tester.calls != before+1 || len(r.gh.approved) != 2 || len(r.gh.reviews) != 1 {
		t.Fatalf("calls %d approved %v", r.tester.calls-before, r.gh.approved)
	}
	r.once()
	if r.tester.calls != before+1 || len(r.gh.approved) != 2 {
		t.Fatalf("tested or approved again: calls %d approved %v", r.tester.calls-before, r.gh.approved)
	}
}

// Results unreadable in the same pass as another reason: the take-back still says they could not be read, so the version is
// tested again before a new approval once the other reason is gone.
func TestUnreadableResultsWinOverAnotherReason(t *testing.T) {
	r := approvedOne(t)
	fs := &flakyStore{IncomingStore: r.store, broken: true}
	r.w.Store = fs
	p := r.gh.prs[1]
	p.Draft = true
	r.gh.prs[1] = p
	_, _ = r.w.Once(ctx, "/repo")
	if !strings.Contains(r.lastCancel().Why, "could not be read") {
		t.Fatalf("%+v", r.lastCancel())
	}
	fs.broken = false
	p.Draft = false
	r.gh.prs[1] = p
	before := r.tester.calls
	r.tester.passed = false
	r.once()
	if r.tester.calls != before+1 || len(r.gh.approved) != 1 {
		t.Fatalf("calls %d approved %v", r.tester.calls-before, r.gh.approved)
	}
}

// A version tested again whose approval is taken back for unreadable results while that test ran is not approved on the
// test that started before the take-back.
func TestUnreadableDuringARetestBlocksApprovingOnIt(t *testing.T) {
	r := approvedByOlderRules(t)
	fs := &flakyStore{IncomingStore: r.store}
	r.w.Store = fs
	r.tester.after = func() { fs.broken = true }
	stop := false
	r.w.GH = &sweepGH{gh: r.gh, after: func() {
		if !stop && fs.broken && len(r.gh.dismissed) > 0 { // the sweep took it back; the store reads again
			stop, fs.broken = true, false
		}
	}}
	_, _ = r.w.Once(ctx, "/repo")
	if len(r.gh.dismissed) != 1 || !strings.Contains(r.lastCancel().Why, "could not be read") {
		t.Fatalf("dismissed %v", r.gh.dismissed)
	}
	if len(r.gh.approved) != 1 || len(r.gh.reviews) != 0 {
		t.Fatalf("approved on the test that ran before the take-back: %v", r.gh.approved)
	}
}

// sweepGH calls after once each Dismiss is done.
type sweepGH struct {
	*gh
	after func()
}

func (s *sweepGH) Dismiss(ctx context.Context, remote string, n int, id int64, why string) error {
	err := s.gh.Dismiss(ctx, remote, n, id, why)
	s.after()
	return err
}
