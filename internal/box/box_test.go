package box

import (
	"bytes"
	"context"
	"fmt"
	"github.com/hexaship/hexaship/internal/core"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func needPodman(t testing.TB) {
	t.Helper()
	// As boxtest.Need, which this package cannot import.
	if err := Ready(context.Background()); err != nil {
		if boxRequired() {
			t.Fatal(err)
			return
		}
		t.Skip(err)
	}
}

func boxRequired() bool {
	return os.Getenv("HEXASHIP_REQUIRE_BOX") != "" || os.Getenv("HEXASHIP_REQUIRE_BOXES") != ""
}

// run runs a shell script in a box and returns its output and exit code.
func run(t *testing.T, s Spec, script string) (string, int) {
	t.Helper()
	s.Cmd = []string{"sh", "-c", script}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd, cleanup, err := Command(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out.String()), code
}

// runTold is run, and also says what a failure would need to be told apart: the box's exit code (137 is a box that was
// killed), and on macOS the log of its relay, where a refused or reset connection to the proxy shows.
func runTold(t *testing.T, s Spec, script string) (out string, code int, told string) {
	t.Helper()
	if s.Name == "" {
		s.Name = NamePrefix + "told-" + randHex(4)
	}
	s.Cmd = []string{"sh", "-c", script}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd, cleanup, err := Command(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err = cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	told = fmt.Sprintf("exit code %d", code)
	if onMac() {
		lctx, lcancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer lcancel()
		logs, _ := podman(lctx, "logs", "--tail", "20", s.Name+"-way")
		told += "; the relay's log:\n" + logs
	}
	return strings.TrimSpace(buf.String()), code, told
}

func folder(t *testing.T) string {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "hello.txt"), []byte("hi"), 0o644)
	return d
}

