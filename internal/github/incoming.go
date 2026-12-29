package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// Incoming pull requests, read and answered with the person's own login. What is written (a review, a dismissal) and who it is
// checked against always come from the person's gh folder with no token from the environment, under a login choice read once.

var loginNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]+(\[bot\])?$`)

const prFields = `{number,title,author:(.user.login // ""),head:.head.sha,head_repo:(.head.repo.full_name // ""),branch:(.head.ref // ""),base:.base.ref,state,draft,auto_merge:(.auto_merge != null),url:.html_url}`

func parsePRs(out string) ([]core.IncomingPR, error) {
	var prs []core.IncomingPR
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var p core.IncomingPR
		if err := json.Unmarshal([]byte(line), &p); err != nil || p.Number == 0 || len(p.Head) < 40 {
			return nil, errors.New("could not read the pull requests from GitHub")
		}
		prs = append(prs, p)
	}
	return prs, nil
}

// OpenPRs lists every open pull request, all pages.
func (c *Client) OpenPRs(ctx context.Context, remote string) ([]core.IncomingPR, error) {
	out, err := gh(ctx, "api", "--paginate", "repos/"+remote+"/pulls?state=open&per_page=100", "--jq", ".[] | "+prFields+" | @json")
	if err != nil {
		return nil, err
	}
	return parsePRs(out)
}

// PullRequest reads one pull request as it is right now.
func (c *Client) PullRequest(ctx context.Context, remote string, n int) (core.IncomingPR, error) {
	out, err := gh(ctx, "api", fmt.Sprintf("repos/%s/pulls/%d", remote, n), "--jq", prFields+" | @json")
	if err != nil {
		return core.IncomingPR{}, err
	}
	prs, err := parsePRs(out)
	if err != nil || len(prs) != 1 {
		return core.IncomingPR{}, errors.New("could not read the pull request from GitHub")
	}
	// Checks that cannot be read stay empty, which never counts as passed. It is not an error: taking an approval back must
	// still work.
	prs[0].CI, _ = ciState(ctx, remote, n, prs[0].Head)
	return prs[0], nil
}

// CanWrite asks GitHub whether login may write to the repo. It never reads that from anything in the pull request.
func (c *Client) CanWrite(ctx context.Context, remote, login string) (bool, error) {
	if !loginNameRe.MatchString(login) {
		return false, nil
	}
	out, err := gh(ctx, "api", fmt.Sprintf("repos/%s/collaborators/%s/permission", remote, login), "--jq", ".permission")
	if err != nil {
		var ge *ghError
		if errors.As(err, &ge) && strings.Contains(ge.raw, "HTTP 404") {
			return false, nil
		}
		return false, err
	}
	switch strings.TrimSpace(out) {
	case "admin", "write":
		return true, nil
	}
	return false, nil
}

// BranchHead is the newest commit of a branch.
func (c *Client) BranchHead(ctx context.Context, remote, branch string) (string, error) {
	if !safeBranch(branch) {
		return "", errors.New("unusual branch name")
	}
	out, err := gh(ctx, "api", "repos/"+remote+"/git/ref/heads/"+branch, "--jq", ".object.sha")
	if err != nil {
		var ge *ghError
		if errors.As(err, &ge) && strings.Contains(ge.raw, "HTTP 404") {
			return "", fmt.Errorf("branch %s is not on GitHub: %w", branch, core.ErrNotFound)
		}
		return "", err
	}
	sha := strings.TrimSpace(out)
	if len(sha) < 40 || !headSHARe.MatchString(sha) {
		return "", errors.New("could not read the branch from GitHub")
	}
	return sha, nil
}

// Me is the person's own GitHub name: the login in their gh folder, which is who ApproveReview and Dismiss write as.
func (c *Client) Me(ctx context.Context) (string, error) {
	choice, err := LoginChoice()
	if err != nil {
		return "", err
	}
	return personName(ctx, choice)
}

// personName is the person's GitHub name under a login choice already read. None chosen refuses: their own login is never
// taken without being asked for.
func personName(ctx context.Context, choice string) (string, error) {
	if choice == "" {
		return "", &core.GitHubAccessError{Why: chooseLogin}
	}
	return ownName(ctx)
}

// ApproveReview leaves an approval from the person's account on exactly this commit.
func (c *Client) ApproveReview(ctx context.Context, remote string, n int, head, body string) error {
	if len(head) < 40 || !headSHARe.MatchString(head) {
		return errors.New("approving needs a full commit id")
	}
	choice, err := LoginChoice()
	if err != nil {
		return err
	}
	if err := c.stopped(ctx); err != nil {
		return err
	}
	_, err = asPerson(ctx, choice, "api", "--method", "POST", fmt.Sprintf("repos/%s/pulls/%d/reviews", remote, n),
		"-f", "commit_id="+head, "-f", "event=APPROVE", "-f", "body="+body)
	return accessError(err, "")
}

// AllReviews lists every review on a pull request, by anyone, oldest first.
func (c *Client) AllReviews(ctx context.Context, remote string, n int) ([]core.Review, error) {
	return allReviews(ctx, gh, remote, n)
}

// allReviews is AllReviews with the way gh is run given, so one operation can use one login throughout.
func allReviews(ctx context.Context, run func(context.Context, ...string) (string, error), remote string, n int) ([]core.Review, error) {
	out, err := run(ctx, "api", "--paginate", fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", remote, n),
		"--jq", `.[] | {id,state,commit:.commit_id,body,user:(.user.login // "")} | @json`)
	if err != nil {
		return nil, err
	}
	var rs []core.Review
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var r struct {
			ID                        int64
			State, Commit, Body, User string
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, errors.New("could not read the reviews from GitHub")
		}
		rs = append(rs, core.Review{ID: r.ID, State: r.State, Commit: r.Commit, Body: r.Body, User: r.User})
	}
	return rs, nil
}

