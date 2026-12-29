package box

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ask makes one request to the proxy itself, as a box would, with everything a hostile box might add.
func ask(p *proxy, method, target, agent, accept string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/x", strings.NewReader("BODY"))
	path, query, asks := strings.Cut(target, "?")
	req.URL.Path, req.URL.RawQuery, req.URL.ForceQuery = path, query, asks && query == ""
	for _, h := range []string{"Authorization", "Proxy-Authorization", "Cookie", "Npm-Auth-Type", "X-Cargo-Token", "If-None-Match", "Range"} {
		req.Header.Set(h, "SECRET")
	}
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Accept", accept)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)
	return w
}

func upstream(t *testing.T, f fakeUpstream) {
	t.Helper()
	old := registryTransport
	t.Cleanup(func() { registryTransport = old })
	registryTransport = f
}

func TestRegistriesAreOnlyRead(t *testing.T) {
	var asked []*http.Request
	upstream(t, func(r *http.Request) *http.Response {
		asked = append(asked, r)
		return answer(200, "FILE", "")
	})
	relayed := 0
	p := &proxy{hosts: map[string]bool{}, relay: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { relayed++ })}
	for path, want := range map[string]string{
		"/npm/is-odd":                                      "https://registry.npmjs.org/is-odd",
		"/npm/JSONStream":                                  "https://registry.npmjs.org/JSONStream",
		"/npm/is-odd/3.0.1":                                "https://registry.npmjs.org/is-odd/3.0.1",
		"/npm/@types/node":                                 "https://registry.npmjs.org/@types/node",
		"/npm/@types/node/-/node-1.0.0.tgz":                "https://registry.npmjs.org/@types/node/-/node-1.0.0.tgz",
		"/npm/is-odd/-/is-odd-3.0.1.tgz":                   "https://registry.npmjs.org/is-odd/-/is-odd-3.0.1.tgz",
		"/is-odd/-/is-odd-3.0.1.tgz":                       "https://registry.npmjs.org/is-odd/-/is-odd-3.0.1.tgz",
		"/@types/node/-/node-1.0.0.tgz":                    "https://registry.npmjs.org/@types/node/-/node-1.0.0.tgz",
		"/pypi/simple/six/":                                "https://pypi.org/simple/six/",
		"/pypi/pypi/six/json":                              "https://pypi.org/pypi/six/json",
		"/pypi/pypi/six/1.17.0/json":                       "https://pypi.org/pypi/six/1.17.0/json",
		"/pypi/files/packages/ab/cd/ef/six-1.0+x.tar.gz":   "https://files.pythonhosted.org/packages/ab/cd/ef/six-1.0+x.tar.gz",
		"/crates/index/1/a":                                "https://index.crates.io/1/a",
		"/crates/index/2/cc":                               "https://index.crates.io/2/cc",
		"/crates/index/3/l/log":                            "https://index.crates.io/3/l/log",
		"/crates/index/it/oa/itoa":                         "https://index.crates.io/it/oa/itoa",
		"/crates/dl/itoa/itoa-1.0.11.crate":                "https://static.crates.io/crates/itoa/itoa-1.0.11.crate",
		"/crates/dl/serde_json/serde_json-1.0.0+b.1.crate": "https://static.crates.io/crates/serde_json/serde_json-1.0.0+b.1.crate",
		"/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/debian-openssl-3.0.x/schema-engine.gz.sha256":              "https://binaries.prisma.sh/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/debian-openssl-3.0.x/schema-engine.gz.sha256",
		"/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/linux-musl-arm64-openssl-3.0.x/libquery_engine.so.node.gz": "https://binaries.prisma.sh/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/linux-musl-arm64-openssl-3.0.x/libquery_engine.so.node.gz",
	} {
		for _, method := range []string{"GET", "HEAD"} {
			asked = nil
			w := ask(p, method, path, "npm/10", "text/x-SECRET")
			if w.Code != 200 || len(asked) != 1 {
				t.Errorf("%s %s: %d %v", method, path, w.Code, asked)
				continue
			}
			r := asked[0]
			if r.URL.String() != want && r.URL.String() != strings.ReplaceAll(want, "+", "%2B") || r.Method != method {
				t.Errorf("%s %s asked %s %s, want %s", method, path, r.Method, r.URL, want)
			}
			// Nothing of the box's own request goes on.
			if r.Body != nil || r.URL.RawQuery != "" {
				t.Errorf("%s: a body or a query went on", path)
			}
			for k, v := range r.Header {
				if strings.Contains(strings.Join(v, ""), "SECRET") || k != "Accept-Encoding" && k != "Accept" && k != "Referer" {
					t.Errorf("%s: sent on %s: %v", path, k, v)
				}
			}
		}
		for _, method := range []string{"POST", "PUT", "DELETE", "PATCH", "OPTIONS", "PROPFIND"} {
			asked = nil
			if w := ask(p, method, path, "npm/10", ""); w.Code != 405 || len(asked) != 0 || relayed != 0 {
				t.Errorf("%s %s: %d, asked %v, relayed %d", method, path, w.Code, asked, relayed)
			}
		}
	}
	// Where things are published, signed in or searched: not there.
	asked = nil
	for _, path := range []string{
		"/npm/-/whoami", "/npm/-/user/org.couchdb.user:x", "/npm/-/npm/v1/security/audits", "/npm/-/v1/search", "/npm/", "/npm/a/b/c",
		"/npm/is-odd?write=true", "/npm/is-odd?SECRET", "/npm/is-odd?", "/npm/..", "/npm/../x", "/npm/a/..", "/npm/.a", "/npm/@a", "/npm//evil.example/x",
		"/pypi/legacy/", "/pypi/simple/", "/pypi/simple/six", "/pypi/simple/../legacy/", "/pypi/account/login/", "/pypi/pypi", "/pypi/pypi/six",
		"/pypi/files/legacy/", "/pypi/files/packages/../x", "/pypi/files/packages/a/%2e%2e", "/pypi/files/packages/",
		"/crates/api/v1/crates/new", "/crates/api/v1/crates", "/crates/index/", "/crates/index/config.json?x", "/crates/index/it/oa/../x",
		"/crates/dl/itoa/serde-1.0.0.crate", "/crates/dl/itoa/itoa-1.0.0.tar", "/crates/dl/a/b/a-1.crate",
		"/prisma/", "/prisma/all_commits/", "/prisma/all_commits/abc/x/y", "/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/../x/y",
		"/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/linux/.env", "/prisma/upload", "/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/a/b/c",
		"/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/linux/a..b",
		"/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/a/%2e%2e", "/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7//x", "/prisma/all_commits/C2990DCA591CBA766E3B7EF5D9E8A84796E47AB7/a/b",
		"/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/a/b?x", "/prisma/all_commits/c2990dca591cba766e3b7ef5d9e8a84796e47ab7/a/%2fetc",
	} {
		if w := ask(p, "GET", path, "npm/10", ""); w.Code != 404 || len(asked) != 0 {
			t.Errorf("%s: %d %v", path, w.Code, asked)
		}
		asked = nil
		if w := ask(p, "PUT", path, "npm/10", ""); w.Code != 405 || len(asked) != 0 || relayed != 0 {
			t.Errorf("PUT %s: %d %v, relayed %d", path, w.Code, asked, relayed)
		}
	}
	// cargo gets Hexaship's own config, which names no API to publish to.
	if w := ask(p, "GET", "/crates/index/config.json", "cargo", ""); w.Code != 200 || len(asked) != 0 ||
		!strings.Contains(w.Body.String(), "/crates/dl/") || strings.Contains(w.Body.String(), `"api"`) {
		t.Errorf("config.json: %d %s", w.Code, w.Body)
	}
	// The relay still gets what is its own.
	if ask(p, "POST", "/v1/messages", "claude", ""); relayed != 1 {
		t.Error("the model call did not reach the relay")
	}
}

