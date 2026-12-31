package box

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeUpstream func(*http.Request) *http.Response

func (f fakeUpstream) RoundTrip(r *http.Request) (*http.Response, error) {
	res := f(r)
	res.Request = r
	return res, nil
}

func answer(code int, body string, location string) *http.Response {
	h := http.Header{}
	if location != "" {
		h.Set("Location", location)
	}
	return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: h, ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(body))}
}

func TestGoModulesAreServedWithOnlyTheOneRedirect(t *testing.T) {
	old := goTransport
	t.Cleanup(func() { goTransport = old })
	var asked []string
	redirect := ""
	goTransport = fakeUpstream(func(r *http.Request) *http.Response {
		asked = append(asked, r.URL.String())
		if r.URL.Host == "proxy.golang.org" && redirect != "" {
			return answer(302, "", redirect)
		}
		return answer(200, "FILE", "")
	})
	p := &proxy{hosts: map[string]bool{}}
	get := func(method, target string) (int, string) {
		asked = nil
		req := httptest.NewRequest(method, "/x", nil)
		req.URL.Path, req.URL.RawQuery, _ = strings.Cut(target, "?")
		req.Header.Set("Authorization", "secret")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	redirect = "https://storage.googleapis.com/proxy-golang-org-prod/abc?sig=1"
	if code, body := get("GET", "/goproxy/modernc.org/sqlite/@v/v1.64.0.zip"); code != 200 || body != "FILE" || len(asked) != 2 {
		t.Fatalf("redirected module: %d %q %v", code, body, asked)
	}
	for _, bad := range []string{
		"https://storage.googleapis.com/attacker-bucket/x", "https://storage.googleapis.com/proxy-golang-org-prod/../attacker/x",
		"https://storage.googleapis.com/proxy-golang-org-prod/%2e%2e/attacker/x", "https://storage.googleapis.com/proxy-golang-org-prod%2f..%2fx",
		"http://storage.googleapis.com/proxy-golang-org-prod/x", "https://storage.googleapis.com:8443/proxy-golang-org-prod/x",
		"https://evil.example/proxy-golang-org-prod/x", "https://u@storage.googleapis.com/proxy-golang-org-prod/x",
	} {
		redirect = bad
		if code, _ := get("GET", "/goproxy/modernc.org/libc/@v/v1.0.0.zip"); code != 502 || len(asked) != 1 {
			t.Errorf("followed %s: %d %v", bad, code, asked)
		}
	}
	redirect = ""
	for _, bad := range []string{
		"/goproxy/sumdb/sum.golang.org/supported", "/goproxy/sumdb/sum.golang.org/lookup/x@v1", "/goproxy/../secret", "/goproxy/a.com/../b/@v/list",
		"/goproxy/nodot/@v/list", "/goproxy/a.com/@v/v1.zip?x=1", "/goproxy/a.com/@v/v1.exe", "/goproxy/A.com/@v/list", "/goproxy/",
	} {
		if code, _ := get("GET", bad); code != 404 || len(asked) != 0 {
			t.Errorf("%s: %d %v", bad, code, asked)
		}
	}
	for _, method := range []string{"POST", "PUT", "HEAD", "DELETE"} {
		if code, _ := get(method, "/goproxy/a.com/@v/list"); code != 405 || len(asked) != 0 {
			t.Errorf("%s: %d %v", method, code, asked)
		}
	}
	goTransport = fakeUpstream(func(*http.Request) *http.Response {
		r := answer(200, "x", "")
		r.ContentLength = goMaxZip + 1
		return r
	})
	if code, _ := get("GET", "/goproxy/a.com/@v/v1.0.0.zip"); code != 502 {
		t.Errorf("too big: %d", code)
	}
}

// A body with no stated length that runs over is cut off, so half a file never looks whole.
func TestGoModuleWithNoLengthIsCutOff(t *testing.T) {
	old := goTransport
	t.Cleanup(func() { goTransport = old })
	goTransport = fakeUpstream(func(*http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{}, ContentLength: -1, Body: io.NopCloser(io.LimitReader(zeros{}, goMaxOther+100))}
	})
	req := httptest.NewRequest("GET", "/goproxy/a.com/@v/v1.0.0.info", nil)
	w := httptest.NewRecorder()
	defer func() {
		if recover() != http.ErrAbortHandler {
			t.Error("the connection was not cut")
		}
		if w.Body.Len() > goMaxOther+1 {
			t.Errorf("passed on %d bytes", w.Body.Len())
		}
	}()
	(&proxy{}).ServeHTTP(w, req)
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestGoModuleFetchesAreLimited(t *testing.T) {
	old := goTransport
	t.Cleanup(func() { goTransport = old })
	var now, most atomic.Int32
	release := make(chan struct{})
	goTransport = fakeUpstream(func(*http.Request) *http.Response {
		n := now.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		<-release
		now.Add(-1)
		return answer(200, "x", "")
	})
	p := &proxy{}
	var wg sync.WaitGroup
	for range goAtOnce * 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/goproxy/a.com/@v/list", nil))
		}()
	}
	for deadline := time.Now().Add(5 * time.Second); now.Load() < goAtOnce && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if most.Load() != goAtOnce {
		t.Errorf("%d fetches at once", most.Load())
	}
}

// A real box fetches a module that the module proxy redirects, with checksums on, and still cannot reach the storage host.
func TestBoxFetchesARedirectedGoModule(t *testing.T) {
	needPodman(t)
	dir := t.TempDir()
	out, code := run(t, Spec{Net: NetPackages, Dir: dir, Mounts: []Mount{{Host: dir, Path: dir, Write: true}},
		Env: map[string]string{"GOCACHE": "/tmp/gc", "GOMODCACHE": "/tmp/gm", "GOFLAGS": "-modcacherw"}},
		`go env GOPROXY GOSUMDB && go mod init x 2>&1 && go get modernc.org/sqlite@v1.64.0 2>&1 | tail -3 && grep -c modernc go.sum
python3 -c "import urllib.request as u;u.urlopen('https://storage.googleapis.com/proxy-golang-org-prod/x',timeout=8)" 2>&1 | tail -1`)
	if code != 0 && !strings.Contains(out, "403") || !strings.Contains(out, goEnv) || !strings.Contains(out, "sum.golang.org") ||
		!strings.Contains(out, "added modernc.org/sqlite") && !strings.Contains(out, "upgraded") || !strings.Contains(out, "403 Forbidden") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

// Only the volumes of one check run are swept: never a job's cache, a seed or somebody else's volume.
func TestSweptVolumeNames(t *testing.T) {
	for name, want := range map[string]bool{
		"hx-0123456789abcdef-check": true, "hx-0123456789abcdef-seedtmp": true, "hx-0123456789abcdef-pg": true, "hx-0123456789abcdef-pg-x": false, "hx-0123456789-pg": false, "hx-0123456789ab-check": true,
		"hx-0123456789ab-agent": false, "hx-seed-0123456789ab": false, "hx-codex-home": false, "hexaship-check-go": false, "hx-0123456789abcdef-check-x": false,
	} {
		if throwaway.MatchString(name) != want {
			t.Errorf("%s: swept = %v", name, !want)
		}
	}
}