// MyReviews lists the reviews the person's account has on a pull request, oldest first.
func (c *Client) MyReviews(ctx context.Context, remote string, n int) ([]core.Review, error) {
	// The login choice is read once: the name and the list both come from the person's gh folder, whatever the setting
	// becomes meanwhile.
	choice, err := LoginChoice()
	if err != nil {
		return nil, err
	}
	me, err := personName(ctx, choice)
	if err != nil {
		return nil, err
	}
	if me == "" {
		return nil, errors.New("could not tell who is signed in to GitHub")
	}
	all, err := allReviews(ctx, func(ctx context.Context, args ...string) (string, error) { return asPerson(ctx, choice, args...) }, remote, n)
	if err != nil {
		return nil, err
	}
	var rs []core.Review
	for _, r := range all {
		if strings.EqualFold(r.User, me) {
			rs = append(rs, r)
		}
	}
	return rs, nil
}

// DismissesStale says whether GitHub itself drops an approval on branch when a new commit is pushed: a ruleset or branch
// protection that dismisses stale approvals or wants the last push approved. An error means it could not be told.
func (c *Client) DismissesStale(ctx context.Context, remote, branch string) (bool, error) {
	if !safeBranch(branch) {
		return false, errors.New("unusual branch name")
	}
	var failed error
	for _, q := range [][2]string{
		{"repos/" + remote + "/rules/branches/" + branch + "?per_page=100",
			`.[] | select(.type=="pull_request") | .parameters | (.dismiss_stale_reviews_on_push == true or .require_last_push_approval == true)`},
		{"repos/" + remote + "/branches/" + branch + "/protection/required_pull_request_reviews",
			`.dismiss_stale_reviews == true or .require_last_push_approval == true`},
	} {
		out, err := gh(ctx, "api", q[0], "--jq", q[1])
		if err != nil {
			var ge *ghError
			if !errors.As(err, &ge) || !strings.Contains(ge.raw, "Branch not protected") {
				failed = err
			}
			continue
		}
		for _, l := range strings.Fields(out) {
			if l == "true" {
				return true, nil
			}
		}
	}
	return false, failed
}

// Dismiss takes an approval back. It is allowed while everything is stopped: it only removes a yes.
func (c *Client) Dismiss(ctx context.Context, remote string, n int, id int64, why string) error {
	choice, err := LoginChoice()
	if err != nil {
		return err
	}
	_, err = asPerson(ctx, choice, "api", "--method", "PUT", fmt.Sprintf("repos/%s/pulls/%d/reviews/%s/dismissals", remote, n, strconv.FormatInt(id, 10)),
		"-f", "message="+why, "-f", "event=DISMISS")
	return err
}
