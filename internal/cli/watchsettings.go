package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// The settings of the watch after a merge: how long it lasts, and each repo's health URL. Both are in config.json, which no
// change can reach.

// mergeWatchSetting shows or changes watch.minutes.
func (a *App) mergeWatchSetting(jsonOut bool) (int, error) {
	const how = "Write: hexaship settings merge-watch [<minutes>|off]."
	switch len(a.pos) {
	case 0:
		m := core.ReadSettings().WatchMinutes()
		if jsonOut {
			a.printJSON(map[string]any{"watch": map[string]any{"minutes": m}})
			return 0, nil
		}
		if m == 0 {
			fmt.Fprintln(a.Out, "A merge is not watched. To watch it again: hexaship settings merge-watch 30.")
			return 0, nil
		}
		fmt.Fprintf(a.Out, "After a merge Hexaship made, main's CI, deploys and health are watched for %d minutes. To change it: hexaship settings merge-watch <minutes>, or off.\n", m)
		return 0, nil
	case 1:
	default:
		return 2, usageError(how)
	}
	m, err := strconv.Atoi(a.pos[0])
	if a.pos[0] == "off" {
		m, err = 0, nil
	}
	if err != nil {
		return 2, usageError(how)
	}
	if err := core.SaveSettings(map[string]int{"watch.minutes": m}, nil); err != nil {
		return 1, fmt.Errorf("Not saved: %v.", err)
	}
	msg := fmt.Sprintf("Saved: a merge is watched for %d minutes, from the next one.", m)
	if m == 0 {
		msg = "Saved: a merge is not watched, from the next one."
	}
	return a.done(jsonOut, "", msg, "hexaship settings health-url")
}

// healthSetting shows or changes the health URL of a repo: the address asked, with one plain GET and no credentials, while
// a merge is watched.
func (a *App) healthSetting(ctx context.Context, jsonOut bool) (int, error) {
	const how = "Write: hexaship settings health-url, hexaship settings health-url <owner/repo>, hexaship settings health-url [<owner/repo>] <url>, or hexaship settings health-url [<owner/repo>] off."
	pos := a.pos
	isURL := func(s string) bool { return s == "off" || strings.Contains(s, "://") }
	var repo, value string
	switch {
	case len(pos) == 0:
	case len(pos) == 1 && isURL(pos[0]):
		value = pos[0]
	case len(pos) == 1:
		repo = pos[0]
	case len(pos) == 2 && isURL(pos[1]):
		repo, value = pos[0], pos[1]
	default:
		return 2, usageError(how)
	}
	s := core.ReadSettings()
	if value == "" { // show
		if repo != "" {
			if !core.GoodRepoName(repo) {
				return 2, usageError("Name the repo as owner/repo.")
			}
			return a.showHealth(jsonOut, map[string]string{repo: s.HealthURL(repo)})
		}
		return a.showHealth(jsonOut, s.Watch.Health)
	}
	if a.agentInside() {
		return 1, errors.New("This is for a person: the health URL is an address Hexaship asks after every merge. This command is running inside a Hexaship agent, so it was refused.")
	}
	if repo == "" {
		var err error
		if repo, err = a.hostsRepo(ctx, ""); err != nil {
			return 2, usageError("Say which repo: hexaship settings health-url <owner/repo> <url>.")
		}
	}
	if value == "off" {
		value = ""
	}
	if err := core.SaveHealthURL(repo, value); err != nil {
		return 1, fmt.Errorf("Not saved: %v.", err)
	}
	if value == "" {
		return a.done(jsonOut, "", fmt.Sprintf("Saved: %s has no health URL, so only CI and deploys are watched after a merge.", repo), "hexaship settings health-url")
	}
	return a.done(jsonOut, "", fmt.Sprintf("Saved: after a merge in %s, %s is asked every 30 seconds with a plain GET, no cookies or credentials, and the answer's body is never kept. Two failed answers in a row go to your inbox.", repo, value), "hexaship settings health-url")
}

func (a *App) showHealth(jsonOut bool, urls map[string]string) (int, error) {
	if jsonOut {
		a.printJSON(map[string]any{"watch": map[string]any{"health": urls}})
		return 0, nil
	}
	repos := make([]string, 0, len(urls))
	for r := range urls {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	if len(repos) == 0 {
		fmt.Fprintln(a.Out, "No repo has a health URL, so after a merge only CI and deploys are watched. Set one: hexaship settings health-url <owner/repo> <url>.")
		return 0, nil
	}
	for _, r := range repos {
		if urls[r] == "" {
			fmt.Fprintf(a.Out, "%s has no health URL, so only CI and deploys are watched after a merge.\n", r)
			continue
		}
		fmt.Fprintf(a.Out, "%s  %s\n", r, urls[r])
	}
	return 0, nil
}
