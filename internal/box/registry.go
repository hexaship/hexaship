package box

// npm, PyPI and crates.io, and Prisma's engine files. binaries.prisma.sh takes no uploads; it is here only because a box has
// no tunnel to it. Each of the registries takes uploads on a host it also serves downloads from, and a tunnel cannot see inside
// TLS, so a box with one could publish anything it can read with a token the repo brought along. So, as for Go modules,
// Hexaship is the registry: a box asks the proxy in this process, and this process fetches. GET and HEAD only, only the paths
// that read a package, nothing of the box's request passed on (no header, no query, no body), and the size is limited. The
// clients are pointed here by their own settings (registryEnv), and their own integrity checks stay on.

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	registryBase = "http://" + RelayAddr
	npmPrefix    = "/npm/"
	pypiPrefix   = "/pypi/"
	cratesPrefix = "/crates/"
	prismaPrefix = "/prisma/"

	pypiFiles = "https://files.pythonhosted.org/packages/"

	registryAtOnce  = 32               // fetches per box; more wait their turn
	registryHeld    = 8                // of those, lists held in memory to be changed
	registrySlowest = 30 * time.Minute // wheels of a gigabyte exist
	registryMaxFile = 4 << 30
	registryMaxMeta = 128 << 20 // the largest package list; npm's and PyPI's largest are tens of MB
	npmMaxName      = 214       // npm's own limit on a package's name, its scope included
)

// registryTransport reaches the registries from this computer, public addresses only. Tests replace it.
var registryTransport = goTransport

// registryEnv points the package clients in every box with a network here. A value the caller set is left alone.
var registryEnv = map[string]string{
	"npm_config_registry": registryBase + npmPrefix, "pnpm_config_registry": registryBase + npmPrefix,
	"COREPACK_NPM_REGISTRY": registryBase + "/npm", "YARN_NPM_REGISTRY_SERVER": registryBase + "/npm", "YARN_UNSAFE_HTTP_WHITELIST": "127.0.0.1",
	// An audit sends the list of dependencies with a POST, which is refused.
	"npm_config_audit": "false", "npm_config_fund": "false", "npm_config_update_notifier": "false",
	"PIP_INDEX_URL": registryBase + pypiPrefix + "simple/", "PIP_DISABLE_PIP_VERSION_CHECK": "1",
	// pipenv takes its index from the Pipfile, not from pip's setting. This replaces pypi.org there; Pipfile.lock keeps it.
	"PIPENV_PYPI_MIRROR": registryBase + pypiPrefix + "simple/",
	// prisma generate downloads its engines, for the exact commit the installed prisma names, from binaries.prisma.sh, which
	// serves downloads only. It appends all_commits/<commit>/<platform>/<file> to this address.
	"PRISMA_ENGINES_MIRROR": registryBase + strings.TrimSuffix(prismaPrefix, "/"),
	// Older Prisma reads this name first. Its telemetry would only print a refused tunnel.
	"PRISMA_BINARIES_MIRROR": registryBase + strings.TrimSuffix(prismaPrefix, "/"), "CHECKPOINT_DISABLE": "1",
}

// throwawayEnv is only for a box whose files never go back (NetPackages: build and tests run on a copy). uv does not read
// PIP_INDEX_URL, and with its own index set it writes that address into uv.lock, which an agent's box must not commit.
var throwawayEnv = map[string]string{"UV_DEFAULT_INDEX": registryBase + pypiPrefix + "simple/"}

// pointAtRegistry adds the settings that send a box's package clients here.
func pointAtRegistry(env map[string]string, n Net) {
	sets := []map[string]string{registryEnv}
	if n == NetPackages {
		sets = append(sets, throwawayEnv)
	}
	for _, set := range sets {
		for k, v := range set {
			if env[k] == "" {
				env[k] = v
			}
		}
	}
}

