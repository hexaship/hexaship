package cli

// The dashboard: a page of the jobs on this computer, where the person can act on the ones that wait. This file is the server
// and what it refuses; dashboard_data.go reads, dashboard_act.go acts.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/mcp"
	"github.com/hexaship/hexaship/internal/store"
)

//go:embed dashboard
var dashboardFiles embed.FS

const (
	dashboardPort = core.DashboardPort
	jobPath       = "/api/job/"
	tokenHeader   = "X-Hexaship-Token" // every POST carries the token this run of the dashboard gave its page
	openPath      = "/api/open"        // where the page trades the printed link's one-time key for that token
	bodyMax       = 64 << 10
)

func init() {
	register("dashboard", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		port := fs.Int("port", dashboardPort, "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) { return a.dashboard(ctx, jsonOut, *port) }
	}})
}

// dashboard serves the page until ctx ends. It listens on the loopback address only.
func (a *App) dashboard(ctx context.Context, jsonOut bool, port int) (int, error) {
	if len(a.pos) > 0 || port < 0 || port > 65535 {
		return 2, usageError("Run it as: hexaship dashboard, or hexaship dashboard --port 7411.")
	}
	run, err := a.childRunner()
	if err != nil {
		return 1, err
	}
	secret, key := make([]byte, 32), make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return 1, fmt.Errorf("Could not make the dashboard's token: %v", err)
	}
	if _, err := rand.Read(key); err != nil {
		return 1, fmt.Errorf("Could not make the dashboard's link: %v", err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return 1, fmt.Errorf("Could not open port %d: %v. Try another: hexaship dashboard --port %d", port, err, dashboardPort+1)
	}
	port = ln.Addr().(*net.TCPAddr).Port
	d := &dash{app: a, run: run, ctx: ctx, token: hex.EncodeToString(secret), key: hex.EncodeToString(key), port: port}
	srv := &http.Server{Handler: d.handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }} // Ctrl-C also stops the commands still running
	// The key is in the fragment, which a browser never sends to a server or in a Referer, and works once: the page trades it
	// for this run's token. Nothing a program on this computer can fetch from the dashboard carries the token.
	link := fmt.Sprintf("http://127.0.0.1:%d/#key=%s", port, d.key)
	if jsonOut {
		a.printJSON(map[string]any{"url": link})
	} else {
		fmt.Fprintf(a.Out, "Dashboard: %s\nOpen this link once, in your browser: it works one time, on this computer only. To open it again, stop it with Ctrl-C and start it again.\n", link)
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	go func() { // a merge's watch that a restart cut off goes on while the dashboard runs
		for {
			a.resumeWatches(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
	select {
	case err := <-failed:
		return 1, err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(stop); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return 1, err
	}
	_ = srv.Close()
	return 0, nil
}

// dash is one running dashboard.
type dash struct {
	app   *App
	run   mcp.Runner      // runs a command the way the command line would for an agent: no terminal
	ctx   context.Context // ends with the dashboard; an action goes on when the page that asked for it is closed
	token string
	key   string // one-time: traded for token by the first page that sends it
	port  int

	mu     sync.Mutex
	opened bool // the key was used
}

const openWithLink = "Open the dashboard with the link hexaship printed."

// handler refuses everything that is not this dashboard's own page on this computer, then routes.
func (d *dash) handler() http.Handler {
	static := map[string]struct {
		body []byte
		kind string
	}{}
	for path, f := range map[string]struct{ name, kind string }{
		"/":         {"index.html", "text/html; charset=utf-8"},
		"/app.js":   {"app.js", "text/javascript; charset=utf-8"},
		"/app.css":  {"app.css", "text/css; charset=utf-8"},
		"/mark.svg": {"mark.svg", "image/svg+xml"},
	} {
		body, err := dashboardFiles.ReadFile("dashboard/" + f.name)
		if err != nil {
			panic(err) // the file is built into the program
		}
		static[path] = struct {
			body []byte
			kind string
		}{body, f.kind}
	}
	hosts := map[string]bool{fmt.Sprintf("127.0.0.1:%d", d.port): true, fmt.Sprintf("localhost:%d", d.port): true}
	// Not a mux: it would tidy "../" away and redirect, and a path that is not one of these is refused as it came.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		switch {
		case !hosts[r.Host]: // another name for this address is how a web page would reach it (DNS rebinding)
			http.Error(w, openWithLink, http.StatusForbidden)
		case r.Header.Get("Sec-Fetch-Site") == "cross-site": // another website's page
			http.Error(w, openWithLink, http.StatusForbidden)
		case r.Method == http.MethodGet:
			if f, ok := static[r.URL.Path]; ok {
				h.Set("Content-Type", f.kind)
				_, _ = w.Write(f.body)
				return
			}
			d.get(w, r)
		case r.Method == http.MethodPost:
			d.post(w, r)
		default:
			h.Set("Allow", "GET, POST")
			http.Error(w, "The dashboard takes GET and POST.", http.StatusMethodNotAllowed)
		}
	})
}

