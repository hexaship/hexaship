package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

const (
	picturesBranch = "hexaship-pictures"
	maxPictures    = 4
	maxPictureSize = 1 << 20
)

var (
	remoteRe = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	prefixRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// ghAs runs gh with only the login in asDir (any token in the environment is dropped) and sends stdin when given.
func ghAs(ctx context.Context, asDir string, stdin []byte, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, ghBin, args...)
	cmd.Env = folderEnv(cmd.Environ(), asDir)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		text := errb.String()
		if text == "" {
			text = err.Error()
		}
		return out.String(), &ghError{raw: text}
	}
	return out.String(), nil
}

// folderEnv is env for gh with the login in dir and no other, and github.com as the host: GH_HOST could otherwise send gh
// to another host's login.
func folderEnv(env []string, dir string) []string {
	var out []string
	for _, e := range env {
		switch k, _, _ := strings.Cut(e, "="); k {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_CONFIG_DIR", "GH_HOST":
			continue
		}
		out = append(out, e)
	}
	return append(out, "GH_CONFIG_DIR="+dir, "GH_HOST=github.com", "GH_PROMPT_DISABLED=1", "NO_COLOR=1", "GH_NO_UPDATE_NOTIFIER=1")
}

func ghAPI(ctx context.Context, asDir, method, path string, body any, into any) error {
	args := []string{"api", "-X", method, path}
	var in []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		in = b
		args = append(args, "--input", "-")
	}
	out, err := ghAs(ctx, asDir, in, args...)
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

func notFound(err error) bool {
	var ge *ghError
	if !errors.As(err, &ge) {
		return false
	}
	l := strings.ToLower(ge.raw)
	return strings.Contains(l, "404") || strings.Contains(l, "not found")
}

// SetPR replaces the description, and the title when it is not empty.
func (c *Client) SetPR(ctx context.Context, remote string, n int, title, body string, asDir string) error {
	if !remoteRe.MatchString(remote) || n <= 0 || asDir == "" {
		return errors.New("cannot update the pull request: missing repo, number or login")
	}
	v := map[string]string{"body": body}
	if title != "" {
		v["title"] = title
	}
	return ghAPI(ctx, asDir, "PATCH", fmt.Sprintf("repos/%s/pulls/%d", remote, n), v, nil)
}

// Pictures adds PNG files as <prefix>/NN.png on the orphan branch hexaship-pictures, using only the git data API
// with Hexaship's own login. No other branch is touched. Links use the new commit, so later pushes cannot change them.
func (c *Client) Pictures(ctx context.Context, remote, asDir, prefix string, files []string) ([]string, error) {
	if !remoteRe.MatchString(remote) || !prefixRe.MatchString(prefix) || strings.Contains(prefix, "..") || asDir == "" {
		return nil, errors.New("cannot store pictures: bad repo, folder or login")
	}
	if len(files) == 0 || len(files) > maxPictures {
		return nil, fmt.Errorf("cannot store pictures: need 1 to %d files", maxPictures)
	}
	type blob struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
		Type string `json:"type"`
		SHA  string `json:"sha"`
	}
	var entries []blob
	var paths []string
	for i, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, errors.New("cannot read a picture")
		}
		if len(b) > maxPictureSize || len(b) < 9 || string(b[:8]) != "\x89PNG\r\n\x1a\n" {
			return nil, errors.New("a picture is not a PNG of at most 1 MB")
		}
		var created struct{ SHA string }
		err = ghAPI(ctx, asDir, "POST", fmt.Sprintf("repos/%s/git/blobs", remote),
			map[string]string{"content": base64.StdEncoding.EncodeToString(b), "encoding": "base64"}, &created)
		if err != nil {
			return nil, err
		}
		p := fmt.Sprintf("%s/%02d.png", prefix, i+1)
		paths = append(paths, p)
		entries = append(entries, blob{p, "100644", "blob", created.SHA})
	}

	var commit string
	for attempt := 0; attempt < 2; attempt++ {
		var parent, baseTree string
		var ref struct{ Object struct{ SHA string } }
		err := ghAPI(ctx, asDir, "GET", fmt.Sprintf("repos/%s/git/ref/heads/%s", remote, picturesBranch), nil, &ref)
		switch {
		case err == nil:
			parent = ref.Object.SHA
			var pc struct{ Tree struct{ SHA string } }
			if err := ghAPI(ctx, asDir, "GET", fmt.Sprintf("repos/%s/git/commits/%s", remote, parent), nil, &pc); err != nil {
				return nil, err
			}
			baseTree = pc.Tree.SHA
		case notFound(err):
		default:
			return nil, err
		}
		tree := map[string]any{"tree": entries}
		if baseTree != "" {
			tree["base_tree"] = baseTree
		}
		var t struct{ SHA string }
		if err := ghAPI(ctx, asDir, "POST", fmt.Sprintf("repos/%s/git/trees", remote), tree, &t); err != nil {
			return nil, err
		}
		cm := map[string]any{"message": "Pictures for " + prefix, "tree": t.SHA, "parents": []string{}}
		if parent != "" {
			cm["parents"] = []string{parent}
		}
		var cr struct{ SHA string }
		if err := ghAPI(ctx, asDir, "POST", fmt.Sprintf("repos/%s/git/commits", remote), cm, &cr); err != nil {
			return nil, err
		}
		if parent == "" {
			err = ghAPI(ctx, asDir, "POST", fmt.Sprintf("repos/%s/git/refs", remote),
				map[string]any{"ref": "refs/heads/" + picturesBranch, "sha": cr.SHA}, nil)
		} else {
			err = ghAPI(ctx, asDir, "PATCH", fmt.Sprintf("repos/%s/git/refs/heads/%s", remote, picturesBranch),
				map[string]any{"sha": cr.SHA, "force": false}, nil)
		}
		if err == nil {
			commit = cr.SHA
			break
		}
		if attempt == 1 {
			return nil, err
		}
	}
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(commit) {
		return nil, errors.New("GitHub did not return a commit for the pictures")
	}
	var urls []string
	for _, p := range paths {
		urls = append(urls, fmt.Sprintf("%s/%s/raw/%s/%s", webBase, remote, commit, p))
	}
	return urls, nil
}