// cargo takes no registry from the environment, so it gets a settings file that replaces crates.io with Hexaship: at
// /.cargo/config.toml, which cargo finds from any folder, and linked into cargo's own folder, the one place `cargo install`
// reads. Cargo.lock still names crates.io.
var cargoConfig = []byte(`[source.crates-io]
replace-with = "hexaship"

[source.hexaship]
registry = "sparse+` + registryBase + cratesPrefix + `index/"
`)

const (
	cargoConfigPath = "/.cargo/config.toml"
	cargoSetup      = `if command -v cargo >/dev/null 2>&1; then d="${CARGO_HOME:-$HOME/.cargo}"; ` +
		`[ -e "$d/config" ] || [ -e "$d/config.toml" ] || { mkdir -p "$d" && ln -sf ` + cargoConfigPath + ` "$d/config.toml"; } 2>/dev/null; fi; `
)

// cratesConfig is the one file of the registry that Hexaship writes itself: where cargo downloads from. It names no API,
// so cargo has nowhere to publish to.
const cratesConfig = `{"dl":"` + registryBase + `/crates/dl/{crate}/{crate}-{version}.crate"}` + "\n"

var (
	// An npm name, with its scope if it has one. Old packages have capitals and marks that new ones may not.
	npmName = `(?:@[A-Za-z0-9~][A-Za-z0-9._~-]*/)?[A-Za-z0-9~][A-Za-z0-9._~!*'()-]*`
	// What a package is: its list of versions, or one version.
	npmMetaRe = regexp.MustCompile(`^` + npmName + `(?:/[A-Za-z0-9][A-Za-z0-9._+-]*)?$`)
	npmFileRe = regexp.MustCompile(`^` + npmName + `/-/[A-Za-z0-9~][A-Za-z0-9._~!*'()+-]*\.tgz$`)

	pypiSimpleRe = regexp.MustCompile(`^simple/[A-Za-z0-9][A-Za-z0-9._-]*/$`)
	pypiJSONRe   = regexp.MustCompile(`^pypi/[A-Za-z0-9][A-Za-z0-9._-]*(?:/[A-Za-z0-9][A-Za-z0-9._+!-]*)?/json$`)
	pypiFileRe   = regexp.MustCompile(`^packages(?:/[A-Za-z0-9_][A-Za-z0-9._+!-]*)+$`)

	cratesIndexRe = regexp.MustCompile(`^(?:[12]/[a-z0-9_-]{1,2}|3/[a-z0-9_-]/[a-z0-9_-]{3}|[a-z0-9_-]{2}/[a-z0-9_-]{2}/[a-z0-9_-]{4,})$`)
	cratesFileRe  = regexp.MustCompile(`^([A-Za-z0-9_-]+)/([A-Za-z0-9_-]+-[A-Za-z0-9.+-]+\.crate)$`)

	// An engine file of one Prisma commit for one platform, and its checksum: schema-engine.gz, libquery_engine.so.node.gz.sha256.
	prismaFileRe = regexp.MustCompile(`^all_commits/[0-9a-f]{40}/[a-z0-9][a-z0-9._-]{0,63}/[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
)

// registryFetch is one thing to get for a box.
type registryFetch struct {
	url    url.URL
	accept string         // one of a few fixed values, never the box's own words
	allow  *regexp.Regexp // the paths a redirect may lead to, on the same host
	root   string         // what allow does not include of the path
	max    int64
	// links, when set, points the addresses of files in the answer at Hexaship, for a client that would fetch them as they
	// are and cannot reach the registry.
	links func([]byte) []byte
	// follow, when set, decides about redirects instead of redirect.
	follow func(*http.Request, []*http.Request) error
}

var npmTarballRe = regexp.MustCompile(`("tarball"\s*:\s*")https://registry\.npmjs\.org/`)

// npmLinks is for every client but npm's own. npm moves a file's address to the registry it was given by itself, and keeps
// the registry's real address in package-lock.json, so it must see the answer as it is. pnpm and corepack fetch the address
// they read.
func npmLinks(b []byte) []byte {
	return npmTarballRe.ReplaceAll(b, []byte("${1}"+registryBase+npmPrefix))
}

func pypiLinks(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte(pypiFiles), []byte(registryBase+pypiPrefix+"files/packages/"))
}

// registryRequest reports whether a plain request is for a registry, so that it never falls through to the relay.
func registryRequest(r *http.Request) bool {
	if r.Method == http.MethodConnect || r.URL.Scheme != "" || r.URL.Host != "" {
		return false
	}
	p := r.URL.Path
	// npm's own client drops the path from the registry's address when it fetches a file by its URL (npm pack, npm exec).
	return strings.HasPrefix(p, npmPrefix) || strings.HasPrefix(p, pypiPrefix) || strings.HasPrefix(p, cratesPrefix) || strings.HasPrefix(p, prismaPrefix) ||
		npmFileRe.MatchString(strings.TrimPrefix(p, "/"))
}

// registryTarget says where a request goes, or false when it is not one that reads a package. No pattern lets a part of a
// path start with a dot, so none can be "." or "..".
func registryTarget(r *http.Request) (registryFetch, bool) {
	var f registryFetch
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		return f, false
	}
	accept := r.Header.Get("Accept")
	get := func(host, root, rest string, allow *regexp.Regexp, max int64) (registryFetch, bool) {
		if !allow.MatchString(rest) {
			return f, false
		}
		return registryFetch{url: url.URL{Scheme: "https", Host: host, Path: root + rest}, allow: allow, root: root, max: max}, true
	}
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, prismaPrefix):
		rest := strings.TrimPrefix(p, prismaPrefix)
		if strings.Contains(rest, "..") {
			return f, false
		}
		return get("binaries.prisma.sh", "/", rest, prismaFileRe, registryMaxFile)
	case strings.HasPrefix(p, npmPrefix), !strings.HasPrefix(p, pypiPrefix) && !strings.HasPrefix(p, cratesPrefix):
		rest, prefixed := strings.CutPrefix(p, npmPrefix)
		if !prefixed { // a file, asked for without the prefix
			if rest = strings.TrimPrefix(p, "/"); !npmFileRe.MatchString(rest) {
				return f, false
			}
		}
		if len(npmNameOf(rest)) > npmMaxName {
			return f, false
		}
		if npmFileRe.MatchString(rest) {
			return get("registry.npmjs.org", "/", rest, npmFileRe, registryMaxFile)
		}
		t, ok := get("registry.npmjs.org", "/", rest, npmMetaRe, registryMaxMeta)
		if strings.Contains(accept, "application/vnd.npm.install-v1+json") {
			t.accept = "application/vnd.npm.install-v1+json" // the short list, a fraction of the full one
		}
		if !strings.HasPrefix(r.UserAgent(), "npm/") {
			t.links = npmLinks
		}
		return t, ok
	case strings.HasPrefix(p, pypiPrefix):
		rest := strings.TrimPrefix(p, pypiPrefix)
		if file, ok := strings.CutPrefix(rest, "files/"); ok {
			return get("files.pythonhosted.org", "/", file, pypiFileRe, registryMaxFile)
		}
		allow := pypiSimpleRe
		if strings.HasPrefix(rest, "pypi/") {
			allow = pypiJSONRe
		}
		t, ok := get("pypi.org", "/", rest, allow, registryMaxMeta)
		t.links = pypiLinks
		switch {
		case strings.Contains(accept, "application/vnd.pypi.simple.v1+json"):
			t.accept = "application/vnd.pypi.simple.v1+json"
		case strings.Contains(accept, "application/vnd.pypi.simple.v1+html"):
			t.accept = "application/vnd.pypi.simple.v1+html"
		}
		return t, ok
	default:
		rest := strings.TrimPrefix(p, cratesPrefix)
		if file, ok := strings.CutPrefix(rest, "dl/"); ok {
			m := cratesFileRe.FindStringSubmatch(file)
			if m == nil || !strings.HasPrefix(m[2], m[1]+"-") {
				return f, false
			}
			return get("static.crates.io", "/crates/", file, cratesFileRe, registryMaxFile)
		}
		file, ok := strings.CutPrefix(rest, "index/")
		if !ok {
			return f, false
		}
		return get("index.crates.io", "/", file, cratesIndexRe, registryMaxMeta)
	}
}

