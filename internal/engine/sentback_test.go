package engine_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
)

// Real git and the real gate: the builder writes a page that fails the check until its nth run.
func sentBackJob(t *testing.T, bad int) (*real, *core.Job) {
	t.Helper()
	r := newReal(t)
	save(t, strict)
	runs := 0
	r.alsoDoes = func(dir string) {
		runs++
		page := strings.Repeat("BAD\n", runs)
		if runs > bad {
			page = "GOOD\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "page.txt"), []byte(page), 0o644); err != nil {
			t.Error(err)
		}
	}
	return r, r.start()
}

func sentBackOf(t *testing.T, r *real, j *core.Job) []string {
	t.Helper()
	evs, err := r.Store.Events(context.Background(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	rc := engine.ReceiptOf(evs, j.Head)
	if rc == nil {
		t.Fatal("no receipt")
	}
	return rc.SentBack
}

func TestSentBackIsOnTheReceiptAndThePullRequest(t *testing.T) {
	r, j := sentBackJob(t, 1)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if got := sentBackOf(t, r, j); !slices.Equal(got, []string{"tests failed"}) {
		t.Fatal(got)
	}
	if !strings.Contains(r.GH.Body, "## Sent back\n\n- Sent back once before it passed: tests failed.\n") {
		t.Fatal(r.GH.Body)
	}
}

// Two send-backs, then the job stops for the person. Their retry is not a third one, and the two still count.
func TestAPersonsRetryIsNotASendBack(t *testing.T) {
	r, j := sentBackJob(t, 3)
	want(t, j, core.NeedsYou, core.NeedHelp)
	if got := sentBackOf(t, r, j); len(got) != 0 {
		t.Fatalf("a version that did not pass says %v", got)
	}
	if _, err := r.Eng.Retry(context.Background(), j.ID, ""); err != nil {
		t.Fatal(err)
	}
	j = r.advance(j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if got := sentBackOf(t, r, j); !slices.Equal(got, []string{"tests failed", "tests failed"}) {
		t.Fatal(got)
	}
	if !strings.Contains(r.GH.Body, "Sent back twice before it passed: tests failed twice.") {
		t.Fatal(r.GH.Body)
	}
}

// pages makes the nth builder run write the nth page, and the last one from then on.
func pages(t *testing.T, r *real, page ...string) {
	runs := 0
	r.alsoDoes = func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "page.txt"), []byte(page[min(runs, len(page)-1)]), 0o644); err != nil {
			t.Error(err)
		}
		runs++
	}
}

// The builder changes nothing when the check fails, and the same version passes later (a check that fails now and then):
// nothing was fixed, so nothing is said.
func TestAVersionThatPassesUnchangedWasNotSentBack(t *testing.T) {
	r := newReal(t)
	ok := filepath.Join(t.TempDir(), "ok")
	save(t, `{"build":"","start":"","test":"test -f `+ok+` || grep -q GOOD page.txt","env":{}}`)
	pages(t, r, "BAD\n")
	j := r.start()
	want(t, j, core.NeedsYou, core.NeedHelp)
	failed := j.Head
	if err := os.WriteFile(ok, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Eng.Retry(context.Background(), j.ID, ""); err != nil {
		t.Fatal(err)
	}
	j = r.advance(j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if j.Head != failed {
		t.Fatalf("passed %s, not the version that failed, %s", j.Head, failed)
	}
	if got := sentBackOf(t, r, j); len(got) != 0 || strings.Contains(r.GH.Body, "Sent back") {
		t.Fatal(got, r.GH.Body)
	}
}

// A person sends a passed version back: what failed before that pass is not "before it passed" for the next one.
func TestSendBacksStartOverAfterAPass(t *testing.T) {
	for name, c := range map[string]struct {
		after []string
		want  []string
	}{
		"none since": {[]string{"GOOD two\n"}, nil},
		"one since":  {[]string{"BAD two\n", "GOOD two\n"}, []string{"tests failed"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReal(t)
			save(t, strict)
			pages(t, r, append([]string{"BAD one\n", "GOOD one\n"}, c.after...)...)
			j := r.start()
			want(t, j, core.NeedsYou, core.NeedApproval)
			first := j.Head
			if _, err := r.Eng.Retry(context.Background(), j.ID, "say two"); err != nil {
				t.Fatal(err)
			}
			j = r.advance(j.ID)
			want(t, j, core.NeedsYou, core.NeedApproval)
			if got := sentBackOf(t, r, j); j.Head == first || !slices.Equal(got, c.want) {
				t.Fatal(j.Head, first, got)
			}
		})
	}
}

// The main branch moves before the merge, the check runs again on a new merged version and passes: the builder was asked
// nothing new, so the line stays on the rewritten description.
func TestARecheckKeepsTheSendBacks(t *testing.T) {
	r, j := sentBackJob(t, 1)
	want(t, j, core.NeedsYou, core.NeedApproval)
	first := j.Head
	r.commit("other.txt", "x\n")
	r.GH.SetBehind(1)
	if _, err := r.Eng.ApproveVia(context.Background(), j.ID, j.Head, core.ViaTerminal, "ok"); !errors.Is(err, engine.ErrRecheck) {
		t.Fatal(err)
	}
	r.GH.SetBehind(0)
	r.GH.Body = ""
	j = r.advance(j.ID)
	want(t, j, core.NeedsYou, core.NeedApproval)
	if got := sentBackOf(t, r, j); j.Head == first || !slices.Equal(got, []string{"tests failed"}) {
		t.Fatal(j.Head, first, got)
	}
	if !strings.Contains(r.GH.Body, "Sent back once before it passed: tests failed.") {
		t.Fatal(r.GH.Body)
	}
}
