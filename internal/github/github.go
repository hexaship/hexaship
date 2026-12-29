// Package github implements core.GitHub with the gh command, with the Hexaship GitHub App or the person's own login.
// It never prints, logs or returns a token, JWT or key in an error.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/scrub"
)

// apiBase, webBase and ghBin are changed by tests only.
var (
	apiBase = "https://api.github.com"
	webBase = "https://github.com"
	ghBin   = "gh"
)

// Client implements core.GitHub.
type Client struct {
	// Halted is the stop switch, asked right before every call that approves or merges. An error counts as halted.
	Halted func(context.Context) (bool, error)
}

func (c *Client) stopped(ctx context.Context) error {
	if c.Halted != nil {
		if h, err := c.Halted(ctx); h || err != nil {
			return core.ErrHalted
		}
	}
	return core.Guarded(ctx) // e.g. the person's standing yes was switched off meanwhile
}

func New() *Client { return &Client{} }

var _ core.GitHub = (*Client)(nil)

// gh runs the gh command with the person's own login and returns stdout.
func gh(ctx context.Context, args ...string) (string, error) {
	choice, err := LoginChoice()
	if err != nil {
		return "", err
	}
	return ghChosen(ctx, choice, args...)
}

// ghChosen runs gh as the login choice names. Approve and Merge pass the choice they checked, so the identity that writes
// is the one that was checked, even if the setting changes meanwhile.
func ghChosen(ctx context.Context, choice string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, ghBin, args...)
	env, err := personEnvFor(cmd.Environ(), choice)
	if err != nil {
		return "", err
	}
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		text := errb.String()
		if text == "" {
			text = err.Error()
		}
		return out.String(), &ghError{raw: text}
	}
	return out.String(), nil
}

// asPerson runs gh for something that is the person's own yes: an approval, a merge, taking an approval back. It always uses
// the login in their gh folder and never a token from the environment, whichever login choice is in use: with the App too, an
// exported bot token must not post their yes as the bot's. choice is the one the caller read and checked; none chosen refuses.
func asPerson(ctx context.Context, choice string, args ...string) (string, error) {
	return asPersonIn(ctx, choice, nil, args...)
}

// asPersonIn is asPerson with stdin given to gh, so text never becomes a command-line argument.
func asPersonIn(ctx context.Context, choice string, stdin []byte, args ...string) (string, error) {
	if choice == "" {
		return "", &core.GitHubAccessError{Why: chooseLogin}
	}
	dir := core.GHConfigDir()
	if dir == "" {
		return "", &core.GitHubAccessError{Why: "could not find your gh settings folder; set GH_CONFIG_DIR"}
	}
	out, err := ghAs(ctx, dir, stdin, args...)
	return strings.TrimSpace(out), err
}

// personChoice reads the login choice once for an operation that writes as the person; none chosen refuses.
func personChoice() (string, error) {
	choice, err := LoginChoice()
	if err != nil {
		return "", err
	}
	if choice == "" {
		return "", &core.GitHubAccessError{Why: chooseLogin}
	}
	return choice, nil
}

// personEnvFor is the environment for gh under a login choice already read. Only with the Hexaship App in use are tokens in
// the environment honoured, and only for reads that are not the person's: everything that is their yes, or that names them,
// goes through asPerson, which never honours one.
func personEnvFor(env []string, choice string) ([]string, error) {
	if choice == LoginApp {
		return append(env, "GH_PROMPT_DISABLED=1", "NO_COLOR=1", "GH_NO_UPDATE_NOTIFIER=1"), nil
	}
	dir := core.GHConfigDir()
	if dir == "" {
		return nil, &core.GitHubAccessError{Why: "could not find your gh settings folder; set GH_CONFIG_DIR"}
	}
	return folderEnv(env, dir), nil
}

// ghError keeps gh's own words for matching and shows only the plain sentence.
type ghError struct{ raw string }

func (e *ghError) Error() string { return PlainError(e.raw) }

var originRe = regexp.MustCompile(`^(?:https?://(?:[^@/]+@)?github\.com/|ssh://git@github\.com/|git@github\.com:)([^/\s]+)/([^/\s]+?)(?:\.git)?/?$`)

