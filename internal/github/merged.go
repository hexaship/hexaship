package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// maxMergedPages bounds how far back the closed pull requests are read.
const maxMergedPages = 30

// MergedSince lists the pull requests merged at or after since, into any branch, newest change first; it stops once it has
// more than max. It reads the closed pull requests by when they last changed: one merged since then changed since then too,
// so the reading ends at the first that did not. It only reads.
func (c *Client) MergedSince(ctx context.Context, remote string, since time.Time, max int) ([]core.MergedPull, error) {
	if err := checkRepo(remote); err != nil {
		return nil, err
	}
	bad := errors.New("could not read the merged pull requests from GitHub")
	var found []core.MergedPull
	seen := map[int]bool{}
	for page := 1; page <= maxMergedPages; page++ {
		out, err := gh(ctx, "api", fmt.Sprintf("repos/%s/pulls?state=closed&sort=updated&direction=desc&per_page=100&page=%d", remote, page),
			"--jq", `.[] | {number,title:(.title // ""),body:(.body // ""),base:.base.ref,head:(.head.ref // ""),commit:(.merge_commit_sha // ""),url:.html_url,updated_at,merged_at} | @json`)
		if err != nil {
			return nil, err
		}
		read, older := 0, false
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line == "" {
				continue
			}
			var p struct {
				Number                               int
				Title, Body, Base, Head, Commit, URL string
				Updated                              time.Time  `json:"updated_at"`
				Merged                               *time.Time `json:"merged_at"`
			}
			if err := json.Unmarshal([]byte(line), &p); err != nil || p.Number == 0 || p.Updated.IsZero() {
				return nil, bad
			}
			read++
			older = p.Updated.Before(since)
			if p.Merged == nil || p.Merged.Before(since) || seen[p.Number] {
				continue
			}
			if p.Commit != "" && (len(p.Commit) < 40 || !headSHARe.MatchString(p.Commit)) {
				return nil, bad
			}
			seen[p.Number] = true
			found = append(found, core.MergedPull{Number: p.Number, Title: p.Title, Body: p.Body, Base: p.Base, Head: p.Head, Commit: p.Commit, URL: p.URL, MergedAt: *p.Merged})
		}
		if older || read < 100 || len(found) > max {
			return found, nil
		}
	}
	return nil, errors.New("too many pull requests changed since then to list them all; choose a later date")
}

// PRCommits lists the commits of a pull request as they were on its branch. GitHub gives at most 250. It only reads.
func (c *Client) PRCommits(ctx context.Context, remote string, n int) ([]string, error) {
	if err := checkRepo(remote); err != nil {
		return nil, err
	}
	out, err := gh(ctx, "api", "--paginate", fmt.Sprintf("repos/%s/pulls/%d/commits?per_page=100", remote, n), "--jq", `.[] | .sha`)
	if err != nil {
		return nil, err
	}
	shas := strings.Fields(out)
	for _, s := range shas {
		if len(s) < 40 || !headSHARe.MatchString(s) {
			return nil, errors.New("could not read the pull request's commits from GitHub")
		}
	}
	return shas, nil
}

// PRFiles lists every file a pull request changes, with the old name of a renamed one. It only reads.
func (c *Client) PRFiles(ctx context.Context, remote string, n int) ([]string, error) {
	if err := checkRepo(remote); err != nil {
		return nil, err
	}
	out, err := gh(ctx, "api", "--paginate", fmt.Sprintf("repos/%s/pulls/%d/files?per_page=100", remote, n),
		"--jq", `.[] | .filename, (.previous_filename // empty)`)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, l := range strings.Split(out, "\n") {
		if l != "" {
			files = append(files, l)
		}
	}
	return files, nil
}
