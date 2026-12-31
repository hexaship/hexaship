package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeAnswers(t *testing.T) {
	for _, c := range []struct {
		status int
		ok     bool
		words  string
	}{
		{200, true, "200 OK"}, {204, true, "204 No Content"}, {500, false, "500 Internal Server Error"},
		{503, false, "503 Service Unavailable"}, {404, false, "404 Not Found"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(c.status); w.Write([]byte("secret body")) }))
		a := Probe(context.Background(), srv.URL)
		srv.Close()
		if a.Status != c.status || a.OK != c.ok || a.Words != c.words || strings.Contains(a.Words, "secret") {
			t.Errorf("%d: %+v", c.status, a)
		}
	}
}

// A 3xx is an answer, taken as it is: the address it points to is never asked.
func TestProbeDoesNotFollowRedirects(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }))
	defer srv.Close()
	a := Probe(context.Background(), srv.URL)
	if a.Status != 302 || !a.OK || a.Words != "302 Found, not followed" || elsewhere.Load() != 0 {
		t.Fatalf("%+v, %d asks elsewhere", a, elsewhere.Load())
	}
}

func TestProbeSendsNoCookiesOrCredentials(t *testing.T) {
	var sawCookie, sawAuth atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Cookies()) > 0 {
			sawCookie.Add(1)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" {
			sawAuth.Add(1)
		}
		if r.Method != http.MethodGet || r.ContentLength > 0 {
			t.Errorf("%s with %d bytes", r.Method, r.ContentLength)
		}
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "abc"})
	}))
	defer srv.Close()
	for range 3 {
		if a := Probe(context.Background(), srv.URL); !a.OK {
			t.Fatalf("%+v", a)
		}
	}
	if sawCookie.Load() != 0 || sawAuth.Load() != 0 {
		t.Fatalf("cookies %d, credentials %d", sawCookie.Load(), sawAuth.Load())
	}
}

func TestProbeNoAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close() // nothing listens there now
	if a := Probe(context.Background(), url); a.OK || a.Status != 0 || a.Words != "no answer: could not connect" {
		t.Fatalf("%+v", a)
	}
}

func TestProbeTimesOut(t *testing.T) {
	defer func(d time.Duration) { Timeout = d }(Timeout)
	Timeout = 50 * time.Millisecond
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	if a := Probe(context.Background(), srv.URL); a.OK || a.Words != "no answer: timed out after 50ms" {
		t.Fatalf("%+v", a)
	}
}

func TestProbeStopsWithItsContext(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if a := Probe(ctx, srv.URL); a.OK || a.Words != "no answer: stopped" {
		t.Fatalf("%+v", a)
	}
}

func TestProbeRefusesOtherSchemesAndLogins(t *testing.T) {
	for _, u := range []string{"file:///etc/passwd", "ftp://x.test/", "gopher://x.test/", "https://user:pass@x.test/", "x.test", ""} {
		if a := Probe(context.Background(), u); a.OK || a.Status != 0 || !strings.HasPrefix(a.Words, "no answer: ") {
			t.Errorf("%q: %+v", u, a)
		}
	}
}
