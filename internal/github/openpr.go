package github

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var prURLRe = regexp.MustCompile(`/pull/([0-9]+)$`)

// OpenPR returns the open pull request from branch in remote, opening one into base with Hexaship's own login when there is
// none. An existing one is left as it is: the caller writes its description.
func (c *Client) OpenPR(ctx context.Context, remote, branch, base, title, body, asDir string) (int, string, error) {
	if !remoteRe.MatchString(remote) || !branchRe.MatchString(branch) || !branchRe.MatchString(base) || strings.HasPrefix(branch, "-") || asDir == "" {
		return 0, "", errors.New("cannot open the pull request: bad repo, branch or login")
	}
	out, err := ghAs(ctx, asDir, nil, "pr", "list", "-R", remote, "--head", branch, "--base", base, "--state", "open", "--json", "number,url,isCrossRepository")
	if err != nil {
		return 0, "", err
	}
	var open []struct {
		Number int
		URL    string
		Fork   bool `json:"isCrossRepository"`
	}
	if err := json.Unmarshal([]byte(out), &open); err != nil {
		return 0, "", errors.New("GitHub answered in a way Hexaship could not read")
	}
	for _, p := range open {
		if !p.Fork { // a fork's branch of the same name is someone else's
			return p.Number, p.URL, nil
		}
	}
	out, err = ghAs(ctx, asDir, []byte(body), "pr", "create", "-R", remote, "--head", branch, "--base", base, "--title", title, "--body-file", "-")
	if err != nil {
		return 0, "", err
	}
	url := strings.TrimSpace(out)
	if i := strings.LastIndexByte(url, '\n'); i >= 0 {
		url = url[i+1:]
	}
	m := prURLRe.FindStringSubmatch(url)
	if m == nil {
		return 0, "", errors.New("GitHub did not say which pull request it opened")
	}
	n, err := strconv.Atoi(m[1])
	return n, url, err
}