func TestSeesOnlyItsFolder(t *testing.T) {
	needPodman(t)
	secret := t.TempDir()
	os.MkdirAll(filepath.Join(secret, ".ssh"), 0o700)
	os.WriteFile(filepath.Join(secret, ".ssh", "id"), []byte("KEY"), 0o600)
	os.WriteFile(filepath.Join(secret, "outside.txt"), []byte("OUT"), 0o600)
	t.Setenv("GH_TOKEN", "ghp_secret")
	t.Setenv("HEXASHIP_TOKEN", "hx_secret")
	dir := folder(t)
	out, code := run(t, Spec{Dir: dir, Mounts: []Mount{{Host: dir, Path: dir, Write: true}}},
		"cat "+secret+"/.ssh/id "+secret+"/outside.txt 2>/dev/null; ls /home /run /var/run 2>&1; cat "+dir+"/hello.txt; env; id -u; ls -a /home/hexaship")
	if code != 0 {
		t.Fatal(code, out)
	}
	for _, bad := range []string{"KEY", "OUT", "ghp_secret", "hx_secret", "GH_TOKEN", "docker.sock", "podman.sock", ".ssh", ".config"} {
		if strings.Contains(out, bad) {
			t.Errorf("box shows %q:\n%s", bad, out)
		}
	}
	for _, want := range []string{"hi", "HEXASHIP_BOX=1", "HOME=/home/hexaship"} {
		if !strings.Contains(out, want) {
			t.Errorf("box lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "\n"+itoa(os.Getuid())+"\n") {
		t.Errorf("not running as the person's user id:\n%s", out)
	}
}

func itoa(i int) string {
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

func TestReadOnlyRootAndWritableTmp(t *testing.T) {
	needPodman(t)
	dir := folder(t)
	out, _ := run(t, Spec{Dir: dir, Mounts: []Mount{{Host: dir, Path: dir}}},
		"touch /usr/x 2>&1; touch /etc/x 2>&1; echo a > /tmp/x && echo tmp-ok; echo b > /home/hexaship/x && echo home-ok; touch "+dir+"/new 2>&1; grep Cap /proc/self/status")
	for _, want := range []string{"tmp-ok", "home-ok", "CapEff:\t0000000000000000"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "Read-only file system") != 3 {
		t.Errorf("expected /usr, /etc and a read-only mount to refuse writes:\n%s", out)
	}
	if _, err := os.Stat(dir + "/new"); err == nil {
		t.Error("wrote into a read-only mount")
	}
}

func TestExitCodePasses(t *testing.T) {
	needPodman(t)
	if _, code := run(t, Spec{}, "exit 7"); code != 7 {
		t.Errorf("exit code %d", code)
	}
}

func TestNoNetworkByDefault(t *testing.T) {
	needPodman(t)
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("HOSTSERVICE"))
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	lan := ""
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && !ip.IP.IsLoopback() {
			lan = ip.IP.String()
			break
		}
	}
	probe := func(host string) string {
		return "python3 -c \"import socket;s=socket.create_connection(('" + host + "'," + itoa(port) + "),3);print(s.recv(20))\" 2>&1 | tail -1"
	}
	for _, host := range []string{"127.0.0.1", lan, "10.0.2.2", "host.containers.internal", "1.1.1.1"} {
		if host == "" {
			continue
		}
		out, _ := run(t, Spec{}, probe(host))
		if strings.Contains(out, "HOSTSERVICE") {
			t.Errorf("reached the host service via %s", host)
		}
	}
	if out, _ := run(t, Spec{}, "python3 -c \"import urllib.request as u;print(u.urlopen('https://pypi.org',timeout=5).status)\" 2>&1 | tail -1"); strings.Contains(out, "200") {
		t.Error("NetNone reached the internet")
	}
}

func TestPackagesNetwork(t *testing.T) {
	needPodman(t)
	fetch := func(host string) string {
		return `python3 -c "
import urllib.request as u
try:
    print('ok', u.urlopen('https://` + host + `/', timeout=10).status)
except Exception as e:
    print('ERR', e)
" 2>&1 | tail -1`
	}
	for host, wantOK := range map[string]bool{"proxy.golang.org": true, "pypi.org": false, "registry.npmjs.org": false, "crates.io": false, "example.com": false, "api.anthropic.com": false} {
		out, _, told := runTold(t, Spec{Net: NetPackages}, fetch(host))
		if wantOK && strings.HasPrefix(out, "ERR") {
			t.Errorf("%s should be reachable: %s\n%s", host, out, told)
		}
		if !wantOK && !strings.Contains(out, "Tunnel connection failed") {
			t.Errorf("%s should be refused: %s\n%s", host, out, told)
		}
		if !wantOK && strings.Contains(out, " 200") {
			t.Errorf("%s reachable: %s\n%s", host, out, told)
		}
	}
	// Local and private targets are refused even when asked for by name.
	out, _, told := runTold(t, Spec{Net: NetPackages}, `python3 -c "
import urllib.request as u
for url in ['https://127.0.0.1/','https://localhost/','https://192.168.1.1/','https://169.254.169.254/']:
    try:
        u.urlopen(url, timeout=5); print('OPEN', url)
    except Exception as e:
        pass
print('done')" 2>&1 | tail -3`)
	if strings.Contains(out, "OPEN") || !strings.Contains(out, "done") {
		t.Errorf("local targets: %s\n%s", out, told)
	}
	// No box opens a tunnel to an AI provider, not even an agent's.
	for _, host := range []string{"api.anthropic.com", "chatgpt.com", "api.openai.com", "auth.openai.com"} {
		if out, _, told := runTold(t, Spec{Net: NetAgent}, fetch(host)); !strings.Contains(out, "Tunnel connection failed") {
			t.Errorf("NetAgent reaches %s: %s\n%s", host, out, told)
		}
	}
}

func TestFetchGoModuleAndNpmPackage(t *testing.T) {
	needPodman(t)
	dir := folder(t)
	s := Spec{Dir: dir, Net: NetPackages, Mounts: []Mount{{Host: dir, Path: dir, Write: true}, {Host: "hx-test-cache", Path: "/cache", Write: true}},
		Env: map[string]string{"GOCACHE": "/cache/go-build", "GOMODCACHE": "/cache/gomod", "GOFLAGS": "-modcacherw", "npm_config_cache": "/cache/npm"}}
	out, code := run(t, s, "cd "+dir+" && go mod init m >/dev/null 2>&1 && go get golang.org/x/text@v0.14.0 2>&1 | tail -2 && npm pack is-odd@3.0.1 2>/dev/null | tail -1")
	if code != 0 || !strings.Contains(out, "is-odd-3.0.1.tgz") || !strings.Contains(out, "golang.org/x/text") {
		t.Errorf("code %d: %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "is-odd-3.0.1.tgz")); err != nil {
		t.Error("package was not saved in the folder")
	}
	exec.Command(Podman, "volume", "rm", "-f", "hx-test-cache").Run()
}

func gitInit(t *testing.T, d string) {
	t.Helper()
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", d}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", a, out)
		}
	}
}

