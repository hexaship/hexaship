package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/hexaship/hexaship/internal/scrub"
)

// RequiredChecks is the names of the checks branch requires, and whether its rules and protection could both be read.
func (c *Client) RequiredChecks(ctx context.Context, remote, branch string) ([]string, bool) {
	if !remoteRe.MatchString(remote) {
		return nil, false
	}
	return requiredChecks(ctx, remote, branch)
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

const maxCheckText = 6000

// FailedCheckText is what a failed check on head said: its summary and, for a GitHub Actions job, the end of its log around
// the errors. The text is the repo's and the change's, so it is untrusted; secrets in it are cut out.
func (c *Client) FailedCheckText(ctx context.Context, remote, head, name string) (string, error) {
	if !remoteRe.MatchString(remote) || !shaRe.MatchString(head) || name == "" {
		return "", errors.New("cannot read the check: bad repo, version or name")
	}
	out, err := ownGH(ctx, "api", "repos/"+remote+"/commits/"+head+"/check-runs?per_page=100", "--paginate")
	if err != nil {
		return "", err
	}
	type run struct {
		ID          int64  `json:"id"`
		Name        string `json:"name"`
		Conclusion  string `json:"conclusion"`
		CompletedAt string `json:"completed_at"`
		App         struct {
			Slug string `json:"slug"`
		} `json:"app"`
		Output struct {
			Title   string `json:"title"`
			Summary string `json:"summary"`
			Text    string `json:"text"`
		} `json:"output"`
	}
	var found *run
	dec := json.NewDecoder(strings.NewReader(out))
	for dec.More() {
		var page struct {
			Runs []run `json:"check_runs"`
		}
		if err := dec.Decode(&page); err != nil {
			return "", err
		}
		for i := range page.Runs {
			r := page.Runs[i]
			if r.Name == name && r.Conclusion != "" && r.Conclusion != "success" && r.Conclusion != "skipped" && r.Conclusion != "neutral" &&
				(found == nil || r.CompletedAt > found.CompletedAt) {
				found = &r
			}
		}
	}
	if found == nil {
		return "", fmt.Errorf("no failed check named %q on this version", name)
	}
	var b strings.Builder
	for _, s := range []string{found.Output.Title, found.Output.Summary, found.Output.Text} {
		if s = strings.TrimSpace(s); s != "" {
			b.WriteString(s + "\n")
		}
	}
	if found.App.Slug == "github-actions" {
		if log, err := ownGH(ctx, "api", "--allow-escape-sequences", fmt.Sprintf("repos/%s/actions/jobs/%d/logs", remote, found.ID)); err == nil {
			b.WriteString(errorPart(log))
		}
	}
	text := scrub.String(escapeRe.ReplaceAllString(b.String(), ""))
	if len(text) > maxCheckText {
		text = text[len(text)-maxCheckText:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
	}
	return text, nil
}

var (
	stampRe  = regexp.MustCompile(`^\d{4}-\d\d-\d\dT[0-9:.]+Z ?`)
	escapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|[\x00-\x08\x0b-\x1f\x7f]`)
)

// errorPart keeps the lines of a job log that matter: each ##[error] line with the lines before it, else the end of the log.
func errorPart(log string) string {
	lines := strings.Split(log, "\n")
	for i, l := range lines {
		lines[i] = escapeRe.ReplaceAllString(stampRe.ReplaceAllString(strings.TrimRight(l, "\r"), ""), "")
	}
	keep := make([]bool, len(lines))
	any := false
	for i, l := range lines {
		if strings.Contains(l, "##[error]") {
			any = true
			for k := max(0, i-8); k <= i; k++ {
				keep[k] = true
			}
		}
	}
	var b strings.Builder
	if !any {
		for _, l := range lines[max(0, len(lines)-60):] {
			b.WriteString(l + "\n")
		}
		return b.String()
	}
	for i, l := range lines {
		if keep[i] && !strings.HasPrefix(l, "##[group]") && !strings.HasPrefix(l, "##[endgroup]") {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}
