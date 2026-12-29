package main

// scripts/install-macos.sh against a pretend Mac: every program it asks about the machine is a stand-in. Nothing here has run
// on a Mac.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type testMac struct {
	t    *testing.T
	root string
	env  []string
}

func newTestMac(t *testing.T) *testMac {
	t.Helper()
	m := &testMac{t: t, root: t.TempDir()}
	for _, d := range []string{"bin", "home", "brew-bin"} {
		os.MkdirAll(filepath.Join(m.root, d), 0o755)
	}
	m.fake("uname", `[ "$1" != -m ] || { echo arm64; exit 0; }
echo Darwin`)
	m.fake("id", `case $1 in -u) echo 501 ;; *) echo sam ;; esac`)
	m.fake("sysctl", `case $2 in
hw.optional.arm64) echo 1 ;;
sysctl.proc_translated) echo 0 ;;
hw.ncpu) echo 10 ;;
hw.memsize) echo 17179869184 ;;
esac`)
	m.fake("sw_vers", `echo 15.6.1`)
	m.fake("brew", `[ "$1" != shellenv ] || exit 0
[ "$1" = install ] || exit 0
shift
for p in "$@"; do cp "$STUBS/$p" "$BIN/$p"; done`)
	// What brew would put on the PATH. The machine's state is a file.
	m.stub("podman", `case "$1 $2" in
"info "*) [ -f "$HOME/running" ] || exit 125
  case "$3" in *Rootless*) cat "$HOME/rootless" 2>/dev/null || echo true ;; *CPUs*) echo 8 ;; esac ;;
"machine list") cat "$HOME/machines" 2>/dev/null || true ;;
"machine init") echo podman-machine-default >"$HOME/machines" ;;
"machine start") touch "$HOME/running" ;;
esac`)
	m.stub("gh", `case "$1 $2" in
"api --hostname")
	# API_FAILS=n: the first n calls fail with API_ERR, as a network blip would.
	if [ -n "${API_FAILS:-}" ]; then
		n=$(cat "$HOME/api-calls" 2>/dev/null || echo 0); echo $((n + 1)) >"$HOME/api-calls"
		[ "$n" -ge "$API_FAILS" ] || { echo "${API_ERR:-error connecting to api.github.com}" >&2; exit 1; }
	fi
	[ ! -f "$HOME/signed-out" ] || exit 1
	echo sam ;;
"auth status") [ -z "${AUTH_BAD:-}" ] || { echo "X Failed to log in to github.com account sam (keyring)
  - The token in keyring is invalid." >&2; exit 1; }
	[ ! -f "$HOME/signed-out" ] || { echo "You are not logged into any GitHub hosts. To log in, run: gh auth login" >&2; exit 1; } ;;
esac`)
	m.stub("go", `[ "$1 $2" != "env GOVERSION" ] || { echo go1.24.0; exit 0; }
[ "$1" = build ] || exit 0
printf '#!/bin/sh\ncase $1 in version) echo "hexaship test" ;; help) echo "  build" ;; esac\n' >"$3" && chmod +x "$3"`)
	m.stub("git", `case "$1" in --version) echo "git version 2.51.0" ;; config) echo helper ;; esac`)
	m.fake("claude", `echo 2.0.0`)
	return m
}

func (m *testMac) write(p, body string) {
	m.t.Helper()
	if err := os.WriteFile(filepath.Join(m.root, p), []byte(body), 0o755); err != nil {
		m.t.Fatal(err)
	}
}
func (m *testMac) fake(name, body string) { m.write("bin/"+name, "#!/bin/sh\n"+body+"\n") }

// stub is a program brew can install: it logs what it was asked.
func (m *testMac) stub(name, body string) {
	m.write("brew-bin/"+name, "#!/bin/sh\necho \""+name+" $*\" >>\""+m.root+"/log\"\n"+body+"\n")
}

