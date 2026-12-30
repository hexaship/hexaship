package box

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Hosts a box may reach, port 443 only, exact names.
var (
	packageHosts = []string{
		"proxy.golang.org", "sum.golang.org", // Go modules
		// npm, PyPI and crates.io take uploads, so none of their hosts is here: see registry.go.
	}
)

// hostsFor is what a box may open a tunnel to. No AI provider is on it: an agent's model calls go through Spec.Relay.
func hostsFor(Net) []string { return append([]string(nil), packageHosts...) }

// RelayAddr is where a box reaches Spec.Relay, over plain HTTP.
const RelayAddr = "127.0.0.1:3128"

// extraHosts adds allowed names; nothing in production sets it.
var extraHosts []string

// allowPrivate lets tunnels reach non-public addresses. Only tests set it.
var allowPrivate bool

type proxy struct {
	dir   string // private folder holding the socket, mounted into the box; none on macOS, see way.go
	ln    net.Listener
	srv   *http.Server
	hosts map[string]bool
	relay http.Handler // answers plain requests made to the proxy itself; nil: there are none
	// fetch are the hosts a person allowed for the box's repo. They are never tunnelled to: see hosts.go.
	fetch  map[string]bool
	blocks *Blocks // what the box asked for and did not get; nil: not noted

	goSlots  slots
	regSlots registrySlots
}

// shortTemp is where a proxy folder goes when the person's temp folder has too long a path for a socket in it. Only tests
// change it.
var shortTemp = "/tmp"

// proxyBase is the folder to make a proxy folder in. A unix socket's path must be shorter than 108 bytes, and the folder's
// name takes part of that.
func proxyBase() string {
	const room = 108
	// The longest name os.MkdirTemp can give ends in ten digits.
	if len(filepath.Join(os.TempDir(), Owned(proxyPrefix)+"4294967295", "p.sock")) >= room {
		return shortTemp
	}
	return os.TempDir()
}

func startProxy(hosts, fetch []string, relay http.Handler, blocks *Blocks) (*proxy, error) {
	ln, dir, err := listen()
	if err != nil {
		return nil, err
	}
	p := &proxy{dir: dir, ln: ln, hosts: map[string]bool{}, relay: relay, fetch: map[string]bool{}, blocks: blocks}
	for _, h := range fetch {
		p.fetch[h] = true
	}
	for _, h := range append(append([]string(nil), hosts...), extraHosts...) {
		p.hosts[strings.ToLower(h)] = true
	}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: time.Minute}
	go p.srv.Serve(ln)
	return p, nil
}

// listen opens what the proxy serves on: a socket in a private folder, or on macOS a port on loopback.
func listen() (net.Listener, string, error) {
	if onMac() {
		ln, err := net.Listen("tcp4", macListen)
		return ln, "", err
	}
	dir, err := os.MkdirTemp(proxyBase(), Owned(proxyPrefix)+"*")
	if err != nil {
		return nil, "", err
	}
	ln, err := net.Listen("unix", filepath.Join(dir, "p.sock"))
	if err != nil {
		os.RemoveAll(dir)
		return nil, "", err
	}
	return ln, dir, nil
}

// port is the loopback port the proxy listens on, on macOS.
func (p *proxy) port() int { return p.ln.Addr().(*net.TCPAddr).Port }

func (p *proxy) Close() {
	p.srv.Close()
	os.RemoveAll(p.dir)
}

