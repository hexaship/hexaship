package github

// The ticket a job was started from: one status comment, and closing it. `gh` as the person: their gh folder, no token from the environment.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// statusMark finds Hexaship's one comment again.
const statusMark = "<!-- hexaship:status -->"

// issue refuses a number that is a pull request: GitHub numbers both alike, and closing one would close someone's work.
func issue(ctx context.Context, run runGH, remote string, n int) (state string, err error) {
	if err := checkRepo(remote); err != nil {
		return "", err
	}
	out, err := run(ctx, nil, "api", fmt.Sprintf("repos/%s/issues/%d", remote, n), "--jq", "{state, pr: (.pull_request != null)}")
	if err != nil {
		return "", err
	}
	var v struct {
		State string
		PR    bool
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &v); err != nil {
		return "", errors.New("could not read the ticket from GitHub")
	}
	if v.PR {
		return "", fmt.Errorf("#%d is a pull request, not a ticket", n)
	}
	return v.State, nil
}

// commentFile remembers the comment's number: GitHub's list lags a few seconds behind a new comment, and two quick
// changes of state must not leave two comments.
func commentFile(remote string, n int) string {
	return filepath.Join(core.Home(), "tickets", fmt.Sprintf("%s-%d", strings.ReplaceAll(remote, "/", "-"), n))
}

func remember(remote string, n int, id int64) {
	f := commentFile(remote, n)
	if os.MkdirAll(filepath.Dir(f), 0o700) == nil {
		_ = os.WriteFile(f, []byte(strconv.FormatInt(id, 10)), 0o600)
	}
}

// TicketStatus writes text into the ticket's one Hexaship comment, adding the comment the first time.
// Only a comment by the signed-in person counts, so nobody else's comment is ever changed.
func (c *Client) TicketStatus(ctx context.Context, remote string, n int, text string) error {
	run, choice, err := person()
	if err != nil {
		return err
	}
	if _, err := issue(ctx, run, remote, n); err != nil {
		return err
	}
	body := statusMark + "\n" + text
	edit := func(id int64) error {
		return ghSend(ctx, run, "PATCH", fmt.Sprintf("repos/%s/issues/comments/%d", remote, id), map[string]string{"body": body}, nil)
	}
	if b, err := os.ReadFile(commentFile(remote, n)); err == nil {
		if id, err := strconv.ParseInt(string(b), 10, 64); err == nil && edit(id) == nil {
			return nil
		} // gone, or another sign-in: look again
	}
	me, err := personName(ctx, choice)
	if err != nil {
		return err
	}
	type comment struct {
		ID         int64
		Body, User string
	}
	cs, err := ghList[comment](ctx, run, fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", remote, n),
		`.[] | {id, body: (.body // ""), user: .user.login}`)
	if err != nil {
		return err
	}
	for _, cm := range cs {
		if strings.EqualFold(cm.User, me) && strings.HasPrefix(cm.Body, statusMark) {
			remember(remote, n, cm.ID)
			if cm.Body == body {
				return nil
			}
			return edit(cm.ID)
		}
	}
	var made struct{ ID int64 }
	if err := ghSend(ctx, run, "POST", fmt.Sprintf("repos/%s/issues/%d/comments", remote, n), map[string]string{"body": body}, &made); err != nil {
		return err
	}
	remember(remote, n, made.ID)
	return nil
}

// CloseTicket closes the ticket as done. A closed ticket stays as it is.
func (c *Client) CloseTicket(ctx context.Context, remote string, n int) error {
	run, _, err := person()
	if err != nil {
		return err
	}
	state, err := issue(ctx, run, remote, n)
	if err != nil || state == "closed" {
		return err
	}
	return ghSend(ctx, run, "PATCH", fmt.Sprintf("repos/%s/issues/%d", remote, n),
		map[string]string{"state": "closed", "state_reason": "completed"}, nil)
}