// run runs the script with only the stand-ins and the plain shell tools on the PATH.
func (m *testMac) run(installed ...string) (string, int) {
	m.t.Helper()
	for _, n := range installed {
		b, err := os.ReadFile(filepath.Join(m.root, "brew-bin", n))
		if err != nil {
			m.t.Fatal(err)
		}
		m.write("bin/"+n, string(b))
	}
	tools := filepath.Join(m.root, "tools")
	os.MkdirAll(tools, 0o755)
	for _, n := range []string{"sh", "bash", "awk", "sed", "head", "grep", "dirname", "mkdir", "cp", "cat", "touch", "chmod",
		"tr", "mktemp", "rm", "mv", "tar", "gzip", "sleep", "shasum"} {
		p, err := exec.LookPath(n)
		if err != nil {
			m.t.Skip("no ", n)
		}
		os.Symlink(p, filepath.Join(tools, n))
	}
	script, err := filepath.Abs("../../scripts/install-macos.sh")
	if err != nil {
		m.t.Fatal(err)
	}
	c := exec.Command(filepath.Join(tools, "bash"), script)
	c.Env = append([]string{"HOME=" + m.root + "/home", "PATH=" + m.root + "/bin:" + tools, "BIN=" + m.root + "/bin",
		"STUBS=" + m.root + "/brew-bin", "HEXASHIP_BREW=" + m.root + "/bin/brew", "HEXASHIP_NO_PROMPT=1"}, m.env...)
	out, err := c.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); ok {
		return string(out), ee.ExitCode()
	} else if err != nil {
		m.t.Fatal(err)
	}
	return string(out), 0
}

func (m *testMac) log() string {
	b, _ := os.ReadFile(filepath.Join(m.root, "log"))
	return string(b)
}

func says(t *testing.T, s string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in:\n%s", w, s)
		}
	}
}

func TestInstallMacFresh(t *testing.T) {
	m := newTestMac(t)
	m.env = []string{"SHELL=/bin/zsh"}
	out, code := m.run("go") // a go that is there is used
	if code != 0 {
		t.Fatal(code, out)
	}
	says(t, out, "Installing with Homebrew: podman gh git\n", "8 CPUs, 10240 MB", "Built ", "hexaship doctor --install",
		"Added one line to "+m.root+"/home/.zshrc")
	says(t, m.log(), "podman machine init --cpus 8 --memory 10240 --disk-size 100 --rootful=false",
		"podman machine start podman-machine-default", "gh repo view hexaship/hexaship", "go build -o ")
	// Again: nothing is installed or created twice.
	os.Remove(filepath.Join(m.root, "log"))
	out, code = m.run()
	if code != 0 || strings.Contains(out, "Installing") || strings.Contains(m.log(), "machine init") || strings.Contains(m.log(), "machine start") {
		t.Fatal(code, out, m.log())
	}
}

func TestInstallMacRefuses(t *testing.T) {
	for _, c := range []struct {
		name, prog, body, want string
		code                   int
	}{
		{"Linux", "uname", `echo Linux`, "for macOS", 1},
		{"Intel", "sysctl", `echo 0`, "Apple silicon", 1},
		{"old macOS", "sw_vers", `echo 13.7`, "macOS 14 or newer", 1},
		{"root", "id", `echo 0`, "not with sudo", 1},
	} {
		m := newTestMac(t)
		m.fake(c.prog, c.body)
		out, code := m.run()
		if code != c.code || !strings.Contains(out, c.want) || m.log() != "" {
			t.Errorf("%s: %d %s %s", c.name, code, out, m.log())
		}
	}
}

