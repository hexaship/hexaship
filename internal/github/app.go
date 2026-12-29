package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/scrub"
)

var now = time.Now

// remint: a login with less than this left is replaced.
const remintBelow = 50 * time.Minute

type app struct {
	ID, Slug string
	Key      *rsa.PrivateKey
}

func envPath() string { return filepath.Join(core.Home(), "app.env") }

func parseDotenv(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		if line == "" || line[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}

// parseKey reads a PEM RSA key: inline (with literal \n allowed) or base64 of the PEM. Errors never quote the key.
func parseKey(s string) (*rsa.PrivateKey, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), `\n`, "\n")
	block, _ := pem.Decode([]byte(s))
	if block == nil {
		if raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), "")); err == nil {
			block, _ = pem.Decode(raw)
		}
	}
	if block == nil {
		return nil, errors.New("the GitHub App key is not a PEM key")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
	}
	return nil, errors.New("the GitHub App key is not an RSA private key")
}

// loadApp reads app.env. GITHUB_APP_KEY is inline PEM, base64 PEM or a path, absolute or relative to app.env.
func loadApp(path string) (*app, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("the Hexaship GitHub App is not set up: %w", core.ErrNotSignedIn)
	}
	if err != nil {
		return nil, errors.New("could not read the GitHub App settings file")
	}
	env := parseDotenv(string(b))
	id, keyText := env["GITHUB_APP_ID"], env["GITHUB_APP_KEY"]
	if id == "" || keyText == "" {
		return nil, errors.New("the GitHub App settings file needs GITHUB_APP_ID and GITHUB_APP_KEY")
	}
	if !strings.Contains(keyText, "-----BEGIN") && len(keyText) < 200 {
		if !filepath.IsAbs(keyText) {
			keyText = filepath.Join(filepath.Dir(path), keyText)
		}
		kb, err := os.ReadFile(keyText)
		if err != nil {
			return nil, errors.New("GITHUB_APP_KEY is neither a PEM key nor a readable key file")
		}
		keyText = string(kb)
	}
	key, err := parseKey(keyText)
	if err != nil {
		return nil, err
	}
	return &app{ID: id, Slug: env["GITHUB_APP_SLUG"], Key: key}, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (a *app) jwt() (string, error) {
	t := now().Unix()
	head, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{"iat": t - 60, "exp": t + 540, "iss": a.ID})
	u := b64(head) + "." + b64(claims)
	sum := sha256.Sum256([]byte(u))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.Key, crypto.SHA256, sum[:])
	if err != nil {
		return "", errors.New("could not sign with the GitHub App key")
	}
	return u + "." + b64(sig), nil
}

// api calls the GitHub API with a bearer credential. Errors carry the status and GitHub's message only.
//
// This is the only way Hexaship talks to GitHub without gh, and only where gh cannot (see each caller):
// gh sends "token", not the "Bearer" an App's own signed pass needs, unless it is put on the command line where other
// programs on the machine can read it; and gh refuses to run with no sign-in at all.
func api(ctx context.Context, method, path, bearer string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, apiBase+path, body)
	if err != nil {
		return errors.New("could not build the GitHub request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "hexaship")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return errors.New("could not reach GitHub")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		var m struct{ Message string }
		_ = json.Unmarshal(data, &m)
		msg, _ := scrub.With(m.Message, "[hidden]")
		return &apiError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return errors.New("GitHub sent an answer Hexaship could not read")
		}
	}
	return nil
}

type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("GitHub answered %d: %s", e.Status, e.Message)
}

func loginDir(remote string) string {
	return filepath.Join(core.Home(), "gh-app", strings.ReplaceAll(remote, "/", "-"))
}

type installation struct {
	ID      int64  `json:"id"`
	AppSlug string `json:"app_slug"`
}

func (a *app) install(ctx context.Context, remote string) (installation, error) {
	jwt, err := a.jwt()
	if err != nil {
		return installation{}, err
	}
	var in installation
	// Not gh: signed with the App's key (Bearer), which gh only takes as a command-line header.
	err = api(ctx, http.MethodGet, "/repos/"+remote+"/installation", jwt, nil, &in)
	return in, err
}

