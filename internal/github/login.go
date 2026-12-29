package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// Which GitHub login Hexaship writes with: the Hexaship App's, or the person's own gh login.
const (
	LoginApp = "app"
	LoginOwn = "own"
)

// configPath is the machine's settings file, shared with other settings. It is in Home, so no repo can change it.
func configPath() string { return filepath.Join(core.Home(), "config.json") }

// readSettings gives every top-level key of the settings file as it is; none when there is no file.
func readSettings() (map[string]json.RawMessage, error) {
	all := map[string]json.RawMessage{}
	b, err := os.ReadFile(configPath())
	if errors.Is(err, os.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not read %s", configPath())
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("%s is not a JSON object; fix it", configPath())
	}
	if all == nil {
		all = map[string]json.RawMessage{}
	}
	return all, nil
}

// githubSettings is the "github" object of the settings, with every key it holds.
func githubSettings(all map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	g := map[string]json.RawMessage{}
	if raw, ok := all["github"]; ok {
		if err := json.Unmarshal(raw, &g); err != nil {
			return nil, fmt.Errorf("\"github\" in %s is not a JSON object; fix it", configPath())
		}
	}
	if g == nil {
		g = map[string]json.RawMessage{}
	}
	return g, nil
}

// chooseLogin is what the person reads when neither login was ever picked.
const chooseLogin = "choose how Hexaship signs in to GitHub: run `hexaship init --github own` or `hexaship init --github app`"

// LoginChoice is the login in use: what the settings say, else the App when one is saved in Home. Empty means the person
// has not chosen, and Hexaship writes nothing: their own login is never taken without being asked for. A setting that cannot be read is an error, never a quiet change of who Hexaship writes as.
func LoginChoice() (string, error) {
	all, err := readSettings()
	if err != nil {
		return "", err
	}
	g, err := githubSettings(all)
	if err != nil {
		return "", err
	}
	raw, ok := g["login"]
	if !ok {
		if _, err := os.Lstat(envPath()); err == nil {
			return LoginApp, nil
		}
		return "", nil
	}
	var v string
	if json.Unmarshal(raw, &v) != nil || v != LoginApp && v != LoginOwn {
		return "", fmt.Errorf("github.login in %s must be \"app\" or \"own\"", configPath())
	}
	return v, nil
}

// SaveLoginChoice writes github.login and keeps every other setting.
func SaveLoginChoice(choice string) error {
	if choice != LoginApp && choice != LoginOwn {
		return errors.New("the GitHub login must be app or own")
	}
	release, err := core.LockSettings()
	if err != nil {
		return err
	}
	defer release()
	all, err := readSettings()
	if err != nil {
		return err
	}
	g, err := githubSettings(all)
	if err != nil {
		return err
	}
	g["login"], _ = json.Marshal(choice)
	all["github"], _ = json.Marshal(g)
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return errors.New("could not write the settings")
	}
	return writePrivate(configPath(), string(b)+"\n")
}

// HasApp says whether a usable GitHub App is saved in Home.
func (c *Client) HasApp() bool {
	_, err := loadApp(envPath())
	return err == nil
}

// InstallURL is where to install the saved App, or empty when there is none.
func (c *Client) InstallURL() string {
	a, err := loadApp(envPath())
	if err != nil {
		return ""
	}
	return installURL(a.Slug)
}

// AppName is the saved App's name on GitHub, or empty when there is none.
func (c *Client) AppName() string {
	a, err := loadApp(envPath())
	if err != nil {
		return ""
	}
	return a.Slug
}

// Login returns the gh config folder that host-side git and gh write to the repo with. It is never put in a box.
func (c *Client) Login(ctx context.Context, remote string) (string, error) {
	choice, err := LoginChoice()
	if err != nil {
		return "", err
	}
	switch choice {
	case LoginApp:
		return c.appLogin(ctx, remote)
	case "":
		return "", &core.GitHubAccessError{Why: chooseLogin}
	}
	if err := c.CheckOwn(ctx, remote); err != nil {
		return "", err
	}
	return core.GHConfigDir(), nil
}

