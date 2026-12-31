package box

// The macOS paths, run on Linux by setting goos. Nothing here has run on a Mac.
// The whole box suite takes the same paths with real podman when HEXASHIP_TEST_GOOS=darwin.

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if v := os.Getenv("HEXASHIP_TEST_GOOS"); v != "" {
		SetGOOSForTest(v)
	}
	os.Exit(m.Run())
}

func as(t *testing.T, system string) {
	t.Helper()
	t.Cleanup(SetGOOSForTest(system))
}

// fakePodman points Podman at a shell script for one test and returns the file its arguments are logged to.
func fakePodman(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "podman")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" >>'"+log+"'\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := Podman
	Podman = bin
	t.Cleanup(func() { Podman = old })
	return log
}

// shortDir is a folder a unix socket fits in, however long TMPDIR or the test's name is: its path has a small limit.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// The disk decides, not the spelling: what a login folder links to, or what is reached by another way, is the same folder.
func TestMacMountRulesGoByTheFolderItself(t *testing.T) {
	uh := resolve(t.TempDir())
	t.Setenv("HOME", uh)
	t.Setenv("HEXASHIP_HOME", filepath.Join(uh, ".hexaship"))
	for _, d := range []string{"dotfiles/aws", ".hexaship/work/j1", "other"} {
		if err := os.MkdirAll(filepath.Join(uh, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(old, name string) {
		if err := os.Symlink(filepath.Join(uh, old), filepath.Join(uh, name)); err != nil {
			t.Fatal(err)
		}
	}
	link("dotfiles/aws", ".aws")
	link("dotfiles", "also")
	for _, p := range []string{"dotfiles/aws", "dotfiles"} {
		d := filepath.Join(uh, p)
		as(t, "darwin")
		if _, err := checkMount(Mount{Host: d, Path: "/x"}); err == nil {
			t.Errorf("macOS allows %s, which ~/.aws links to", p)
		}
		as(t, "linux")
		if _, err := checkMount(Mount{Host: d, Path: "/x"}); err != nil {
			t.Errorf("Linux rules changed for %s: %v", p, err)
		}
	}
	as(t, "darwin")
	if _, err := checkMount(Mount{Host: filepath.Join(uh, "other"), Path: "/x"}); err != nil {
		t.Errorf("an ordinary folder: %v", err)
	}
	// Another spelling that the disk says is the same folder.
	if rel, ok := where(filepath.Join(uh, "also", "aws"), filepath.Join(uh, "dotfiles")); ok {
		t.Errorf("a link is not the folder itself: %q", rel)
	}
	if rel, ok := where(filepath.Join(uh, "also", "aws"), filepath.Join(uh, "dotfiles", "aws")); !ok || rel != "." {
		t.Errorf("the same folder by another way: %q %v", rel, ok)
	}
	// Names alone still count, in any case, for what is not there; the answer keeps p's spelling.
	if rel, ok := where(filepath.Join(uh, ".HexaShip", "Work", "J9"), filepath.Join(uh, ".hexaship")); !ok || rel != "Work/J9" {
		t.Errorf("by name: %q %v", rel, ok)
	}
	for _, p := range []string{"/.nofollow/Users/x/.ssh", "/.resolve/1/Users", "/.VOL/16777220/2"} {
		if !macAlias(p) {
			t.Errorf("%s is another door", p)
		}
	}
	if macAlias("/Users/x/.volumes") {
		t.Error("an ordinary path is refused")
	}
	// A symlink inside Home is refused as on Linux, however Home is spelled.
	link("other", ".hexaship/work/j1/out")
	if _, err := checkMount(Mount{Host: filepath.Join(uh, ".hexaship", "work", "j1", "out"), Path: "/x"}); err == nil {
		t.Error("a link out of a job folder")
	}
}

// On macOS nothing of the proxy is mounted and podman passes no proxy settings on; on Linux the arguments are as before.
func TestCreateArgumentsByOS(t *testing.T) {
	for _, system := range []string{"linux", "darwin"} {
		as(t, system)
		log := fakePodman(t, `case "$1 $2" in "network inspect") echo 10.89.0.0/24;; inspect\ *) echo '{"b-net":{"IPAddress":"10.89.0.2"}}';; esac`)
		_, cleanup, err := Command(context.Background(), Spec{Name: "b", Net: NetPackages, Cmd: []string{"true"}})
		if err != nil {
			t.Fatal(err)
		}
		cleanup()
		b, _ := os.ReadFile(log)
		mac := system == "darwin"
		calls := string(b)
		for s, want := range map[string]bool{
			"network create --internal --disable-dns": mac, "--network b-net,podman": mac,
			"TCP:host.containers.internal:": mac, "range=10.89.0.0/24": mac, "rm -f --time 0 b-way": mac, "network rm b-net": mac,
		} {
			if strings.Contains(calls, s) != want {
				t.Errorf("%s: %q in the calls should be %v:\n%s", system, s, want, calls)
			}
		}
		if mac && strings.Index(calls, "rm -f --time 0 b\n") > strings.Index(calls, "network rm b-net") {
			t.Errorf("the network is removed before its box:\n%s", calls)
		}
		_, create, _ := strings.Cut(calls, "create --interactive")
		create, _, _ = strings.Cut(create, "\nrm ")
		network := "--network none"
		if mac {
			network = "--network b-net "
		}
		for s, want := range map[string]bool{
			network: true, "--cap-drop=ALL": true, "--userns=keep-id": true, "--memory 4096m": true,
			"destination=/run/hxproxy": !mac, "UNIX-CONNECT:/run/hxproxy/p.sock": !mac,
			"--http-proxy=false": mac, "UNIX-CONNECT:/run/hxproxy": !mac, "TCP:10.89.0.2:3128": mac,
		} {
			if strings.Contains(create, s) != want {
				t.Errorf("%s: %q in the arguments should be %v:\n%s", system, s, want, create)
			}
		}
	}
}

// A Mac's disk ignores case, and its logins live in Library too.
func TestMacMountRules(t *testing.T) {
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("HEXASHIP_HOME", filepath.Join(uh, ".hexaship"))
	mk := func(p string) string {
		d := filepath.Join(uh, p)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	mk(".hexaship/work/j1")
	for _, p := range []string{".SSH", ".Config/GH", "Library", "Library/Keychains", "library/x", ".HEXASHIP/gh-app",
		".local/share/containers/podman/machine", ".config/containers", ".zsh_sessions"} {
		d := mk(p)
		as(t, "darwin")
		if _, err := checkMount(Mount{Host: d, Path: "/x"}); err == nil {
			t.Errorf("macOS allows %s", p)
		}
	}
	as(t, "darwin")
	if _, err := checkMount(Mount{Host: filepath.Join(uh, ".hexaship/work/j1"), Path: "/x"}); err != nil {
		t.Errorf("a job folder: %v", err)
	}
	as(t, "linux")
	if _, err := checkMount(Mount{Host: filepath.Join(uh, "Library"), Path: "/x"}); err != nil {
		t.Errorf("Linux rules changed: %v", err)
	}
	if runtime.GOOS == "linux" {
		as(t, "darwin")
		for _, d := range []string{"/etc", "/usr/../etc"} {
			if _, err := checkMount(Mount{Host: d, Path: "/x"}); err == nil {
				t.Errorf("macOS allows %s", d)
			}
		}
	}
}

func TestMacReadyNamesTheMachineStep(t *testing.T) {
	as(t, "darwin")
	info := func(rootless, cpus, list string) string {
		return `case "$1 $2" in
"machine list") echo '` + list + `' ;;
"info --format") case "$3" in
  *Rootless*) ` + rootless + ` ;;
  *) echo ` + cpus + ` ;;
  esac ;;
esac`
	}
	const stopped = `[{"Name":"podman-machine-default","Default":true,"Running":false}]`
	for _, c := range []struct{ name, script, want string }{
		{"no machine", info("exit 125", "8", "[]"), "podman machine init"},
		{"stopped", info("exit 125", "8", stopped), "podman machine start"},
		{"rootful", info("echo false", "8", "[]"), "--rootful=false"},
		{"too small", info("echo true", "2", "[]"), "--cpus 4"},
	} {
		fakePodman(t, c.script)
		if err := Ready(context.Background()); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	fakePodman(t, info("echo true", "8", "[]"))
	if err := Ready(context.Background()); err != nil {
		t.Errorf("a good machine: %v", err)
	}
	log := fakePodman(t, info("echo true", "8", stopped))
	if !MachineStopped(context.Background()) {
		t.Error("a stopped machine is not seen")
	}
	if err := StartMachine(context.Background(), io.Discard); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "machine start podman-machine-default\n") {
		t.Errorf("not started: %s", b)
	}
	as(t, "linux")
	if MachineStopped(context.Background()) {
		t.Error("Linux has no podman machine")
	}
}

// Without /proc the owner of a box is named by what ps says.
func TestMacOwnerID(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("no ps")
	}
	as(t, "darwin")
	t.Setenv("TZ", "Asia/Kuala_Lumpur")
	id := procID(os.Getpid())
	if !strings.Contains(id, ":") || strings.ContainsAny(id, " \n=") {
		t.Fatalf("owner %q", id)
	}
	t.Setenv("TZ", "America/New_York")
	if !ownerAlive(id) {
		t.Error("this process is not seen as alive")
	}
	// The id is part of a proxy folder's name, and InUse reads it back from there.
	name := proxyPrefix + strings.ReplaceAll(id, ":", ".") + "-"
	if !InUse(name+"1", proxyPrefix) {
		t.Errorf("folder name %q", name)
	}
	if ownerAlive(id+"x") || ownerAlive("999999999:x") {
		t.Error("a dead owner is seen as alive")
	}
	t.Setenv("PATH", t.TempDir()) // ps cannot be run
	if !ownerAlive(id) {
		t.Error("a live owner is called dead because ps failed")
	}
	if ownerAlive("999999999:x") {
		t.Error("a pid that is not there is seen as alive")
	}
}

// A run killed hard leaves its network and its relay container. The sweep removes those of a dead owner or past their
// deadline, and keeps those of a live run.
func TestSweepRemovesTheNetworksAndRelaysOfDeadRuns(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	useShortTemp(t)
	ownName() // this process's id, named the way the system now in use names it
	t.Cleanup(ownName)
	now := time.Now()
	labels := func(owner string, deadline time.Time) string {
		return `{"` + LabelBox + `":"1","` + LabelDeadline + `":"` + strconv.FormatInt(deadline.Unix(), 10) + `","` + LabelOwner + `":"` + owner + `"}`
	}
	dead, live := "999999999:1", ownerID()
	soon, past := now.Add(time.Hour), now.Add(-time.Hour)
	log := fakePodman(t, `case "$1 $2" in
"ps -a") cat <<'EOF'
[{"Id":"way-dead","Labels":`+labels(dead, soon)+`},{"Id":"way-late","Labels":`+labels(live, past)+`},{"Id":"way-live","Labels":`+labels(live, soon)+`}]
EOF
;;
"network ls") cat <<'EOF'
[{"name":"net-dead","labels":`+labels(dead, soon)+`},{"name":"net-late","labels":`+labels(live, past)+`},{"name":"net-live","labels":`+labels(live, soon)+`}]
EOF
;;
"volume ls") echo "[]";;
esac`)
	if err := Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	got := string(b)
	for _, want := range []string{"rm -f --time 0 way-dead\n", "rm -f --time 0 way-late\n", "network rm net-dead\n", "network rm net-late\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("not done: %q\n%s", want, got)
		}
	}
	for _, kept := range []string{"rm -f --time 0 way-live", "network rm net-live"} {
		if strings.Contains(got, kept) {
			t.Errorf("a live run's box was removed: %q\n%s", kept, got)
		}
	}
}

// The macOS way out with real Podman: what a box sends and gets back arrives whole, many at once.
func TestWayCarriesManyLargeTransfers(t *testing.T) {
	needPodman(t)
	as(t, "darwin")
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		w.Write(b)
	})
	out, code := run(t, Spec{Net: NetAgent, Relay: echo, Timeout: 2 * time.Minute}, `python3 -c "
import concurrent.futures as f, urllib.request as u
o = u.build_opener(u.ProxyHandler({}))
def one(i):
    want = bytes([97 + i]) * (768 * 1024 + i)
    return o.open('http://127.0.0.1:3128/echo', data=want, timeout=60).read() == want
with f.ThreadPoolExecutor(12) as p:
    print(sum(p.map(one, range(12))), 'whole')
"`)
	if code != 0 || out != "12 whole" {
		t.Errorf("%d %q", code, out)
	}
}