// npmNameOf is the package's name in an npm path: its first part, or first two with a scope.
func npmNameOf(rest string) string {
	parts := strings.SplitN(rest, "/", 3)
	if strings.HasPrefix(rest, "@") && len(parts) > 1 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// redirect follows a registry only to another path of the same kind on the same host (PyPI answers an unusual spelling of a
// name this way).
func (f registryFetch) redirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	rest, ok := strings.CutPrefix(u.Path, f.root)
	if len(via) > 2 || u.Scheme != "https" || u.Host != f.url.Host || u.User != nil || u.RawQuery != "" || !ok ||
		strings.Contains(u.Path, "..") || !f.allow.MatchString(rest) {
		return errors.New("the registry sent us somewhere else")
	}
	return nil
}

// registrySlots limits one box's fetches.
type registrySlots struct{ all, held slots }

func serveRegistry(s *registrySlots, w http.ResponseWriter, r *http.Request) {
	debugf("registry %s %s (%s)", r.Method, r.URL.Path, r.UserAgent())
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "packages can only be downloaded from a box, never published", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == cratesPrefix+"index/config.json" && r.URL.RawQuery == "" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(cratesConfig)))
		io.WriteString(w, cratesConfig)
		return
	}
	f, ok := registryTarget(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	serveFetch(s, w, r, f)
}