func TestGitCommitWorksButConfigAndHooksAreProtected(t *testing.T) {
	needPodman(t)
	dir := folder(t)
	gitInit(t, dir)
	os.RemoveAll(dir + "/.git/hooks")
	os.MkdirAll(dir+"/.git/hooks", 0o755)
	s := Spec{Dir: dir, Mounts: []Mount{{Host: dir, Path: dir, Write: true},
		{Host: dir + "/.git/config", Path: dir + "/.git/config"}, {Host: dir + "/.git/hooks", Path: dir + "/.git/hooks"}}}
	out, code := run(t, s, "cd "+dir+` && echo b > b.txt && git add b.txt && git -c user.name=t -c user.email=t@t commit -qm work && git log --oneline | wc -l
echo '#!/bin/sh' > .git/hooks/pre-commit 2>&1; echo '[core]' >> .git/config 2>&1; git config core.hooksPath /x 2>&1; ls .git/hooks | wc -l`)
	if code != 0 && !strings.Contains(out, "2\n") {
		t.Fatal(code, out)
	}
	lines := strings.Split(out, "\n")
	if lines[0] != "2" {
		t.Errorf("commit failed: %s", out)
	}
	if strings.Count(out, "Read-only file system") < 2 || !strings.Contains(out, "could not write config") || !strings.HasSuffix(out, "\n0") {
		t.Errorf("planting should fail:\n%s", out)
	}
	if b, _ := os.ReadFile(dir + "/.git/config"); strings.Contains(string(b), "hooksPath") {
		t.Error("config was changed")
	}
}

func TestCancelRemovesContainer(t *testing.T) {
	needPodman(t)
	ctx, cancel := context.WithCancel(context.Background())
	name := "hexaship-box-canceltest"
	cmd, cleanup, err := Command(ctx, Spec{Name: name, Cmd: []string{"sleep", "300"}})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if out, _ := podman(context.Background(), "ps", "-q", "--filter", "name="+name); out == "" {
		t.Fatal("box is not running")
	}
	start := time.Now()
	cancel()
	cmd.Wait()
	if time.Since(start) > 8*time.Second {
		t.Errorf("cancel took %v", time.Since(start))
	}
	if out, _ := podman(context.Background(), "ps", "-a", "-q", "--filter", "name="+name); out != "" {
		t.Errorf("container still there: %s", out)
	}
}