// publishedPort starts a container that publishes a port on the computer, and returns the port. It is removed with the test.
func publishedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	name := NamePrefix + "waypub-" + randHex(4)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if out, err := podman(ctx, "run", "--detach", "--rm", "--pull=never", "--name", name, "--timeout", "600",
		"--label", LabelBox+"=1", "--label", LabelOwner+"="+ownerID(), "-p", "0.0.0.0:"+port+":8080",
		DefaultImage, "python3", "-m", "http.server", "8080"); err != nil {
		t.Fatalf("a container that publishes a port: %s", out)
	}
	t.Cleanup(func() { removeContainer(name) })
	return port
}

// The box's network leads to the proxy and nowhere else, and the proxy still refuses a host that is not listed. Nothing is
// left behind.
func TestWayLeadsOnlyToTheProxy(t *testing.T) {
	needPodman(t)
	as(t, "darwin")
	other, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, port, _ := net.SplitHostPort(other.Addr().String())
	// A port another container publishes: its own network's gateway must not lead to it either.
	hp := publishedPort(t)
	name := NamePrefix + "waytest-" + randHex(4)
	out, code := run(t, Spec{Name: name, Net: NetPackages, Timeout: 3 * time.Minute}, `python3 -c "
import socket
def reach(h, p):
    s = socket.socket()
    s.settimeout(5)
    try:
        s.connect((h, p))
        return True
    except OSError:
        return False
routes = [l.split() for l in open('/proc/net/route').readlines()[1:]]
if any(r[1] == '00000000' for r in routes):
    print('a default route')
for h, p in [('1.1.1.1', 443), ('8.8.8.8', 53), ('169.254.1.2', `+port+`), ('192.168.127.254', `+port+`)]:
    if reach(h, p):
        print('reached', h, p)
# Binding to the interface needs no right and no route: the box must still get nothing that way.
for h, p in [('10.88.0.1', 53), ('10.88.0.1', 22), ('1.1.1.1', 443)]:
    s = socket.socket()
    s.settimeout(5)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_BINDTODEVICE, b'eth0')
    try:
        s.connect((h, p))
        print('reached through eth0', h, p)
    except ConnectionRefusedError:
        print('answered through eth0', h, p)
    except OSError:
        pass
# The box's own network keeps a gateway address (the first one of its range, even on an internal network): through it the
# box must reach nothing, neither a listener of the computer, nor a published port of another container, nor a service of
# the gateway itself (ssh, dns).
def probe(fam, addr, p):
    s = socket.socket(fam)
    s.settimeout(2)
    try:
        s.connect(addr)
        return 'reached'
    except ConnectionRefusedError:
        return 'answered'
    except OSError:
        return ''
gw = ''
for l in open('/proc/net/route').readlines()[1:]:
    f = l.split()
    if f[0] == 'eth0' and f[1] != '00000000':
        b = bytearray(int(f[1], 16).to_bytes(4, 'little'))
        b[3] += 1
        gw = socket.inet_ntoa(bytes(b))
if not gw:
    print('no gateway to probe')
for p in [22, 53, 80, 443, 3128, `+port+`, `+hp+`]:
    r = gw and probe(socket.AF_INET, (gw, p), p)
    if r:
        print(r, 'at the gateway', gw, p)
# Its link-local IPv6 address comes from the bridge's hardware address, which the gateway's ARP entry has by now.
cands = ['fe80::1']
for l in open('/proc/net/arp').readlines()[1:]:
    f = l.split()
    if f[0] == gw and f[3] != '00:00:00:00:00:00':
        m = bytes.fromhex(f[3].replace(':', ''))
        cands.append(socket.inet_ntop(socket.AF_INET6, b'\xfe\x80' + bytes(6) + bytes([m[0] ^ 2, m[1], m[2], 0xff, 0xfe, m[3], m[4], m[5]])))
for h in cands:
    for p in [22, 53, 80, 3128, `+port+`, `+hp+`]:
        r = probe(socket.AF_INET6, (h, p, 0, socket.if_nametoindex('eth0')), p)
        if r:
            print(r, 'at the gateway', h, p)
for name in ['host.containers.internal', 'example.com']:
    try:
        socket.getaddrinfo(name, 80)
        if name == 'example.com':
            print('resolved', name)
        elif reach(name, `+port+`):
            print('reached', name)
    except OSError:
        pass
s = socket.create_connection(('127.0.0.1', 3128), 10)
s.sendall(b'CONNECT example.com:443 HTTP/1.1\\r\\nHost: example.com:443\\r\\n\\r\\n')
print(s.recv(12).decode())
"`)
	if code != 0 || out != "HTTP/1.1 403" {
		t.Errorf("%d %q", code, out)
	}
	for _, args := range [][]string{{"ps", "-a", "--format", "{{.Names}}"}, {"network", "ls", "--format", "{{.Name}}"}} {
		if left, err := podman(context.Background(), args...); err != nil || strings.Contains(left, name) {
			t.Errorf("left behind: %s %v", left, err)
		}
	}
}
