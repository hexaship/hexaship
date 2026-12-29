package github

// The receipt `hexaship check` leaves on a pull request: one comment, rewritten on the next check. It is Hexaship's own
// writing, so it goes out as the chosen login, like the pull requests Hexaship opens, and never as an approval.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// ReceiptMark starts the comment, so the next check finds it.
const ReceiptMark = "<!-- hexaship:receipt -->"

// writer reads the login choice once and gives the gh folder it writes with and the name it writes as.
func (c *Client) writer(ctx context.Context, remote string) (dir, me string, err error) {
	choice, err := LoginChoice()
	if err != nil {
		return "", "", err
	}
	switch choice {
	case LoginApp:
		dir, err = c.appLogin(ctx, remote)
		if err != nil {
			return "", "", err
		}
		// The name the login was written with (the installation's slug when GitHub gave one), not the saved App's.
		if me = loginUser(dir); me == "" {
			me = c.AppName() + "[bot]"
		}
		return dir, me, nil
	case "":
		return "", "", &core.GitHubAccessError{Why: chooseLogin}
	}
	if err := c.CheckOwn(ctx, remote); err != nil {
		return "", "", err
	}
	me, err = ownName(ctx)
	return core.GHConfigDir(), me, err
}

// loginUser is the user a saved gh login folder writes as, or empty when it cannot be read.
func loginUser(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "hosts.yml"))
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if u, ok := strings.CutPrefix(l, "    user: "); ok {
			return strings.TrimSpace(u)
		}
	}
	return ""
}

// PostReceipt writes body into Hexaship's receipt comment on the pull request, adding the comment the first time. Only a
// comment by the login that writes now is ever changed. It returns the comment's address.
func (c *Client) PostReceipt(ctx context.Context, remote string, n int, body string) (string, error) {
	if err := checkRepo(remote); err != nil {
		return "", err
	}
	if n <= 0 {
		return "", fmt.Errorf("there is no pull request to post on")
	}
	dir, me, err := c.writer(ctx, remote)
	if err != nil {
		return "", err
	}
	run := func(ctx context.Context, stdin []byte, args ...string) (string, error) {
		return ghAs(ctx, dir, stdin, args...)
	}
	type comment struct {
		ID         int64
		Body, User string
		URL        string
	}
	cs, err := ghList[comment](ctx, run, fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", remote, n),
		`.[] | {id, body: (.body // ""), user: (.user.login // ""), url: .html_url}`)
	if err != nil {
		return "", err
	}
	method, path := "POST", fmt.Sprintf("repos/%s/issues/%d/comments", remote, n)
	for _, cm := range cs {
		if strings.EqualFold(cm.User, me) && strings.HasPrefix(cm.Body, ReceiptMark) {
			method, path = "PATCH", fmt.Sprintf("repos/%s/issues/comments/%d", remote, cm.ID)
			break
		}
	}
	if err := c.stopped(ctx); err != nil {
		return "", err
	}
	var made struct {
		URL string `json:"html_url"`
	}
	if err := ghSend(ctx, run, method, path, map[string]string{"body": ReceiptMark + "\n" + body}, &made); err != nil {
		return "", err
	}
	return made.URL, nil
}
