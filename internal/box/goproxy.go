package box

// Go modules. proxy.golang.org sends some files on to storage.googleapis.com, and the box's tunnel cannot allow that host: it
// sees host names only, so it would open every bucket there, one an attacker can write to included. So Hexaship serves GOPROXY
// itself: a box asks the proxy in this process for a module file, and this process fetches it, following only that one redirect.
// GET only, module paths only, nothing of the box's request is passed on, and the size is limited. go.sum and the checksum
// database stay on: we answer "not found" for /sumdb/, so go asks sum.golang.org itself.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	goPrefix = "/goproxy/"
	goEnv    = "http://127.0.0.1:3128/goproxy" // what a box with a network gets as GOPROXY

	goUpstream     = "https://proxy.golang.org/"
	goStorageHost  = "storage.googleapis.com"
	goStorageRoute = "/proxy-golang-org-prod/"

	goAtOnce   = 16              // module fetches per box; more wait their turn
	goSlowest  = 5 * time.Minute // a box that does not take its file by then is cut off
	goMaxZip   = 500 << 20       // the largest module zip go itself accepts
	goMaxOther = 16 << 20
)

var goPathRe = regexp.MustCompile(`^([a-z0-9._~!-]+(?:/[a-z0-9._~!-]+)*)/(?:@latest|@v/list|@v/[A-Za-z0-9._+!-]+\.(?:info|mod|zip))$`)

// goTransport reaches the module proxy from this computer, public addresses only. Tests replace it.
var goTransport http.RoundTripper = &http.Transport{
	DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		return dial(ctx, host, port)
	},
	ForceAttemptHTTP2:     true,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: time.Minute,
}

func goRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Host == "" && strings.HasPrefix(r.URL.Path, goPrefix)
}

func goRedirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	p := u.EscapedPath()
	if len(via) != 1 || u.Scheme != "https" || u.Host != goStorageHost || u.User != nil || !strings.HasPrefix(p, goStorageRoute) ||
		strings.Contains(u.Path, "..") || strings.Contains(strings.ToLower(p), "%2f") {
		return errors.New("the module proxy sent us somewhere else")
	}
	return nil
}

// goPath returns the module file asked for, or "" when the request is anything else.
func goPath(r *http.Request) string {
	p := strings.TrimPrefix(r.URL.Path, goPrefix)
	m := goPathRe.FindStringSubmatch(p)
	if m == nil || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return ""
	}
	parts := strings.Split(m[1], "/")
	if !strings.Contains(parts[0], ".") { // a module path starts with a domain
		return ""
	}
	for _, s := range parts {
		if s == "." || s == ".." {
			return ""
		}
	}
	return p
}

// slots limits one box's fetches: what they buffer is this computer's memory, not the box's.
type slots struct {
	once sync.Once
	c    chan struct{}
}

// take waits for one of n places; n is the same every time for one set of slots.
func (s *slots) take(ctx context.Context, n int) (free func(), ok bool) {
	s.once.Do(func() { s.c = make(chan struct{}, n) })
	select {
	case s.c <- struct{}{}:
		return func() { <-s.c }, true
	case <-ctx.Done():
		return nil, false
	}
}

func serveGo(s *slots, w http.ResponseWriter, r *http.Request) {
	p := goPath(r)
	if p == "" {
		http.NotFound(w, r)
		return
	}
	free, ok := s.take(r.Context(), goAtOnce)
	if !ok {
		return
	}
	defer free()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(goSlowest))
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, goUpstream+p, nil)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	client := &http.Client{Transport: goTransport, CheckRedirect: goRedirect, Timeout: goSlowest}
	res, err := client.Do(req)
	if err != nil {
		debugf("module %s: %v", p, err)
		http.Error(w, "cannot fetch "+p, http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	max := int64(goMaxOther)
	if strings.HasSuffix(p, ".zip") {
		max = goMaxZip
	}
	if res.ContentLength > max {
		http.Error(w, p+" is too big", http.StatusBadGateway)
		return
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusNotFound, http.StatusGone: // go reads the last two as "no such module here"
	default:
		http.Error(w, "the module proxy answered "+res.Status, http.StatusBadGateway)
		return
	}
	if res.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	w.WriteHeader(res.StatusCode)
	n, err := io.Copy(w, io.LimitReader(res.Body, max+1))
	if err != nil || n > max {
		panic(http.ErrAbortHandler) // cut the connection, so half a file never looks whole
	}
}