// Opened says whether author, as gh names a pull request's author, is who Hexaship opens pull requests as here.
func (c *Client) Opened(ctx context.Context, _, author string) (bool, error) {
	choice, err := LoginChoice()
	if err != nil {
		return false, err
	}
	return opened(ctx, choice, author)
}

// opened says whether author is the login choice writes as; Approve and Merge pass the choice they read, so one call sees one login.
func opened(ctx context.Context, choice, author string) (bool, error) {
	switch choice {
	case LoginApp:
		return strings.HasPrefix(author, "app/"), nil // how gh names an App
	case "":
		return false, &core.GitHubAccessError{Why: chooseLogin}
	}
	me, err := ownName(ctx)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(me, author), nil
}

// ownGH runs gh exactly as the host-side writes do: the person's gh folder, and no token from the environment.
func ownGH(ctx context.Context, args ...string) (string, error) {
	dir := core.GHConfigDir()
	if dir == "" {
		return "", &core.GitHubAccessError{Why: "could not find your gh settings folder; set GH_CONFIG_DIR"}
	}
	out, err := ghAs(ctx, dir, nil, args...)
	return strings.TrimSpace(out), err
}

// SignIn checks the person's gh sign-in with one call, made the way every write is: from their gh folder with no token from
// the environment, with the App or their own login alike. A token in the environment is never used for what Hexaship writes,
// so it cannot make this check pass.
func SignIn(ctx context.Context) error {
	choice, err := LoginChoice()
	if err != nil {
		return err
	}
	if _, err := ownName(ctx); err != nil {
		var ge *ghError
		if choice == LoginApp && errors.As(err, &ge) && strings.Contains(strings.ToLower(ge.raw), "resource not accessible by integration") {
			return &core.GitHubAccessError{Why: "the login in your gh folder is an app's own token, not your sign-in; " +
				"run `gh auth login` with your own account"}
		}
		return err
	}
	return nil
}

// accessError turns a gh failure that only the person can mend into what to do. Other failures stay as they are.
func accessError(err error, remote string) error {
	var ge *ghError
	if !errors.As(err, &ge) {
		return err
	}
	l := strings.ToLower(ge.raw)
	switch {
	case strings.Contains(l, "executable file not found"):
		return &core.GitHubAccessError{Why: "the GitHub command `gh` is not installed; install it from https://cli.github.com, then run `gh auth login`"}
	case strings.Contains(l, "gh auth login"), strings.Contains(l, "not logged in"), strings.Contains(l, "bad credentials"), strings.Contains(l, "http 401"):
		return &core.GitHubAccessError{Why: "you are not signed in with gh on this computer (a GH_TOKEN in the environment is not used); run `gh auth login`"}
	case remote != "" && strings.Contains(l, "http 404"):
		return &core.GitHubAccessError{Why: "your GitHub login cannot see " + remote + "; ask for access, or run `gh auth login` with an account that has it"}
	}
	return err
}

func ownName(ctx context.Context) (string, error) {
	me, err := ownGH(ctx, "api", "user", "--jq", ".login")
	if err != nil {
		return "", accessError(err, "")
	}
	if !loginNameRe.MatchString(me) {
		return "", errors.New("could not read your login from GitHub")
	}
	return me, nil
}

// OwnToken is the person's own gh sign-in, for a program that only reads GitHub with it. It is never printed or saved.
func (c *Client) OwnToken(ctx context.Context) (string, error) {
	t, err := ownGH(ctx, "auth", "token", "--hostname", "github.com")
	if err != nil {
		return "", accessError(err, "")
	}
	return t, nil
}

func cannotPush(me, remote string) error {
	return &core.GitHubAccessError{Why: "your GitHub login " + me + " cannot push to " + remote +
		"; ask for write access, or run `gh auth login` with an account that has it"}
}

