package github

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"
)

// MergedPR is one merged pull request and the checks GitHub reported on it.
type MergedPR struct {
	Number         int
	Checks, Failed []string // the names of all of them, and of those that finished without succeeding
}

// merged is one of them as gh gives it.
type merged struct {
	Number            int
	MergedAt          time.Time
	StatusCheckRollup []check
}

// mergedLooked is how many merged pull requests are read to find the ones merged last: gh lists by when they were opened.
const mergedLooked = 30

// MergedChecks reads the checks on the n pull requests into branch that were merged last, looked for among the newest
// mergedLooked by opening.
func (c *Client) MergedChecks(ctx context.Context, remote, branch string, n int) ([]MergedPR, error) {
	if err := checkRepo(remote); err != nil {
		return nil, err
	}
	if !branchRe.MatchString(branch) {
		return nil, errors.New("unusual branch name")
	}
	out, err := gh(ctx, "pr", "list", "-R", remote, "--state", "merged", "--base="+branch, "--limit", strconv.Itoa(mergedLooked),
		"--json", "number,mergedAt,statusCheckRollup")
	if err != nil {
		return nil, err
	}
	var v []merged
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return nil, errors.New("could not read the merged pull requests from GitHub")
	}
	slices.SortStableFunc(v, func(a, b merged) int { return b.MergedAt.Compare(a.MergedAt) })
	prs := make([]MergedPR, 0, n)
	for _, p := range v[:min(n, len(v))] {
		m := MergedPR{Number: p.Number}
		for _, x := range p.StatusCheckRollup {
			name := x.Name
			if name == "" {
				name = x.Context
			}
			if name == "" {
				name = "a check with no name"
			}
			m.Checks = append(m.Checks, name)
			if checksFailed([]check{x}) {
				m.Failed = append(m.Failed, name)
			}
		}
		prs = append(prs, m)
	}
	return prs, nil
}
