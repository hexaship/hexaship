package github

// Milestones and tickets for a plan the person said yes to. Every call here is `gh` as the person: their gh folder, no token from the environment.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Item is one milestone or ticket already on GitHub.
type Item struct {
	Number int
	Title  string
	Body   string
}

// runGH is how one operation runs gh: as the person, under a login choice read once at its start.
type runGH func(ctx context.Context, stdin []byte, args ...string) (string, error)

// person reads the login choice once and gives gh run from the person's gh folder with no token from the environment. None
// chosen refuses. Every call of one operation, reads and writes, then uses the same login, even if the setting changes.
func person() (runGH, string, error) {
	choice, err := personChoice()
	if err != nil {
		return nil, "", err
	}
	return func(ctx context.Context, stdin []byte, args ...string) (string, error) {
		return asPersonIn(ctx, choice, stdin, args...)
	}, choice, nil
}

// ghSend sends body as JSON as the person, so no text ever becomes a command-line argument or a flag.
func ghSend(ctx context.Context, run runGH, method, path string, body, into any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	out, err := run(ctx, b, "api", "-X", method, path, "--input", "-")
	if err != nil {
		return err
	}
	if into != nil {
		if err := json.Unmarshal([]byte(out), into); err != nil {
			return errors.New("GitHub answered in a way Hexaship could not read")
		}
	}
	return nil
}

// ghList reads every page of a list as the person, keeping what jq picks, one JSON object after another.
func ghList[T any](ctx context.Context, run runGH, path, jq string) ([]T, error) {
	out, err := run(ctx, nil, "api", "--paginate", path, "--jq", jq)
	if err != nil {
		return nil, err
	}
	var all []T
	dec := json.NewDecoder(strings.NewReader(out))
	for {
		var v T
		if err := dec.Decode(&v); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, errors.New("could not read a list from GitHub")
		}
		all = append(all, v)
	}
}

func checkRepo(remote string) error {
	if !remoteRe.MatchString(remote) {
		return errors.New("not a GitHub repo name")
	}
	return nil
}

func (c *Client) Private(ctx context.Context, remote string) (bool, error) {
	if err := checkRepo(remote); err != nil {
		return false, err
	}
	out, err := gh(ctx, "api", "repos/"+remote, "--jq", ".private")
	return strings.TrimSpace(out) == "true", err
}

func (c *Client) Milestones(ctx context.Context, remote string) ([]Item, error) {
	if err := checkRepo(remote); err != nil {
		return nil, err
	}
	run, _, err := person()
	if err != nil {
		return nil, err
	}
	return ghList[Item](ctx, run, "repos/"+remote+"/milestones?state=all&per_page=100", `.[] | {number, title, body: (.description // "")}`)
}

func (c *Client) CreateMilestone(ctx context.Context, remote, title, description string) (int, error) {
	if err := checkRepo(remote); err != nil {
		return 0, err
	}
	run, _, err := person()
	if err != nil {
		return 0, err
	}
	var v struct{ Number int }
	err = ghSend(ctx, run, "POST", "repos/"+remote+"/milestones", map[string]string{"title": title, "description": description}, &v)
	return v.Number, err
}

// Tickets lists a milestone's issues, open and closed; pull requests are left out.
func (c *Client) Tickets(ctx context.Context, remote string, milestone int) ([]Item, error) {
	if err := checkRepo(remote); err != nil {
		return nil, err
	}
	run, _, err := person()
	if err != nil {
		return nil, err
	}
	return ghList[Item](ctx, run, fmt.Sprintf("repos/%s/issues?milestone=%d&state=all&per_page=100", remote, milestone),
		`.[] | select(.pull_request == null) | {number, title, body: (.body // "")}`)
}

func (c *Client) CreateTicket(ctx context.Context, remote string, milestone int, title, body string) (int, error) {
	if err := checkRepo(remote); err != nil {
		return 0, err
	}
	run, _, err := person()
	if err != nil {
		return 0, err
	}
	var v struct{ Number int }
	err = ghSend(ctx, run, "POST", "repos/"+remote+"/issues", map[string]any{"title": title, "body": body, "milestone": milestone}, &v)
	return v.Number, err
}
