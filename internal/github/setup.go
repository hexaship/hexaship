package github

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"
)

var codeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

// setupTimeout is how long the person has to finish in the browser.
var setupTimeout = 10 * time.Minute

var ownerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// lookupTimeout is how long GitHub has to say whether the owner is an organization.
const lookupTimeout = 10 * time.Second

// appPage is where GitHub takes the manifest, and what to tell the person first, if anything. A private App installs only
// on the account that owns it, so for an organization's repo the App is made under the organization. owner is empty when
// there is no repo to ask about.
func appPage(ctx context.Context, owner string) (page, note string) {
	const own = "/settings/apps/new"
	if owner == "" {
		return own, ""
	}
	if ownerRe.MatchString(owner) {
		ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
		defer cancel()
		if kind, err := ownGH(ctx, "api", "users/"+owner, "--jq", ".type"); err == nil {
			if kind != "Organization" {
				return own, ""
			}
			return "/organizations/" + owner + "/settings/apps/new", "The App is made under the organization " + owner +
				". Creating an App for an organization needs an owner of " + owner + "; installing it does too. " +
				"If you are not one, ask an owner, or press Ctrl-C and use the own login."
		}
	}
	return own, "Could not check whether " + owner + " is an organization, so the App is made on your own account."
}

// Setup runs GitHub's App manifest flow on a one-shot listener at 127.0.0.1, saves app.env and app.pem,
// and returns the link to install the App. owner is who owns the repo the App is for, empty when not known. say is given
// what the person should read first. openURL is called once with the local start page.
func (c *Client) Setup(ctx context.Context, owner string, say, openURL func(string)) (Status, error) {
	if _, err := loadApp(envPath()); err == nil {
		return Status{}, errors.New("a GitHub App is already saved in the Hexaship folder")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Status{}, errors.New("could not open a local port for setup")
	}
	origin := "http://" + ln.Addr().String()
	page, note := appPage(ctx, owner)
	state := rand.Text()
	manifest, _ := json.Marshal(map[string]any{
		"name":                     "Hexaship " + rand.Text()[:6],
		"url":                      "https://github.com/hexaship/hexaship",
		"redirect_url":             origin + "/callback",
		"public":                   false,
		"request_oauth_on_install": false,
		"hook_attributes":          map[string]any{"active": false, "url": "https://example.invalid/unused"},
		// No issues permission: Hexaship's tokens ask only for contents and pull requests, and issue comments go through the
		// person's own gh login. A "Closes #N" in a pull request is closed by GitHub itself when it merges.
		"default_permissions": map[string]string{
			"metadata": "read", "contents": "write", "pull_requests": "write",
		},
	})

	type result struct {
		st  Status
		err error
	}
	done := make(chan result, 1)
	mux := http.NewServeMux()
	// Each page is good once: the start page holds the state, and only one callback may finish the setup, so done is sent
	// to at most once.
	var started, claimed atomic.Bool
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		if !started.CompareAndSwap(false, true) {
			http.Error(w, "This page was already opened. Start setup again.", http.StatusGone)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><title>Hexaship</title><p>Sending you to GitHub to create the Hexaship App…</p>
<form id=f method=post action="%s%s?state=%s"><input type=hidden name=manifest value="%s"><noscript><button>Continue</button></noscript></form>
<script>document.getElementById('f').submit()</script>`, webBase, page, state, html.EscapeString(string(manifest)))
	})
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "This page does not belong to the setup in progress. Start setup again.", http.StatusBadRequest)
			return
		}
		if !claimed.CompareAndSwap(false, true) {
			http.Error(w, "This setup was already answered. Start setup again if it did not finish.", http.StatusGone)
			return
		}
		code := q.Get("code")
		if !codeRe.MatchString(code) {
			http.Error(w, "GitHub did not send a setup code. Start setup again.", http.StatusBadRequest)
			done <- result{err: errors.New("GitHub did not send a setup code")}
			return
		}
		st, err := finishSetup(r.Context(), code)
		if err != nil {
			http.Error(w, "Setup failed. See the terminal.", http.StatusInternalServerError)
		} else {
			fmt.Fprint(w, "<!doctype html><title>Hexaship</title><p>The Hexaship App is created. Go back to the terminal.</p>")
		}
		done <- result{st, err}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()

	if note != "" && say != nil {
		say(note)
	}
	openURL(origin + "/start")
	select {
	case r := <-done:
		time.Sleep(50 * time.Millisecond) // let the last page reach the browser
		return r.st, r.err
	case <-ctx.Done():
		return Status{}, ctx.Err()
	case <-time.After(setupTimeout):
		return Status{}, errors.New("setup timed out; run it again")
	}
}

func finishSetup(ctx context.Context, code string) (Status, error) {
	var app struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
		PEM  string `json:"pem"`
	}
	// Not gh: GitHub takes the one-time code with no sign-in; gh would refuse without one, or send the person's.
	if err := api(ctx, http.MethodPost, "/app-manifests/"+code+"/conversions", "", nil, &app); err != nil {
		return Status{}, errors.New("GitHub refused to create the App; run setup again")
	}
	key, err := parseKey(app.PEM)
	if err != nil || app.ID <= 0 || app.Slug == "" {
		return Status{}, errors.New("GitHub sent an App Hexaship could not use")
	}
	if err := saveApp(strconv.FormatInt(app.ID, 10), app.Slug, key); err != nil {
		return Status{}, err
	}
	return Status{HasApp: true, Slug: app.Slug, InstallURL: installURL(app.Slug),
		Message: "App created. Install it on your repos: " + installURL(app.Slug)}, nil
}
