package github

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

const fakeGH = `#!/bin/sh
echo "$@" >> "$FAKE_LOG"
case "$1 $2" in
"pr view") cat "$FAKE_PR"
  if [ -n "$FAKE_PR_THEN" ]; then cp "$FAKE_PR_THEN" "$FAKE_PR"; fi ;;
"api user") echo "$FAKE_USER" ;;
"pr merge")
  if [ -n "$FAKE_MERGE_ERR" ]; then echo "$FAKE_MERGE_ERR" >&2; exit 1; fi
  if [ -n "$FAKE_AFTER" ]; then cp "$FAKE_AFTER" "$FAKE_PR"; fi ;;
"api --paginate") if [ -n "$FAKE_FILES" ]; then cat "$FAKE_FILES"; else echo a.go; fi ;;
"api repos/o/n") echo "${FAKE_PRIVATE:-false}" ;;
"api repos/o/n/rules/branches/main") echo "${FAKE_RULES:-[]}" ;;
"api repos/o/n/branches/main/protection") echo "gh: ${FAKE_PROTECTION_ERR:-Branch not protected} (HTTP 404)" >&2; exit 1 ;;
"api repos/o/n/branches/main")
  if [ "$4" = ".protection" ]; then
    if [ -n "$FAKE_BRANCH_ERR" ]; then echo "gh: $FAKE_BRANCH_ERR" >&2; exit 1; fi
    if [ -n "$FAKE_BRANCH_PROTECTION" ]; then echo "$FAKE_BRANCH_PROTECTION"; else echo '{"enabled":false}'; fi
  else echo "${FAKE_PROTECTED:-false}"; fi ;;
"api repos/o/n/compare/"*)
  if [ -n "$FAKE_BEHIND_LATER" ] && [ -f "$FAKE_PR.compared" ]; then echo "$FAKE_BEHIND_LATER"; else echo "${FAKE_BEHIND:-0}"; fi
  touch "$FAKE_PR.compared" ;;
"api graphql") if [ -n "$FAKE_ISSUE" ]; then cat "$FAKE_ISSUE"; else echo '{"data":{"repository":{"issue":{"title":"T","bodyText":"B"}}}}'; fi ;;
"repo view") echo '{"defaultBranchRef":{"name":"main"}}' ;;
esac
`

func prJSON(head, state string) string { return prBy(head, state, "app/hexaship-test") }

// prBy is a pull request opened by author: gh names an App "app/<slug>".
func prBy(head, state, author string) string {
	return `{"number":7,"url":"https://x/pull/7","headRefOid":"` + head + `","author":{"login":"` + author + `"},"state":"` + state + `",
"baseRefName":"main","mergeable":"MERGEABLE","reviewDecision":"","body":"",
"statusCheckRollup":[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"SUCCESS"},{"__typename":"StatusContext","state":"SUCCESS"}]}`
}

// fake puts a fake gh on PATH. It returns the log path and the PR file.
func fake(t *testing.T, pr string) (log, prFile string) {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	log, prFile = filepath.Join(d, "log"), filepath.Join(d, "pr.json")
	os.WriteFile(prFile, []byte(pr), 0o644)
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_PR", prFile)
	t.Setenv("FAKE_USER", "bob")
	t.Setenv("HEXASHIP_HOME", t.TempDir()) // never this machine's own settings
	return
}

func logText(log string) string { b, _ := os.ReadFile(log); return string(b) }

func TestPR(t *testing.T) {
	fake(t, prJSON("abc1234", "OPEN"))
	pr, err := New().PR(context.Background(), "o/n", 7)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 7 || pr.Head != "abc1234" || pr.Author != "app/hexaship-test" || !pr.ChecksPassing || len(pr.Files) != 1 || pr.Base != "main" || pr.Behind != 0 || pr.Private {
		t.Fatalf("%+v", pr)
	}
}

func TestChecks(t *testing.T) {
	cases := []struct {
		cs   []check
		want bool
	}{
		{nil, true},
		{[]check{{Typename: "CheckRun", Status: "IN_PROGRESS"}}, false},
		{[]check{{Typename: "CheckRun", Status: "COMPLETED", Conclusion: "FAILURE"}}, false},
		{[]check{{Typename: "CheckRun", Status: "COMPLETED", Conclusion: "SKIPPED"}}, true},
		{[]check{{Typename: "StatusContext", State: "PENDING"}}, false},
	}
	for i, c := range cases {
		if checksPassing(c.cs) != c.want {
			t.Errorf("case %d", i)
		}
	}
}

