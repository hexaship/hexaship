package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/scrub"
)

// MergeCommit is the commit pull request n made on its base branch when it merged.
func (c *Client) MergeCommit(ctx context.Context, remote string, n int) (string, error) {
	if !remoteRe.MatchString(remote) || n <= 0 {
		return "", errors.New("cannot read the pull request: bad repo or number")
	}
	out, err := gh(ctx, "pr", "view", strconv.Itoa(n), "-R", remote, "--json", "mergeCommit")
	if err != nil {
		return "", err
	}
	var v struct {
		MergeCommit struct{ Oid string }
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return "", errors.New("could not read the merge commit from GitHub")
	}
	sha := strings.ToLower(v.MergeCommit.Oid)
	if !shaRe.MatchString(sha) {
		return "", errors.New("GitHub did not say which commit the merge made")
	}
	return sha, nil
}

// CommitState reads, and only reads (GET through `gh api`), where everything GitHub runs for commit sha stands.
func (c *Client) CommitState(ctx context.Context, remote, sha string) ([]core.Seen, error) {
	if !remoteRe.MatchString(remote) || !shaRe.MatchString(sha) {
		return nil, errors.New("cannot read the commit: bad repo or version")
	}
	base := "repos/" + remote
	var out []found
	failed := 0
	// A source GitHub will not show (a login without the right to read deployments, say) is not green: it comes back as
	// unread, and only reading nothing at all is an error.
	for _, src := range []struct {
		name string
		read func(context.Context, string, string) ([]found, error)
	}{{"workflow runs", workflowRuns}, {"check runs", checkRuns}, {"deployments", deployments}, {"commit statuses", commitStatuses}} {
		seen, err := src.read(ctx, base, sha)
		if err != nil {
			failed++
			out = append(out, found{Seen: core.Seen{Kind: unreadKind[src.name], Name: src.name, State: core.SeenUnread, Detail: shorten(err.Error(), 100)}})
			continue
		}
		out = append(out, seen...)
	}
	if failed == 4 {
		return nil, errors.New(out[0].Detail)
	}
	// Check runs of a GitHub Actions workflow are the workflow's own jobs: the workflow run says it once, by its own name.
	return nameTwins(dropSuiteChecks(out)), nil
}

var unreadKind = map[string]string{"workflow runs": core.SeenWorkflow, "check runs": core.SeenCheck, "deployments": core.SeenDeployment, "commit statuses": core.SeenStatus}

// pages decodes what `gh api --paginate` printed: one JSON value per page, one after the other.
func pages[T any](out string) ([]T, error) {
	var all []T
	dec := json.NewDecoder(strings.NewReader(out))
	for dec.More() {
		var p T
		if err := dec.Decode(&p); err != nil {
			return nil, errors.New("could not read GitHub's answer")
		}
		all = append(all, p)
	}
	return all, nil
}

// found is a Seen with the check suite it came from, when it came from one: only dropSuiteChecks reads the suite.
type found struct {
	core.Seen
	suite int64
}

func checkRuns(ctx context.Context, base, sha string) ([]found, error) {
	out, err := gh(ctx, "api", "--paginate", base+"/commits/"+sha+"/check-runs?per_page=100")
	if err != nil {
		return nil, err
	}
	ps, err := pages[struct {
		Runs []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			URL        string `json:"html_url"`
			Suite      struct {
				ID int64 `json:"id"`
			} `json:"check_suite"`
		} `json:"check_runs"`
	}](out)
	if err != nil {
		return nil, err
	}
	var seen []found
	for _, p := range ps {
		for _, r := range p.Runs {
			seen = append(seen, found{core.Seen{Kind: core.SeenCheck, Name: clean(r.Name), State: concluded(r.Status, r.Conclusion), Link: link(r.URL),
				Detail: detailOf(r.Status, r.Conclusion)}, r.Suite.ID})
		}
	}
	return seen, nil
}

func workflowRuns(ctx context.Context, base, sha string) ([]found, error) {
	out, err := gh(ctx, "api", "--paginate", base+"/actions/runs?per_page=100&head_sha="+sha)
	if err != nil {
		return nil, err
	}
	ps, err := pages[struct {
		Runs []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			URL        string `json:"html_url"`
			SuiteID    int64  `json:"check_suite_id"`
		} `json:"workflow_runs"`
	}](out)
	if err != nil {
		return nil, err
	}
	var seen []found
	for _, p := range ps {
		for _, r := range p.Runs {
			seen = append(seen, found{core.Seen{Kind: core.SeenWorkflow, Name: clean(r.Name), State: concluded(r.Status, r.Conclusion), Link: link(r.URL),
				Detail: detailOf(r.Status, r.Conclusion)}, r.SuiteID})
		}
	}
	return seen, nil
}

