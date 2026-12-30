package incoming_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/incoming"
)

// mergedGH is the usual fake with a list of merged pull requests.
type mergedGH struct {
	*gh
	merged []core.MergedPull
	files  map[int][]string
	asked  int
	// commits are each pull request's commits on its branch; commitErr fails reading them.
	commits   map[int][]string
	commitErr error
	// later are merged between the first list and the second.
	later []core.MergedPull
}

func (g *mergedGH) MergedSince(context.Context, string, time.Time, int) ([]core.MergedPull, error) {
	g.asked++
	if g.asked%2 == 0 {
		return append(slices.Clone(g.merged), g.later...), nil
	}
	return slices.Clone(g.merged), nil
}

func (g *mergedGH) PRCommits(_ context.Context, _ string, n int) ([]string, error) {
	return g.commits[n], g.commitErr
}

func (g *mergedGH) PRFiles(_ context.Context, _ string, n int) ([]string, error) {
	if f, ok := g.files[n]; ok {
		return f, nil
	}
	return nil, errors.New("no files")
}

// historySrc is the usual fake with what reached main; bases records the commit each change was compared with.
type historySrc struct {
	*src
	span  incoming.Span
	bases []string
	// merged is what the range was kept behind; restored are the files that are as they were before.
	merged   map[string]bool
	restored []string
}

func (s *historySrc) Since(_ context.Context, _, _, _ string, _ time.Time, merged map[string]bool) (incoming.Span, error) {
	s.merged = merged
	return s.span, nil
}

func (s *historySrc) Unchanged(_ context.Context, _, _, _ string, files []string) (bool, error) {
	return !slices.ContainsFunc(files, func(f string) bool { return !slices.Contains(s.restored, f) }), nil
}

func (s *historySrc) Change(ctx context.Context, dir, remote, base, head string) (incoming.Change, error) {
	s.bases = append(s.bases, base)
	return s.src.Change(ctx, dir, remote, base, head)
}

var january = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func pull(n int, base, title, body string) core.MergedPull {
	return core.MergedPull{Number: n, Title: title, Body: body, Base: base, Commit: sha(n), URL: "u", MergedAt: january.Add(time.Duration(n) * time.Hour)}
}

func sinceRig(t *testing.T, merged []core.MergedPull, onMain ...int) (*rig, *mergedGH, *historySrc) {
	r := newRig(t)
	g := &mergedGH{gh: r.gh, merged: merged, files: map[int][]string{}, commits: map[int][]string{}}
	h := &historySrc{src: r.src, span: incoming.Span{Base: sha(90), Commits: map[string]string{}}}
	for _, n := range onMain {
		h.span.Commits[sha(n)] = "commit"
	}
	for _, p := range merged {
		g.files[p.Number] = []string{"a.go"}
	}
	r.w.GH, r.w.Source = g, h
	return r, g, h
}

func (r *rig) since() (incoming.Receipt, error) {
	return r.w.CheckSince(ctx, ".", january, "2026-01-01")
}

func text(r incoming.Receipt) string {
	s := r.Heading() + "\n"
	for _, x := range r.Sections() {
		s += x.Title + ":\n  " + strings.Join(x.Lines, "\n  ") + "\n"
	}
	return s
}