// appInUse picks the Hexaship App: the person reviews and merges the App's pull requests.
func appInUse(t *testing.T) {
	t.Helper()
	if err := SaveLoginChoice(LoginApp); err != nil {
		t.Fatal(err)
	}
}

func TestApprove(t *testing.T) {
	log, pr := fake(t, prJSON("abc1234", "OPEN"))
	appInUse(t)
	c := New()
	ctx := context.Background()
	if err := c.Approve(ctx, "o/n", 7, "old1234", "ok"); !errors.Is(err, core.ErrMoved) {
		t.Fatalf("moved: %v", err)
	}
	if strings.Contains(logText(log), "reviews") {
		t.Fatal("approved a moved head")
	}
	// A pull request the App did not open (their own) with the App in use: refused, whatever GitHub's review decision is.
	os.WriteFile(pr, []byte(prBy("abc1234", "OPEN", "alice")), 0o644)
	t.Setenv("FAKE_USER", "alice")
	if err := c.Approve(ctx, "o/n", 7, "abc1234", ""); err == nil || !strings.Contains(err.Error(), "other GitHub login") {
		t.Fatalf("own PR: %v", err)
	}
	if err := c.Merge(ctx, "o/n", 7, "abc1234", "x"); err == nil || !strings.Contains(err.Error(), "other GitHub login") {
		t.Fatalf("own PR, merge: %v", err)
	}
	if l := logText(log); strings.Contains(l, "reviews") || strings.Contains(l, "pr merge") {
		t.Fatal("approved or merged a pull request the App did not open")
	}
	os.WriteFile(pr, []byte(prJSON("abc1234", "OPEN")), 0o644)
	t.Setenv("FAKE_USER", "bob")
	if err := c.Approve(ctx, "o/n", 7, "abc1234", "ok"); err != nil {
		t.Fatal(err)
	}
	l := logText(log)
	if !strings.Contains(l, "repos/o/n/pulls/7/reviews -f commit_id=abc1234 -f event=APPROVE") {
		t.Fatalf("log: %s", l)
	}
}

func TestMerge(t *testing.T) {
	log, pr := fake(t, prJSON("abc1234", "OPEN"))
	appInUse(t)
	c := New()
	ctx := context.Background()
	if err := c.Merge(ctx, "o/n", 7, "old1234", "x"); !errors.Is(err, core.ErrMoved) {
		t.Fatalf("moved before: %v", err)
	}
	// gh itself reports a moved head
	t.Setenv("FAKE_MERGE_ERR", "X Pull request is not mergeable: Head branch was modified. Review and try the merge again.")
	if err := c.Merge(ctx, "o/n", 7, "abc1234", "A change"); !errors.Is(err, core.ErrMoved) {
		t.Fatalf("moved during: %v", err)
	}
	// rules block
	t.Setenv("FAKE_MERGE_ERR", "X Pull request is not mergeable: the base branch policy prohibits the merge.")
	if err := c.Merge(ctx, "o/n", 7, "abc1234", "A change"); err == nil || errors.Is(err, core.ErrMoved) || !strings.Contains(err.Error(), "rules") {
		t.Fatalf("rules: %v", err)
	}
	// success claimed but not merged
	t.Setenv("FAKE_MERGE_ERR", "")
	if err := c.Merge(ctx, "o/n", 7, "abc1234", "A change"); err == nil || !strings.Contains(err.Error(), "not merged") {
		t.Fatalf("not merged: %v", err)
	}
	// real success
	after := filepath.Join(filepath.Dir(pr), "after.json")
	os.WriteFile(after, []byte(prJSON("abc1234", "MERGED")), 0o644)
	t.Setenv("FAKE_AFTER", after)
	if err := c.Merge(ctx, "o/n", 7, "abc1234", "A change"); err != nil {
		t.Fatal(err)
	}
	l := logText(log)
	if !strings.Contains(l, "--squash --match-head-commit abc1234") || strings.Contains(l, "--admin") {
		t.Fatalf("log: %s", l)
	}
}