// foreign says why the App, not installed on remote, never can be: it is private and belongs to another account than the
// repo. Empty when the owners match or GitHub does not say. A machine has one app.env, so it serves one owner.
func (a *app) foreign(ctx context.Context, remote string) string {
	jwt, err := a.jwt()
	if err != nil {
		return ""
	}
	var me struct {
		Owner struct{ Login string } `json:"owner"`
	}
	// Not gh: signed with the App's key, as install is.
	if api(ctx, http.MethodGet, "/app", jwt, nil, &me) != nil {
		return ""
	}
	owner, _, _ := strings.Cut(remote, "/")
	if me.Owner.Login == "" || strings.EqualFold(me.Owner.Login, owner) {
		return ""
	}
	return fmt.Sprintf("The Hexaship App belongs to %s and is private, so it cannot be installed on %s. Transfer it to %s "+
		"(App settings, Advanced, Transfer ownership), or remove %s and run `hexaship init --github app` here.",
		me.Owner.Login, owner, owner, envPath())
}

// Foreign is foreign for the saved App on remote. Empty too when there is no App or it is installed there.
func (c *Client) Foreign(ctx context.Context, remote string) string {
	a, err := loadApp(envPath())
	if err != nil {
		return ""
	}
	_, err = a.install(ctx, remote)
	var ae *apiError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return a.foreign(ctx, remote)
	}
	return ""
}

// appLogin writes a one-hour login for the Hexaship App, limited to this repo, and returns its gh config folder.
func (c *Client) appLogin(ctx context.Context, remote string) (string, error) {
	dir := loginDir(remote)
	if left, ok := timeLeft(dir); ok && left >= remintBelow {
		knowLogin(dir)
		return dir, nil
	}
	a, err := loadApp(envPath())
	if err != nil {
		return "", err
	}
	in, err := a.install(ctx, remote)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return "", fmt.Errorf("the Hexaship GitHub App is not installed on %s: %w", remote, core.ErrNotSignedIn)
		}
		return "", err
	}
	jwt, err := a.jwt()
	if err != nil {
		return "", err
	}
	_, name, _ := strings.Cut(remote, "/")
	var tok struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	// Not gh: same reason, the App's signed pass. The person's login must never make the App's token.
	err = api(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", in.ID), jwt, map[string]any{
		"repositories": []string{name},
		"permissions":  map[string]string{"contents": "write", "pull_requests": "write"},
	}, &tok)
	if err != nil {
		return "", err
	}
	if tok.Token == "" {
		return "", errors.New("GitHub did not give a token")
	}
	scrub.Add(tok.Token)
	slug := in.AppSlug
	if slug == "" {
		slug = a.Slug
	}
	user := slug + "[bot]"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errors.New("could not create the login folder")
	}
	_ = os.Chmod(dir, 0o700)
	yml := fmt.Sprintf("github.com:\n    users:\n        %s:\n            oauth_token: %s\n    git_protocol: https\n    user: %s\n    oauth_token: %s\n", user, tok.Token, user, tok.Token)
	if err := writePrivate(filepath.Join(dir, "hosts.yml"), yml); err != nil {
		return "", err
	}
	if err := writePrivate(filepath.Join(dir, "expires"), tok.ExpiresAt.UTC().Format(time.RFC3339)); err != nil {
		return "", err
	}
	return dir, nil
}

// knowLogin tells the scrubber the token in a saved App login, so it is cut from logs whatever it looks like.
func knowLogin(dir string) {
	b, err := os.ReadFile(filepath.Join(dir, "hosts.yml"))
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		if t, ok := strings.CutPrefix(strings.TrimSpace(line), "oauth_token:"); ok {
			scrub.Add(t)
		}
	}
}

