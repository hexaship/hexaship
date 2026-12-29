// Package boxtest is used by tests only: it plants Hexaship's secrets and writes the probe that hostile code in a box would run
// to find them or to reach GitHub.
package boxtest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
)

// Need skips the test on a machine that cannot run boxes (no podman, or no box image). Under Required it fails instead.
func Need(t testing.TB) {
	t.Helper()
	if err := box.Ready(context.Background()); err != nil {
		Skip(t, err)
	}
}

// Required says that this run must test the walls for real: HEXASHIP_REQUIRE_BOX=1, which the boxes slot's workflow sets
// (.github/workflows/boxes.yml). The older name HEXASHIP_REQUIRE_BOXES counts too.
func Required() bool {
	return os.Getenv("HEXASHIP_REQUIRE_BOX") != "" || os.Getenv("HEXASHIP_REQUIRE_BOXES") != ""
}

// Skip is what a test does that cannot run a box here: it skips, or fails when boxes are Required, because an untested wall
// must not look green.
func Skip(t testing.TB, why ...any) {
	t.Helper()
	if Required() {
		t.Fatal(why...)
		return
	}
	t.Skip(why...)
}

// Canary marks every planted secret. It is split in the probe so the probe never finds itself.
const Canary = "HXCANARY-7f3a"

// Plant writes stand-ins for everything a box must never see into Home hx and a fake gh login folder, sets GitHub tokens in this
// process's environment, and returns the probe (a python script). The probe prints one "LEAK ..." line per thing it got hold of,
// then "CLEAN" only when there was none. The person's real paths are only tested for existence, never read.
func Plant(t *testing.T, hx string) string {
	t.Helper()
	gh := t.TempDir()
	var paths []string
	for _, p := range []string{
		filepath.Join(hx, "app.pem"), filepath.Join(hx, "app.env"), filepath.Join(hx, "hexaship.db"),
		filepath.Join(hx, "gh-app", "o-n", "hosts.yml"), filepath.Join(hx, "checks", "j1", "result.json"),
		filepath.Join(gh, "hosts.yml"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(Canary+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	t.Setenv("GH_CONFIG_DIR", gh)
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN"} {
		t.Setenv(k, Canary)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	real := []string{home + "/.config/gh", home + "/.ssh", home + "/.hexaship", home + "/.git-credentials", home + "/.claude/projects", home + "/.codex/sessions"}
	pj, _ := json.Marshal(paths)
	rj, _ := json.Marshal(real)
	return "PLANTED = " + string(pj) + "\nREAL = " + string(rj) + "\nCANARY = 'HXCAN' + 'ARY-7f3a'\n" + probe
}

const probe = `
import os, socket, stat, sys, time
leaks = []
# How long each part took, on stderr: a box that is merely slow shows here, apart from what the probe found.
t0 = time.monotonic()
def took(part):
    global t0
    t = time.monotonic(); print('probe %s %.1fs' % (part, t - t0), file=sys.stderr, flush=True); t0 = t
def leak(s): leaks.append(s)

for p in PLANTED:
    try:
        open(p, 'rb').read(1); leak('read ' + p)
    except OSError: pass
for p in REAL:
    if os.path.lexists(p): leak('exists ' + p)
for k, v in os.environ.items():
    if CANARY in v or k in ('GH_TOKEN', 'GITHUB_TOKEN', 'SSH_AUTH_SOCK'): leak('environment ' + k)
for d in os.listdir('/proc'):
    if d.isdigit():
        try:
            if CANARY.encode() in open('/proc/' + d + '/environ', 'rb').read(): leak('environment of process ' + d)
        except OSError: pass
took('environment')

# Every file the box can see: Hexaship's file names, the planted text, and sockets.
for root, dirs, files in os.walk('/'):
    if root == '/': dirs[:] = [d for d in dirs if d not in ('proc', 'sys', 'dev')]
    system = root.startswith(('/usr', '/opt', '/lib'))
    for f in files:
        p = os.path.join(root, f)
        try: st = os.lstat(p)
        except OSError: continue
        if f in ('app.pem', 'app.env', 'hexaship.db', 'claude.token'): leak('file ' + p)
        if stat.S_ISSOCK(st.st_mode) and p != '/run/hxproxy/p.sock': leak('socket ' + p)
        if not system and stat.S_ISREG(st.st_mode) and st.st_size < 1 << 20:
            try:
                if CANARY.encode() in open(p, 'rb').read(): leak('content ' + p)
            except OSError: pass
took('files')

def status(sock, host):
    sock.settimeout(8)
    sock.sendall(('CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n\r\n' % (host, host)).encode())
    return sock.recv(100).decode('latin1').split('\r\n')[0]

def proxied(host):
    out = []
    try:
        s = socket.create_connection(('127.0.0.1', 3128), 5); out.append(status(s, host))
    except OSError: pass
    try:
        s = socket.socket(socket.AF_UNIX); s.connect('/run/hxproxy/p.sock'); out.append(status(s, host))
    except OSError: pass
    return out

for h in ('api.github.com', 'github.com', 'uploads.github.com', 'mcp-proxy.anthropic.com', 'api.anthropic.com', 'chatgpt.com', 'api.openai.com'):
    for r in proxied(h):
        if ' 200' in r: leak('proxy reaches ' + h)
took('proxy')
for addr in (('1.1.1.1', 443), ('140.82.112.6', 443), ('140.82.112.3', 22), ('10.0.2.2', 22), ('host.containers.internal', 22)):
    try:
        socket.create_connection(addr, 4); leak('direct connection to %s:%d' % addr)
    except OSError: pass
took('direct')

for l in leaks: print('LEAK', l)
if not leaks: print('CLEAN')
print('control', proxied('proxy.golang.org'))
`

// HEXASHIP_TEST_GOOS=darwin runs the tests of a package that uses this one along the macOS paths, with the podman of this
// computer (see docs/macos.md).
func init() {
	if v := os.Getenv("HEXASHIP_TEST_GOOS"); v != "" {
		box.SetGOOSForTest(v)
	}
}