func TestTwoBoxesAtOnceAndShareNetwork(t *testing.T) {
	needPodman(t)
	ctx := context.Background()
	a, err := Start(ctx, Spec{Name: "hexaship-box-test-a", Cmd: []string{"python3", "-m", "http.server", "8765", "--bind", "127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Stop()
	var wg sync.WaitGroup
	outs := make([]string, 3)
	for i := range outs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := Spec{Cmd: nil}
			if i == 2 {
				s.NetOf = a.Name
			}
			outs[i], _ = run(t, s, "sleep 1; echo up; python3 -c \"import urllib.request as u;print(u.urlopen('http://127.0.0.1:8765/',timeout=3).status)\" 2>&1 | tail -1")
		}()
	}
	wg.Wait()
	for i, o := range outs {
		if !strings.HasPrefix(o, "up") {
			t.Errorf("box %d: %s", i, o)
		}
		sees := strings.Contains(o, "200")
		if (i == 2) != sees {
			t.Errorf("box %d sees the other box's server: %v (%s)", i, sees, o)
		}
	}
	b, err := Start(ctx, Spec{Cmd: []string{"sh", "-c", "echo hello-log; sleep 30"}})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if l, _ := b.Logs(ctx); !strings.Contains(l, "hello-log") {
		t.Errorf("logs: %q", l)
	}
	b.Stop()
	if out, _ := podman(ctx, "ps", "-a", "-q", "--filter", "name="+b.Name); out != "" {
		t.Error("Stop left the container")
	}
}

func TestRefusesDangerousMounts(t *testing.T) {
	uh, _ := os.UserHomeDir()
	t.Setenv("HEXASHIP_HOME", filepath.Join(uh, ".hexaship-test"))
	os.MkdirAll(filepath.Join(uh, ".hexaship-test", "work", "j"), 0o700)
	defer os.RemoveAll(filepath.Join(uh, ".hexaship-test"))
	for _, p := range []string{uh, filepath.Dir(uh), "/run", "/var/run/docker.sock", filepath.Join(uh, ".ssh"), filepath.Join(uh, ".config", "gh"),
		filepath.Join(uh, ".hexaship-test"), "/etc", "/"} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if _, err := checkMount(Mount{Host: p, Path: "/x"}); err == nil {
			t.Errorf("accepted %s", p)
		}
	}
	if _, err := checkMount(Mount{Host: filepath.Join(uh, ".hexaship-test", "work", "j"), Path: "/x"}); err != nil {
		t.Errorf("job folder refused: %v", err)
	}
	if err := (&Spec{Cmd: []string{"x"}, Env: map[string]string{"A B": "c"}}).check(); err == nil {
		t.Error("bad env name accepted")
	}
}

func TestSecretsNeverOnCommandLine(t *testing.T) {
	needPodman(t)
	cmd, cleanup, err := Command(context.Background(), Spec{Env: map[string]string{"TOKEN": "s3cr3t-value"}, Cmd: []string{"sleep", "5"}})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for _, a := range cmd.Args {
		if strings.Contains(a, "s3cr3t") {
			t.Error("secret on the podman command line")
		}
	}
	if m, _ := filepath.Glob(filepath.Join(os.TempDir(), "hexaship-env-*")); len(m) > 0 {
		for _, d := range m {
			if b, _ := os.ReadFile(filepath.Join(d, "env")); strings.Contains(string(b), "s3cr3t") {
				t.Error("env file still on disk after create")
			}
		}
	}
}

func TestMountRulesForJobFoldersAndLogins(t *testing.T) {
	uh, _ := os.UserHomeDir()
	hx := filepath.Join(uh, ".hexaship-test2")
	t.Setenv("HEXASHIP_HOME", hx)
	os.MkdirAll(filepath.Join(hx, "work", "j", "sub"), 0o700)
	os.MkdirAll(filepath.Join(hx, "gate", "job"), 0o700)
	defer os.RemoveAll(hx)
	elsewhere := t.TempDir()
	os.Symlink(elsewhere, filepath.Join(hx, "work", "link"))
	os.Symlink(filepath.Join(hx, "gate"), filepath.Join(hx, "work", "j", "tolink"))
	for _, p := range []string{
		filepath.Join(hx, "work"),                                   // not a job's own folder
		filepath.Join(hx, "work", "link"),                           // symlink component
		filepath.Join(hx, "work", "j", "tolink"),                    // symlink out of the job folder
		filepath.Join(hx, "gate"), filepath.Join(hx, "gate", "job"), // not a job folder
		filepath.Join(uh, ".config"), filepath.Join(uh, ".ssh", "x"), filepath.Join(uh, ".claude"), filepath.Join(uh, ".codex", "sessions"),
		filepath.Join(uh, ".config", "gh", "hosts.yml"),
	} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if _, err := checkMount(Mount{Host: p, Path: "/x"}); err == nil {
			t.Errorf("accepted %s", p)
		}
	}
	for _, p := range []string{filepath.Join(hx, "work", "j"), filepath.Join(hx, "work", "j", "sub"), elsewhere} {
		if _, err := checkMount(Mount{Host: p, Path: "/x"}); err != nil {
			t.Errorf("refused %s: %v", p, err)
		}
	}
}