func TestRegistryListsPointHereOnlyWhereTheClientNeedsIt(t *testing.T) {
	const npm = `{"dist":{"tarball":"https://registry.npmjs.org/a/-/a-1.0.0.tgz"},"homepage":"https://registry.npmjs.org/a"}`
	const pypi = `<a href="https://files.pythonhosted.org/packages/ab/a-1.0.tar.gz#sha256=1">a</a> https://pypi.org/x`
	var accept string
	upstream(t, func(r *http.Request) *http.Response {
		accept = r.Header.Get("Accept")
		if r.URL.Host == "pypi.org" {
			return answer(200, pypi, "")
		}
		return answer(200, npm, "")
	})
	p := &proxy{}
	// npm's own client keeps what it reads in package-lock.json, so it reads the truth.
	if w := ask(p, "GET", "/npm/a", "npm/10.9.9 node/v22", "application/vnd.npm.install-v1+json; q=1.0, */*"); w.Body.String() != npm ||
		accept != "application/vnd.npm.install-v1+json" {
		t.Errorf("npm: %s (asked for %q)", w.Body, accept)
	}
	w := ask(p, "GET", "/npm/a", "pnpm/12.26.0", "application/json")
	want := `{"dist":{"tarball":"http://127.0.0.1:3128/npm/a/-/a-1.0.0.tgz"},"homepage":"https://registry.npmjs.org/a"}`
	if w.Body.String() != want || w.Header().Get("Content-Length") != itoa(len(want)) || accept != "" {
		t.Errorf("pnpm: %s (asked for %q)", w.Body, accept)
	}
	w = ask(p, "GET", "/pypi/simple/a/", "pip/25", "application/vnd.pypi.simple.v1+json, text/html; q=0.01")
	if got := w.Body.String(); !strings.Contains(got, `href="http://127.0.0.1:3128/pypi/files/packages/ab/a-1.0.tar.gz#sha256=1"`) ||
		!strings.Contains(got, "https://pypi.org/x") || accept != "application/vnd.pypi.simple.v1+json" {
		t.Errorf("pypi: %s (asked for %q)", got, accept)
	}
}

