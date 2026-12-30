package box

// Hosts a person allowed for one repo, besides the package registries, for its build and test boxes only: an agent's box
// gets none. Nothing here opens a tunnel: a box asks the proxy in
// this process at /_host/<host>/<path>, and this process fetches, as for the registries (registry.go): GET and HEAD only,
// nothing of the box's request but the path passed on (no header, no query, no body), public addresses only.
//
// What a box asks for and may not have is noted, so the person can be asked about it (package check).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/hexaship/hexaship/internal/core"
)

const (
	// hostPrefix starts with a mark no npm name can start with, so it is never taken for a package's file (registry.go).
	hostPrefix   = "/_host/"
	hostAccept   = 5  // redirects followed for one file
	mostBlocked  = 5  // different hosts noted for one box
	longestShape = 80 // of a path that is noted
)

// HostURL is where a box asks for the files of an allowed host.
func HostURL(host string) string { return registryBase + hostPrefix + host + "/" }

// hostName is one exact DNS name with at least two labels. The last starts with a letter, so no spelling of an IP address
// matches.
var hostName = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// Names and endings that are never allowed, each with what to tell the person. A name also covers what is under it.
var refusedHosts = []struct {
	why   string
	names []string
}{
	{"is a name for this computer or a private network", []string{"localhost", "local", "internal", "lan", "home", "corp", "arpa", "ts.net", "onion"}},
	{"is already fetched by Hexaship, so there is nothing to allow", []string{"proxy.golang.org", "sum.golang.org", "registry.npmjs.org",
		"pypi.org", "files.pythonhosted.org", "index.crates.io", "static.crates.io", "binaries.prisma.sh"}},
	{"takes uploads", []string{"registry.yarnpkg.com", "upload.pypi.org", "test.pypi.org", "upload.test.pypi.org", "crates.io",
		"api.github.com", "uploads.github.com", "gist.github.com", "pastebin.com", "transfer.sh"}},
	// Where anyone can have an address of their own and read what is sent to it: request catchers, hooks, web scripts.
	{"lets anyone collect what is sent to an address of their own on it", []string{"webhook.site", "webhook.cool", "requestbin.com",
		"requestbin.net", "requestcatcher.com", "pipedream.net", "hookb.in", "beeceptor.com", "mockbin.io", "ptsv2.com", "ptsv3.com",
		"typedwebhook.tools", "oastify.com", "burpcollaborator.net", "interact.sh", "oast.pro", "oast.live", "oast.site", "oast.online",
		"oast.fun", "oast.me", "canarytokens.com", "script.google.com", "script.googleusercontent.com", "hooks.zapier.com",
		"make.com", "hooks.slack.com", "discord.com", "discordapp.com", "api.telegram.org"}},
	{"is shared storage where anyone can have a space of their own and take uploads", []string{"storage.googleapis.com",
		"amazonaws.com", "blob.core.windows.net", "r2.cloudflarestorage.com", "r2.dev", "digitaloceanspaces.com"}},
	{"is an AI provider, which a box reaches only through Hexaship's relay", []string{"anthropic.com", "claude.ai", "openai.com", "chatgpt.com"}},
}

// CheckHost says why host may not be allowed, nil when it may. It asks nothing of the network.
func CheckHost(host string) error {
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return fmt.Errorf("%q is an IP address. Allow a host by its name, like files.example.org", host)
	}
	// A name under one of the private endings is refused as that, also when it has one label only (localhost).
	for _, r := range refusedHosts {
		for _, n := range r.names {
			if host == n || strings.HasSuffix(host, "."+n) {
				return fmt.Errorf("%s %s", host, r.why)
			}
		}
	}
	if len(host) > 253 || !hostName.MatchString(host) {
		return fmt.Errorf("%q is not one exact host name. Write only the name, like files.example.org: no https://, no port, no path and no *", host)
	}
	return nil
}

// lookupHost finds a host's addresses. Tests replace it.
var lookupHost = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// CheckHostAddresses refuses a name that leads to this computer or a private network. Each fetch checks again (dial).
func CheckHostAddresses(ctx context.Context, host string) error {
	addrs, err := lookupHost(ctx, host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("could not look up %s, so it was not allowed. Check the name and your connection, then try again", host)
	}
	for _, a := range addrs {
		if !public(a) {
			return fmt.Errorf("%s leads to %s, an address on this computer or a private network", host, a.Unmap())
		}
	}
	return nil
}