func deployments(ctx context.Context, base, sha string) ([]found, error) {
	out, err := gh(ctx, "api", "--paginate", base+"/deployments?per_page=100&sha="+sha)
	if err != nil {
		return nil, err
	}
	ps, err := pages[[]struct {
		ID          int64  `json:"id"`
		Environment string `json:"environment"`
	}](out)
	if err != nil {
		return nil, err
	}
	newest := map[string]int64{} // the latest deployment of each environment: an older one was replaced
	for _, p := range ps {
		for _, d := range p {
			if d.ID > newest[d.Environment] {
				newest[d.Environment] = d.ID
			}
		}
	}
	envs := make([]string, 0, len(newest))
	for env := range newest {
		envs = append(envs, env)
	}
	slices.Sort(envs)
	var seen []found
	for _, env := range envs {
		out, err := gh(ctx, "api", fmt.Sprintf("%s/deployments/%d/statuses?per_page=1", base, newest[env]))
		if err != nil {
			return nil, err
		}
		sp, err := pages[[]struct {
			State       string `json:"state"`
			Description string `json:"description"`
			LogURL      string `json:"log_url"`
			TargetURL   string `json:"target_url"`
			EnvURL      string `json:"environment_url"`
		}](out)
		if err != nil {
			return nil, err
		}
		s := core.Seen{Kind: core.SeenDeployment, Name: clean(env), State: core.SeenPending, Detail: "no status yet"}
		if len(sp) > 0 && len(sp[0]) > 0 { // the newest comes first
			st := sp[0][0]
			switch st.State {
			case "success":
				s.State, s.Detail = core.SeenOK, ""
			case "failure", "error":
				s.State, s.Detail = core.SeenFailed, st.State
			case "inactive": // replaced by a later deployment of the same environment
				continue
			default:
				s.State, s.Detail = core.SeenPending, st.State
			}
			s.Link = link(st.LogURL)
			if s.Link == "" {
				s.Link = link(st.TargetURL)
			}
			if d := clean(st.Description); d != "" && s.State != core.SeenOK {
				s.Detail += ": " + shorten(d, 80)
			}
		}
		seen = append(seen, found{Seen: s})
	}
	return seen, nil
}

func commitStatuses(ctx context.Context, base, sha string) ([]found, error) {
	out, err := gh(ctx, "api", base+"/commits/"+sha+"/status?per_page=100")
	if err != nil {
		return nil, err
	}
	var v struct {
		Statuses []struct {
			Context     string `json:"context"`
			State       string `json:"state"`
			Description string `json:"description"`
			TargetURL   string `json:"target_url"`
		} `json:"statuses"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return nil, errors.New("could not read GitHub's answer")
	}
	var seen []found
	for _, st := range v.Statuses {
		s := core.Seen{Kind: core.SeenStatus, Name: clean(st.Context), Link: link(st.TargetURL)}
		switch st.State {
		case "success":
			s.State = core.SeenOK
		case "failure", "error":
			s.State, s.Detail = core.SeenFailed, st.State
		default:
			s.State, s.Detail = core.SeenPending, "pending"
		}
		if d := clean(st.Description); d != "" && s.State != core.SeenOK {
			s.Detail += ": " + shorten(d, 80)
		}
		seen = append(seen, found{Seen: s})
	}
	return seen, nil
}

// concluded is the state of a check run or a workflow run. A run that did not finish is pending; one that finished without
// success, skipped or neutral is red. A cancelled one is its own state: a repo that cancels the runs of an older merge when a
// newer one lands would otherwise raise an alarm for each. It is told at the end, as not green.
func concluded(status, conclusion string) string {
	if status != "completed" {
		return core.SeenPending
	}
	switch conclusion {
	case "success", "skipped", "neutral":
		return core.SeenOK
	case "cancelled":
		return core.SeenCancelled
	}
	return core.SeenFailed
}

func detailOf(status, conclusion string) string {
	switch {
	case status != "completed":
		return clean(status)
	case concluded(status, conclusion) == core.SeenOK:
		return ""
	case conclusion == "":
		return "no result"
	}
	return strings.ReplaceAll(clean(conclusion), "_", " ")
}

// dropSuiteChecks removes the check runs that belong to a check suite a workflow run is of.
func dropSuiteChecks(in []found) []core.Seen {
	flows := map[int64]bool{}
	for _, f := range in {
		if f.Kind == core.SeenWorkflow && f.suite != 0 {
			flows[f.suite] = true
		}
	}
	var out []core.Seen
	for _, f := range in {
		if f.Kind == core.SeenCheck && f.suite != 0 && flows[f.suite] {
			continue
		}
		out = append(out, f.Seen)
	}
	return out
}

// nameTwins tells apart things of one kind that carry one name (a workflow that ran twice for the commit) by their link.
func nameTwins(in []core.Seen) []core.Seen {
	count := map[string]int{}
	for _, s := range in {
		count[s.Key()]++
	}
	seen := map[string]int{}
	for i, s := range in {
		if count[s.Key()] > 1 {
			seen[s.Key()]++
			in[i].Name = fmt.Sprintf("%s (%d)", s.Name, seen[s.Key()])
		}
	}
	return in
}

// link keeps an address that can be shown and opened: http or https, on one line. Anything else is dropped.
func link(u string) string {
	u = strings.TrimSpace(u)
	if !(strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) || len(u) > 500 ||
		strings.ContainsFunc(u, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return ""
	}
	return scrub.String(u)
}

// clean is a name or a description someone else wrote, as one plain line with nothing in it a terminal acts on.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	return scrub.String(strings.Join(strings.Fields(s), " "))
}

func shorten(s string, n int) string {
	s = clean(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
