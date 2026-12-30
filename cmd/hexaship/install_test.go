package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestInstallScriptParses(t *testing.T) {
	for _, s := range []string{"../../install.sh", "../../scripts/install.sh", "../../scripts/install-macos.sh", "../../scripts/ci-install.sh",
		"../../scripts/ci-shellcheck.sh", "../../scripts/test-install-mac.sh",
		"../../scripts/release.sh", "../../scripts/test-install-release.sh", "../../scripts/test-release.sh",
		"../../scripts/release-gate.sh", "../../scripts/test-release-gate.sh"} {
		if out, err := exec.Command("bash", "-n", s).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", s, err, out)
		}
	}
}

// machine is a pretend computer for install.sh: PATH holds only fakes and the plain tools, so nothing here can install,
// sign in or use sudo for real.
type machine struct {
	t    *testing.T
	root string
	env  map[string]string
}

func newMachine(t *testing.T) *machine {
	m := &machine{t: t, root: t.TempDir()}
	for _, dir := range []string{"bin", "stash", "home", "etc", "src/.git", "src/scripts"} {
		if err := os.MkdirAll(m.path(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"bash", "sh", "awk", "sed", "grep", "sort", "head", "cat", "tr", "mkdir", "mktemp", "rm", "mv", "cp",
		"dirname", "sha256sum", "tar", "gzip", "chmod", "env"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("no %s here", tool)
		}
		if err := os.Symlink(p, m.path("bin/"+tool)); err != nil {
			t.Fatal(err)
		}
	}
	m.env = map[string]string{"PATH": m.path("bin"), "HOME": m.path("home"), "FAKE": m.root, "HEXASHIP_SRC": m.path("src"),
		"HEXASHIP_ETC": m.path("etc"), "HEXASHIP_SYSTEM_GO": m.path("none"), "HEXASHIP_NO_PROMPT": "1",
		"HEXASHIP_GH_RETRY_WAIT": "0"}
	// The certificates install.sh looks for, so these tests do not depend on where this computer keeps its own.
	if err := os.MkdirAll(m.path("etc/ssl/certs"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.write("etc/ssl/certs/ca-certificates.crt", "")
	m.write("etc/subuid", "tester:100000:65536\n")
	m.write("etc/subgid", "tester:100000:65536\n")
	m.write("src/go.mod", "module github.com/hexaship/hexaship\n\ngo 1.27.3\n")
	script, err := os.ReadFile("../../scripts/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	m.write("src/scripts/install.sh", string(script))

	m.fake("id", `case $1 in -u) echo ${FAKE_UID:-1000} ;; -un) echo "${FAKE_USER:-tester}" ;; esac`)
	m.fake("uname", `case $1 in -s) echo Linux ;; -m) echo x86_64 ;; esac`)
	m.fake("git", `echo "git $*" >>$FAKE/log
while [ "$1" = -c ]; do shift 2; done
case "$1 $3" in clone*) net=clone ;; *" fetch") net=fetch ;; *) net= ;; esac
[ -z "$net" ] || echo "git $net config=$GIT_CONFIG_GLOBAL nosystem=$GIT_CONFIG_NOSYSTEM" >>$FAKE/env
case "$*" in *symbolic-ref*) echo main ;; esac
# The installer reads the clone's go.mod at HEAD to tell a Hexaship clone from any other folder.
[ "$1 $3 $4 $5" != "-C cat-file blob HEAD:go.mod" ] || cat "$2/go.mod"
[ "$1" = --version ] && echo "git version 2.53.0"
[ "$1" != clone ] || { for a; do dest=$a; done; cp -r $FAKE/template "$dest"; }
exit 0`)
	m.fake("gh", `echo "gh $*" >>$FAKE/log
echo "env $GIT_TERMINAL_PROMPT/$GH_PROMPT_DISABLED/$GIT_SSH_COMMAND" >>$FAKE/env
case "$1 $2" in
"api --hostname")
	# API_FAILS=n: the first n calls fail with API_ERR, as a network blip would.
	if [ -n "${API_FAILS:-}" ]; then
		n=$(cat $FAKE/api-calls 2>/dev/null || echo 0); echo $((n + 1)) >$FAKE/api-calls
		[ "$n" -ge "$API_FAILS" ] || { echo "${API_ERR:-error connecting to api.github.com}" >&2; exit 1; }
	fi
	[ -z "${TOKEN_ONLY:-}" ] || [ -n "${GH_TOKEN:-}" ] || exit 1; [ -z "${SIGNED_OUT:-}" ] || [ -e $FAKE/signed-in ] || exit 1; echo sam ;;
"auth status") [ -z "${AUTH_BAD:-}" ] || { echo "X Failed to log in to github.com account sam (keyring)
  - The token in keyring is invalid." >&2; exit 1; }
	[ -z "${SIGNED_OUT:-}" ] || [ -e $FAKE/signed-in ] || { echo "You are not logged into any GitHub hosts. To log in, run: gh auth login" >&2; exit 1; } ;;
"auth login") : >$FAKE/signed-in ;;
"repo view") [ -z "${NO_ACCESS:-}" ] || { echo "Could not resolve to a Repository" >&2; exit 1; } ;;
esac`)
	m.fake("podman", `echo "podman $*" >>$FAKE/log
[ "$1" != info ] || echo true`)
	for _, name := range []string{"newuidmap", "passt", "apt-get"} {
		m.fake(name, "exit 0")
	}
	m.fake("curl", `echo "curl $*" >>$FAKE/log
for a; do url=$a; done
case $url in
https://claude.ai/install.sh) echo "printf '#!/bin/sh\nexit 0\n' >$FAKE/bin/claude; chmod +x $FAKE/bin/claude" ;;
https://go.dev/dl/\?*) cat $FAKE/go.json ;;
https://go.dev/dl/*) cp $FAKE/go.tar.gz "$4" ;;
esac`)
	// sudo only records what it was asked, and then the packages and ids are "there".
	m.fake("sudo", `echo "sudo $*" >>$FAKE/log
cp $FAKE/stash/* $FAKE/bin/ 2>/dev/null
echo tester:100000:65536 >$FAKE/etc/subuid
echo tester:100000:65536 >$FAKE/etc/subgid`)
	m.fake("go", fakeGo)
	return m
}

// fakeGo "builds" a hexaship that records how it was run.
const fakeGo = `case $1 in
env) echo ${FAKE_GO:-go1.27.3} ;;
build)
	echo "go build with $0" >>$FAKE/log
	cat >"$3" <<'BIN'
#!/bin/sh
case $1 in
version) echo "hexaship 9.9" ;;
*) echo "hexaship $* path-add=${HEXASHIP_PATH_ADD:-}" >>$FAKE/log ;;
esac
BIN
	chmod +x "$3" ;;
esac`

func (m *machine) path(p string) string { return filepath.Join(m.root, p) }

func (m *machine) write(p, body string) {
	m.t.Helper()
	if err := os.WriteFile(m.path(p), []byte(body), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) fake(name, body string) {
	m.t.Helper()
	if err := os.WriteFile(m.path("bin/"+name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

// missing takes a command away until sudo is run.
func (m *machine) missing(name string) {
	m.t.Helper()
	if err := os.Rename(m.path("bin/"+name), m.path("stash/"+name)); err != nil {
		m.t.Fatal(err)
	}
}

// install pipes the script into bash, like `curl | bash`, in a session with no terminal of its own.
func (m *machine) install(script []byte) (out string, code int) {
	m.t.Helper()
	if script == nil {
		var err error
		if script, err = os.ReadFile("../../install.sh"); err != nil {
			m.t.Fatal(err)
		}
	}
	c := exec.Command(m.path("bin/bash"))
	c.Stdin, c.Dir = bytes.NewReader(script), m.root
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	for k, v := range m.env {
		c.Env = append(c.Env, k+"="+v)
	}
	b, err := c.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(b), exit.ExitCode()
	} else if err != nil {
		m.t.Fatal(err)
	}
	return string(b), 0
}

func (m *machine) log() string {
	b, _ := os.ReadFile(m.path("log"))
	return string(b)
}

func has(t *testing.T, s string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Fatalf("missing %q in:\n%s", w, s)
		}
	}
}

func TestInstallNoPromptNeverUsesSudo(t *testing.T) {
	for name, env := range map[string]string{"asked for": "1", "asked for in words": "true", "no terminal": ""} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.env["HEXASHIP_NO_PROMPT"] = env
			m.missing("gh")
			m.write("etc/subuid", "other:100000:65536\n")
			m.write("etc/subgid", "")
			out, code := m.install(nil)
			if code != 10 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			// Everything the person must do, said once.
			if want := "Run this yourself, then run the install line again:\n  sudo sh -c 'apt-get update && " +
				"DEBIAN_FRONTEND=noninteractive apt-get install -y gh && usermod --add-subuids 165536-231071 " +
				"--add-subgids 165536-231071 tester' && podman system migrate\n  gh auth login\n  gh auth setup-git\n"; out != want {
				t.Fatalf("got:\n%s\nwant:\n%s", out, want)
			}
			if strings.Contains(m.log(), "sudo") {
				t.Fatal(m.log())
			}
		})
	}
}

func TestInstallNoPromptSignIn(t *testing.T) {
	m := newMachine(t)
	m.env["SIGNED_OUT"] = "1"
	out, code := m.install(nil)
	if code != 10 || strings.Contains(m.log(), "auth login") {
		t.Fatalf("exit %d\n%s\n%s", code, out, m.log())
	}
	has(t, out, "Run this yourself, then run the install line again:\n  gh auth login\n  gh auth setup-git\n")
}

// One failed "gh api user" (a network blip, or gh renewing its token) is tried again, and is not "not signed in".
func TestInstallRetriesTheSignInCheck(t *testing.T) {
	for name, run := range map[string]func(*machine) (string, int){
		"bootstrap":    func(m *machine) (string, int) { return m.install(nil) },
		"build script": func(m *machine) (string, int) { return m.buildFromClone() },
	} {
		t.Run(name+", fails once", func(t *testing.T) {
			m := newMachine(t)
			m.env["API_FAILS"] = "1"
			out, code := run(m)
			// The build script stops on the missing coding tool in this pretend machine; it is the gh line that counts.
			if (name == "bootstrap" && code != 0) || strings.Contains(out, "not signed in") || strings.Contains(m.log(), "auth login") ||
				(name == "build script" && !strings.Contains(out, "ok       gh, signed in")) {
				t.Fatalf("exit %d\n%s\n%s", code, out, m.log())
			}
		})
		t.Run(name+", fails twice with gh signed in", func(t *testing.T) {
			m := newMachine(t)
			m.env["API_FAILS"] = "9"
			out, code := run(m)
			if code == 0 || strings.Contains(out, "not signed in") || strings.Contains(m.log(), "auth login") {
				t.Fatalf("exit %d\n%s\n%s", code, out, m.log())
			}
			has(t, out, "could not check your GitHub sign-in", "error connecting to api.github.com")
			if strings.Contains(out, "Run: gh auth login") || strings.Contains(out, "  gh auth login") {
				t.Fatalf("told to sign in:\n%s", out)
			}
		})
		t.Run(name+", truly signed out", func(t *testing.T) {
			m := newMachine(t)
			m.env["SIGNED_OUT"] = "1"
			out, code := run(m)
			if strings.Contains(out, "could not check") {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if name == "build script" {
				has(t, out, "missing  gh is not signed in", "gh auth login")
			} else if code != 10 {
				t.Fatalf("exit %d\n%s", code, out)
			} else {
				has(t, out, "Run this yourself, then run the install line again:\n  gh auth login")
			}
		})
		// With the API unreachable, gh auth status also says the token is invalid: that is not a sign-out.
		t.Run(name+", network down, auth status says the token is invalid", func(t *testing.T) {
			m := newMachine(t)
			m.env["API_FAILS"], m.env["AUTH_BAD"] = "9", "1"
			out, code := run(m)
			if code == 0 || strings.Contains(out, "not signed in") || strings.Contains(m.log(), "auth login") ||
				strings.Contains(out, "Run this yourself") {
				t.Fatalf("exit %d\n%s\n%s", code, out, m.log())
			}
			has(t, out, "could not check your GitHub sign-in", "error connecting to api.github.com")
		})
		t.Run(name+", the API says 401", func(t *testing.T) {
			m := newMachine(t)
			m.env["API_FAILS"], m.env["AUTH_BAD"], m.env["API_ERR"] = "9", "1", "gh: Bad credentials (HTTP 401)"
			out, code := run(m)
			if strings.Contains(out, "could not check") {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if name == "build script" {
				has(t, out, "missing  gh is not signed in")
			} else {
				has(t, out, "Run this yourself, then run the install line again:\n  gh auth login")
			}
		})
	}
}

// A token in the environment passes the check, and it is said that the person's own login will not use it (#86).
func TestInstallSaysATokenIsNotYourOwnLogin(t *testing.T) {
	m := newMachine(t)
	m.env["TOKEN_ONLY"], m.env["GH_TOKEN"] = "1", "not-a-real-token"
	out, code := m.install(nil)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	has(t, out, "ok       gh, signed in", "For your own login: env -u GH_TOKEN -u GITHUB_TOKEN gh auth login")
	if n := strings.Count(out, "which your own login (--github own) does not use"); n != 1 {
		t.Fatalf("said %d times:\n%s", n, out)
	}
	// With a stored login as well, there is nothing to say.
	delete(m.env, "TOKEN_ONLY")
	if out, code = m.install(nil); code != 0 || strings.Contains(out, "--github own) does not use") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestInstallNoPromptWithATerminalStillNeverAsks(t *testing.T) {
	m := newMachine(t)
	m.write("tty", "y\n")
	m.env["HEXASHIP_TTY"] = m.path("tty")
	out, code := m.install(nil)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if strings.Contains(out, "[Y/n]") || strings.Contains(m.log(), "claude.ai") || strings.Contains(m.log(), "hexaship setup") {
		t.Fatalf("%s\n%s", out, m.log())
	}
	env, _ := os.ReadFile(m.path("env"))
	has(t, string(env), "env 0/1/ssh -oBatchMode=yes")

	// 0 means the same as not set.
	m.env["HEXASHIP_NO_PROMPT"] = "0"
	out, code = m.install(nil)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	has(t, m.log(), "claude.ai/install.sh", "hexaship setup")
}

func TestInstallWithoutApt(t *testing.T) {
	m := newMachine(t)
	m.missing("passt")
	m.missing("apt-get")
	out, code := m.install(nil)
	if code != 10 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	has(t, out, "Run this yourself", "install these with your package manager: passt")
}

func TestInstallKeepsAnOddUserNameAwayFromRoot(t *testing.T) {
	for _, name := range []string{"x';touch pwned;'", "a b", "$(touch pwned)", "a;touch pwned", "-G"} {
		for _, prompt := range []bool{true, false} {
			m := newMachine(t)
			m.env["FAKE_USER"] = name
			m.write("etc/subuid", "")
			if prompt {
				m.write("tty", "n\n")
				m.env["HEXASHIP_NO_PROMPT"], m.env["HEXASHIP_TTY"] = "", m.path("tty")
			}
			out, code := m.install(nil)
			if want := map[bool]int{true: 1, false: 10}[prompt]; code != want {
				t.Fatalf("%q: exit %d, want %d\n%s", name, code, want, out)
			}
			has(t, out, "usermod --add-subuids 165536-231071 --add-subgids 165536-231071 <your user>")
			if _, err := os.Stat(m.path("pwned")); err == nil || strings.Contains(m.log(), "sudo") || strings.Contains(out, "pwned") {
				t.Fatalf("%q: %s\n%s", name, out, m.log())
			}
		}
	}
}

func TestInstallSaysWhatAnAdminMustRun(t *testing.T) {
	m := newMachine(t)
	m.write("tty", "n\n")
	m.env["HEXASHIP_NO_PROMPT"], m.env["HEXASHIP_TTY"] = "", m.path("tty")
	m.missing("passt")
	m.fake("sudo", "exit 1")
	out, code := m.install(nil)
	if code != 1 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	has(t, out, "ask an admin to run this as root:\n  apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y passt\n")
}

// The first run clones and needs sudo; running the line again only updates and builds.
func TestInstallAgain(t *testing.T) {
	m := newMachine(t)
	if err := os.Rename(m.path("src"), m.path("template")); err != nil {
		t.Fatal(err)
	}
	m.write("tty", "n\n")
	m.env["HEXASHIP_NO_PROMPT"], m.env["HEXASHIP_TTY"] = "", m.path("tty")
	m.missing("passt")
	out, code := m.install(nil)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if log := m.log(); strings.Count(log, "sudo ") != 1 || strings.Count(log, " clone ") != 1 {
		t.Fatal(log)
	}
	// Over https with gh's sign-in, whatever the person's git and gh are set to.
	has(t, m.log(), "-c credential.helper= -c credential.helper=!gh auth git-credential clone --quiet "+
		"https://github.com/hexaship/hexaship.git "+m.path("src"))

	if err := os.Remove(m.path("log")); err != nil {
		t.Fatal(err)
	}
	out, code = m.install(nil)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	log := m.log()
	if strings.Contains(log, "sudo") || strings.Contains(log, "clone") {
		t.Fatal(log)
	}
	has(t, log, "fetch --quiet --tags --force https://github.com/hexaship/hexaship.git +refs/heads/*:refs/remotes/origin/*",
		"checkout --quiet main --", "merge --quiet --ff-only refs/remotes/origin/main", "go build", "hexaship setup")
	env, _ := os.ReadFile(m.path("env"))
	has(t, string(env), "git clone config=/dev/null nosystem=1\n", "git fetch config=/dev/null nosystem=1\n")
}

func TestInstallRefuses(t *testing.T) {
	m := newMachine(t)
	m.env["FAKE_UID"] = "0"
	out, code := m.install(nil)
	if code != 1 || m.log() != "" {
		t.Fatalf("exit %d\n%s\n%s", code, out, m.log())
	}
	has(t, out, "not with sudo")

	m = newMachine(t)
	m.env["NO_ACCESS"] = "1"
	out, code = m.install(nil)
	if code != 1 || strings.Contains(m.log(), "go build") || strings.Contains(m.log(), "clone") {
		t.Fatalf("exit %d\n%s\n%s", code, out, m.log())
	}
	has(t, out, "GitHub user sam is signed in, but hexaship/hexaship could not be reached: run the line again")

	m = newMachine(t)
	m.env["HEXASHIP_SRC"] = "--upload-pack=x"
	out, code = m.install(nil)
	if code != 1 || m.log() != "" {
		t.Fatalf("exit %d\n%s\n%s", code, out, m.log())
	}

	// A ref with anything odd in it is refused before anything runs.
	for _, ref := range []string{"main&x=1", "a b", "x?y", "v1#2", "-x", "$(touch pwned)"} {
		m = newMachine(t)
		m.env["HEXASHIP_REF"] = ref
		out, code = m.install(nil)
		if code != 1 || m.log() != "" {
			t.Fatalf("%q: exit %d\n%s\n%s", ref, code, out, m.log())
		}
		has(t, out, "HEXASHIP_REF must be a branch or a tag")
	}

	// A download cut short runs nothing.
	m = newMachine(t)
	script, err := os.ReadFile("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []int{len(script) / 3, len(script) / 2, bytes.LastIndex(script, []byte("\nmain "))} {
		m.install(script[:at])
		if m.log() != "" {
			t.Fatalf("cut at %d ran: %s", at, m.log())
		}
	}
}

func TestInstallNoPromptSucceeds(t *testing.T) {
	m := newMachine(t)
	m.fake("hexaship", "exit 0") // another one, first on PATH
	out, code := m.install(nil)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	has(t, out, "Warning: typing hexaship runs "+m.path("bin/hexaship"))
	has(t, out, "Installed: "+m.path("home/.local/bin/hexaship")+" (9.9)\nNext: hexaship setup\n", "No coding tool yet")
	has(t, m.log(), "git -C "+m.path("src")+" checkout --quiet main --", "merge --quiet --ff-only refs/remotes/origin/main")
	if log := m.log(); strings.Contains(log, "sudo") || strings.Contains(log, "hexaship setup") || strings.Contains(log, "claude.ai") {
		t.Fatal(log)
	}
	if strings.Contains(out, "Next steps") {
		t.Fatalf("the build script's own steps are for a person running it by hand:\n%s", out)
	}
}

func TestInstallAsksForSudoOnceAndHandsOver(t *testing.T) {
	m := newMachine(t)
	// The "terminal" is a file that answers yes.
	m.write("tty", "y\n")
	m.env["HEXASHIP_NO_PROMPT"], m.env["HEXASHIP_TTY"], m.env["SIGNED_OUT"] = "", m.path("tty"), "1"
	m.env["HEXASHIP_REF"] = "some/branch"
	m.missing("gh")
	m.missing("passt")
	m.write("etc/subuid", "")
	out, code := m.install(nil)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	log := m.log()
	if strings.Count(log, "sudo ") != 1 {
		t.Fatal(log)
	}
	has(t, log, "sudo sh -c apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y gh passt && "+
		"usermod --add-subuids 165536-231071 tester\n",
		"podman system migrate", "gh auth login --hostname github.com --git-protocol https --web", "gh auth setup-git",
		"checkout --quiet some/branch --", "curl -fsSL https://claude.ai/install.sh",
		"hexaship setup path-add="+m.path("home/.local/bin"))
	has(t, out, "Hexaship needs sudo once", "install these packages: gh passt")
}

func TestInstallFetchesGo(t *testing.T) {
	// install.sh hands a Mac to install-macos.sh before it gets to fetch_go, and a Mac's sha256sum has no --status.
	if runtime.GOOS != "linux" {
		t.Skip("install.sh fetches Go only on Linux")
	}
	var tarball bytes.Buffer
	gz := gzip.NewWriter(&tarball)
	tw := tar.NewWriter(gz)
	body := "#!/bin/sh\n" + strings.Replace(fakeGo, "${FAKE_GO:-go1.27.3}", "go1.27.3", 1) + "\n"
	if err := tw.WriteHeader(&tar.Header{Name: "go/bin/go", Mode: 0o755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write([]byte(body))
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	good := fmt.Sprintf("%x", sha256.Sum256(tarball.Bytes()))

	for name, sum := range map[string]string{"right sum": good, "wrong sum": strings.Repeat("0", 64)} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.env["FAKE_GO"] = "go1.22.0" // the one on PATH is too old
			m.write("go.tar.gz", tarball.String())
			m.write("go.json", `[
 {
  "version": "go1.27.3",
  "files": [
   {
    "filename": "go1.27.3.linux-arm64.tar.gz",
    "sha256": "`+strings.Repeat("1", 64)+`"
   },
   {
    "filename": "go1.27.3.linux-amd64.tar.gz",
    "os": "linux",
    "sha256": "`+sum+`",
    "kind": "archive"
   }
  ]
 }
]`)
			out, code := m.install(nil)
			own := m.path("home/.local/share/hexaship/go/bin/go")
			_, err := os.Stat(own)
			if sum != good {
				if code != 1 || err == nil || strings.Contains(m.log(), "go build") {
					t.Fatalf("exit %d\n%s", code, out)
				}
				has(t, out, "does not match")
				if left, _ := filepath.Glob(m.path("home/.local/share/hexaship/go*")); len(left) != 0 {
					t.Fatalf("left behind: %v", left)
				}
				return
			}
			if code != 0 || err != nil {
				t.Fatalf("exit %d %v\n%s", code, err, out)
			}
			has(t, m.log(), "go build with "+own)
			if strings.Contains(m.log(), "sudo") {
				t.Fatal(m.log())
			}
		})
	}
}

// buildFromClone runs scripts/install.sh from the pretend clone, as a person who did the install by hand does.
func (m *machine) buildFromClone() (out string, code int) {
	m.t.Helper()
	c := exec.Command(m.path("bin/bash"), m.path("src/scripts/install.sh"))
	c.Dir = m.root
	for k, v := range m.env {
		c.Env = append(c.Env, k+"="+v)
	}
	b, err := c.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(b), exit.ExitCode()
	} else if err != nil {
		m.t.Fatal(err)
	}
	return string(b), 0
}

// scripts/install.sh says what is missing and builds nothing until it is all there.
func TestBuildScriptBuildsNothingWithSomethingMissing(t *testing.T) {
	oldGit := func(v string) func(*machine) {
		return func(m *machine) { m.fake("git", `[ "$1" != --version ] || echo "git version `+v+`"`) }
	}
	for name, c := range map[string]struct {
		spoil func(*machine)
		says  []string
	}{
		"old git": {oldGit("2.30.0"), []string{"missing  git 2.41 or newer (found 2.30.0)"}},
		// 2.9 is older than 2.41, though it sorts after it as text.
		"old git, one digit": {oldGit("2.9.5"), []string{"missing  git 2.41 or newer (found 2.9.5)"}},
		"gh not signed in":   {func(m *machine) { m.env["SIGNED_OUT"] = "1" }, []string{"missing  gh is not signed in", "gh auth login"}},
		"old Go": {func(m *machine) { m.env["FAKE_GO"] = "go1.22.0" },
			[]string{"missing  Go 1.27.3 or newer (found 1.22.0)", "https://go.dev/dl/go1.27.3.linux-amd64.tar.gz",
				"sha256sum go1.27.3.linux-amd64.tar.gz", "https://go.dev/dl/\n"}},
		// go.mod may name no patch, and there is no go1.28.linux-amd64.tar.gz.
		"old Go, no patch in go.mod": {func(m *machine) {
			m.env["FAKE_GO"] = "go1.22.0"
			m.write("src/go.mod", "module github.com/hexaship/hexaship\n\ngo 1.28\n")
		}, []string{"Go 1.28 or newer", "https://go.dev/dl/go1.28.0.linux-amd64.tar.gz", "sha256sum go1.28.0.linux-amd64.tar.gz",
			"-xzf go1.28.0.linux-amd64.tar.gz"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			c.spoil(m)
			out, code := m.buildFromClone()
			if code != 1 || strings.Contains(m.log(), "go build") {
				t.Fatalf("exit %d\n%s\n%s", code, out, m.log())
			}
			has(t, out, append(c.says, "Nothing was built.")...)
		})
	}
}

// The build goes beside the installed program and replaces it only when it runs.
func TestBuildScriptKeepsTheOldProgramUntilTheNewOneRuns(t *testing.T) {
	const old = "#!/bin/sh\necho old\n"
	for name, c := range map[string]struct {
		build string
		code  int
	}{
		"the build stops half way": {`echo half >"$3"; exit 1`, 1},
		"what was built fails":     {`printf '#!/bin/sh\nexit 1\n' >"$3"; chmod +x "$3"`, 1},
		"a good build":             {`printf '#!/bin/sh\necho "hexaship 9.9"\n' >"$3"; chmod +x "$3"`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			if err := os.MkdirAll(m.path("home/.local/bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			live := m.path("home/.local/bin/hexaship")
			if err := os.WriteFile(live, []byte(old), 0o755); err != nil {
				t.Fatal(err)
			}
			// The live path must hold the old program while the build runs.
			m.fake("go", `case $1 in env) echo go1.27.3 ;; build) echo "$3" >$FAKE/out; `+c.build+` ;; esac`)
			m.env["HEXASHIP_FROM_BOOTSTRAP"] = "1"
			out, code := m.buildFromClone()
			if code != c.code {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if to, _ := os.ReadFile(m.path("out")); strings.TrimSpace(string(to)) != m.path("home/.local/bin/.hexaship.new") {
				t.Fatalf("built to %s", to)
			}
			b, err := os.ReadFile(live)
			if err != nil || (string(b) == old) != (c.code != 0) {
				t.Fatalf("%v: the live program is %q\n%s", err, b, out)
			}
			if _, err := os.Stat(m.path("home/.local/bin/.hexaship.new")); err == nil {
				t.Fatal("the new build was left behind")
			}
		})
	}
}

// Long-running hexaship processes keep the old program after an update, and are named. With no ps nothing is said.
func TestBuildScriptNamesWhatStillRuns(t *testing.T) {
	m := newMachine(t)
	m.env["HEXASHIP_FROM_BOOTSTRAP"] = "1"
	out, code := m.buildFromClone()
	if code != 0 || strings.Contains(out, "still running") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	m.fake("ps", `printf ' %s %s\n' 1000 '/x/hexaship dashboard' 1000 'hexaship status' 2000 'hexaship watch'`)
	out, code = m.buildFromClone()
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	has(t, out, "Warning: still running the old program: hexaship dashboard. Restart them to use the new one.\n")
}

func TestBuildScriptClaudeOffThePath(t *testing.T) {
	m := newMachine(t)
	if err := os.MkdirAll(m.path("home/.local/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.path("home/.local/bin/claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, code := m.buildFromClone()
	if code != 1 || strings.Contains(out, "claude.ai/install.sh") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	has(t, out, "installed, but not on your PATH\n           export PATH=\"$HOME/.local/bin:$PATH\"\n")
}

// A folder that is not on the PATH goes into the shell's startup file, once.
func TestBuildScriptAddsItsFolderToThePathOnce(t *testing.T) {
	for shell, rc := range map[string]string{"/bin/bash": ".bashrc", "/usr/bin/zsh": ".zshrc", "/bin/sh": ".profile", "": ".profile"} {
		m := newMachine(t)
		m.env["SHELL"] = shell
		m.fake("claude", "exit 0")
		bin := m.path("home/.local/bin")
		for _, say := range []string{"Added one line to ", "already adds it"} {
			out, code := m.buildFromClone()
			if code != 0 {
				t.Fatalf("%q: exit %d\n%s", shell, code, out)
			}
			has(t, out, "Building hexaship from source, about 3 to 5 minutes", say, "For this terminal, run: export PATH=\""+bin+":$PATH\"")
		}
		got, err := os.ReadFile(m.path("home/" + rc))
		if err != nil || strings.Count(string(got), "# added by hexaship") != 1 {
			t.Fatalf("%q: %v\n%s", shell, err, got)
		}
		// What was written works, and does not add the folder twice.
		cmd := exec.Command("sh", "-c", `. "$1"; . "$1"; echo "$PATH"`, "_", m.path("home/"+rc))
		cmd.Env = []string{"PATH=/usr/bin"}
		if out, err := cmd.Output(); err != nil || string(out) != bin+":/usr/bin\n" {
			t.Fatalf("%q: %q %v", shell, out, err)
		}
	}
}

func TestBuildScriptLeavesTheShellAlone(t *testing.T) {
	for _, on := range []string{"opted out", "on the PATH"} {
		m := newMachine(t)
		m.env["SHELL"] = "/bin/bash"
		m.fake("claude", "exit 0")
		if on == "opted out" {
			m.env["HEXASHIP_NO_MODIFY_PATH"] = "1"
		} else {
			m.env["PATH"] += ":" + m.path("home/.local/bin")
		}
		out, code := m.buildFromClone()
		if _, err := os.Stat(m.path("home/.bashrc")); code != 0 || err == nil {
			t.Fatalf("%s: exit %d, %v\n%s", on, code, err, out)
		}
		if on == "opted out" {
			has(t, out, "No file was changed")
		}
	}
}

// fish gets the command to run, and a bash with only .bash_profile gets the line there.
func TestBuildScriptPicksTheShellsFile(t *testing.T) {
	m := newMachine(t)
	m.env["SHELL"] = "/usr/bin/fish"
	m.fake("claude", "exit 0")
	out, code := m.buildFromClone()
	if _, err := os.Stat(m.path("home/.profile")); code != 0 || err == nil {
		t.Fatalf("exit %d, %v\n%s", code, err, out)
	}
	has(t, out, "fish_add_path "+m.path("home/.local/bin"))
	if strings.Contains(out, "new terminals find") {
		t.Fatal(out)
	}

	m.env["SHELL"] = "/bin/bash"
	m.write("home/.bash_profile", "")
	out, code = m.buildFromClone()
	got, _ := os.ReadFile(m.path("home/.bash_profile"))
	if _, err := os.Stat(m.path("home/.bashrc")); code != 0 || err == nil || !strings.Contains(string(got), "# added by hexaship") {
		t.Fatalf("exit %d, %v %q\n%s", code, err, got, out)
	}
}

// Each of the three installers runs without the others, so each has the function: they must say the same.
func TestInstallersAddToThePathAlike(t *testing.T) {
	var first string
	for _, p := range []string{"../../install.sh", "../../scripts/install.sh", "../../scripts/install-macos.sh"} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		_, after, found := strings.Cut(strings.ReplaceAll(string(b), "hxm_add_to_path", "add_to_path"), "\nadd_to_path() {")
		body, _, closed := strings.Cut(after, "\n}\n")
		if !found || !closed || (first != "" && body != first) {
			t.Fatalf("%s: add_to_path is missing or differs", p)
		}
		first = body
	}
}