func TestInstallMacLeavesToThePerson(t *testing.T) {
	m := newTestMac(t)
	m.env = []string{"HEXASHIP_BREW=" + m.root + "/nothing"}
	out, code := m.run()
	if code != 10 || m.log() != "" {
		t.Errorf("no Homebrew: %d %s", code, out)
	}
	says(t, out, "raw.githubusercontent.com/Homebrew/install/HEAD/install.sh")

	m = newTestMac(t)
	m.write("home/signed-out", "")
	out, code = m.run()
	if code != 10 || strings.Contains(m.log(), "go build") {
		t.Errorf("no GitHub sign-in: %d %s", code, out)
	}
	says(t, out, "gh auth login")

	// One failed sign-in check is tried again; two failures with gh still signed in say gh's error and never start a sign-in.
	m = newTestMac(t)
	m.env = []string{"API_FAILS=1", "HEXASHIP_GH_RETRY_WAIT=0"}
	out, code = m.run("go")
	if code != 0 || strings.Contains(out, "gh auth login") || strings.Contains(m.log(), "auth login") {
		t.Errorf("one blip: %d %s %s", code, out, m.log())
	}
	m = newTestMac(t)
	m.env = []string{"API_FAILS=9", "HEXASHIP_GH_RETRY_WAIT=0"}
	out, code = m.run()
	if code != 1 || strings.Contains(m.log(), "auth login") || strings.Contains(out, "gh auth login") || strings.Contains(m.log(), "go build") {
		t.Errorf("two failures: %d %s %s", code, out, m.log())
	}
	says(t, out, "gh could not check your GitHub sign-in", "error connecting to api.github.com", "Run the installer again.")

	// With the API unreachable, gh auth status also says the token is invalid: not a sign-out. A 401 from the API is.
	m = newTestMac(t)
	m.env = []string{"API_FAILS=9", "AUTH_BAD=1", "HEXASHIP_GH_RETRY_WAIT=0"}
	out, code = m.run()
	if code != 1 || strings.Contains(m.log(), "auth login") || strings.Contains(out, "gh auth login") {
		t.Errorf("network down: %d %s %s", code, out, m.log())
	}
	says(t, out, "gh could not check your GitHub sign-in", "error connecting to api.github.com")
	m = newTestMac(t)
	m.env = []string{"API_FAILS=9", "AUTH_BAD=1", "API_ERR=gh: Bad credentials (HTTP 401)", "HEXASHIP_GH_RETRY_WAIT=0"}
	out, code = m.run()
	if code != 10 || strings.Contains(out, "could not check") {
		t.Errorf("401: %d %s", code, out)
	}
	says(t, out, "gh auth login")

	// An answer that is not a number is said plainly, not compared.
	m = newTestMac(t)
	m.stub("podman", `case "$*" in *CPUs*) echo "<no value>" ;; *Rootless*) echo true ;; esac`)
	out, code = m.run("podman")
	if code != 1 || strings.Contains(out, "integer") {
		t.Errorf("odd CPU count: %d %s", code, out)
	}
	says(t, out, "how many CPUs")

	// A machine that is already there is started, never changed; a rootful one stops the install.
	m = newTestMac(t)
	m.write("home/machines", "work\n")
	m.write("home/rootless", "false\n")
	out, code = m.run("podman")
	if code != 1 || strings.Contains(m.log(), "machine init") || strings.Contains(m.log(), "machine set") {
		t.Errorf("rootful: %d %s %s", code, out, m.log())
	}
	says(t, out, "podman machine set --rootful=false")
	says(t, m.log(), "podman machine start work")
}

// Tools from anywhere are enough: MacPorts' folder is put on the PATH, and Homebrew is not asked for.
func TestInstallMacWithoutHomebrew(t *testing.T) {
	m := newTestMac(t)
	ports := filepath.Join(m.root, "ports")
	os.MkdirAll(ports, 0o755)
	for _, n := range []string{"podman", "gh", "git", "go"} {
		b, err := os.ReadFile(filepath.Join(m.root, "brew-bin", n))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(ports, n), b, 0o755)
	}
	m.env = []string{"HEXASHIP_BREW=" + m.root + "/nothing", "HEXASHIP_MACPORTS=" + ports}
	out, code := m.run()
	if code != 0 || strings.Contains(out, "with Homebrew") || strings.Contains(m.log(), "brew install") {
		t.Fatal(code, out)
	}
	says(t, m.log(), "go build -o ")
	// The person's PATH lacked the folder, so they are told the line that adds it.
	says(t, out, "Warning: "+ports+" (MacPorts) is not on your PATH.", "echo 'export PATH=\""+ports+":$PATH\"' >> ~/.zprofile")
}

