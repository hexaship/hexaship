package github

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

const ownFakeGH = `#!/bin/sh
echo "CFG=$GH_CONFIG_DIR TOKEN=${GH_TOKEN:-unset} $*" >> "$FAKE_LOG"
if [ -n "$FAKE_SIGNED_OUT" ]; then echo "To get started with GitHub CLI, please run:  gh auth login" >&2; exit 4; fi
case "$2 $4" in
"user .login") echo "${FAKE_USER:-alice}" ;;
"repos/o/n .permissions.push") echo "${FAKE_PUSH:-true}" ;;
"repos/o/n [.permissions.push, .default_branch] | @tsv") printf '%s\tmain\n' "${FAKE_PUSH:-true}" ;;
"repos/o/n/rules/branches/main ") echo "${FAKE_RULES:-[]}" ;;
"repos/o/n/branches/main .protected") echo "${FAKE_PROTECTED:-false}" ;;
"repos/o/n/branches/main/protection ")
  if [ -n "$FAKE_PROTECTION" ]; then echo "$FAKE_PROTECTION"; else echo "gh: ${FAKE_PROTECTION_ERR:-Branch not protected} (HTTP 404)" >&2; exit 1; fi ;;
*) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;;
esac
`

// ownFake is a Home with no App and a fake gh for the person's own login. It returns the log path and their gh folder.
func ownFake(t *testing.T) (log, ghDir string) {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(ownFakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	log, ghDir = filepath.Join(d, "log"), t.TempDir()
	t.Setenv("FAKE_LOG", log)
	t.Setenv("GH_CONFIG_DIR", ghDir)
	t.Setenv("GH_TOKEN", "from-the-environment")
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	return log, ghDir
}

func chosen(t *testing.T, login string) {
	t.Helper()
	if err := SaveLoginChoice(login); err != nil {
		t.Fatal(err)
	}
}

// Nobody chose a login and there is no App: nothing is written as anyone until they do.
func TestNoLoginChosen(t *testing.T) {
	log, _ := ownFake(t)
	c, ctx := New(), context.Background()
	dir, err := c.Login(ctx, "o/n")
	var ge *core.GitHubAccessError
	if dir != "" || !errors.As(err, &ge) || !errors.Is(err, core.ErrNotSignedIn) || !strings.Contains(ge.Why, "hexaship init --github own") || !strings.Contains(ge.Why, "--github app") {
		t.Fatalf("%q %v", dir, err)
	}
	if _, err := c.Opened(ctx, "o/n", "alice"); !errors.As(err, &ge) {
		t.Fatal(err)
	}
	st, err := c.Status(ctx, "o/n")
	if err != nil || st.Ready || !strings.Contains(st.Message, "hexaship init --github own") {
		t.Fatalf("%+v %v", st, err)
	}
	if logText(log) != "" {
		t.Fatal(logText(log))
	}
}

func TestOwnLogin(t *testing.T) {
	log, ghDir := ownFake(t)
	c, ctx := New(), context.Background()
	chosen(t, LoginOwn)
	dir, err := c.Login(ctx, "o/n")
	if err != nil || dir != ghDir {
		t.Fatalf("%q %v", dir, err)
	}
	// Checked with the same folder and without the environment's token, as the push will be.
	if l := logText(log); !strings.Contains(l, "CFG="+ghDir+" TOKEN=unset api repos/o/n --jq .permissions.push") || strings.Contains(l, "from-the-environment") {
		t.Fatal(l)
	}
	for author, want := range map[string]bool{"Alice": true, "mallory": false, "app/hexaship": false} {
		if got, err := c.Opened(ctx, "o/n", author); err != nil || got != want {
			t.Errorf("Opened(%s) = %v %v", author, got, err)
		}
	}
	refused := func(remote, want string) {
		t.Helper()
		dir, err := c.Login(ctx, remote)
		var ge *core.GitHubAccessError
		if dir != "" || !errors.Is(err, core.ErrNotSignedIn) || !errors.As(err, &ge) || !strings.Contains(ge.Why, want) {
			t.Fatalf("%q %v, want %q", dir, err, want)
		}
	}
	refused("o/other", "cannot see o/other")
	t.Setenv("FAKE_PUSH", "false")
	refused("o/n", "alice cannot push to o/n; ask for write access")
	t.Setenv("FAKE_SIGNED_OUT", "1")
	refused("o/n", "gh auth login")
}

func TestOwnGHFolder(t *testing.T) {
	ownFake(t)
	chosen(t, LoginOwn)
	home, xdg := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GH_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if dir, err := New().Login(context.Background(), "o/n"); err != nil || dir != filepath.Join(xdg, "gh") {
		t.Fatal(dir, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	if dir, err := New().Login(context.Background(), "o/n"); err != nil || dir != filepath.Join(home, ".config", "gh") {
		t.Fatal(dir, err)
	}
}

func TestLoginChoice(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	cfg := filepath.Join(home, "config.json")
	want := func(v string) {
		t.Helper()
		if got, err := LoginChoice(); err != nil || got != v {
			t.Fatalf("%q %v, want %q", got, err, v)
		}
	}
	want("") // no file, no App: not chosen
	os.WriteFile(filepath.Join(home, "app.env"), []byte("x"), 0o600)
	want(LoginApp) // no file, an App saved
	os.WriteFile(cfg, []byte(`{"models":{"claude":"m"},"jobs":2,"github":{"other":1}}`), 0o600)
	want(LoginApp)
	if err := SaveLoginChoice(LoginOwn); err != nil {
		t.Fatal(err)
	}
	want(LoginOwn)
	b, _ := os.ReadFile(cfg)
	for _, kept := range []string{`"claude": "m"`, `"jobs": 2`, `"other": 1`, `"login": "own"`} {
		if !strings.Contains(string(b), kept) {
			t.Fatalf("lost %s:\n%s", kept, b)
		}
	}
	for _, bad := range []string{`{"github":{"login":"bot"}}`, `{"github":{"login":1}}`, `{"github":"own"}`, `not json`} {
		os.WriteFile(cfg, []byte(bad), 0o600)
		if v, err := LoginChoice(); err == nil {
			t.Errorf("%s read as %q", bad, v)
		}
		if _, err := New().Login(context.Background(), "o/n"); err == nil {
			t.Errorf("%s still gave a login", bad)
		}
	}
	os.WriteFile(cfg, []byte("not json"), 0o600)
	if SaveLoginChoice(LoginApp) == nil {
		t.Fatal("wrote over a file it could not read")
	}
}

func TestOwnStatus(t *testing.T) {
	ownFake(t)
	chosen(t, LoginOwn)
	says := func(want string) {
		t.Helper()
		st, err := New().Status(context.Background(), "o/n")
		if err != nil || st.Login != LoginOwn || !strings.Contains(st.Message, want) {
			t.Fatalf("%+v %v, want %q", st, err, want)
		}
	}
	says("alice is in use: it can push to o/n. main does not require a review.")
	t.Setenv("FAKE_PROTECTION_ERR", "Not Found") // as GitHub answers someone who is not an admin
	says("main does not require a review.")
	t.Setenv("FAKE_PROTECTED", "true")
	says("Could not tell whether main requires a review")
	t.Setenv("FAKE_RULES", `[{"type":"pull_request","parameters":{"required_approving_review_count":1}}]`)
	says("main requires a review, so your own pull requests need another reviewer.")
	t.Setenv("FAKE_RULES", "")
	t.Setenv("FAKE_PROTECTION", `{"required_pull_request_reviews":{"required_approving_review_count":2}}`)
	says("main requires a review")
	t.Setenv("FAKE_PUSH", "false")
	says("cannot push to o/n")
	t.Setenv("FAKE_SIGNED_OUT", "1")
	says("gh auth login")
}

// envBotGH answers as a bot when a token is in the environment, and as alice, the author, from the gh folder.
const envBotGH = `#!/bin/sh
who=alice
if [ -n "$GH_TOKEN$GITHUB_TOKEN" ]; then who=bot; fi
echo "$who $*" >> "$FAKE_LOG"
case "$1 $2" in
"pr view") cat "$FAKE_PR" ;;
"pr merge") if [ -n "$FAKE_MERGE_ERR" ]; then echo "$FAKE_MERGE_ERR" >&2; exit 1; fi; cp "$FAKE_AFTER" "$FAKE_PR" ;;
"api user") echo $who ;;
"api --paginate") echo a.go ;;
"api repos/o/n")
  if [ "$4" != .permissions.admin ]; then echo false
  elif [ "$FAKE_ADMIN" = fail ]; then echo "gh: Server Error (HTTP 502)" >&2; exit 1
  else echo "${FAKE_ADMIN:-false}"; fi ;;
"api repos/o/n/compare/"*) echo 0 ;;
"api repos/o/n/rules/branches/main") echo "${FAKE_RULES:-[]}" ;;
"api repos/o/n/branches/main/protection") echo "gh: ${FAKE_PROTECTION_ERR:-Branch not protected} (HTTP 404)" >&2; exit 1 ;;
"api repos/o/n/branches/main") echo "${FAKE_PROTECTED:-false}" ;;
esac
`

func TestOwnPullRequestReview(t *testing.T) {
	decided := func(decision, state string) string {
		return strings.Replace(prBy("abc1234", state, "alice"), `"reviewDecision":""`, `"reviewDecision":"`+decision+`"`, 1)
	}
	for _, choice := range []string{LoginOwn} { // nothing chosen refuses outright: TestNoLoginChosenNeverApprovesOrMerges
		t.Run("choice "+choice, func(t *testing.T) {
			log, _ := ownFake(t)
			d := t.TempDir()
			os.WriteFile(filepath.Join(d, "gh"), []byte(envBotGH), 0o755)
			t.Setenv("PATH", d+":"+os.Getenv("PATH"))
			t.Setenv("GH_TOKEN", "a-bot-token")
			t.Setenv("GITHUB_TOKEN", "a-bot-token")
			pr, after := filepath.Join(d, "pr.json"), filepath.Join(d, "after.json")
			t.Setenv("FAKE_PR", pr)
			t.Setenv("FAKE_AFTER", after)
			os.WriteFile(after, []byte(decided("", "MERGED")), 0o644)
			if choice != "" {
				chosen(t, choice)
			}
			c, ctx := New(), context.Background()
			refused := func(why string) {
				t.Helper()
				for name, err := range map[string]error{"approve": c.Approve(ctx, "o/n", 7, "abc1234", "yes"), "merge": c.Merge(ctx, "o/n", 7, "abc1234", "x")} {
					if err == nil || !strings.Contains(err.Error(), "approve your own pull request") || !strings.Contains(err.Error(), "never turns protection off") {
						t.Errorf("%s, %s: %v", why, name, err)
					}
				}
			}
			// Opened by the App before the person switched to their own login: neither may act on it.
			os.WriteFile(pr, []byte(strings.Replace(decided("APPROVED", "OPEN"), `"login":"alice"`, `"login":"app/hexaship-test"`, 1)), 0o644)
			for name, err := range map[string]error{"approve": c.Approve(ctx, "o/n", 7, "abc1234", "yes"), "merge": c.Merge(ctx, "o/n", 7, "abc1234", "x")} {
				if err == nil || !strings.Contains(err.Error(), "other GitHub login") {
					t.Errorf("App's PR in own mode, %s: %v", name, err)
				}
			}
			for _, decision := range []string{"REVIEW_REQUIRED", "CHANGES_REQUESTED"} {
				os.WriteFile(pr, []byte(decided(decision, "OPEN")), 0o644)
				refused(decision)
			}
			// GitHub shows no decision, so the rules are read too.
			os.WriteFile(pr, []byte(decided("", "OPEN")), 0o644)
			t.Setenv("FAKE_RULES", `[{"type":"pull_request","parameters":{"required_approving_review_count":1}}]`)
			refused("a ruleset wants a review")
			t.Setenv("FAKE_RULES", "")
			t.Setenv("FAKE_PROTECTION_ERR", "Not Found")
			t.Setenv("FAKE_PROTECTED", "true")
			refused("protection that cannot be read")
			if l := logText(log); strings.Contains(l, "reviews") || strings.Contains(l, "pr merge") || strings.Contains(l, "bot ") {
				t.Fatal(l)
			}
			// Someone else approved: nothing to post, and the merge goes on.
			os.WriteFile(pr, []byte(decided("APPROVED", "OPEN")), 0o644)
			if err := c.Approve(ctx, "o/n", 7, "abc1234", "yes"); err != nil {
				t.Fatal(err)
			}
			if err := c.Merge(ctx, "o/n", 7, "abc1234", "x"); err != nil {
				t.Fatal(err)
			}
			// No review asked for: the same.
			t.Setenv("FAKE_PROTECTED", "false")
			os.WriteFile(pr, []byte(decided("", "OPEN")), 0o644)
			if err := c.Approve(ctx, "o/n", 7, "abc1234", "yes"); err != nil {
				t.Fatal(err)
			}
			// GitHub's own refusal for a missing review reads the same way.
			t.Setenv("FAKE_MERGE_ERR", "GraphQL: At least 1 approving review is required by reviewers with write access. (mergePullRequest)")
			if err := c.Merge(ctx, "o/n", 7, "abc1234", "x"); err == nil || !strings.Contains(err.Error(), "requires a review") || !strings.Contains(err.Error(), "merge it yourself") {
				t.Fatal(err)
			}
			l := logText(log)
			if strings.Contains(l, "reviews") || strings.Contains(l, "bot ") || strings.Contains(l, "--admin") || strings.Contains(l, "--auto") {
				t.Fatal(l)
			}
		})
	}
}

// With the App, branch protection that only admins can read stops an admin, never someone GitHub holds to it anyway.
func TestAppModeMergeWithARuleItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		name, admin, rules, want string
	}{
		{"not an admin", "false", "", ""},
		{"an admin", "true", "", "could not tell whether main needs a review"},
		{"admin unknown", "fail", "", "could not tell whether main needs a review"},
		{"not an admin, a ruleset wants a review", "false", `[{"type":"pull_request","parameters":{"required_approving_review_count":1}}]`, "GitHub requires a review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, _ := ownFake(t)
			d := t.TempDir()
			os.WriteFile(filepath.Join(d, "gh"), []byte(envBotGH), 0o755)
			t.Setenv("PATH", d+":"+os.Getenv("PATH"))
			pr, after := filepath.Join(d, "pr.json"), filepath.Join(d, "after.json")
			os.WriteFile(pr, []byte(prJSON("abc1234", "OPEN")), 0o644)
			os.WriteFile(after, []byte(prJSON("abc1234", "MERGED")), 0o644)
			t.Setenv("FAKE_PR", pr)
			t.Setenv("FAKE_AFTER", after)
			t.Setenv("FAKE_ADMIN", tc.admin)
			t.Setenv("FAKE_RULES", tc.rules)
			t.Setenv("FAKE_PROTECTION_ERR", "Not Found")
			t.Setenv("FAKE_PROTECTED", "true")
			chosen(t, LoginApp)
			err := New().Merge(context.Background(), "o/n", 7, "abc1234", "x")
			merged := strings.Contains(logText(log), "pr merge")
			if tc.want == "" && (err != nil || !merged) || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || merged) {
				t.Fatalf("merged %v: %v", merged, err)
			}
		})
	}
}