func TestCheckSinceOneReceipt(t *testing.T) {
	r, g, h := sinceRig(t, []core.MergedPull{
		pull(3, "main", "Take payments back", "Reverts o/n#2"),
		pull(1, "main", "Add a page", ""),
		pull(2, "main", "Add payments", ""),
		pull(4, "release", "Old line", ""),
		pull(5, "main", "Billing", ""),
		pull(6, "feature", "Part of a feature", ""),
	}, 1, 2, 3, 5, 6)
	g.files[5] = []string{"billing/charge.go"}
	g.files[2], h.restored = []string{"pay.go"}, []string{"pay.go"}
	r.src.ch.Files = []string{"billing/charge.go"}
	got, err := r.since()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Passed || !got.Complete || got.Since != "2026-01-01" || got.BaseSHA != sha(90) || got.Head != sha(100) {
		t.Fatalf("%+v", got)
	}
	// The change is compared with main as it was before the date, so its settings are read there too.
	if !slices.Equal(h.bases, []string{sha(90)}) || r.tester.calls != 1 {
		t.Fatal(h.bases, r.tester.calls)
	}
	var covered []int
	for _, p := range got.PullRequests {
		covered = append(covered, p.Number)
	}
	if !slices.Equal(covered, []int{1, 3, 5, 6}) { // oldest first
		t.Fatal(covered)
	}
	out := text(got)
	for _, want := range []string{
		"o/n main since 2026-01-01, 4 pull requests, at 00000000 against 00000000: passed what was checked; part of it only a person can judge",
		"Pull requests covered:\n  #1 Add a page\n  #3 Take payments back\n  #5 Billing. Risk: it touches payments (billing/charge.go)\n  #6 Part of a feature (merged into feature, then reached main)\n",
		"Checks:\n  PASS  tests\n",
		"Risk, for a person to judge:\n  it touches payments (billing/charge.go)",
		"#2 Add payments: reverted by #3 and its files are as they were before, so nothing of it is in what was checked",
		"commits pushed straight to main with a date before 2026-01-01",
		"#4 Old line: merged into release, not main, and that merge is not in main's history",
		"against commit 00000000, where it stood before 2026-01-01 and these pull requests.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	// It only reads: nothing approved, dismissed or kept for `watch`.
	if vs, _ := r.store.Verdicts(ctx, "o/n"); len(vs) != 0 || len(r.gh.approved) != 0 || len(r.gh.dismissed) != 0 {
		t.Fatalf("kept %v, approved %v, dismissed %v", vs, r.gh.approved, r.gh.dismissed)
	}
}

// What should be in it and is not counts as failed, and a failed check says which part failed.
func TestCheckSinceLeftOutAndFailed(t *testing.T) {
	lost := pull(2, "main", "No commit", "")
	lost.Commit = ""
	r, g, h := sinceRig(t, []core.MergedPull{pull(1, "main", "One", ""), lost, pull(3, "main", "Rewritten away", "")}, 1)
	got, err := r.since()
	if err != nil {
		t.Fatal(err)
	}
	if got.Passed || got.Complete || got.Result != "could not be checked in full" {
		t.Fatalf("%+v", got)
	}
	out := text(got)
	for _, want := range []string{"2 left out", "#2 No commit: GitHub names no merge commit", "#3 Rewritten away: its merge commit is not in main's history",
		"Hexaship found nothing in the combined change"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}

	g.merged = g.merged[:1]
	r.tester.lines, r.tester.passed = []string{"PASS  build", "FAIL  tests: exit 1"}, false
	delete(g.files, 1)
	h.span.ProfileChanged = true
	if got, err = r.since(); err != nil || got.Passed || got.Result != "did not pass" {
		t.Fatal(got, err)
	}
	out = text(got)
	for _, want := range []string{"FAIL  tests: exit 1", "its list of files could not be read", "the checks that ran are the ones main had before"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

func TestCheckSinceReverts(t *testing.T) {
	// #2 reverts #1, #3 reverts #2: #1 is back.
	r, _, _ := sinceRig(t, []core.MergedPull{pull(1, "main", "One", ""), pull(2, "main", "Revert", "Reverts o/n#1"), pull(3, "main", "Revert the revert", "Reverts o/n#2")}, 1, 2, 3)
	got, err := r.since()
	if err != nil || len(got.PullRequests) != 3 || got.PullRequests[0].SaidReverted != "" || got.PullRequests[1].SaidReverted != "#3" {
		t.Fatal(got.PullRequests, err)
	}
	// A revert committed straight to main, in git's own words.
	r, g, h := sinceRig(t, []core.MergedPull{pull(1, "main", "One", ""), pull(2, "main", "Two", "")}, 1, 2)
	h.span.Commits[sha(7)] = "Revert \"One\"\n\nThis reverts commit " + sha(1) + "."
	g.files[1], h.restored = []string{"one.go"}, []string{"one.go"}
	if got, err = r.since(); err != nil || len(got.PullRequests) != 1 || !strings.Contains(text(got), "#1 One: reverted by commit 00000000") {
		t.Fatal(text(got), err)
	}
}

// Words alone take nothing off the receipt: the files have to be back.
func TestCheckSinceSaidToBeReverted(t *testing.T) {
	r, g, h := sinceRig(t, []core.MergedPull{pull(1, "main", "Add payments", ""), pull(2, "main", "Harmless", "Reverts o/n#1")}, 1, 2)
	g.files[1] = []string{"billing/charge.go"}
	got, err := r.since()
	if err != nil || len(got.PullRequests) != 2 {
		t.Fatal(got.PullRequests, err)
	}
	want := "#1 Add payments (said to be reverted by #2, which its files do not confirm, so it stays counted). Risk: it touches payments (billing/charge.go)"
	if !strings.Contains(text(got), want) {
		t.Fatalf("no %q in\n%s", want, text(got))
	}
	// A list of files that cannot be read confirms nothing either.
	delete(g.files, 1)
	h.restored = []string{"billing/charge.go", "a.go"}
	if got, err = r.since(); err != nil || len(got.PullRequests) != 2 || got.PullRequests[0].SaidReverted != "#2" {
		t.Fatal(got.PullRequests, err)
	}
}

// The range is kept behind every commit of what was merged, since a commit's date is only what its author wrote.
func TestCheckSinceKeepsTheStartBehindTheirCommits(t *testing.T) {
	back := pull(3, "release", "Release", "")
	back.Head = "main" // main merged into a release branch brings main's own old commits
	r, g, h := sinceRig(t, []core.MergedPull{pull(1, "main", "One", ""), pull(2, "feature", "Part", ""), back}, 1)
	g.commits = map[int][]string{1: {sha(11), sha(12)}, 2: {sha(21)}, 3: {sha(31)}}
	if _, err := r.since(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{sha(1), sha(2), sha(3), sha(11), sha(12), sha(21)} {
		if !h.merged[c] {
			t.Error("not kept behind", c, h.merged)
		}
	}
	if h.merged[sha(31)] {
		t.Error("main's own old commits would drag the start back", h.merged)
	}

	// Where GitHub stops listing, the start cannot be vouched for.
	g.commits[1] = slices.Repeat([]string{sha(11)}, 250)
	got, err := r.since()
	if err != nil || got.Passed || got.Complete || got.Result != "could not be checked in full" {
		t.Fatal(got.Result, err)
	}
	if out := text(got); !strings.Contains(out, "#1 One: GitHub lists only 250 of its commits") || !strings.Contains(out, "could not be placed safely") {
		t.Error(out)
	}
	// Commits that cannot be read at all: nothing runs.
	calls := r.tester.calls
	g.commitErr = errors.New("GitHub said no")
	if _, err := r.since(); err == nil || !strings.Contains(err.Error(), "cannot be placed safely") || r.tester.calls != calls {
		t.Fatal(err)
	}
}

func TestCheckSinceMergedWhileItRan(t *testing.T) {
	r, g, _ := sinceRig(t, []core.MergedPull{pull(1, "main", "One", "")}, 1, 2)
	// #2 was merged before the head was read, #3 after it.
	g.later = []core.MergedPull{pull(2, "main", "In time", ""), pull(3, "main", "Too late", "")}
	got, err := r.since()
	if err != nil || !got.Passed || len(got.PullRequests) != 2 || got.PullRequests[1].Number != 2 {
		t.Fatal(got.PullRequests, got.Result, err)
	}
	if out := text(got); !strings.Contains(out, "#3 Too late: merged after the version checked was read") {
		t.Error(out)
	}
}

func TestCheckSinceSaysNothingFoundOnlyAfterAReview(t *testing.T) {
	const none = "found nothing in the combined change"
	r, _, _ := sinceRig(t, []core.MergedPull{pull(1, "main", "One", "")}, 1)
	if got, err := r.since(); err != nil || !strings.Contains(text(got), none) {
		t.Fatal(text(got), err)
	}
	r.src.ch.Whole = false // too big: the checks run, nobody reads all of it
	got, err := r.since()
	if err != nil || strings.Contains(text(got), none) || !strings.Contains(text(got), "too big to review in full") {
		t.Fatal(text(got), err)
	}
}

func TestCheckSinceNothing(t *testing.T) {
	var nothing incoming.Nothing
	// Nothing merged; only merges into other branches.
	for _, merged := range [][]core.MergedPull{nil, {pull(4, "release", "Old line", "")}} {
		r, _, _ := sinceRig(t, merged)
		if _, err := r.since(); !errors.As(err, &nothing) || !strings.Contains(err.Error(), "No pull request was merged into main since 2026-01-01: nothing to check.") || r.tester.calls != 0 {
			t.Fatal(err, r.tester.calls)
		}
	}
	// A date in the future asks GitHub for nothing.
	r, g, _ := sinceRig(t, []core.MergedPull{pull(1, "main", "One", "")}, 1)
	r.w.Now = func() time.Time { return january.Add(-time.Hour) }
	if _, err := r.since(); !errors.As(err, &nothing) || !strings.Contains(err.Error(), "in the future") || g.asked != 0 {
		t.Fatal(err, g.asked)
	}
}

func TestCheckSinceRefuses(t *testing.T) {
	var many []core.MergedPull
	for i := 1; i <= 101; i++ {
		many = append(many, pull(i, "main", "x", ""))
	}
	r, _, _ := sinceRig(t, many, 1)
	if _, err := r.since(); err == nil || !strings.Contains(err.Error(), "More than 100") || r.tester.calls != 0 {
		t.Fatal(err)
	}
	r, _, h := sinceRig(t, []core.MergedPull{pull(1, "main", "One", "")}, 1)
	h.span.Base = ""
	if _, err := r.since(); err == nil || !strings.Contains(err.Error(), "Choose a later date") || r.tester.calls != 0 {
		t.Fatal(err)
	}
	if err := r.store.SetHalted(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.since(); !errors.Is(err, core.ErrHalted) {
		t.Fatal(err)
	}
}