// With no go, Go comes from go.dev (a stand-in curl here), is checked against the published sum and is never asked of Homebrew.
func TestInstallMacFetchesGo(t *testing.T) {
	for _, good := range []bool{true, false} {
		m := newTestMac(t)
		// The tarball holds the stand-in go. go.mod's version names the file.
		dl := filepath.Join(m.root, "dl")
		os.MkdirAll(filepath.Join(dl, "go", "bin"), 0o755)
		b, err := os.ReadFile(filepath.Join(m.root, "brew-bin", "go"))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dl, "go", "bin", "go"), b, 0o755)
		os.Remove(filepath.Join(m.root, "brew-bin", "go"))
		mod, err := os.ReadFile("../../go.mod")
		if err != nil {
			t.Fatal(err)
		}
		name := "go" + regexp.MustCompile(`(?m)^go (\S+)`).FindStringSubmatch(string(mod))[1] + ".darwin-arm64.tar.gz"
		if out, err := exec.Command("tar", "-C", dl, "-czf", filepath.Join(dl, name), "go").CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
		tarball, err := os.ReadFile(filepath.Join(dl, name))
		if err != nil {
			t.Fatal(err)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(tarball))
		if !good {
			sum = strings.Repeat("0", 64)
		}
		m.write("dl/index.json", `[{"files": [{"filename": "`+name+`", "sha256": "`+sum+`"}]}]`)
		m.fake("curl", `echo "curl $*" >>"`+m.root+`/log"
case "$*" in
*mode=json*) cat "`+dl+`/index.json" ;;
*) while [ "$1" != -o ]; do shift; done; cp "`+filepath.Join(dl, name)+`" "$2" ;;
esac`)

		out, code := m.run()
		got := filepath.Join(m.root, "home/.local/share/hexaship/go")
		says(t, out, "Installing with Homebrew: podman gh git\n")
		says(t, m.log(), "https://go.dev/dl/"+name)
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(got), "go-download.*")); len(left) != 0 {
			t.Error("left behind:", left)
		}
		if !good {
			if code != 1 || strings.Contains(m.log(), "go build") {
				t.Error(code, out, m.log())
			}
			says(t, out, "does not match go.dev's")
			if _, err := os.Stat(got); err == nil {
				t.Error("installed despite the checksum")
			}
			continue
		}
		if code != 0 {
			t.Fatal(code, out, m.log())
		}
		says(t, out, "Downloading Go ", "Built ")
		says(t, m.log(), "go build -o ")
		// Again: the Go fetched before is used.
		os.Remove(filepath.Join(m.root, "log"))
		out, code = m.run()
		if code != 0 || strings.Contains(m.log(), "curl ") {
			t.Fatal(code, out, m.log())
		}
		says(t, m.log(), "go build -o ")
	}
}

func TestInstallMacStopsAHungStart(t *testing.T) {
	m := newTestMac(t)
	m.stub("podman", `case "$1 $2" in
"info "*) exit 125 ;;
"machine list") echo work ;;
"machine start") exec sleep 60 ;;
esac`)
	m.env = []string{"HEXASHIP_VM_START_TIMEOUT=2"}
	start := time.Now()
	out, code := m.run("podman")
	if code != 1 || time.Since(start) > 30*time.Second {
		t.Fatal(code, time.Since(start), out)
	}
	says(t, out, "did not start within 2 s", "nested virtualisation")
	says(t, m.log(), "podman machine stop work")

	// A start that fails at once is said as before.
	m = newTestMac(t)
	m.stub("podman", `case "$1 $2" in "info "*) exit 125 ;; "machine list") echo work ;; "machine start") exit 3 ;; esac`)
	out, code = m.run("podman")
	if code != 1 || strings.Contains(m.log(), "machine stop") {
		t.Fatal(code, out, m.log())
	}
	says(t, out, "did not start. Fix what it says above")
}
