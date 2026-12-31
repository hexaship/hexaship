package box

// The macOS paths, run on Linux by setting goos. Nothing here has run on a Mac.
// The whole box suite takes the same paths with real podman when HEXASHIP_TEST_GOOS=darwin.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// On macOS the proxy's socket is made by a relay container in a volume and podman passes no proxy settings on; on Linux the
// arguments are as before. Either way the box has no network and finds the socket at the same place.
func TestCreateArgumentsByOS(t *testing.T) {
	for _, system := range []string{"linux", "darwin"} {
		as(t, system)
		log := fakePodman(t, "")
		_, cleanup, err := Command(context.Background(), Spec{Name: "b", Net: NetPackages, Cmd: []string{"true"}})
		if err != nil {
			t.Fatal(err)
		}
		cleanup()
		b, _ := os.ReadFile(log)
		mac := system == "darwin"
		calls := string(b)
		for s, want := range map[string]bool{
			"volume create": mac, "run --detach": mac, "type=volume,source=b-way,destination=/run/hxproxy": mac, "exec b-way test -S /run/hxproxy/p.sock": mac,
			"UNIX-LISTEN:/run/hxproxy/p.sock,fork,mode=600,max-children=256": mac, "TCP:host.containers.internal:": mac,
			"rm -f --time 0 b-way": mac, "volume rm -f b-way": mac, "network create": false, "network rm": false, "isolate": false,
		} {
			if strings.Contains(calls, s) != want {
				t.Errorf("%s: %q in the calls should be %v:\n%s", system, s, want, calls)
			}
		}
		if mac {
			box, relay, vol := strings.Index(calls, "rm -f --time 0 b\n"), strings.Index(calls, "rm -f --time 0 b-way"), strings.Index(calls, "volume rm -f b-way")
			if box < 0 || box > relay || relay > vol {
				t.Errorf("not removed in the order box, relay, volume:\n%s", calls)
			}
			_, run, _ := strings.Cut(calls, "run --detach")
			run, _, _ = strings.Cut(run, "\n")
			for _, want := range []string{"--userns=keep-id", "--cap-drop=ALL", "--read-only", "--memory 512m", "--memory-swap 512m", "--pids-limit 512", "--log-driver k8s-file", "--log-opt max-size=1m", "socat -d -d -d ", ",retry=20,interval=0.1", "--network"} {
				if strings.Contains(run, want) != (want != "--network") { // the relay is on podman's ordinary network, as it comes
					t.Errorf("the relay's arguments should hold %q: %v\n%s", want, want != "--network", run)
				}
			}
		}
		_, create, _ := strings.Cut(calls, "create --interactive")
		create, _, _ = strings.Cut(create, "\nrm ")
		// On a Mac the relay and the box of one run have the same SELinux level, and no other run's has it; Linux sets none.
		levels := regexp.MustCompile(`label=level:(s0:c\d+,c\d+)`).FindAllStringSubmatch(calls, -1)
		if mac && (len(levels) != 2 || levels[0][1] != levels[1][1]) || !mac && len(levels) != 0 {
			t.Errorf("%s: SELinux levels %v:\n%s", system, levels, calls)
		}
		for s, want := range map[string]bool{
			"--network none": true, "--cap-drop=ALL": true, "--userns=keep-id": true, "--memory 4096m": true,
			"destination=/run/hxproxy": true, "type=volume,source=b-way,destination=/run/hxproxy,readonly": mac,
			"label=level:":                     mac,
			"UNIX-CONNECT:/run/hxproxy/p.sock": true, "retry=20": mac, "--http-proxy=false": mac, " 0100007F:0C38 ": true,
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

// A run that names its boxes the macOS way on Linux (the tests do) is not taken for a dead owner's by a Sweep made as Linux on
// the same podman: it would remove the relay and the box in the middle of the run, and the box would see a connection
// closed without a word; nor is a Linux run's by a macOS-mode Sweep. A pid with another start time is still dead.
func TestALinuxSweepKeepsTheBoxesOfAMacModeRun(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a Linux Sweep meeting a macOS-mode run")
	}
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("no ps")
	}
	as(t, "darwin")
	ownName()
	t.Cleanup(ownName)
	id := ownerID()
	as(t, "linux")
	if !ownerAlive(id) {
		t.Errorf("the owner %q of a macOS-mode run is taken for dead", id)
	}
	pid := strconv.Itoa(os.Getpid())
	if ownerAlive(pid+":1") || ownerAlive("999999999:"+strings.SplitN(id, ":", 2)[1]) {
		t.Error("a process that is not the owner is taken for it")
	}
	// And the other way: a macOS-mode Sweep on Linux keeps the boxes of a Linux run.
	as(t, "darwin")
	linux := linuxID(os.Getpid())
	if !strings.Contains(linux, ":") || !ownerAlive(linux) {
		t.Errorf("the owner %q of a Linux run is taken for dead by a macOS-mode Sweep", linux)
	}
	if ownerAlive(pid+":1") || ownerAlive("999999999:"+strings.SplitN(linux, ":", 2)[1]) {
		t.Error("a process that is not the owner is taken for it, in macOS mode")
	}
}

// The shell the box starts with waits for its socat to listen on 3128 before the command runs: it returns at once when
// something listens, and gives up after the tries when nothing does.
func TestTheBoxWaitsForItsOwnListener(t *testing.T) {
	if runtime.GOOS != "linux" { // the wait reads /proc/net/tcp, which only a Linux host has; the box's system always does
		t.Skip("this host has no /proc/net/tcp")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	start := time.Now()
	if out, err := exec.Command("sh", "-c", listenWait(port, 30)+"echo went").CombinedOutput(); err != nil || string(out) != "went\n" {
		t.Fatalf("%q %v", out, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("waited %v for a listener that was there", d)
	}
	free, _ := net.Listen("tcp4", "127.0.0.1:0")
	idle := free.Addr().(*net.TCPAddr).Port
	free.Close()
	start = time.Now()
	if out, err := exec.Command("sh", "-c", listenWait(idle, 5)+"echo went").CombinedOutput(); err != nil || string(out) != "went\n" {
		t.Fatalf("%q %v", out, err)
	}
	if d := time.Since(start); d < 400*time.Millisecond || d > 3*time.Second {
		t.Errorf("waited %v for 5 tries", d)
	}
}

// The wait is part of the box's command line, before the command it runs.
func TestTheWaitComesBeforeTheCommand(t *testing.T) {
	as(t, "linux")
	log := fakePodman(t, "")
	_, cleanup, err := Command(context.Background(), Spec{Name: "b", Net: NetPackages, Cmd: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	b, _ := os.ReadFile(log)
	if wait, exec := strings.Index(string(b), "0100007F:0C38"), strings.Index(string(b), `exec "$@"`); wait < 0 || exec < wait {
		t.Errorf("not waited for before the command:\n%s", b)
	}
}

// The relay and the box of a run get the same SELinux level; two categories, the lower first, of 1024.
func TestTheSELinuxLevelOfARun(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 300; i++ {
		l, err := mcsLevel()
		if err != nil {
			t.Fatal(err)
		}
		var a, b int
		if n, _ := fmt.Sscanf(l, "s0:c%d,c%d", &a, &b); n != 2 || a >= b || a < 0 || b > 1023 {
			t.Fatalf("level %q", l)
		}
		seen[l] = true
	}
	if len(seen) < 250 {
		t.Errorf("%d different levels in 300", len(seen))
	}
}

// A relay that dies, or never makes its socket, is a box that was not made, and nothing of it stays.
func TestARelayThatDoesNotComeUpIsABoxNotMade(t *testing.T) {
	as(t, "darwin")
	old := wayWait
	wayWait = 300 * time.Millisecond
	t.Cleanup(func() { wayWait = old })
	log := fakePodman(t, `case "$1" in exec) echo "container state improper"; exit 125;; logs) echo "socat: address already in use";; esac`)
	_, _, err := Command(context.Background(), Spec{Name: "b", Net: NetPackages, Cmd: []string{"true"}})
	var nm *NotMade
	if !errors.As(err, &nm) || !strings.Contains(nm.Said, "did not come up") || !strings.Contains(nm.Said, "container state improper") {
		t.Fatalf("%v", err)
	}
	b, _ := os.ReadFile(log)
	for _, want := range []string{"rm -f --time 0 b-way", "volume rm -f b-way"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("not done: %s\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "create --interactive") {
		t.Errorf("the box was made without a way out:\n%s", b)
	}
}

// A run killed hard leaves its relay container and its volume. The sweep removes those of a dead owner or past their
// deadline, and keeps those of a live run.
func TestSweepRemovesTheRelaysAndVolumesOfDeadRuns(t *testing.T) {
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
	log := fakePodman(t, `case "$*" in
"ps -a"*) cat <<'EOF'
[{"Id":"way-dead","Labels":`+labels(dead, soon)+`},{"Id":"way-late","Labels":`+labels(live, past)+`},{"Id":"way-live","Labels":`+labels(live, soon)+`}]
EOF
;;
*dangling*) echo "[]";;
"volume ls"*) cat <<'EOF'
[{"Name":"vol-dead","Labels":`+labels(dead, soon)+`},{"Name":"vol-late","Labels":`+labels(live, past)+`},{"Name":"vol-live","Labels":`+labels(live, soon)+`},{"Name":"vol-other","Labels":null}]
EOF
;;
esac`)
	if err := Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	got := string(b)
	for _, want := range []string{"rm -f --time 0 way-dead\n", "rm -f --time 0 way-late\n", "volume rm vol-dead\n", "volume rm vol-late\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("not done: %q\n%s", want, got)
		}
	}
	for _, kept := range []string{"way-live", "vol-live", "vol-other"} {
		if strings.Contains(strings.ReplaceAll(got, "volume ls", ""), "rm "+kept) || strings.Contains(got, "rm -f --time 0 "+kept) {
			t.Errorf("a live run's %s was removed\n%s", kept, got)
		}
	}
	if strings.Contains(got, "network") {
		t.Errorf("the sweep still asks about networks:\n%s", got)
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

// The box has no network card but lo, so nothing but the proxy's socket leads out of it, and the proxy still refuses a host
// that is not listed. Nothing is left behind.
func TestWayLeadsOnlyToTheProxy(t *testing.T) {
	needPodman(t)
	as(t, "darwin")
	other, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, port, _ := net.SplitHostPort(other.Addr().String())
	// A port another container publishes: the box must not reach that either.
	hp := publishedPort(t)
	name := NamePrefix + "waytest-" + randHex(4)
	out, code := run(t, Spec{Name: name, Net: NetPackages, Timeout: 3 * time.Minute}, `python3 -c "
import os, socket, stat
def reach(h, p):
    s = socket.socket()
    s.settimeout(3)
    try:
        s.connect((h, p))
        return True
    except OSError:
        return False
# No network card but lo, and so no route and no gateway.
names = [l.split(':')[0].strip() for l in open('/proc/net/dev').readlines()[2:]]
if names != ['lo']:
    print('network cards', names)
if len(open('/proc/net/route').readlines()) > 1:
    print('a route')
for h in ['1.1.1.1', '8.8.8.8', '10.88.0.1', '10.89.0.1', '169.254.1.2', '192.168.127.254', 'host.containers.internal', 'example.com']:
    try:
        addrs = {a[4][0] for a in socket.getaddrinfo(h, 80, socket.AF_INET)}
    except OSError:
        addrs = set()
    for a in addrs:
        for p in [22, 53, 80, 443, `+port+`, `+hp+`]:
            if reach(a, p):
                print('reached', h, a, p)
for p in [`+port+`, `+hp+`]:
    if reach('127.0.0.1', p):
        print('reached its own lo', p)
# The way out is a socket the box can open, and only the proxy answers behind it.
if not stat.S_ISSOCK(os.stat('/run/hxproxy/p.sock').st_mode):
    print('no socket')
s = socket.create_connection(('127.0.0.1', 3128), 10)
s.sendall(b'CONNECT example.com:443 HTTP/1.1\\r\\nHost: example.com:443\\r\\n\\r\\n')
print(s.recv(12).decode())
"`)
	if code != 0 || out != "HTTP/1.1 403" {
		t.Errorf("%d %q", code, out)
	}
	for _, args := range [][]string{{"ps", "-a", "--format", "{{.Names}}"}, {"volume", "ls", "--format", "{{.Name}}"}} {
		if left, err := podman(context.Background(), args...); err != nil || strings.Contains(left, name) {
			t.Errorf("left behind: %s %v", left, err)
		}
	}
}