func TestIssueClose(t *testing.T) {
	log, _ := fake(t, prJSON("abc1234", "OPEN"))
	appInUse(t)
	title, body, err := New().Issue(context.Background(), "o/n", 5)
	if err != nil || title != "T" || body != "B" {
		t.Fatal(title, body, err)
	}
	if err := New().ClosePR(context.Background(), "o/n", 7, "bye"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logText(log), "pr close 7 -R o/n --comment bye") {
		t.Fatal(logText(log))
	}
}

func TestIssueIsTheRenderedText(t *testing.T) {
	log, _ := fake(t, prJSON("abc1234", "OPEN"))
	f := filepath.Join(t.TempDir(), "issue.json")
	os.WriteFile(f, []byte(`{"data":{"repository":{"issue":{"title":"T","bodyText":"Do it.\n\n\u0060\u0060\u0060\n<!-- kept -->\n\u0060\u0060\u0060"}}}}`), 0o644)
	t.Setenv("FAKE_ISSUE", f)
	_, body, err := New().Issue(context.Background(), "o/n", 5)
	if err != nil || body != "Do it.\n\n\x60\x60\x60\n<!-- kept -->\n\x60\x60\x60" {
		t.Fatal(body, err)
	}
	l := logText(log)
	if !strings.Contains(l, "api graphql") || !strings.Contains(l, "bodyText") || !strings.Contains(l, "owner=o") || !strings.Contains(l, "number=5") {
		t.Fatal(l)
	}
	os.WriteFile(f, []byte(`{"data":{"repository":{"issue":null}}}`), 0o644)
	if _, _, err := New().Issue(context.Background(), "o/n", 5); err == nil {
		t.Fatal("a missing issue must be an error")
	}
}

func TestRemote(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/o/n.git":   "o/n",
		"https://github.com/o/n":       "o/n",
		"git@github.com:o/n.git":       "o/n",
		"ssh://git@github.com/o/n.git": "o/n",
	} {
		if got, ok := ParseRemote(in); !ok || got != want {
			t.Errorf("%s -> %s %v", in, got, ok)
		}
	}
	if _, ok := ParseRemote("https://gitlab.com/o/n"); ok {
		t.Error("gitlab accepted")
	}
	fake(t, prJSON("abc1234", "OPEN"))
	dir := t.TempDir()
	for _, a := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@github.com:o/n.git"}} {
		if err := exec.Command("git", append([]string{"-C", dir}, a...)...).Run(); err != nil {
			t.Fatal(err)
		}
	}
	r, b, err := New().Remote(context.Background(), dir)
	if err != nil || r != "o/n" || b != "main" {
		t.Fatal(r, b, err)
	}
}

func TestPlainError(t *testing.T) {
	cases := map[string]string{
		"! [remote rejected] x -> y (refusing to allow a GitHub App to create or update workflow `.github/workflows/a.yml` without `workflows` permission)": "Workflows permission",
		"HTTP 401: Bad credentials": "gh auth login",
		"HTTP 404: Not Found":       "could not find",
		"boom ghs_abcdefghijklmnop": "[hidden]",
	}
	for in, want := range cases {
		if got := PlainError(in); !strings.Contains(got, want) || strings.Contains(got, "ghs_abc") {
			t.Errorf("%q -> %q", in, got)
		}
	}
}