// CheckOwn says, in plain words, why the person's own login cannot be used for remote.
func (c *Client) CheckOwn(ctx context.Context, remote string) error {
	if !remoteRe.MatchString(remote) {
		return errors.New("that is not a GitHub repo name")
	}
	me, err := ownName(ctx)
	if err != nil {
		return err
	}
	push, err := ownGH(ctx, "api", "repos/"+remote, "--jq", ".permissions.push")
	if err != nil {
		return accessError(err, remote)
	}
	if push != "true" {
		return cannotPush(me, remote)
	}
	return nil
}

// ownStatus says what the person's own login can do in remote.
func (c *Client) ownStatus(ctx context.Context, remote string) (Status, error) {
	st := Status{Login: LoginOwn}
	stop := func(err error) (Status, error) {
		var ge *core.GitHubAccessError
		if errors.As(err, &ge) {
			st.Message = "Your own login is in use, but " + ge.Why + "."
			return st, nil
		}
		return st, err
	}
	me, err := ownName(ctx)
	if err != nil {
		return stop(err)
	}
	out, err := ownGH(ctx, "api", "repos/"+remote, "--jq", "[.permissions.push, .default_branch] | @tsv")
	if err != nil {
		return stop(accessError(err, remote))
	}
	push, branch, _ := strings.Cut(out, "\t")
	if push != "true" {
		return stop(cannotPush(me, remote))
	}
	st.Ready = true
	st.Message = "Your own login " + me + " is in use: it can push to " + remote + ". "
	switch required, known := reviewRequired(ctx, remote, branch); {
	case required:
		st.Message += branch + " requires a review, so your own pull requests need another reviewer."
	case known:
		st.Message += branch + " does not require a review."
	default:
		st.Message += "Could not tell whether " + branch + " requires a review; if it does, your own pull requests need another reviewer."
	}
	return st, nil
}

// ReviewRequired says whether branch asks for a review before a merge. known is false when GitHub would not show enough to
// say that none is required.
func (c *Client) ReviewRequired(ctx context.Context, remote, branch string) (required, known bool) {
	if !remoteRe.MatchString(remote) {
		return false, false
	}
	return reviewRequired(ctx, remote, branch)
}

// reviewRules counts what a review rule asks for. Rulesets and branch protection name the fields differently.
type reviewRules struct {
	Count      int  `json:"required_approving_review_count"`
	CodeOwner  bool `json:"require_code_owner_review"`
	CodeOwners bool `json:"require_code_owner_reviews"`
	LastPush   bool `json:"require_last_push_approval"`
}

func (r reviewRules) any() bool { return r.Count > 0 || r.CodeOwner || r.CodeOwners || r.LastPush }

// reviewRequired reads the rulesets and the branch protection of branch. known is false when GitHub would not show enough to
// say that no review is required: branch protection is only shown to admins.
func reviewRequired(ctx context.Context, remote, branch string) (required, known bool) {
	if !branchRe.MatchString(branch) {
		return false, false
	}
	rulesKnown := false
	if out, err := ownGH(ctx, "api", "repos/"+remote+"/rules/branches/"+url.PathEscape(branch)); err == nil {
		var rules []struct {
			Type       string      `json:"type"`
			Parameters reviewRules `json:"parameters"`
		}
		if json.Unmarshal([]byte(out), &rules) == nil {
			rulesKnown = true
			for _, r := range rules {
				if r.Type == "pull_request" && r.Parameters.any() {
					return true, true
				}
			}
		}
	}
	path := "repos/" + remote + "/branches/" + url.PathEscape(branch)
	out, err := ownGH(ctx, "api", path+"/protection")
	if err != nil {
		var ge *ghError
		if errors.As(err, &ge) && strings.Contains(strings.ToLower(ge.raw), "branch not protected") {
			return false, rulesKnown
		}
		// GitHub only shows the protection to admins; anyone who can push may ask whether there is any.
		protected, perr := ownGH(ctx, "api", path, "--jq", ".protected")
		return false, perr == nil && protected == "false" && rulesKnown
	}
	var p struct {
		Reviews *reviewRules `json:"required_pull_request_reviews"`
	}
	if json.Unmarshal([]byte(out), &p) != nil {
		return false, false
	}
	if p.Reviews != nil && p.Reviews.any() {
		return true, true
	}
	return false, rulesKnown
}