// Both writers of config.json hold the same lock, so neither loses what the other wrote.
func TestSettingsWritersKeepEachOther(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	for i := range 40 {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := SaveLoginChoice(LoginOwn); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := core.SaveSettings(map[string]int{"box.cpus": 1 + i%8}, nil); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		if got, err := LoginChoice(); err != nil || got != LoginOwn || core.ReadSettings().Box.CPUs != 1+i%8 {
			t.Fatalf("lost a change in round %d: %q %v %d", i, got, err, core.ReadSettings().Box.CPUs)
		}
		if err := os.Remove(filepath.Join(core.Home(), "config.json")); err != nil {
			t.Fatal(err)
		}
	}
}

// whoGH answers as a bot when any token is in its environment, and as alice, from the person's gh folder, otherwise. It logs
// who it ran as, the gh folder, and the arguments.
const whoGH = `#!/bin/sh
who=alice
if [ -n "$GH_TOKEN$GITHUB_TOKEN$GH_ENTERPRISE_TOKEN$GITHUB_ENTERPRISE_TOKEN" ]; then who=bot; fi
echo "$who CFG=$GH_CONFIG_DIR $*" >> "$FAKE_LOG"
case "$1 $2" in
"pr view") cat "$FAKE_PR" ;;
"pr merge") cp "$FAKE_AFTER" "$FAKE_PR" ;;
"api user")
  # FAKE_FLIP is the settings file the person's settings change to while Hexaship is in the middle of a call.
  if [ -n "$FAKE_FLIP" ]; then echo "$FAKE_FLIP" > "$HEXASHIP_HOME/config.json"; fi
  echo $who ;;
"api --paginate")
  case "$3" in
  *reviews*) echo '{"id":2,"state":"APPROVED","commit":"c","body":"","user":"alice"}' ;;
  *comments*|*milestones*|*issues*) echo '{"number":5,"title":"t","body":"","id":1,"user":"alice"}' ;;
  *) echo a.go ;;
  esac ;;
"api repos/o/n") echo false ;;
"api repos/o/n/compare/"*) echo 0 ;;
"api -X") cat > /dev/null; echo '{"id":7,"number":5}' ;;
"api repos/o/n/issues/3") echo '{"state":"open","pr":false}' ;;
"api repos/o/n/rules/branches/main") echo "${FAKE_RULES:-[]}" ;;
"api repos/o/n/branches/main/protection") echo "gh: Branch not protected (HTTP 404)" >&2; exit 1 ;;
"api repos/o/n/branches/main") echo false ;;
esac
`

