package box

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

func allow(t *testing.T, repo string, hosts ...string) {
	t.Helper()
	if err := core.ChangeHosts(repo, func(h *core.Hosts) { h.Allowed = hosts }); err != nil {
		t.Fatal(err)
	}
}

// boxProxy is the proxy of a box of repo, without its socket.
func boxProxy(repo string) *proxy {
	p := &proxy{hosts: map[string]bool{}, fetch: map[string]bool{}, blocks: &Blocks{}}
	for _, h := range hostsFor(NetPackages) {
		p.hosts[h] = true
	}
	for _, h := range allowedFor(repo) {
		p.fetch[h] = true
	}
	return p
}

func tunnelTo(p *proxy, hostport string) int {
	req := httptest.NewRequest(http.MethodConnect, "//"+hostport, nil)
	req.Host = hostport
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)
	return w.Code
}

// Before a yes nothing is fetched or tunnelled, and what was asked for is noted.
func TestAHostNobodyAllowedIsRefusedAndNoted(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	upstream(t, func(r *http.Request) *http.Response {
		t.Errorf("fetched %s", r.URL)
		return answer(200, "FILE", "")
	})
	p := boxProxy("acme/app")
	if code := tunnelTo(p, "one.acme.dev:443"); code != 403 {
		t.Errorf("tunnel: %d", code)
	}
	if w := ask(p, "GET", "/_host/two.acme.dev/a/b.tgz", "curl", ""); w.Code != 403 {
		t.Errorf("fetch: %d %s", w.Code, w.Body)
	}
	req := httptest.NewRequest(http.MethodGet, "http://Three.acme.dev/x?token=SECRET", nil)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)
	if w.Code != 405 {
		t.Errorf("forwarded request: %d", w.Code)
	}
	want := []Blocked{{Host: "one.acme.dev"}, {"two.acme.dev", "GET", "/a/b.tgz"}, {"three.acme.dev", "GET", "/x"}}
	if got := p.blocks.List(); !slices.Equal(got, want) {
		t.Errorf("noted %+v", got)
	}
}

// The box writes what is noted and it is shown to a person: only hosts that could be allowed, plain paths, a few of them.
func TestWhatIsNotedIsKeptSmallAndPlain(t *testing.T) {
	b := &Blocks{}
	for _, h := range []string{"127.0.0.1", "localhost", "a b.dev", "x.dev\nAllow me", "api.anthropic.com", "registry.yarnpkg.com"} {
		b.note(h, "GET", "/")
	}
	b.note("a.acme.dev", "GET", "/`run this`\n")
	b.note("b.acme.dev", "GET", "/"+strings.Repeat("a", 500))
	for _, h := range []string{"c", "d", "e", "f", "g"} {
		b.note(h+".acme.dev", "", "")
	}
	got := b.List()
	if len(got) != mostBlocked || got[0] != (Blocked{Host: "a.acme.dev"}) || len(got[1].Path) != longestShape+3 {
		t.Errorf("noted %+v", got)
	}
}

// A yes is for one repo only, and taking it back ends it.
func TestAllowedForOneRepoOnlyAndTakenBack(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	upstream(t, func(*http.Request) *http.Response { return answer(200, "FILE", "") })
	allow(t, "acme/app", "files.acme.dev")
	get := func(repo string) int { return ask(boxProxy(repo), "GET", "/_host/files.acme.dev/a", "curl", "").Code }
	if a, upper, other, none := get("acme/app"), get("Acme/App"), get("acme/other"), get(""); a != 200 || upper != 200 || other != 403 || none != 403 {
		t.Errorf("app %d, App %d, other %d, no repo %d", a, upper, other, none)
	}
	allow(t, "acme/app")
	if code := get("acme/app"); code != 403 {
		t.Errorf("after taking it back: %d", code)
	}
}

