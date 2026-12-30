package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// shortName is a repo name typed without its owner, like widget.
var shortName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ghTimeout keeps a missing, slow or signed-out gh from holding setup.
const ghTimeout = 10 * time.Second

// maxDetected is how many checkouts setup offers as a numbered list.
const maxDetected = 15

type detected struct{ top, repo string }

// detectRepos lists the GitHub checkouts among the folders directly inside the current folder and ~/code, sorted and without
// repeats, the first maxDetected of them: the numbered list setup offers.
func (a *App) detectRepos(ctx context.Context) []detected {
	all := a.allRepos(ctx)
	if len(all) > maxDetected {
		all = all[:maxDetected]
	}
	return all
}

// allRepos is every checkout detectRepos would offer, with no limit.
func (a *App) allRepos(ctx context.Context) []detected {
	roots := []string{a.Cwd}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, "code"))
	}
	var all []detected
	seen := map[string]bool{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			top, repo, ok := checkoutAt(ctx, filepath.Join(root, e.Name()))
			if !ok || seen[top] {
				continue
			}
			seen[top] = true
			all = append(all, detected{top, repo})
		}
	}
	slices.SortFunc(all, func(x, y detected) int {
		if c := strings.Compare(strings.ToLower(x.repo), strings.ToLower(y.repo)); c != 0 {
			return c
		}
		return strings.Compare(x.top, y.top)
	})
	return all
}

// namedIn is the path of the folder in root called name, spelled any way if there is no exact one.
func namedIn(root, name string) string {
	exact := filepath.Join(root, name)
	if _, err := os.Stat(exact); err == nil {
		return exact
	}
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if strings.EqualFold(e.Name(), name) {
				return filepath.Join(root, e.Name())
			}
		}
	}
	return exact
}

// checkoutAt is originOf for a folder that is itself the top of a checkout, not one inside another.
func checkoutAt(ctx context.Context, dir string) (top, repo string, ok bool) {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", "", false
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return "", "", false
	}
	return originOf(ctx, dir)
}

// shortCheckout finds the repo a short name stands for: a checkout of that name here, one in ~/code, then your own repos on
// GitHub. One match is used, cloning it into ~/code when it is not on this computer; several are listed and asked about.
func (a *App) shortCheckout(ctx context.Context, home, name string) (top, repo string, err error) {
	for _, root := range []string{a.Cwd, filepath.Join(home, "code")} {
		if top, repo, ok := checkoutAt(ctx, namedIn(root, name)); ok {
			return a.whichFolder(ctx, top, repo)
		}
	}
	// A folder here of that name that is no checkout is what was meant: say so rather than clone a repo of the same name.
	if p := filepath.Join(a.Cwd, name); isDir(p) {
		return "", "", fmt.Errorf("%s is not the top of a git checkout whose origin is on github.com. Give owner/name for a repo "+
			"called %s.", p, name)
	}
	matches, asked := ghRepos(ctx, name)
	switch {
	case len(matches) == 0 && !asked:
		return "", "", fmt.Errorf("There is no checkout called %s here or in ~/code, and gh could not list your GitHub repos "+
			"(is it installed and signed in?). Give the folder of your checkout, or owner/name.", name)
	case len(matches) == 0:
		return "", "", fmt.Errorf("There is no checkout called %s here or in ~/code, and no repo named %s in your GitHub repos. "+
			"Give the folder of your checkout, or owner/name.", name, name)
	case len(matches) == 1:
		return a.checkout(ctx, matches[0])
	}
	fmt.Fprintf(a.Out, "More than one repo is named %s:\n", name)
	i, err := a.pickOne(ctx, matches)
	if err != nil {
		return "", "", err
	}
	if i < 0 {
		return "", "", fmt.Errorf("No choice was made for %s. Give owner/name.", name)
	}
	return a.checkout(ctx, matches[i])
}

// whichFolder asks which checkout to use when other folders here or in ~/code hold the same repo as top (~/code/widget and
// ~/code/widget-live, say): taking the first without a word could set up the wrong copy.
func (a *App) whichFolder(ctx context.Context, top, repo string) (string, string, error) {
	tops := []string{top}
	for _, d := range a.allRepos(ctx) { // not the first 15 only: a second copy may sort past them
		if strings.EqualFold(d.repo, repo) && !slices.Contains(tops, d.top) {
			tops = append(tops, d.top)
		}
	}
	if len(tops) == 1 {
		return top, repo, nil
	}
	fmt.Fprintf(a.Out, "More than one folder holds %s:\n", repo)
	i, err := a.pickOne(ctx, tops)
	if err != nil {
		return "", "", err
	}
	if i < 0 {
		return "", "", fmt.Errorf("No folder was chosen for %s. Give the folder of the checkout to use.", repo)
	}
	return tops[i], repo, nil
}

// pickOne lists choices by number and asks for one, three times at most; -1 when none was given.
func (a *App) pickOne(ctx context.Context, choices []string) (int, error) {
	for i, c := range choices {
		fmt.Fprintf(a.Out, "  %d  %s\n", i+1, c)
	}
	for range 3 {
		answer, err := a.ask(ctx, "Which one? Type its number: ")
		if err != nil {
			return -1, err
		}
		answer = strings.TrimSpace(answer)
		for i, c := range choices {
			if answer == fmt.Sprint(i+1) || strings.EqualFold(answer, c) {
				return i, nil
			}
		}
		a.marked(amber, fmt.Sprintf("Type a number from 1 to %d.", len(choices)))
	}
	return -1, nil
}

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// ghRepos is owner/name of the person's own repos called name: from their repo list, else their own login with that name.
// Any gh failure, or gh being absent or signed out, means no matches; asked says whether gh answered at all.
func ghRepos(ctx context.Context, name string) (found []string, asked bool) {
	var list []struct {
		NameWithOwner string `json:"nameWithOwner"`
	}
	if out, err := ghOutput(ctx, "repo", "list", "--json", "nameWithOwner", "--limit", "200"); err == nil && json.Unmarshal(out, &list) == nil {
		asked = true
		for _, r := range list {
			if _, n, ok := strings.Cut(r.NameWithOwner, "/"); ok && strings.EqualFold(n, name) && !slices.Contains(found, r.NameWithOwner) {
				found = append(found, r.NameWithOwner)
			}
		}
		if len(found) > 0 {
			return found, true
		}
	}
	login, err := ghOutput(ctx, "api", "user", "--jq", ".login")
	if l := strings.TrimSpace(string(login)); err != nil || !shortName.MatchString(l) {
		return nil, asked
	} else {
		login = []byte(l)
	}
	full, err := ghOutput(ctx, "api", "repos/"+string(login)+"/"+name, "--jq", ".full_name")
	if f := strings.TrimSpace(string(full)); err == nil && repoName.MatchString(f) {
		return []string{f}, true
	}
	return nil, true // gh knows the login, so a missing repo is an answer
}

func ghOutput(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ghTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, "gh", args...)
	c.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	c.WaitDelay = time.Second // a child that keeps the pipe open must not outlive the timeout
	return c.Output()
}