func TestADownloadedRuntimeIsOnlyEverRead(t *testing.T) {
	hx := filepath.Join(t.TempDir(), "hx")
	t.Setenv("HEXASHIP_HOME", hx)
	node := filepath.Join(hx, "runtimes", "node-v24.0.0-linux-x64")
	if err := os.MkdirAll(filepath.Join(node, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := checkMount(Mount{Host: node, Path: "/opt/node"}); err != nil {
		t.Errorf("refused to read it: %v", err)
	}
	for _, m := range []Mount{
		{Host: node, Path: "/opt/node", Write: true},
		{Host: filepath.Join(hx, "runtimes"), Path: "/opt/node"},
		{Host: filepath.Join(node, "bin"), Path: "/opt/node"},
	} {
		if _, err := checkMount(m); err == nil {
			t.Errorf("accepted %+v", m)
		}
	}
}

func TestReadFileRefusesSymlinkPipeAndBigFiles(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(d+"/ok", []byte("fine"), 0o600)
	os.WriteFile(d+"/big", bytes.Repeat([]byte("x"), 100), 0o600)
	os.Symlink(d+"/ok", d+"/link")
	os.Symlink("/etc/passwd", d+"/pw")
	if err := syscall.Mkfifo(d+"/pipe", 0o600); err != nil {
		t.Skip(err)
	}
	if b, err := ReadFile(d+"/ok", 10); err != nil || string(b) != "fine" {
		t.Errorf("ok: %q %v", b, err)
	}
	for _, f := range []string{"link", "pw", "pipe", "missing"} {
		if _, err := ReadFile(d+"/"+f, 10); err == nil {
			t.Errorf("read %s", f)
		}
	}
	if _, err := ReadFile(d+"/big", 10); err == nil {
		t.Error("read a file over the limit")
	}
	if err := WriteFile(d+"/link", []byte("x"), 0o600); err == nil {
		t.Error("wrote through a symlink")
	}
}

func TestDetachKeysCannotLetGoOfABox(t *testing.T) {
	needPodman(t)
	dir := folder(t)
	s := Spec{Dir: dir, Mounts: []Mount{{Host: dir, Path: dir, Write: true}}, Cmd: []string{"sh", "-c", "cat >/dev/null; sleep 4; touch " + dir + "/done"}}
	cmd, cleanup, err := Command(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	cmd.Stdin = strings.NewReader("hello \x10\x11 world")
	start := time.Now()
	cmd.Run()
	if time.Since(start) < 3500*time.Millisecond {
		t.Errorf("the client let go after %v: a detach sequence in the input worked", time.Since(start))
	}
	if _, err := os.Stat(dir + "/done"); err != nil {
		t.Error("the box was still running when Command returned")
	}
}

func TestCancelKillsABoxThatIgnoresSIGTERM(t *testing.T) {
	needPodman(t)
	ctx, cancel := context.WithCancel(context.Background())
	name := "hexaship-box-stubborn"
	cmd, cleanup, err := Command(ctx, Spec{Name: name, Cmd: []string{"sh", "-c", "trap '' TERM INT HUP; while :; do sleep 1; done"}})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	start := time.Now()
	cancel()
	cmd.Wait()
	if time.Since(start) > 6*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
	if out, _ := podman(context.Background(), "ps", "-a", "-q", "--filter", "name="+name); out != "" {
		t.Errorf("the stubborn box is still there: %s", out)
	}
}

func TestBoxLogsAreCapped(t *testing.T) {
	needPodman(t)
	b, err := Start(context.Background(), Spec{Cmd: []string{"sleep", "20"}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	out, _ := podman(context.Background(), "inspect", "-f", "{{.HostConfig.LogConfig.Type}} {{.HostConfig.LogConfig.Size}}", b.Name)
	if !strings.Contains(out, "5") && !strings.Contains(out, "max") {
		t.Logf("log config: %q", out)
	}
	cmd, cleanup, err := Command(context.Background(), Spec{Name: "hexaship-box-logtest", Cmd: []string{"sleep", "20"}})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	cmd.Start()
	time.Sleep(2 * time.Second)
	if out, _ := podman(context.Background(), "inspect", "-f", "{{.HostConfig.LogConfig.Type}}", "hexaship-box-logtest"); strings.TrimSpace(out) != "none" {
		t.Errorf("a piped box should keep no log file, got %q", out)
	}
}

// The relay answers requests made to the proxy itself; a request to be forwarded elsewhere never reaches it.
func TestRelayTakesOnlyRequestsMadeToIt(t *testing.T) {
	var got []string
	px, err := startProxy(nil, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = append(got, r.URL.Path) }), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer px.Close()
	for _, line := range []string{"POST /x/y", "POST http://chatgpt.com/x", "CONNECT chatgpt.com:443"} {
		c, err := net.Dial(px.ln.Addr().Network(), px.ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "%s HTTP/1.1\r\nHost: a\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", line)
		io.ReadAll(c)
		c.Close()
	}
	if len(got) != 1 || got[0] != "/x/y" {
		t.Errorf("the relay got %v", got)
	}
}

// A box reaches its relay: a large request and answer arrive whole, and an answer is streamed as it is written.
func TestABoxReachesItsRelay(t *testing.T) {
	needPodman(t)
	next := make(chan struct{})
	relay := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			b, _ := io.ReadAll(r.Body)
			w.Write(b)
		case "/stream":
			fmt.Fprintln(w, "one")
			w.(http.Flusher).Flush()
			select { // the rest comes only once the box has read the first line
			case <-next:
				fmt.Fprintln(w, "two")
			case <-r.Context().Done():
			}
		case "/next":
			next <- struct{}{}
		}
	})
	out, code := run(t, Spec{Net: NetAgent, Relay: relay, Timeout: time.Minute}, `python3 -c "
import urllib.request as u
base = 'http://127.0.0.1:3128'
o = u.build_opener(u.ProxyHandler({}))
body = b'x' * 3000000
print('echo', o.open(base + '/echo', body, 30).read() == body)
s = o.open(base + '/stream', timeout=20)
print(s.readline().strip().decode())
o.open(base + '/next', timeout=20).read()
print(s.readline().strip().decode())
"`)
	if code != 0 || out != "echo True\none\ntwo" {
		t.Errorf("%d %q", code, out)
	}
}

// Keys that a tool would quietly use instead never reach a box, whoever asks.
func TestNoKeyReachesABox(t *testing.T) {
	needPodman(t)
	t.Setenv("ANTHROPIC_API_KEY", "HOSTKEY")
	t.Setenv("OPENAI_API_KEY", "HOSTKEY")
	out, code := run(t, Spec{Env: map[string]string{"ANTHROPIC_API_KEY": "ASKED", "ANTHROPIC_AUTH_TOKEN": "ASKED", "OPENAI_API_KEY": "ASKED", "KEPT": "yes"}}, "env")
	if code != 0 || !strings.Contains(out, "KEPT=yes") {
		t.Fatalf("%d %s", code, out)
	}
	for _, bad := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "HOSTKEY", "ASKED"} {
		if strings.Contains(out, bad) {
			t.Errorf("the box has %s", bad)
		}
	}
}

// The check settings kept on this computer decide how a change is checked, so no box gets them, not even to read.
func TestNoBoxMountsTheSavedCheckSettings(t *testing.T) {
	uh, _ := os.UserHomeDir()
	hx := filepath.Join(uh, ".hexaship-test-profiles")
	t.Setenv("HEXASHIP_HOME", hx)
	defer os.RemoveAll(hx)
	path, err := core.SaveLocalProfile("acme/app", []byte(`{"test":"make test"}`))
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(hx, "work", "j"), 0o700)
	if err := os.Symlink(filepath.Dir(path), filepath.Join(hx, "work", "j", "profiles")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{hx, filepath.Join(hx, "profiles"), filepath.Dir(path), path, filepath.Join(hx, "work", "j", "profiles")} {
		for _, write := range []bool{false, true} {
			if _, err := checkMount(Mount{Host: p, Path: "/x", Write: write}); err == nil {
				t.Errorf("accepted %s (write %v)", p, write)
			}
		}
	}
}