// whoFake is ownFake with whoGH as gh and a bot's token in every place gh reads one. It returns the log and the person's gh folder.
func whoFake(t *testing.T) (log, ghDir string) {
	t.Helper()
	log, ghDir = ownFake(t)
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "gh"), []byte(whoGH), 0o755)
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(k, "a-bot-token")
	}
	pr, after := filepath.Join(d, "pr.json"), filepath.Join(d, "after.json")
	os.WriteFile(pr, []byte(prJSON("abc1234", "OPEN")), 0o644)
	os.WriteFile(after, []byte(prJSON("abc1234", "MERGED")), 0o644)
	t.Setenv("FAKE_PR", pr)
	t.Setenv("FAKE_AFTER", after)
	return log, ghDir
}

// With the App in use a bot's token in the environment must never post the person's yes: approvals, incoming approvals and
// merges run from their gh folder with every token stripped.
func TestAppModeWritesNeverUseATokenFromTheEnvironment(t *testing.T) {
	log, ghDir := whoFake(t)
	chosen(t, LoginApp)
	c, ctx := New(), context.Background()
	head := strings.Repeat("a", 40)
	if err := c.Approve(ctx, "o/n", 7, "abc1234", "ok"); err != nil {
		t.Fatal(err)
	}
	if err := c.ApproveReview(ctx, "o/n", 8, head, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := c.Merge(ctx, "o/n", 7, "abc1234", "x"); err != nil {
		t.Fatal(err)
	}
	l := logText(log)
	for _, want := range []string{"repos/o/n/pulls/7/reviews -f commit_id=abc1234 -f event=APPROVE", "repos/o/n/pulls/8/reviews -f commit_id=" + head, "pr merge 7"} {
		if !strings.Contains(l, "alice CFG="+ghDir+" api --method POST "+want) && !strings.Contains(l, "alice CFG="+ghDir+" api "+want) && !strings.Contains(l, "alice CFG="+ghDir+" "+want) {
			t.Fatalf("missing a write as alice for %q:\n%s", want, l)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(l), "\n") {
		if strings.HasPrefix(line, "bot ") && (strings.Contains(line, "reviews") || strings.Contains(line, "pr merge")) {
			t.Fatalf("a write ran as the bot: %s", line)
		}
		if (strings.Contains(line, "event=APPROVE") || strings.Contains(line, "pr merge")) && !strings.HasPrefix(line, "alice CFG="+ghDir+" ") {
			t.Fatalf("a write did not run from the person's gh folder: %s", line)
		}
	}
}

// A line of the log is a call to gh: who it ran as, from which folder.
func allAsPerson(t *testing.T, log, ghDir string) {
	t.Helper()
	l := strings.TrimSpace(logText(log))
	if l == "" {
		t.Fatal("gh was never called")
	}
	for _, line := range strings.Split(l, "\n") {
		if !strings.HasPrefix(line, "alice CFG="+ghDir+" ") {
			t.Fatalf("gh ran as another login, or from another folder: %s", line)
		}
	}
}

// Dismissing, listing the person's reviews and reading their name write and read as their gh login, with the App in use too.
func TestIncomingAsThePersonWhateverTheSetting(t *testing.T) {
	for _, choice := range []string{LoginApp, LoginOwn} {
		t.Run(choice, func(t *testing.T) {
			log, ghDir := whoFake(t)
			chosen(t, choice)
			c, ctx := New(), context.Background()
			if me, err := c.Me(ctx); err != nil || me != "alice" {
				t.Fatalf("%q %v", me, err)
			}
			if rs, err := c.MyReviews(ctx, "o/n", 7); err != nil || len(rs) != 1 || rs[0].ID != 2 {
				t.Fatalf("%+v %v", rs, err)
			}
			if err := c.Dismiss(ctx, "o/n", 7, 2, "stale"); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(logText(log), "dismissals") {
				t.Fatal(logText(log))
			}
			allAsPerson(t, log, ghDir)
		})
	}
}

// The setting changing in the middle of a call cannot move a write to another account than the one checked.
func TestSettingChangeMidCallKeepsTheAccount(t *testing.T) {
	flipToApp := `{"github":{"login":"app"}}`
	t.Run("name then list", func(t *testing.T) {
		log, ghDir := whoFake(t)
		chosen(t, LoginOwn)
		t.Setenv("FAKE_FLIP", flipToApp) // as the name is asked for, the setting changes to the App, which honours a token
		if rs, err := New().MyReviews(context.Background(), "o/n", 7); err != nil || len(rs) != 1 {
			t.Fatalf("%+v %v", rs, err)
		}
		if got, _ := LoginChoice(); got != LoginApp {
			t.Fatalf("the test never changed the setting: %q", got)
		}
		allAsPerson(t, log, ghDir)
	})
	t.Run("checked then written", func(t *testing.T) {
		log, ghDir := whoFake(t)
		chosen(t, LoginOwn)
		c := &Client{Halted: func(context.Context) (bool, error) { // the last look before the write
			chosen(t, LoginApp)
			return false, nil
		}}
		if err := c.ApproveReview(context.Background(), "o/n", 7, strings.Repeat("a", 40), "ok"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(logText(log), "event=APPROVE") {
			t.Fatal("nothing was written")
		}
		allAsPerson(t, log, ghDir)
	})
}

// With no login chosen nothing is read or written as the person.
func TestIncomingRefusesWithNoLoginChosen(t *testing.T) {
	log, _ := whoFake(t)
	c, ctx := New(), context.Background()
	errs := map[string]error{
		"approve": c.ApproveReview(ctx, "o/n", 7, strings.Repeat("a", 40), "ok"),
		"dismiss": c.Dismiss(ctx, "o/n", 7, 2, "stale"),
	}
	_, errs["me"] = c.Me(ctx)
	_, errs["mine"] = c.MyReviews(ctx, "o/n", 7)
	for name, err := range errs {
		var ge *core.GitHubAccessError
		if !errors.As(err, &ge) || !strings.Contains(ge.Why, "hexaship init --github") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if l := logText(log); l != "" {
		t.Fatal(l)
	}
}

// Ticket and plan calls, and closing a pull request, are the person's too: with the App in use a bot's token in the
// environment never writes them.
func TestTicketsPlansAndClosesRunAsThePerson(t *testing.T) {
	log, ghDir := whoFake(t)
	chosen(t, LoginApp)
	c, ctx := New(), context.Background()
	for name, err := range map[string]error{
		"status": c.TicketStatus(ctx, "o/n", 3, "Building it."),
		"close":  c.CloseTicket(ctx, "o/n", 3),
		"pr":     c.ClosePR(ctx, "o/n", 7, "bye"),
	} {
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := c.CreateMilestone(ctx, "o/n", "m", "d"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateTicket(ctx, "o/n", 5, "t", "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Milestones(ctx, "o/n"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Tickets(ctx, "o/n", 5); err != nil {
		t.Fatal(err)
	}
	l := logText(log)
	for _, want := range []string{"-X POST repos/o/n/issues/3/comments", "-X PATCH repos/o/n/issues/3", "pr close 7", "-X POST repos/o/n/milestones", "-X POST repos/o/n/issues "} {
		if !strings.Contains(l, want) {
			t.Fatalf("missing %q:\n%s", want, l)
		}
	}
	allAsPerson(t, log, ghDir)
}

// With no login chosen none of them touches GitHub.
func TestTicketsPlansAndClosesRefuseWithNoLogin(t *testing.T) {
	log, _ := whoFake(t)
	c, ctx := New(), context.Background()
	_, e1 := c.CreateMilestone(ctx, "o/n", "m", "d")
	_, e2 := c.CreateTicket(ctx, "o/n", 5, "t", "b")
	_, e3 := c.Milestones(ctx, "o/n")
	_, e4 := c.Tickets(ctx, "o/n", 5)
	for i, err := range []error{c.TicketStatus(ctx, "o/n", 3, "x"), c.CloseTicket(ctx, "o/n", 3), c.ClosePR(ctx, "o/n", 7, ""), e1, e2, e3, e4} {
		var ge *core.GitHubAccessError
		if !errors.As(err, &ge) {
			t.Errorf("%d: %v", i, err)
		}
	}
	if l := logText(log); l != "" {
		t.Fatal(l)
	}
}

// With the App a token in the environment cannot make the sign-in check pass: it is made from the person's gh folder.
func TestSignInIgnoresATokenInTheEnvironment(t *testing.T) {
	ownFake(t) // GH_TOKEN is set
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "gh"), []byte("#!/bin/sh\nif [ -n \"$GH_TOKEN\" ]; then echo bot; exit 0; fi\necho 'To get started with GitHub CLI, please run:  gh auth login' >&2; exit 4\n"), 0o755)
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	for _, choice := range []string{LoginApp, LoginOwn} {
		chosen(t, choice)
		var ge *core.GitHubAccessError
		if err := SignIn(context.Background()); !errors.As(err, &ge) || !strings.Contains(ge.Why, "gh auth login") {
			t.Fatalf("%s: a token-only setup passed: %v", choice, err)
		}
	}
}

// Merging as the person, with the App in use, still waits for a review the rules ask for.
func TestAppModeMergeWaitsForARequiredReview(t *testing.T) {
	log, _ := whoFake(t)
	chosen(t, LoginApp)
	c, ctx := New(), context.Background()
	t.Setenv("FAKE_RULES", `[{"type":"pull_request","parameters":{"required_approving_review_count":1}}]`)
	err := c.Merge(ctx, "o/n", 7, "abc1234", "x")
	if err == nil || !strings.Contains(err.Error(), "requires a review") {
		t.Fatalf("%v", err)
	}
	if strings.Contains(logText(log), "pr merge") {
		t.Fatal("merged past a review the rules ask for")
	}
	// GitHub shows it approved: the merge goes on.
	pr := os.Getenv("FAKE_PR")
	b, _ := os.ReadFile(pr)
	os.WriteFile(pr, []byte(strings.Replace(string(b), `"reviewDecision":""`, `"reviewDecision":"APPROVED"`, 1)), 0o644)
	if err := c.Merge(ctx, "o/n", 7, "abc1234", "x"); err != nil {
		t.Fatal(err)
	}
}

func TestFolderEnvPinsTheHost(t *testing.T) {
	got := folderEnv([]string{"GH_HOST=evil.example", "GH_TOKEN=x", "PATH=/bin"}, "/g")
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "evil.example") || strings.Contains(joined, "GH_TOKEN") || !strings.Contains(joined, "GH_HOST=github.com") || strings.Count(joined, "GH_HOST=") != 1 {
		t.Fatal(joined)
	}
}
