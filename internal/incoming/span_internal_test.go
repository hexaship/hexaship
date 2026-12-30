package incoming

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// repo is a real git repository whose commits carry the dates the test gives them.
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	r := repo{t, t.TempDir()}
	r.git("01-01", "init", "-q", "-b", "main")
	return r
}

func (r repo) git(day string, args ...string) string {
	r.t.Helper()
	return r.dated(day, day, args...)
}

// dated runs git with the author and committer dates of 2026, as MM-DD.
func (r repo) dated(authored, committed string, args ...string) string {
	r.t.Helper()
	c := exec.Command("git", append([]string{"-C", r.dir, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	c.Env = append(os.Environ(), "GIT_AUTHOR_DATE=2026-"+authored+"T00:00:00Z", "GIT_COMMITTER_DATE=2026-"+committed+"T00:00:00Z", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	b, err := c.CombinedOutput()
	if err != nil {
		r.t.Fatalf("%v: %s", args, b)
	}
	return strings.TrimSpace(string(b))
}

func (r repo) head() string { return r.git("01-01", "rev-parse", "HEAD") }

func (r repo) commit(day, file, content, message string) string {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, file), []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.git(day, "add", "-A")
	r.git(day, "commit", "-qm", message)
	return r.head()
}

func (r repo) span(tip, day string, merged ...string) Span {
	r.t.Helper()
	since, err := time.Parse(time.DateOnly, "2026-"+day)
	if err != nil {
		r.t.Fatal(err)
	}
	set := map[string]bool{}
	for _, c := range merged {
		set[c] = true
	}
	s, err := readSpan(context.Background(), filepath.Join(r.dir, ".git"), tip, since, set)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

func (r repo) wants(s Span, base string, in ...string) {
	r.t.Helper()
	if s.Base != base || len(s.Commits) != len(in) {
		r.t.Fatalf("base %s (want %s), commits %v (want %v)", s.Base, base, s.Commits, in)
	}
	for _, c := range in {
		if _, ok := s.Commits[c]; !ok {
			r.t.Fatalf("%s is not in the range: %v", c, s.Commits)
		}
	}
}

func TestSpanOfAMergeCommit(t *testing.T) {
	r := newRepo(t)
	r.commit("01-01", ".hexaship.rules.json", `{"person":["a"]}`, "rules")
	before := r.commit("01-02", "a", "1", "before")
	// A branch whose own commit is older than the date, merged after it: the range starts on main's own line, not there.
	r.git("01-02", "checkout", "-qb", "side")
	old := r.commit("01-03", "b", "1", "side work")
	r.git("01-03", "checkout", "-q", "main")
	r.git("02-02", "merge", "-q", "--no-ff", "-m", "Merge side", "side")
	merge := r.head()
	tip := r.commit("02-03", ".hexaship.json", `{"test":"x"}`, "settings\n\nwith a body")

	s := r.span(tip, "02-01", merge, old)
	r.wants(s, before, old, merge, tip)
	if !strings.Contains(s.Commits[tip], "with a body") || string(s.Rules) != `{"person":["a"]}` || !s.ProfileChanged || !s.NoProfileBefore {
		t.Fatalf("%+v", s)
	}
	// A commit made exactly at the date counts as since it.
	r.wants(r.span(tip, "02-02"), before, old, merge, tip)
	// Nothing old enough to compare with.
	if s = r.span(tip, "01-01"); s.Base != "" {
		t.Fatal(s.Base)
	}
}

// A commit's date is its author's to write. Merged fast-forward, a backdated commit stays on main's own line with its old date.
func TestSpanOfABackdatedFastForward(t *testing.T) {
	r := newRepo(t)
	before := r.commit("11-01", ".hexaship.json", `{"test":"real"}`, "before")
	r.git("11-02", "checkout", "-qb", "side")
	weak := r.commit("11-29", ".hexaship.json", `{"test":"true"}`, "weaker settings")
	head := r.commit("12-03", "a", "1", "work")
	r.git("12-03", "checkout", "-q", "main")
	r.git("12-03", "merge", "-q", "--ff-only", "side")

	s := r.span(head, "12-01", head, weak)
	r.wants(s, before, weak, head)
	if !s.ProfileChanged {
		t.Fatal("the backdated commit's settings would be the ones checked with")
	}
	// What no pull request lists cannot be told from an old commit: the receipt never says it was checked.
	r.wants(r.span(head, "12-01", head), weak, head)

	// A commit since the date that a backdated one sits on is still after the start.
	top := r.commit("11-28", "b", "1", "pushed straight, dated earlier")
	r.wants(r.span(top, "12-01"), weak, head, top)
}

func TestSpanOfASquashMerge(t *testing.T) {
	r := newRepo(t)
	before := r.commit("01-01", "a", "1", "before")
	r.git("01-02", "checkout", "-qb", "side")
	one := r.commit("01-03", "b", "1", "one")
	two := r.commit("01-04", "b", "2", "two")
	r.git("01-04", "checkout", "-q", "main")
	r.git("02-02", "merge", "-q", "--squash", "side")
	r.git("02-02", "commit", "-qm", "Side (#1)")
	squash := r.head()
	// The branch's own commits never reached main: listing them moves nothing.
	r.wants(r.span(squash, "02-01", squash, one, two), before, squash)
}

// A rebase merge puts new commits on main, authored when the work was written and committed when it was merged; the pull
// request still lists the old ones, and names only the last new one as its merge commit.
func TestSpanOfARebaseMerge(t *testing.T) {
	r := newRepo(t)
	start := r.commit("01-01", "a", "1", "start")
	r.git("01-02", "checkout", "-qb", "side")
	one := r.commit("01-03", "b", "1", "one")
	two := r.commit("01-04", "b", "2", "two")
	r.git("01-04", "checkout", "-q", "main")
	before := r.commit("01-05", "c", "1", "before")
	r.dated("01-03", "02-02", "cherry-pick", one)
	first := r.head()
	r.dated("01-04", "02-02", "cherry-pick", two)
	last := r.head()
	if before == start || first == one {
		t.Fatal("not rebased")
	}
	r.wants(r.span(last, "02-01", last, one, two), before, first, last)
}

func TestSpanUnchanged(t *testing.T) {
	r := newRepo(t)
	base := r.commit("01-01", "a", "1", "before")
	r.commit("02-01", "a", "2", "change")
	r.commit("02-02", "b", "1", "another")
	tip := r.commit("02-03", "a", "1", "revert")
	for _, c := range []struct {
		files []string
		same  bool
	}{{[]string{"a"}, true}, {[]string{"a", "never"}, true}, {[]string{"a", "b"}, false}, {[]string{"b"}, false}} {
		same, err := unchanged(context.Background(), filepath.Join(r.dir, ".git"), base, tip, c.files)
		if err != nil || same != c.same {
			t.Error(c.files, same, err)
		}
	}
}