func debugf(format string, a ...any) {
	if os.Getenv("HEXASHIP_BOX_DEBUG") != "" {
		log.Printf("box proxy: "+format, a...)
	}
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if goRequest(r) { // Go modules, see goproxy.go; before the relay, which takes every other plain request
		serveGo(&p.goSlots, w, r)
		return
	}
	if registryRequest(r) { // npm, PyPI and crates.io, see registry.go
		serveRegistry(&p.regSlots, w, r)
		return
	}
	if hostRequest(r) { // hosts a person allowed for this repo, see hosts.go
		p.serveHost(w, r)
		return
	}
	// A request made to the proxy itself (no scheme or host in it) is for the relay. A request to be forwarded has both.
	if p.relay != nil && r.Method != http.MethodConnect && r.URL.Scheme == "" && r.URL.Host == "" {
		p.relay.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodConnect {
		if r.Method == http.MethodGet || r.Method == http.MethodHead { // nothing else would be fetched after a yes
			p.blocks.note(strings.ToLower(r.URL.Hostname()), r.Method, r.URL.EscapedPath())
		}
		http.Error(w, "only CONNECT is allowed", http.StatusMethodNotAllowed)
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		http.Error(w, "bad CONNECT target", http.StatusBadRequest)
		return
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !p.hosts[host] || port != "443" {
		debugf("refused %s", r.Host)
		if port == "443" && !p.hosts[host] {
			p.blocks.note(host, "", "")
		}
		http.Error(w, r.Host+" is not on the allow-list", http.StatusForbidden)
		return
	}
	upstream, err := dial(r.Context(), host, port)
	if err != nil {
		debugf("dial %s: %v", r.Host, err)
		http.Error(w, "cannot reach "+r.Host, http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	hj, ok := w.(http.Hijacker)
	if !ok {
		return
	}
	raw, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer raw.Close()
	var client net.Conn = raw
	if rw != nil && rw.Reader.Buffered() > 0 {
		client = &bufferedConn{Conn: raw, r: rw.Reader}
	}
	client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	// The tunnel must carry TLS for the host that was allowed, so an allowed name cannot front for another one.
	hello, sni, err := readClientHello(client)
	if err != nil || strings.ToLower(strings.TrimSuffix(sni, ".")) != host {
		debugf("refused %s: server name %q", r.Host, sni)
		return
	}
	if _, err := upstream.Write(hello); err != nil {
		return
	}
	debugf("allowed %s", r.Host)
	var wg sync.WaitGroup
	wg.Add(2)
	pipe := func(dst, src net.Conn) {
		defer wg.Done()
		io.Copy(dst, src)
		if c, ok := dst.(interface{ CloseWrite() error }); ok {
			c.CloseWrite()
		}
	}
	go pipe(upstream, client)
	go pipe(client, upstream)
	wg.Wait()
}

var errAbort = errors.New("client hello read")

// recorder keeps every byte read from the client so the ClientHello can be replayed upstream untouched.
type recorder struct {
	net.Conn
	buf bytes.Buffer
}

func (r *recorder) Read(p []byte) (int, error) {
	n, err := r.Conn.Read(p)
	r.buf.Write(p[:n])
	return n, err
}

func (r *recorder) Write([]byte) (int, error) { return 0, errAbort }

// readClientHello reads the client's TLS ClientHello with the standard library's parser, stopping before any reply. It returns
// the exact bytes read and the server name.
func readClientHello(c net.Conn) ([]byte, string, error) {
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	rec := &recorder{Conn: c}
	var sni string
	err := tls.Server(rec, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		sni = h.ServerName
		return nil, errAbort
	}}).Handshake()
	if sni == "" {
		if err == nil {
			err = errors.New("no SNI")
		}
		return nil, "", err
	}
	return rec.buf.Bytes(), sni, nil
}

// dial resolves host itself and dials the address it checked, so the check and the connection cannot disagree.
func dial(ctx context.Context, host, port string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	last := errors.New("no addresses")
	for _, a := range addrs {
		a = a.Unmap()
		if !allowPrivate && !public(a) {
			last = fmt.Errorf("%s resolves to a non-public address", host)
			continue
		}
		c, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(a.String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

var denied = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, s := range []string{
		// IPv4
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		// IPv6
		"::/128", "::1/128", "::ffff:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16",
		"fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
	} {
		ps = append(ps, netip.MustParsePrefix(s))
	}
	return ps
}()

// public reports whether ip is a routable public unicast address: not loopback, private, CGNAT (tailnets), link-local,
// reserved, documentation, translation, tunnelling, multicast or broadcast.
func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() {
		return false
	}
	for _, p := range denied {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// bufferedConn reads what the HTTP server already buffered before reading from the connection itself.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// CloseWrite half-closes the underlying connection, so the tunnel still ends when upstream does.
func (c *bufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