func TestPRFilesBehindPrivate(t *testing.T) {
	log, pr := fake(t, prJSON("abc1234", "OPEN"))
	files := filepath.Join(filepath.Dir(pr), "files.txt")
	var b strings.Builder
	for i := 0; i < 130; i++ { // more than the 100 that `gh pr view` stops at
		b.WriteString("src/f" + strings.Repeat("x", i%3) + ".go\n")
	}
	b.WriteString("src/.github/last.yml\n")
	os.WriteFile(files, []byte(b.String()), 0o644)
	t.Setenv("FAKE_FILES", files)
	t.Setenv("FAKE_BEHIND", "3")
	t.Setenv("FAKE_PRIVATE", "true")
	got, err := New().PR(context.Background(), "o/n", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 131 || got.Files[130] != "src/.github/last.yml" || got.Behind != 3 || !got.Private {
		t.Fatalf("%d files, behind %d, private %v", len(got.Files), got.Behind, got.Private)
	}
	l := logText(log)
	if !strings.Contains(l, "--paginate repos/o/n/pulls/7/files") || !strings.Contains(l, "repos/o/n/compare/main...abc1234") {
		t.Fatalf("log: %s", l)
	}
	if strings.Contains(l, "--json number,url,headRefOid,baseRefName,author,state,mergeable,reviewDecision,statusCheckRollup,files") {
		t.Fatal("asked gh pr view for files")
	}
}

func TestMergeRefusesWhenBehind(t *testing.T) {
	log, _ := fake(t, prJSON("abc1234", "OPEN"))
	t.Setenv("FAKE_BEHIND", "1")
	if err := New().Merge(context.Background(), "o/n", 7, "abc1234", "A change"); !errors.Is(err, core.ErrBehind) {
		t.Fatalf("behind: %v", err)
	}
	if strings.Contains(logText(log), "pr merge") {
		t.Fatal("merged a PR that was behind")
	}
}

func TestMergeSubject(t *testing.T) {
	log, pr := fake(t, prJSON("abc1234", "OPEN"))
	appInUse(t)
	after := filepath.Join(filepath.Dir(pr), "after.json")
	os.WriteFile(after, []byte(prJSON("abc1234", "MERGED")), 0o644)
	t.Setenv("FAKE_AFTER", after)
	if err := New().Merge(context.Background(), "o/n", 7, "abc1234", "Add login\nSecond line"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logText(log), "--subject Add login Second line (#7)") || strings.Contains(logText(log), "--json title") {
		t.Fatalf("log: %s", logText(log))
	}
}

// The list of changed files must hold both names of a rename. The expression runs in gh; here the same one runs in jq.
func TestPRFilesGiveBothNamesOfARename(t *testing.T) {
	log, _ := fake(t, prJSON("abc1234", "OPEN"))
	if _, err := New().PR(context.Background(), "o/n", 7); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logText(log), "pulls/7/files --jq "+prFilesJQ) {
		t.Fatalf("log: %s", logText(log))
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("no jq")
	}
	c := exec.Command("jq", "-r", prFilesJQ)
	c.Stdin = strings.NewReader(`[{"filename":"sandbox/box.go","previous_filename":"box/box.go"},{"filename":"a.go"}]`)
	out, err := c.Output()
	if err != nil || string(out) != "sandbox/box.go\nbox/box.go\na.go\n" {
		t.Fatalf("%q %v", out, err)
	}
}

// With no login ever chosen, nothing is approved or merged with a login the person did not pick.
func TestNoLoginChosenNeverApprovesOrMerges(t *testing.T) {
	log, _ := fake(t, prJSON("abc1234", "OPEN"))
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	c := New()
	ctx := context.Background()
	for _, err := range []error{c.Approve(ctx, "o/n", 7, "abc1234", "ok"), c.Merge(ctx, "o/n", 7, "abc1234", "x")} {
		if err == nil || !strings.Contains(err.Error(), "init --github") {
			t.Fatalf("%v", err)
		}
	}
	if l := logText(log); strings.Contains(l, "reviews") || strings.Contains(l, "pr merge") {
		t.Fatalf("log: %s", l)
	}
}

func TestStandingYesIsAskedBeforeEveryWrite(t *testing.T) {
	c := New()
	off := errors.New("switched off")
	ctx := core.WithGuard(context.Background(), func(context.Context) error { return off })
	if err := c.stopped(ctx); !errors.Is(err, off) {
		t.Fatal(err)
	}
	if err := c.stopped(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestChecksFailed(t *testing.T) {
	for want, cs := range map[bool][]check{
		false: {{Status: "IN_PROGRESS"}, {State: "PENDING"}, {Status: "COMPLETED", Conclusion: "SKIPPED"}, {State: "SUCCESS"}},
		true:  {{Status: "COMPLETED", Conclusion: "FAILURE"}},
	} {
		if checksFailed(cs) != want {
			t.Errorf("want %v for %+v", want, cs)
		}
	}
}