func timeLeft(dir string) (time.Duration, bool) {
	if _, err := os.Stat(filepath.Join(dir, "hosts.yml")); err != nil {
		return 0, false
	}
	b, err := os.ReadFile(filepath.Join(dir, "expires"))
	if err != nil {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	return t.Sub(now()), true
}

// writePrivate writes a 0600 file without ever exposing it with wider rights.
func writePrivate(path, data string) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return errors.New("could not write a private file")
	}
	if _, err := f.WriteString(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return errors.New("could not write a private file")
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return errors.New("could not write a private file")
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return errors.New("could not write a private file")
	}
	return nil
}

// Logout revokes the repo's token and deletes its login files.
func (c *Client) Logout(ctx context.Context, remote string) error {
	dir := loginDir(remote)
	b, err := os.ReadFile(filepath.Join(dir, "hosts.yml"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var revokeErr error
	if len(b) > 0 {
		// gh with the App's own login folder: the token revokes itself, the person's login is not involved.
		_, revokeErr = ghAs(ctx, dir, nil, "api", "-X", "DELETE", "installation/token")
	}
	rmErr := os.RemoveAll(dir)
	if rmErr != nil {
		return errors.New("could not delete the login folder")
	}
	return revokeErr
}

// Status says whether the Hexaship App exists and is installed on a repo.
type Status struct {
	Login      string // which login is in use: LoginApp or LoginOwn
	HasApp     bool
	Installed  bool
	Ready      bool
	Slug       string
	InstallURL string // where to install the App
	Message    string // one plain sentence
}

func installURL(slug string) string { return webBase + "/apps/" + slug + "/installations/new" }

func (c *Client) Status(ctx context.Context, remote string) (Status, error) {
	choice, err := LoginChoice()
	if err != nil {
		return Status{}, err
	}
	switch choice {
	case LoginOwn:
		return c.ownStatus(ctx, remote)
	case "":
		return Status{Message: "No GitHub login chosen yet: " + chooseLogin + "."}, nil
	}
	st, err := c.appStatus(ctx, remote)
	st.Login = LoginApp
	return st, err
}

func (c *Client) appStatus(ctx context.Context, remote string) (Status, error) {
	a, err := loadApp(envPath())
	if errors.Is(err, core.ErrNotSignedIn) {
		return Status{Message: "No GitHub App yet. Run `hexaship init --github app` to create it, or `hexaship init --github own` to use your own login."}, nil
	}
	if err != nil {
		return Status{}, err
	}
	st := Status{HasApp: true, Slug: a.Slug, InstallURL: installURL(a.Slug)}
	in, err := a.install(ctx, remote)
	var ae *apiError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		st.Message = "The Hexaship App is not installed on " + remote + ". Install it: " + st.InstallURL
		if why := a.foreign(ctx, remote); why != "" {
			st.InstallURL, st.Message = "", why
		}
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if in.AppSlug != "" {
		st.Slug = in.AppSlug
	}
	st.Installed, st.Ready = true, true
	st.Message = "Ready: the Hexaship App is installed on " + remote + "."
	return st, nil
}

// saveApp writes app.pem and app.env into Home. It refuses to replace an existing app.env.
func saveApp(id, slug string, key *rsa.PrivateKey) error {
	home := core.Home()
	if err := os.MkdirAll(home, 0o700); err != nil {
		return errors.New("could not create the Hexaship folder")
	}
	if _, err := os.Lstat(envPath()); err == nil {
		if old, err := loadApp(envPath()); err == nil && old.ID == id && old.Key.Equal(key) {
			return nil // the same App again: nothing to change
		}
		return errors.New("a different GitHub App is already saved in the Hexaship folder")
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := writePrivate(filepath.Join(home, "app.pem"), string(pemBytes)); err != nil {
		return err
	}
	env := fmt.Sprintf("GITHUB_APP_ID=%s\nGITHUB_APP_SLUG=%s\nGITHUB_APP_KEY=app.pem\n", id, slug)
	return writePrivate(envPath(), env)
}

// ImportApp copies an existing app.env and its key into Home.
func (c *Client) ImportApp(envFile string) error {
	a, err := loadApp(envFile)
	if err != nil {
		if errors.Is(err, core.ErrNotSignedIn) {
			return errors.New("that GitHub App settings file does not exist")
		}
		return err
	}
	return saveApp(a.ID, a.Slug, a.Key)
}
