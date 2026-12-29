package github

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

func TestMergeChecksAgainThatMainDidNotMove(t *testing.T) {
	log, _ := fake(t, prJSON("abc1234", "OPEN"))
	appInUse(t)
	t.Setenv("FAKE_BEHIND_LATER", "1") // up to date at the first look, moved just before the merge
	if err := New().Merge(context.Background(), "o/n", 7, "abc1234", "A change"); !errors.Is(err, core.ErrBehind) {
		t.Fatalf("behind: %v", err)
	}
	if strings.Contains(logText(log), "pr merge") {
		t.Fatal("merged although main had moved")
	}
}

func TestStopSwitchBeforeApproveAndMerge(t *testing.T) {
	sha := strings.Repeat("a", 40)
	log, _ := fake(t, prJSON(sha, "OPEN"))
	appInUse(t)
	for _, halted := range []func(context.Context) (bool, error){
		func(context.Context) (bool, error) { return true, nil },
		func(context.Context) (bool, error) { return false, errors.New("cannot tell") },
	} {
		c := &Client{Halted: halted}
		ctx := context.Background()
		for _, err := range []error{c.Approve(ctx, "o/n", 7, sha, "n"), c.Merge(ctx, "o/n", 7, sha, "s"), c.ApproveReview(ctx, "o/n", 7, sha, "b")} {
			if !errors.Is(err, core.ErrHalted) {
				t.Fatalf("not refused: %v", err)
			}
		}
	}
	if l := logText(log); strings.Contains(l, "pr merge") || strings.Contains(l, "event=APPROVE") {
		t.Fatalf("GitHub was asked to approve or merge: %s", l)
	}
}

func TestDismissesStale(t *testing.T) {
	d := t.TempDir()
	script := "#!/bin/sh\ncase \"$2\" in\n*rules/*) [ -n \"$RULES_ERR\" ] && { echo 'gh: Upgrade (HTTP 403)' >&2; exit 1; }; echo $RULES ;;\n" +
		"*protection/*) [ -z \"$PROT\" ] && { echo 'gh: Branch not protected (HTTP 404)' >&2; exit 1; }; echo $PROT ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	for _, c := range []struct {
		rules, rulesErr, prot string
		ok, fails             bool
	}{{"true", "", "", true, false}, {"false", "", "true", true, false}, {"", "", "", false, false}, {"false", "", "false", false, false},
		{"", "1", "", false, true}, {"", "1", "true", true, false}} {
		t.Setenv("RULES", c.rules)
		t.Setenv("RULES_ERR", c.rulesErr)
		t.Setenv("PROT", c.prot)
		ok, err := New().DismissesStale(context.Background(), "o/n", "main")
		if ok != c.ok || (err != nil) != c.fails {
			t.Errorf("%+v: %v %v", c, ok, err)
		}
	}
}

func TestManagedUserNamesAreAsked(t *testing.T) {
	if !loginNameRe.MatchString("ann_corp") || loginNameRe.MatchString("a/../b") {
		t.Fatal("login names")
	}
}

func TestPullRequestCarriesItsChecks(t *testing.T) {
	head := strings.Repeat("a", 40)
	d := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\napi) echo '{\"number\":7,\"head\":\"" + head + "\"}' ;;\npr) [ -z \"$ROLLUP\" ] && exit 1; echo \"$ROLLUP\" ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	view := func(at, checks string) string {
		return `{"headRefOid":"` + at + `","statusCheckRollup":[` + checks + `]}`
	}
	for name, c := range map[string]struct{ view, ci string }{
		"none":          {view(head, ""), core.CINone},
		"green":         {view(head, `{"__typename":"StatusContext","state":"SUCCESS"}`), core.CIPassed},
		"red":           {view(head, `{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"}`), core.CIFailed},
		"running":       {view(head, `{"__typename":"CheckRun","status":"QUEUED"}`), core.CIPending},
		"other version": {view(strings.Repeat("b", 40), ""), ""}, // moved between the two reads: not known
		"unreadable":    {"", ""},
	} {
		t.Setenv("ROLLUP", c.view)
		p, err := New().PullRequest(context.Background(), "o/n", 7)
		if err != nil || p.CI != c.ci {
			t.Errorf("%s: %q %v", name, p.CI, err)
		}
	}
}

func TestReviewsByAnyoneAndMine(t *testing.T) {
	d := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in\n\"api user\"*) echo bob ;;\n*reviews*)\n" +
		"echo '{\"id\":1,\"state\":\"CHANGES_REQUESTED\",\"commit\":\"c\",\"body\":\"\",\"user\":\"sam\"}'\n" +
		"echo '{\"id\":2,\"state\":\"APPROVED\",\"commit\":\"c\",\"body\":\"\",\"user\":\"Bob\"}' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	appInUse(t)
	all, err := New().AllReviews(context.Background(), "o/n", 7)
	if err != nil || len(all) != 2 || all[0].User != "sam" || all[0].State != "CHANGES_REQUESTED" {
		t.Fatalf("%+v %v", all, err)
	}
	mine, err := New().MyReviews(context.Background(), "o/n", 7)
	if err != nil || len(mine) != 1 || mine[0].ID != 2 {
		t.Fatalf("%+v %v", mine, err)
	}
}