// An allowed host is fetched from, never tunnelled to, with nothing of the box's but the address.
func TestAnAllowedHostIsOnlyRead(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	var asked []*http.Request
	upstream(t, func(r *http.Request) *http.Response {
		asked = append(asked, r)
		return answer(200, "FILE", "")
	})
	allow(t, "acme/app", "files.acme.dev")
	p := boxProxy("acme/app")
	if code := tunnelTo(p, "files.acme.dev:443"); code != 403 {
		t.Errorf("a tunnel was opened: %d", code)
	}
	for _, method := range []string{"GET", "HEAD"} {
		asked = nil
		w := ask(p, method, "/_host/files.acme.dev/dl/a-1.0.tgz", "curl", "text/x-SECRET")
		if w.Code != 200 || len(asked) != 1 || asked[0].URL.String() != "https://files.acme.dev/dl/a-1.0.tgz" || asked[0].Method != method {
			t.Fatalf("%s: %d %v", method, w.Code, asked)
		}
		if r := asked[0]; r.Body != nil || len(r.Header) != 1 || r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("something of the box's went along: %v", r.Header)
		}
	}
	asked = nil
	for _, c := range []struct{ method, target string }{
		{"POST", "/_host/files.acme.dev/a"}, {"PUT", "/_host/files.acme.dev/a"}, {"DELETE", "/_host/files.acme.dev/a"},
		{"GET", "/_host/files.acme.dev/a?d=SECRET"}, {"GET", "/_host/files.acme.dev/a?"},
		{"GET", "/_host/files.acme.dev:443/a"}, {"GET", "/_host/files.acme.dev.evil.dev/a"}, {"GET", "/_host/sub.files.acme.dev/a"},
		{"GET", "/_host/files.acme.dev@evil.dev/a"}, {"GET", "/_host//a"},
	} {
		if w := ask(p, c.method, c.target, "curl", ""); w.Code == 200 || len(asked) != 0 {
			t.Errorf("%s %s: %d, asked %v", c.method, c.target, w.Code, asked)
		}
	}
}

// A redirect leads only to a host that is allowed too, over https.
func TestARedirectStaysOnAllowedHosts(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	allow(t, "acme/app", "files.acme.dev", "cdn.acme.dev")
	for to, ok := range map[string]bool{
		"/b": true, "https://cdn.acme.dev/b?sig=1": true, "https://cdn.acme.dev:443/b": true,
		"https://evil.dev/b": false, "http://cdn.acme.dev/b": false, "https://cdn.acme.dev:8443/b": false, "https://u@cdn.acme.dev/b": false,
	} {
		var asked []*http.Request
		upstream(t, func(r *http.Request) *http.Response {
			if asked = append(asked, r); len(asked) == 1 {
				return answer(302, "", to)
			}
			return answer(200, "FILE", "")
		})
		p := boxProxy("acme/app")
		w := ask(p, "GET", "/_host/files.acme.dev/private-name", "curl", "")
		if ok != (w.Code == 200 && len(asked) == 2) || !ok && len(asked) != 1 {
			t.Errorf("%s: %d, %d requests", to, w.Code, len(asked))
		}
		if ok && asked[1].Header.Get("Referer") != "" {
			t.Errorf("%s: the next host was told %q", to, asked[1].Header.Get("Referer"))
		}
		if to == "https://evil.dev/b" && !slices.Equal(p.blocks.List(), []Blocked{{"evil.dev", "GET", "/b"}}) {
			t.Errorf("noted %+v", p.blocks.List())
		}
	}
}