func TestRegistryRedirectsStayInPlace(t *testing.T) {
	to, asked := "", 0
	upstream(t, func(r *http.Request) *http.Response {
		if asked++; asked == 1 {
			return answer(301, "", to)
		}
		return answer(200, "x", "")
	})
	for location, followed := range map[string]bool{
		"/simple/six/": true, "https://pypi.org/simple/six/": true,
		"/legacy/": false, "/simple/six/?a=b": false, "https://upload.pypi.org/simple/six/": false,
		"http://pypi.org/simple/six/": false, "https://evil.example/simple/six/": false, "https://u@pypi.org/simple/six/": false,
	} {
		to, asked = location, 0
		w := ask(&proxy{}, "GET", "/pypi/simple/Six/", "pip", "")
		if ok := w.Code == 200 && asked == 2; ok != followed || !followed && (w.Code != 502 || asked != 1) {
			t.Errorf("%s: %d after %d", location, w.Code, asked)
		}
	}
}

func TestRegistryAnswersAreLimited(t *testing.T) {
	length := int64(registryMaxMeta + 1)
	upstream(t, func(*http.Request) *http.Response {
		r := answer(200, "x", "")
		r.ContentLength = length
		return r
	})
	if w := ask(&proxy{}, "GET", "/npm/a", "npm/1", ""); w.Code != 502 {
		t.Errorf("too big: %d", w.Code)
	}
	length = registryMaxMeta + 1 // a file may be larger than a list
	upstream(t, func(*http.Request) *http.Response {
		return &http.Response{StatusCode: 500, Status: "500 broken", Header: http.Header{}, Body: io.NopCloser(strings.NewReader("inside"))}
	})
	if w := ask(&proxy{}, "GET", "/npm/a", "npm/1", ""); w.Code != 502 || strings.Contains(w.Body.String(), "inside") {
		t.Errorf("an error: %d %s", w.Code, w.Body)
	}
	// A list with no stated length that runs over is refused, not cut to size.
	upstream(t, func(*http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{}, ContentLength: -1, Body: io.NopCloser(io.LimitReader(zeros{}, registryMaxMeta+100))}
	})
	if w := ask(&proxy{}, "GET", "/pypi/simple/a/", "pip", ""); w.Code != 502 || w.Body.Len() > 1000 {
		t.Errorf("too long a list: %d, %d bytes", w.Code, w.Body.Len())
	}
}

func TestBoxSettingsForPipenvAndUv(t *testing.T) {
	const index = "http://127.0.0.1:3128/pypi/simple/"
	for n, uv := range map[Net]string{NetPackages: index, NetAgent: ""} {
		env := map[string]string{}
		pointAtRegistry(env, n)
		if env["PIPENV_PYPI_MIRROR"] != index || env["PIP_INDEX_URL"] != index || env["UV_DEFAULT_INDEX"] != uv {
			t.Errorf("net %d: pipenv %q, pip %q, uv %q", n, env["PIPENV_PYPI_MIRROR"], env["PIP_INDEX_URL"], env["UV_DEFAULT_INDEX"])
		}
	}
	env := map[string]string{"UV_DEFAULT_INDEX": "mine", "PIPENV_PYPI_MIRROR": "mine"}
	pointAtRegistry(env, NetPackages)
	if env["UV_DEFAULT_INDEX"] != "mine" || env["PIPENV_PYPI_MIRROR"] != "mine" {
		t.Errorf("the caller's own values were replaced: %v", env)
	}
}

// No host that takes an upload may be tunnelled to.
func TestNoTunnelToARegistryThatTakesUploads(t *testing.T) {
	p := &proxy{hosts: map[string]bool{}}
	for _, h := range hostsFor(NetAgent) {
		p.hosts[h] = true
	}
	for _, h := range []string{"registry.npmjs.org", "registry.yarnpkg.com", "pypi.org", "upload.pypi.org", "files.pythonhosted.org", "crates.io", "index.crates.io", "static.crates.io"} {
		req := httptest.NewRequest(http.MethodConnect, "//"+h+":443", nil)
		req.Host = h + ":443"
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Errorf("%s: %d", h, w.Code)
		}
	}
}

// npm names stop at 214 characters, scope included.
func TestAnNpmNameOverNpmsLimitIsRefused(t *testing.T) {
	long := strings.Repeat("a", npmMaxName)
	for path, ok := range map[string]bool{
		"/npm/" + long: true, "/npm/" + long + "a": false,
		"/npm/" + long + "/-/a-1.0.0.tgz": true, "/npm/" + long + "a/-/a-1.0.0.tgz": false,
		"/npm/@s/" + long[3:]: true, "/npm/@s/" + long[2:]: false,
	} {
		if _, got := registryTarget(httptest.NewRequest("GET", path, nil)); got != ok {
			t.Errorf("%d characters %.20s: %v", len(path), path, got)
		}
	}
}