// allowed says why a POST is refused, or nothing. A change needs all of: our own page as the origin (another port on this
// computer is another origin), the token only a page opened with the printed link was given, and a JSON body, which no plain
// HTML form can send. Trading the key for the token is the one POST without the token.
func (d *dash) allowed(r *http.Request) (int, string) {
	site := r.Header.Get("Sec-Fetch-Site")
	got := r.Header.Get(tokenHeader)
	switch {
	case site != "" && site != "same-origin", r.Header.Get("Origin") != "http://"+r.Host:
		return http.StatusForbidden, openWithLink
	case r.URL.Path == openPath:
	case got == "":
		return http.StatusForbidden, "This page was not opened with the link hexaship printed. " + newLink
	case subtle.ConstantTimeCompare([]byte(got), []byte(d.token)) != 1:
		return http.StatusForbidden, "This page is from an earlier run of the dashboard. " + newLink
	}
	if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
		return http.StatusUnsupportedMediaType, "Send JSON."
	}
	return 0, ""
}

func (d *dash) get(w http.ResponseWriter, r *http.Request) {
	switch path := r.URL.Path; {
	case path == "/api/jobs":
		d.jobs(w, r)
	case path == "/api/settings":
		d.showSettings(w, r)
	case path == memoryPath:
		d.showMemory(w, r)
	case strings.HasPrefix(path, jobPath):
		id, rest, _ := strings.Cut(strings.TrimPrefix(path, jobPath), "/")
		file, isShot := strings.CutPrefix(rest, "shot/")
		switch {
		case !store.ValidID(id) || rest == "" && strings.HasSuffix(path, "/") || rest != "" && !isShot:
			http.Error(w, "That is not a job id.", http.StatusBadRequest)
		case isShot:
			d.shot(w, id, file)
		default:
			d.job(w, r, id)
		}
	default:
		http.NotFound(w, r)
	}
}

func (d *dash) post(w http.ResponseWriter, r *http.Request) {
	if code, why := d.allowed(r); code != 0 {
		fail(w, code, why)
		return
	}
	switch path := r.URL.Path; {
	case path == openPath:
		d.open(w, r)
	case path == "/api/stop-all":
		d.stopAll(w, r)
	case path == "/api/resume-all":
		d.resumeAll(w, r)
	case path == "/api/settings":
		d.saveSettings(w, r)
	case path == "/api/models":
		d.listModels(w, r)
	case path == "/api/login":
		d.login(w, r)
	case path == "/api/approve-for-me-off":
		d.approveForMeOff(w, r)
	case path == memorySetPath:
		d.saveMemory(w, r)
	case path == memoryTextPath:
		d.saveNotes(w, r)
	case strings.HasPrefix(path, jobPath):
		id, action, _ := strings.Cut(strings.TrimPrefix(path, jobPath), "/")
		if !store.ValidID(id) {
			fail(w, http.StatusBadRequest, "That is not a job id.")
			return
		}
		d.act(w, r, id, action)
	default:
		fail(w, http.StatusNotFound, "There is nothing to do there.")
	}
}

const newLink = "Open the newest link in the terminal where hexaship dashboard runs. A link works once: for a new one, stop the dashboard with Ctrl-C and start it again."

// open gives this run's token to the first page that brings the printed link's key, and to no one after.
func (d *dash) open(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyMax)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "That could not be read.")
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case subtle.ConstantTimeCompare([]byte(in.Key), []byte(d.key)) != 1:
		fail(w, http.StatusForbidden, "That is not this dashboard's link. "+newLink)
	case d.opened:
		fail(w, http.StatusForbidden, "This link was used already. "+newLink)
	default:
		d.opened = true
		reply(w, http.StatusOK, map[string]any{"token": d.token})
	}
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, why string) { reply(w, code, map[string]any{"error": why}) }