// allowedFor is the hosts a box of repo may have files from. It is read on this computer when the box is made, never from
// the change. A list that cannot be read allows nothing, and what was written into it by hand is checked again.
func allowedFor(repo string) []string {
	if repo == "" {
		return nil
	}
	h, err := core.ReadHosts(repo)
	if err != nil {
		debugf("%v", err)
		return nil
	}
	return slices.DeleteFunc(h.Allowed, func(host string) bool { return CheckHost(host) != nil })
}

// Blocked is a host a box asked for and was not given. Method and Path are empty for an HTTPS connection, which is
// encrypted: only the host is seen.
type Blocked struct{ Host, Method, Path string }

// Blocks collects what one box, or the boxes of one step, asked for and did not get.
type Blocks struct {
	mu   sync.Mutex
	list []Blocked
}

var (
	pathShape   = regexp.MustCompile(`^/[A-Za-z0-9._~%+/-]*$`) // no @: what is noted may reach a comment on GitHub
	methodShape = regexp.MustCompile(`^[A-Z]{3,7}$`)
)

// note keeps one refusal. The box chooses every word of it, and it is shown to a person: a host that could not be allowed
// is not noted, a path is noted only in a plain shape, and there is no room for more than a few.
func (b *Blocks) note(host, method, path string) {
	if b == nil || CheckHost(host) != nil {
		return
	}
	if !methodShape.MatchString(method) || !pathShape.MatchString(path) {
		method, path = "", ""
	}
	if len(path) > longestShape {
		path = path[:longestShape] + "..."
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, x := range b.list {
		if x.Host == host {
			if x.Path == "" {
				b.list[i] = Blocked{host, method, path}
			}
			return
		}
	}
	if len(b.list) < mostBlocked {
		b.list = append(b.list, Blocked{host, method, path})
	}
}

// List is what was noted so far.
func (b *Blocks) List() []Blocked {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.list)
}

// hostRequest reports whether a plain request is for an allowed host, so that it never falls through to the relay.
func hostRequest(r *http.Request) bool {
	return r.Method != http.MethodConnect && r.URL.Scheme == "" && r.URL.Host == "" && strings.HasPrefix(r.URL.Path, hostPrefix)
}

var errSentElsewhere = errors.New("sent to a host that is not allowed for this repository")

func (p *proxy) serveHost(w http.ResponseWriter, r *http.Request) {
	debugf("host %s %s", r.Method, r.URL.Path)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "files can only be downloaded from a box, never sent", http.StatusMethodNotAllowed)
		return
	}
	host, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), hostPrefix), "/")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.Error(w, "only a file's address is passed on, without a query", http.StatusNotFound)
		return
	}
	if !p.fetch[host] {
		p.blocks.note(host, r.Method, "/"+rest)
		http.Error(w, "Hexaship does not fetch from "+host+" for this box", http.StatusForbidden)
		return
	}
	u, err := url.Parse("https://" + host + "/" + rest)
	if err != nil || u.Host != host || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		http.NotFound(w, r)
		return
	}
	serveFetch(&p.regSlots, w, r, registryFetch{url: *u, max: registryMaxFile, follow: p.hostRedirect(r.Method)})
}

// hostRedirect follows a redirect only over https to a host that is itself allowed for this repo. The address is the one
// that host's server wrote, query and all; the box has no say in it.
func (p *proxy) hostRedirect(method string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		u := req.URL
		req.Header.Del("Referer") // it would tell the next host what the box asked the first one for
		if len(via) > hostAccept || u.Scheme != "https" || u.User != nil || u.Port() != "" && u.Port() != "443" {
			return errors.New("the host sent us somewhere else")
		}
		if host := strings.ToLower(u.Hostname()); !p.fetch[host] {
			p.blocks.note(host, method, u.EscapedPath())
			return fmt.Errorf("%w: %s", errSentElsewhere, host)
		}
		return nil
	}
}
