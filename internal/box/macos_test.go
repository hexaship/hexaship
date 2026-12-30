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
	// The id is part of a proxy folder's name. A Mac's temp folder is about 50 bytes and a socket path holds 104.
	name := proxyPrefix + strings.ReplaceAll(id, ":", ".") + "-"
	if !InUse(name+"1", proxyPrefix) || len(name+"4294967295/p.sock") > 104-50 {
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
	name := NamePrefix + "waytest-" + randHex(4)
	out, code := run(t, Spec{Name: name, Net: NetPackages, Timeout: 2 * time.Minute}, `python3 -c "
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