// ParseRemote turns an origin URL (https or ssh) into "owner/name".
func ParseRemote(u string) (string, bool) {
	m := originRe.FindStringSubmatch(strings.TrimSpace(u))
	if m == nil {
		return "", false
	}
	return m[1] + "/" + m[2], true
}

// Origin is the GitHub repo the checkout at dir has as origin, read with git alone.
func Origin(ctx context.Context, dir string) (string, error) {
	b, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", errors.New("this folder has no origin remote; add one that points at GitHub")
	}
	remote, ok := ParseRemote(string(b))
	if !ok {
		return "", errors.New("the origin remote does not point at GitHub")
	}
	return remote, nil
}

func (c *Client) Remote(ctx context.Context, repoDir string) (string, string, error) {
	remote, err := Origin(ctx, repoDir)
	if err != nil {
		return "", "", err
	}
	out, err := gh(ctx, "repo", "view", remote, "--json", "defaultBranchRef")
	if err != nil {
		return "", "", err
	}
	var v struct {
		DefaultBranchRef struct{ Name string } `json:"defaultBranchRef"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.DefaultBranchRef.Name == "" {
		return "", "", errors.New("could not read the default branch from GitHub")
	}
	return remote, v.DefaultBranchRef.Name, nil
}

// issueQuery asks for bodyText, the text a reader sees: GitHub leaves out what it hides (comments).
const issueQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){issue(number:$number){title bodyText}}}`

// Issue returns a ticket's title and the text GitHub shows for it.
func (c *Client) Issue(ctx context.Context, remote string, n int) (string, string, error) {
	owner, name, ok := strings.Cut(remote, "/")
	if !ok {
		return "", "", errors.New("could not read the issue from GitHub")
	}
	out, err := gh(ctx, "api", "graphql", "-f", "query="+issueQuery, "-f", "owner="+owner, "-f", "name="+name, "-F", "number="+strconv.Itoa(n))
	if err != nil {
		return "", "", err
	}
	var v struct {
		Data struct {
			Repository struct {
				Issue *struct{ Title, BodyText string }
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.Data.Repository.Issue == nil {
		return "", "", errors.New("could not read the issue from GitHub")
	}
	return v.Data.Repository.Issue.Title, v.Data.Repository.Issue.BodyText, nil
}

type check struct {
	Typename   string `json:"__typename"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
	Name       string `json:"name"`    // a check run
	Context    string `json:"context"` // a commit status
	StartedAt  string `json:"startedAt"`
	Workflow   string `json:"workflowName"`
}

func (c check) name() string {
	if c.Name != "" {
		return c.Name
	}
	return c.Context
}

// latest keeps each check's newest run, in the order first seen: a run started again, or after a new push, supersedes an
// older one of the same name in the same workflow, cancelled or not. A job of the same name in another workflow is another
// check: both count. A run not started yet (no start time) is the newest.
func latest(cs []check) []check {
	at := map[string]int{}
	var out []check
	for _, c := range cs {
		key := c.Workflow + "\x00" + c.name()
		i, seen := at[key]
		switch {
		case !seen:
			at[key] = len(out)
			out = append(out, c)
		case out[i].queued(): // the run kept has not started: nothing listed supersedes it
		case c.queued() || c.StartedAt >= out[i].StartedAt: // RFC 3339 in UTC sorts as text; a tie keeps the later
			out[i] = c
		}
	}
	return out
}

// queued says a check run waits to start, so it has no start time yet: none, or Go's zero time as gh may print it. A commit
// status has none either way.
func (c check) queued() bool {
	return c.Typename != "StatusContext" && c.State == "" && c.Status != "COMPLETED" && (c.StartedAt == "" || strings.HasPrefix(c.StartedAt, "0001-"))
}

// requiredChecks is the names of the checks the branch's rules and protection require, and whether both could be read.
func requiredChecks(ctx context.Context, remote, branch string) (names []string, known bool) {
	if !branchRe.MatchString(branch) {
		return nil, false
	}
	add := func(n string) {
		if n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	rulesKnown := false
	// Every page: gh prints one array per page, one after another.
	if out, err := ownGH(ctx, "api", "repos/"+remote+"/rules/branches/"+url.PathEscape(branch), "--paginate"); err == nil {
		rulesKnown = true
		dec := json.NewDecoder(strings.NewReader(out))
		for dec.More() {
			var rules []struct {
				Type       string `json:"type"`
				Parameters struct {
					Checks []struct {
						Context string `json:"context"`
					} `json:"required_status_checks"`
				} `json:"parameters"`
			}
			if dec.Decode(&rules) != nil {
				rulesKnown = false
				break
			}
			for _, r := range rules {
				if r.Type == "required_status_checks" {
					for _, c := range r.Parameters.Checks {
						add(c.Context)
					}
				}
			}
		}
		if strings.TrimSpace(out) == "" {
			rulesKnown = false
		}
	}
	// The branch itself shows its protection's required checks to anyone who can read the repo; /protection is for admins.
	out, err := ownGH(ctx, "api", "repos/"+remote+"/branches/"+url.PathEscape(branch), "--jq", ".protection")
	if err != nil {
		return names, false
	}
	var p struct {
		Enabled  *bool `json:"enabled"`
		Required *struct {
			Enforcement string   `json:"enforcement_level"`
			Contexts    []string `json:"contexts"`
			Checks      []struct {
				Context string `json:"context"`
			} `json:"checks"`
		} `json:"required_status_checks"`
	}
	if json.Unmarshal([]byte(out), &p) != nil || p.Enabled == nil {
		return names, false
	}
	if *p.Enabled && p.Required != nil && p.Required.Enforcement != "off" { // a protection switched off requires nothing
		for _, n := range p.Required.Contexts {
			add(n)
		}
		for _, c := range p.Required.Checks {
			add(c.Context)
		}
	}
	return names, rulesKnown
}

// judged is the checks a merge goes by, and what to tell the person about the rest. A person's own yes (core.RequiredOnly)
// goes by the checks the repo requires, each by its latest run: a required one that is missing counts as not finished. When
// the required list cannot be read, or the repo requires none, every check's latest run counts, and the note says so.
// Without the mark, every run counts, as before: Approve for me waits on any failure.
func judged(ctx context.Context, remote, base string, cs []check) (use []check, note string) {
	if !core.IsRequiredOnly(ctx) {
		return cs, ""
	}
	cs = latest(cs)
	names, known := requiredChecks(ctx, remote, base)
	switch {
	case !known:
		return cs, "Hexaship could not read which checks " + base + " requires, so every check's latest run counts."
	case len(names) == 0:
		return cs, base + " requires no checks, so every check's latest run counts."
	}
	var others []string
	for _, n := range names {
		found := false
		for _, c := range cs { // every workflow's latest run of that name must pass
			if c.name() == n {
				use, found = append(use, c), true
			}
		}
		if !found {
			use = append(use, check{Name: n, Status: "QUEUED"}) // required and not there yet
		}
	}
	for _, c := range cs {
		if !slices.Contains(names, c.name()) && checksFailed([]check{c}) {
			others = append(others, c.name())
		}
	}
	if len(others) > 0 {
		note = "Not required by " + base + ", and failed: " + strings.Join(others, ", ") + "."
	}
	return use, note
}

func checksPassing(cs []check) bool {
	for _, c := range cs {
		if c.Typename == "StatusContext" || c.State != "" {
			switch c.State {
			case "SUCCESS":
			default:
				return false
			}
			continue
		}
		if c.Status != "COMPLETED" {
			return false
		}
		switch c.Conclusion {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
		default:
			return false
		}
	}
	return true
}

// checksFailed says whether any check has finished without succeeding, as against still running.
func checksFailed(cs []check) bool {
	for _, c := range cs {
		if c.State == "FAILURE" || c.State == "ERROR" || (c.State == "" && c.Status == "COMPLETED" && !checksPassing([]check{c})) {
			return true
		}
	}
	return false
}

// rollup reads the checks on pull request n and the version they are of.
func rollup(ctx context.Context, remote string, n int) (head string, cs []check, err error) {
	out, err := gh(ctx, "pr", "view", strconv.Itoa(n), "-R", remote, "--json", "headRefOid,baseRefName,statusCheckRollup")
	if err != nil {
		return "", nil, err
	}
	var v struct {
		HeadRefOid        string
		BaseRefName       string
		StatusCheckRollup []check
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return "", nil, errors.New("could not read the pull request's checks from GitHub")
	}
	cs, _ = judged(ctx, remote, v.BaseRefName, v.StatusCheckRollup)
	return v.HeadRefOid, cs, nil
}

// ciState is where the checks on pull request n stand now. When the pull request is no longer at head it says it moved, and
// a pull request with no checks at all is CINone: the caller decides whether that is enough.
func ciState(ctx context.Context, remote string, n int, head string) (string, error) {
	at, cs, err := rollup(ctx, remote, n)
	switch {
	case err != nil:
		return "", err
	case at != head:
		return "", core.ErrMoved
	case checksFailed(cs):
		return core.CIFailed, nil
	case !checksPassing(cs):
		return core.CIPending, nil
	case len(cs) == 0:
		return core.CINone, nil
	}
	return core.CIPassed, nil
}

// Checks says how many checks on pull request n still run and which ones failed.
func (c *Client) Checks(ctx context.Context, remote string, n int) (core.Checks, error) {
	head, cs, err := rollup(ctx, remote, n)
	if err != nil {
		return core.Checks{}, err
	}
	out := core.Checks{Head: head, Total: len(cs)}
	for _, x := range cs {
		switch one := []check{x}; {
		case checksFailed(one):
			name := x.Name
			if name == "" {
				name = x.Context
			}
			out.Failed = append(out.Failed, name)
			if name == "" {
				out.Failed[len(out.Failed)-1] = "a check with no name"
			}
		case !checksPassing(one):
			out.Running++
		}
	}
	return out, nil
}

// HasWorkflows says whether .github/workflows at ref holds a workflow file.
func (c *Client) HasWorkflows(ctx context.Context, remote, ref string) (bool, error) {
	if !headSHARe.MatchString(ref) {
		return false, errors.New("unusual version")
	}
	out, err := gh(ctx, "api", "repos/"+remote+"/contents/.github/workflows?ref="+ref, "--jq", ".[].name")
	if err != nil {
		var ge *ghError
		if errors.As(err, &ge) && strings.Contains(ge.raw, "HTTP 404") {
			return false, nil
		}
		return false, err
	}
	for _, name := range strings.Fields(out) {
		if strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml") {
			return true, nil
		}
	}
	return false, nil
}

var (
	branchRe  = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	headSHARe = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
)

// safeBranch is branchRe plus what a path must not hold: `..`, `@{`, a leading or trailing slash, an empty part, a `.lock` end.
// A branch name goes into an API path, so `../pull/5/head` must never reach a fork's pull request head.
func safeBranch(b string) bool {
	if !branchRe.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, "@{") || strings.Contains(b, "//") ||
		strings.HasPrefix(b, "/") || strings.HasSuffix(b, "/") || strings.HasPrefix(b, "-") || strings.HasSuffix(b, ".lock") || strings.HasSuffix(b, ".") {
		return false
	}
	return true
}

// prFilesJQ gives both names of a renamed file: a file moved out of a folder that is watched still counts.
const prFilesJQ = ".[] | .filename, (.previous_filename // empty)"

func (c *Client) PR(ctx context.Context, remote string, n int) (core.PR, error) {
	// `files` is left out on purpose: gh stops at 100 files. The paged list below has them all.
	out, err := gh(ctx, "pr", "view", strconv.Itoa(n), "-R", remote, "--json",
		"number,url,headRefOid,baseRefName,author,state,mergeable,reviewDecision,statusCheckRollup,body")
	if err != nil {
		return core.PR{}, err
	}
	var v struct {
		Number            int
		URL, HeadRefOid   string
		BaseRefName       string
		Author            struct{ Login string }
		State, Mergeable  string
		ReviewDecision    string
		StatusCheckRollup []check
		Body              string
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return core.PR{}, errors.New("could not read the pull request from GitHub")
	}
	cs, note := judged(ctx, remote, v.BaseRefName, v.StatusCheckRollup)
	pr := core.PR{
		Number: v.Number, URL: v.URL, Head: v.HeadRefOid, Author: v.Author.Login, Base: v.BaseRefName,
		State: v.State, Mergeable: v.Mergeable, ReviewDecision: v.ReviewDecision,
		ChecksPassing: checksPassing(cs), ChecksFailed: checksFailed(cs), ChecksNote: note, Body: v.Body,
	}
	// Every changed file, page after page (gh joins the pages; one name per line).
	files, err := gh(ctx, "api", "--paginate", fmt.Sprintf("repos/%s/pulls/%d/files", remote, n), "--jq", prFilesJQ)
	if err != nil {
		return core.PR{}, err
	}
	for _, f := range strings.Split(files, "\n") {
		if f = strings.TrimSpace(f); f != "" {
			pr.Files = append(pr.Files, f)
		}
	}
	if pr.Behind, err = behind(ctx, remote, pr.Base, pr.Head); err != nil {
		return core.PR{}, err
	}
	priv, err := gh(ctx, "api", "repos/"+remote, "--jq", ".private")
	if err != nil {
		return core.PR{}, err
	}
	pr.Private = strings.TrimSpace(priv) == "true"
	return pr, nil
}

// behind is how far the base branch has moved on. Not knowing counts as moved: it is never silently zero.
func behind(ctx context.Context, remote, base, head string) (int, error) {
	if !branchRe.MatchString(base) || !headSHARe.MatchString(head) {
		return 1, nil
	}
	b, err := gh(ctx, "api", fmt.Sprintf("repos/%s/compare/%s...%s", remote, base, head), "--jq", ".behind_by")
	if err != nil {
		return 0, err
	}
	k, err := strconv.Atoi(strings.TrimSpace(b))
	if err != nil || k < 0 {
		return 0, errors.New("could not tell whether the main branch moved")
	}
	return k, nil
}

// Approve posts the person's review. With their own login the pull request is theirs and nothing is ever posted: it only
// says whether a missing review stands in the way, and their yes is recorded by the caller. With no login chosen it refuses.
func (c *Client) Approve(ctx context.Context, remote string, n int, head, note string) error {
	choice, err := LoginChoice()
	if err != nil {
		return err
	}
	if choice == "" {
		return &core.GitHubAccessError{Why: chooseLogin}
	}
	pr, err := c.PR(ctx, remote, n)
	if err != nil {
		return err
	}
	if pr.Head != head {
		return core.ErrMoved
	}
	if err := sameLogin(ctx, choice, pr.Author); err != nil {
		return err
	}
	if choice != LoginApp {
		if err := ownReviewStands(ctx, remote, pr); err != nil {
			return err
		}
		return c.stopped(ctx)
	}
	// Who posts the review is the login in the person's gh folder, not whatever a token in the environment says.
	me, err := ownName(ctx)
	if err != nil {
		return err
	}
	if strings.EqualFold(me, pr.Author) {
		return errors.New(ownReview)
	}
	args := []string{"api", fmt.Sprintf("repos/%s/pulls/%d/reviews", remote, n),
		"-f", "commit_id=" + head, "-f", "event=APPROVE"}
	if note != "" {
		args = append(args, "-f", "body="+note)
	}
	if err := c.stopped(ctx); err != nil {
		return err
	}
	_, err = asPerson(ctx, choice, args...)
	return accessError(err, "")
}

func (c *Client) Merge(ctx context.Context, remote string, n int, head, subject string) error {
	pr, err := c.PR(ctx, remote, n)
	if err != nil {
		return err
	}
	if pr.Head != head {
		return core.ErrMoved
	}
	if pr.Behind > 0 {
		return core.ErrBehind
	}
	choice, err := LoginChoice()
	if err != nil {
		return err
	}
	if choice == "" { // nobody chose a login: never merge with one the person did not pick
		return &core.GitHubAccessError{Why: chooseLogin}
	}
	if err := sameLogin(ctx, choice, pr.Author); err != nil {
		return err
	}
	// Decided here and not left to GitHub: a repo admin's own login could get past the rule. With the App too, the merge now
	// always runs as the person, who may be an admin.
	if choice != LoginApp {
		if err := ownReviewStands(ctx, remote, pr); err != nil {
			return err
		}
	} else if err := appReviewStands(ctx, remote, pr); err != nil {
		return err
	}
	subject = strings.Join(strings.Fields(subject), " ")
	if subject == "" {
		subject = "Change by Hexaship"
	}
	// Read afresh right before merging: a check can turn red, or start, after the caller looked, and a repo may not require it.
	switch ci, err := ciState(ctx, remote, n, head); {
	case err != nil:
		return err
	case ci == core.CIFailed:
		return core.ErrChecksFailed
	case ci != core.CIPassed && ci != core.CINone: // a repo may ask for no checks; GitHub holds the ones it requires
		return core.ErrChecksPending
	}
	// Asked again as the very last thing: main may have moved while the rest was read, and --match-head-commit pins only the
	// pull request's side. GitHub offers no way to pin the base, so only the moment of this one call stays open.
	if k, err := behind(ctx, remote, pr.Base, head); err != nil {
		return err
	} else if k > 0 {
		return core.ErrBehind
	}
	if err := c.stopped(ctx); err != nil {
		return err
	}
	// Our own message: GitHub's default copies every commit's text to main, tool signatures included.
	_, err = asPerson(ctx, choice, "pr", "merge", strconv.Itoa(n), "-R", remote, "--squash", "--match-head-commit", head,
		"--subject", fmt.Sprintf("%s (#%d)", subject, n), "--body", "")
	if err != nil {
		var ge *ghError
		if errors.As(err, &ge) && movedText(ge.raw) {
			return core.ErrMoved
		}
		return accessError(err, "")
	}
	after, err := c.PR(ctx, remote, n)
	if err != nil {
		return err
	}
	if after.State != "MERGED" {
		return errors.New("GitHub accepted the merge but the pull request is not merged yet; check it on GitHub")
	}
	return nil
}

// What the person reads when a review stands between a pull request and main.
const (
	ownReview = "GitHub does not let you approve your own pull request; if the repo requires a review, another person must approve it, " +
		"or merge it yourself on GitHub; Hexaship never turns protection off"
	needsReview = "GitHub requires a review before this can merge: another person must approve it, or merge it yourself on GitHub. " +
		"Hexaship never turns protection off."
	unknownReview = "Hexaship could not tell whether %s needs a review before a merge, so it did not merge. " +
		"Merge it on GitHub after checking, or approve again here once GitHub answers. Hexaship never turns protection off."
)

// ownReviewStands refuses to go on with the person's own pull request unless someone else has approved it, or it is sure
// that the repo asks for no review.
func ownReviewStands(ctx context.Context, remote string, pr core.PR) error {
	if !reviewStands(ctx, remote, pr) {
		return errors.New(ownReview)
	}
	return nil
}

// reviewStands says whether a merge as the person is not held back by a review: GitHub shows the pull request approved, or
// shows no decision and the rules are known to ask for none. Not knowing counts as held back.
func reviewStands(ctx context.Context, remote string, pr core.PR) bool {
	switch pr.ReviewDecision {
	case "APPROVED": // GitHub never counts the author
		return true
	case "":
		if required, known := reviewRequired(ctx, remote, pr.Base); known && !required {
			return true
		}
	}
	return false
}

// appReviewStands is reviewStands for a merge with the App in use. It is there so that an admin's login cannot merge past the
// rule. GitHub shows branch protection to admins only, so when the rule cannot be read, someone who is surely not an admin
// goes on and GitHub itself holds them to it.
func appReviewStands(ctx context.Context, remote string, pr core.PR) error {
	switch pr.ReviewDecision {
	case "APPROVED":
		return nil
	case "":
		required, known := reviewRequired(ctx, remote, pr.Base)
		if required {
			break
		}
		if known {
			return nil
		}
		if admin, err := ownGH(ctx, "api", "repos/"+remote, "--jq", ".permissions.admin"); err == nil && admin == "false" {
			return nil
		}
		return fmt.Errorf(unknownReview, pr.Base)
	}
	return errors.New(needsReview)
}

func movedText(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "head branch was modified") || strings.Contains(l, "expected head sha")
}

func (c *Client) ClosePR(ctx context.Context, remote string, n int, note string) error {
	args := []string{"pr", "close", strconv.Itoa(n), "-R", remote}
	if note != "" {
		args = append(args, "--comment", note)
	}
	choice, err := personChoice()
	if err != nil {
		return err
	}
	_, err = asPerson(ctx, choice, args...)
	return err
}

// HeadBranch says which branch of which repo a pull request is made from.
func (c *Client) HeadBranch(ctx context.Context, remote string, n int) (string, string, error) {
	if !remoteRe.MatchString(remote) || n <= 0 {
		return "", "", errors.New("cannot read the pull request: bad repo or number")
	}
	out, err := gh(ctx, "pr", "view", strconv.Itoa(n), "-R", remote, "--json", "headRefName,headRepository,headRepositoryOwner,isCrossRepository")
	if err != nil {
		return "", "", err
	}
	var v struct {
		HeadRefName         string
		HeadRepository      *struct{ Name string }
		HeadRepositoryOwner struct{ Login string }
		IsCrossRepository   bool
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return "", "", errors.New("could not read the pull request from GitHub")
	}
	if v.HeadRepository == nil || v.IsCrossRepository || v.HeadRepositoryOwner.Login == "" {
		return v.HeadRefName, "", nil
	}
	return v.HeadRefName, v.HeadRepositoryOwner.Login + "/" + v.HeadRepository.Name, nil
}

func branchPath(remote, branch string) (string, error) {
	if !remoteRe.MatchString(remote) || !safeBranch(branch) {
		return "", errors.New("cannot reach the branch: bad repo or branch name")
	}
	return fmt.Sprintf("repos/%s/git/refs/heads/%s", remote, branch), nil
}

// BranchTip reads where a branch ends, with the login in asDir.
func (c *Client) BranchTip(ctx context.Context, remote, branch, asDir string) (string, bool, error) {
	path, err := branchPath(remote, branch)
	if err != nil || asDir == "" {
		return "", false, errors.New("cannot read the branch: bad repo, branch or login")
	}
	var ref struct{ Object struct{ SHA string } }
	switch err := ghAPI(ctx, asDir, "GET", strings.Replace(path, "/git/refs/", "/git/ref/", 1), nil, &ref); {
	case err == nil:
		return ref.Object.SHA, true, nil
	case notFound(err):
		return "", false, nil
	default:
		return "", false, err
	}
}

// DeleteBranch deletes one branch, with the login in asDir. It never touches anything else.
func (c *Client) DeleteBranch(ctx context.Context, remote, branch, asDir string) error {
	path, err := branchPath(remote, branch)
	if err != nil || asDir == "" {
		return errors.New("cannot delete the branch: bad repo, branch or login")
	}
	return ghAPI(ctx, asDir, "DELETE", path, nil, nil)
}

// PlainError turns common gh and GitHub failures into one plain sentence.
func PlainError(text string) string {
	l := strings.ToLower(text)
	has := func(s ...string) bool {
		for _, x := range s {
			if strings.Contains(l, x) {
				return true
			}
		}
		return false
	}
	switch {
	case has("workflow") && has("without `workflows` permission", "without workflows permission", "refusing to allow a github app to create or update workflow"):
		return "GitHub does not let Hexaship change files under .github/workflows; give the Hexaship App the Workflows permission, or make that change yourself."
	case movedText(text):
		return core.ErrMoved.Error() + "."
	case has("approve your own pull request", "can not approve your own"):
		return ownReview + "."
	case has("approving review is required", "approving reviews are required", "review is required", "review required", "waiting on code owner review"):
		return needsReview
	case has("base branch policy prohibits", "required status check", "protected branch", "is not mergeable"):
		return "GitHub rules still block this merge; it needs the required approval or passing checks first."
	case has("gh auth login", "not logged in", "bad credentials", "http 401"):
		return "GitHub says you are not signed in; run `gh auth login`."
	case has("rate limit"):
		return "GitHub says too many requests were made; wait a few minutes and try again."
	case has("could not resolve to", "http 404", "not found"):
		return "GitHub could not find that repo, pull request or issue, or you cannot see it."
	case has("executable file not found", "gh: command not found"):
		return "The GitHub command `gh` is not installed."
	}
	text, _ = scrub.With(text, "[hidden]")
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 200 {
				line = line[:200]
			}
			return line
		}
	}
	return "GitHub reported an error."
}

// sameLogin refuses when the pull request was not opened by the login now chosen: a switch while the job waited must not
// let another identity approve or merge it, which could satisfy a review the person's own pull request needs.
func sameLogin(ctx context.Context, choice, author string) error {
	ok, err := opened(ctx, choice, author)
	if err != nil {
		return err
	}
	if !ok {
		return &core.GitHubAccessError{Why: "this pull request was opened with the other GitHub login; switch back with `hexaship init --github own` or `--github app`, or reject the job"}
	}
	return nil
}