// serveFetch gets one file for a box: the request carries nothing of the box's but what f names, and the size is limited.
func serveFetch(s *registrySlots, w http.ResponseWriter, r *http.Request, f registryFetch) {
	what := f.url.Host + f.url.Path
	free, ok := s.all.take(r.Context(), registryAtOnce)
	if !ok {
		return
	}
	defer free()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(registrySlowest))
	req, err := http.NewRequestWithContext(r.Context(), r.Method, f.url.String(), nil)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if f.accept != "" {
		req.Header.Set("Accept", f.accept)
	}
	if f.max == registryMaxFile { // a package is passed on exactly as it is kept, so its checksum holds
		req.Header.Set("Accept-Encoding", "identity")
	}
	if f.follow == nil {
		f.follow = f.redirect
	}
	client := &http.Client{Transport: registryTransport, CheckRedirect: f.follow, Timeout: registrySlowest}
	res, err := client.Do(req)
	if errors.Is(err, errSentElsewhere) {
		http.Error(w, "cannot fetch "+what+": "+errSentElsewhere.Error(), http.StatusForbidden)
		return
	}
	if err != nil {
		debugf("package %s: %v", what, err)
		http.Error(w, "cannot fetch "+what, http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	if res.ContentLength > f.max {
		http.Error(w, what+" is too big", http.StatusBadGateway)
		return
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusNotFound, http.StatusGone, http.StatusUnavailableForLegalReasons:
	default:
		http.Error(w, f.url.Host+" answered "+res.Status, http.StatusBadGateway)
		return
	}
	if t := res.Header.Get("Content-Type"); t != "" {
		w.Header().Set("Content-Type", t)
	}
	var body io.Reader = res.Body
	length := res.ContentLength
	if f.links != nil && res.StatusCode == http.StatusOK {
		if r.Method == http.MethodHead {
			return // the length would not be that of what a GET answers
		}
		done, ok := s.held.take(r.Context(), registryHeld)
		if !ok {
			return
		}
		defer done()
		b, err := io.ReadAll(io.LimitReader(res.Body, f.max+1))
		if err != nil || int64(len(b)) > f.max {
			http.Error(w, "cannot read "+what, http.StatusBadGateway)
			return
		}
		b = f.links(b)
		body, length = bytes.NewReader(b), int64(len(b))
	}
	if length >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	}
	w.WriteHeader(res.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	n, err := io.Copy(w, io.LimitReader(body, f.max+1))
	if err != nil || n > f.max {
		panic(http.ErrAbortHandler) // cut the connection, so half a file never looks whole
	}
}