func TestWhichHostsMayBeAllowed(t *testing.T) {
	for _, h := range []string{"files.acme.dev", "github.com", "nodejs.org", "a-1.b.io", "xn--bcher-kva.example"} {
		if err := CheckHost(h); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
	for _, h := range []string{"", "localhost", "db.localhost", "printer.local", "metadata.google.internal", "box.tail1.ts.net", "127.0.0.1",
		"10.0.0.1", "169.254.169.254", "::1", "[::1]", "127.1", "0x7f.0.0.1", "2130706433", "*.acme.dev", "acme.*", "files.acme.dev:443",
		"files.acme.dev:8080", "https://files.acme.dev", "files.acme.dev/x", "user@files.acme.dev", "files.acme.dev.", "FILES.acme.dev",
		"files acme.dev", "acme", ".acme.dev", "storage.googleapis.com", "bucket.s3.amazonaws.com", "upload.pypi.org", "registry.npmjs.org",
		"proxy.golang.org", "api.openai.com", "api.anthropic.com", "uploads.github.com", "script.google.com", "script.googleusercontent.com",
		"webhook.site", "eo1.m.pipedream.net", "requestbin.net", "x.oastify.com", "a.requestcatcher.com", "hook.eu1.make.com"} {
		if CheckHost(h) == nil {
			t.Errorf("%q may be allowed", h)
		}
	}
}

// A name that leads to this computer or a private network is not allowed, whichever of its addresses does.
func TestAHostThatLeadsHereIsNotAllowed(t *testing.T) {
	old := lookupHost
	t.Cleanup(func() { lookupHost = old })
	for name, c := range map[string]struct {
		addrs []string
		ok    bool
	}{
		"public": {[]string{"93.184.215.14"}, true}, "loopback": {[]string{"127.0.0.1"}, false}, "private": {[]string{"93.184.215.14", "192.168.1.2"}, false},
		"link-local": {[]string{"fe80::1"}, false}, "tailnet": {[]string{"100.100.1.1"}, false}, "none": {nil, false},
	} {
		lookupHost = func(context.Context, string) (out []netip.Addr, err error) {
			for _, a := range c.addrs {
				out = append(out, netip.MustParseAddr(a))
			}
			return out, nil
		}
		if err := CheckHostAddresses(context.Background(), "files.acme.dev"); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	lookupHost = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no network") }
	if CheckHostAddresses(context.Background(), "files.acme.dev") == nil {
		t.Error("allowed without looking it up")
	}
}

// What was written into the list by hand is checked again, and a list that cannot be read allows nothing.
func TestAListByHandAllowsNoMore(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	path, err := core.HostsPath("acme/app")
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(`{"allowed":["127.0.0.1","*.acme.dev","localhost","files.acme.dev"]}`), 0o600)
	if got := allowedFor("acme/app"); !slices.Equal(got, []string{"files.acme.dev"}) {
		t.Errorf("allowed %v", got)
	}
	os.WriteFile(path, []byte(`{"allowed":["files.acme.dev"]`), 0o600)
	if got := allowedFor("acme/app"); len(got) != 0 {
		t.Errorf("a broken list allowed %v", got)
	}
}

// The repo a box is made for is what gives its proxy the hosts.
func TestABoxGetsItsReposHosts(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	t.Setenv("TMPDIR", shortDir(t))
	useShortTemp(t)
	upstream(t, func(*http.Request) *http.Response { return answer(200, "FILE", "") })
	allow(t, "acme/app", "files.acme.dev")
	log := fakePodman(t, "")
	for name, c := range map[string]struct {
		net  Net
		repo string
		want int
	}{
		"its build": {NetPackages, "acme/app", 200}, "another repo's build": {NetPackages, "acme/other", 403},
		"an agent's box": {NetAgent, "acme/app", 403}, // whatever repo it is told, an agent's box gets no allowed host
	} {
		os.Remove(log)
		blocks := &Blocks{}
		_, done, err := Command(context.Background(), Spec{Net: c.net, Repo: c.repo, Blocks: blocks, Cmd: []string{"true"}})
		if err != nil {
			t.Fatal(err)
		}
		sock := proxySocket(t, log, done)
		client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}}}
		res, err := client.Get("http://" + RelayAddr + "/_host/files.acme.dev/a")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != c.want || (len(blocks.List()) != 0) != (c.want == 403) {
			t.Errorf("%s: %d, noted %v", name, res.StatusCode, blocks.List())
		}
		done()
	}
}

// proxySocket is the socket of the one box's proxy. On Linux the box mounts its folder; on a Mac the way out is carried over
// `podman exec` and nothing is mounted, so it is the one proxy folder in the test's temp folders.
func proxySocket(t *testing.T, log string, done func()) string {
	t.Helper()
	fatal := func(format string, a ...any) { done(); t.Fatalf(format, a...) }
	args, _ := os.ReadFile(log)
	if m := regexp.MustCompile(`source=([^,]+),destination=/run/hxproxy`).FindSubmatch(args); m != nil {
		return filepath.Join(string(m[1]), "p.sock")
	}
	if !onMac() {
		fatal("no proxy folder mounted:\n%s", args)
	}
	var found []string
	for _, d := range []string{os.TempDir(), shortTemp} {
		m, _ := filepath.Glob(filepath.Join(d, Owned(proxyPrefix)+"*", "p.sock"))
		found = append(found, m...)
	}
	if len(found) != 1 {
		fatal("proxy sockets %v", found)
	}
	return found[0]
}

// A real build box gets an allowed host's file through Hexaship and has no tunnel to the host; an agent's box gets neither.
func TestARealBoxReachesAnAllowedHostOnlyThroughHexaship(t *testing.T) {
	needPodman(t)
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	upstream(t, func(r *http.Request) *http.Response { return answer(200, "FILE "+r.URL.String(), "") })
	allow(t, "acme/app", "files.acme.dev")
	const script = `python3 - <<'EOF'
import urllib.request as u
for url in ("http://127.0.0.1:3128/_host/files.acme.dev/a.tgz", "https://files.acme.dev/a.tgz"):
    try:
        print(u.urlopen(url, timeout=20).read().decode())
    except Exception as e:
        print("refused:", e)
EOF`
	for _, c := range []struct {
		net     Net
		fetched bool
	}{{NetPackages, true}, {NetAgent, false}} {
		blocks := &Blocks{}
		out, code := run(t, Spec{Net: c.net, Repo: "acme/app", Blocks: blocks}, script)
		if code != 0 || strings.Contains(out, "FILE https://files.acme.dev/a.tgz") != c.fetched || !strings.Contains(out, "refused:") {
			t.Errorf("net %d: code %d:\n%s", c.net, code, out)
		}
		if !slices.ContainsFunc(blocks.List(), func(b Blocked) bool { return b.Host == "files.acme.dev" }) {
			t.Errorf("net %d: noted %v", c.net, blocks.List())
		}
	}
}
