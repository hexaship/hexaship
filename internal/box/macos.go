package box

// What differs on macOS, where podman runs its containers in a Linux VM (`podman machine`). Run on one M3 so far:
// see docs/macos.md. The file has no build tag so these paths compile and are tested on Linux too.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// goos is the system Hexaship runs on. Only tests change it.
var goos = runtime.GOOS

func onMac() bool { return goos == "darwin" }

// OnMac reports whether Hexaship runs on macOS.
func OnMac() bool { return onMac() }

// SetGOOSForTest makes this package act as on another system, so tests can take the macOS paths on Linux. It returns what
// puts it back. Nothing but tests calls it.
func SetGOOSForTest(system string) (restore func()) {
	old, listen := goos, macListen
	goos = system
	if system == "darwin" && runtime.GOOS == "linux" {
		macListen = "0.0.0.0:0" // a container here reaches the computer by another address than loopback, see way.go
	}
	return func() { goos, macListen = old, listen }
}

// minMachineCPUs is what the largest check box asks for; podman refuses a box that asks for more CPUs than the machine has.
const minMachineCPUs = 4

// macHostEnv are the person's settings the podman client needs on macOS to find its machine. CONTAINER_HOST and
// CONTAINER_CONNECTION are left out on purpose: a box must not go to some other computer.
var macHostEnv = []string{"TMPDIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "PODMAN_CONNECTIONS_CONF", "CONTAINERS_MACHINE_PROVIDER"}

// macLoginFolders are macOS's own places for logins and keys, relative to the person's home: the keychains, cookies, browser
// profiles and app data all sit in Library. Then podman's own: the machine's ssh key and image store, its connections; and the shell's saved history.
var macLoginFolders = []string{"Library", ".local/share/containers", ".config/containers", ".zsh_sessions"}

// macSystemFolders are never mounted on macOS, where /etc and /var are links into /private.
var macSystemFolders = []string{"/private/etc", "/private/var/run", "/private/var/db", "/Library", "/System"}

// withinFold is within for a disk that ignores case, as a Mac's normally does: ~/.SSH is ~/.ssh there.
func withinFold(p, root string) bool { return within(strings.ToLower(p), strings.ToLower(root)) }

// where reports whether p is root or sits inside it, and where: "." for root itself, else p's own last names. On macOS one
// folder has many spellings (letter case, Unicode form, other prefixes), so the disk is asked whether any folder above p is
// root itself; the names are compared as well, for what does not exist yet. Either one is enough.
func where(p, root string) (string, bool) {
	if !onMac() {
		if !within(p, root) {
			return "", false
		}
		rel, err := filepath.Rel(root, p)
		return rel, err == nil
	}
	if want, err := os.Stat(root); err == nil {
		for at := p; ; at = filepath.Dir(at) {
			if fi, err := os.Lstat(at); err == nil && os.SameFile(fi, want) {
				rel, err := filepath.Rel(at, p)
				return rel, err == nil
			}
			if at == filepath.Dir(at) {
				break
			}
		}
	}
	if !withinFold(p, root) {
		return "", false
	}
	rel, err := filepath.Rel(strings.ToLower(root), strings.ToLower(p))
	if err != nil || rel == "." {
		return rel, err == nil
	}
	names := strings.Split(filepath.Clean(p), "/")
	return strings.Join(names[len(names)-len(strings.Split(rel, "/")):], "/"), true
}

// macAlias reports a path that uses one of macOS's other doors to the same files.
func macAlias(p string) bool {
	return withinFold(p, "/.nofollow") || withinFold(p, "/.resolve") || withinFold(p, "/.vol")
}

type machine struct {
	Name    string
	Default bool
	Running bool
}

// machines lists the podman machines, with the person's own podman settings.
func machines(ctx context.Context) ([]machine, error) {
	out, err := exec.CommandContext(ctx, Podman, "machine", "list", "--format", "json").Output()
	if err != nil {
		return nil, err
	}
	var ms []machine
	return ms, json.Unmarshal(out, &ms)
}

// defaultMachine is the machine podman talks to: the default one, else any that runs, else the first.
func defaultMachine(ms []machine) (machine, bool) {
	for _, m := range ms {
		if m.Default {
			return m, true
		}
	}
	for _, m := range ms {
		if m.Running {
			return m, true
		}
	}
	if len(ms) > 0 {
		return ms[0], true
	}
	return machine{}, false
}

// MachineStopped reports, on macOS only, that there is a podman machine and it is not running.
func MachineStopped(ctx context.Context) bool {
	if !onMac() {
		return false
	}
	ms, err := machines(ctx)
	m, ok := defaultMachine(ms)
	return err == nil && ok && !m.Running
}

// StartMachine starts the podman machine, with the person's own podman settings.
func StartMachine(ctx context.Context, out io.Writer) error {
	ms, err := machines(ctx)
	if err != nil {
		return fmt.Errorf("could not list the podman machines: %w", err)
	}
	m, ok := defaultMachine(ms)
	if !ok {
		return errNoMachine
	}
	if m.Running {
		return nil
	}
	c := exec.CommandContext(ctx, Podman, "machine", "start", strings.TrimSuffix(m.Name, "*"))
	c.Stdout, c.Stderr = out, out
	if err := c.Run(); err != nil {
		return fmt.Errorf("the podman machine did not start: run `podman machine start` and read what it says (%w)", err)
	}
	return nil
}

var errNoMachine = errors.New("there is no podman machine yet: run `podman machine init --now`, then `hexaship doctor --install`")

// macInfoError says why `podman info` failed on a Mac.
func macInfoError(ctx context.Context, out string) error {
	ms, err := machines(ctx)
	if err == nil {
		m, ok := defaultMachine(ms)
		switch {
		case !ok:
			return errNoMachine
		case !m.Running:
			return errors.New("the podman machine is not running: run `podman machine start`")
		}
	}
	return fmt.Errorf("podman does not work: run `podman info` and read the error (%s)", firstLine(out))
}

var errRootfulMachine = errors.New("the podman machine is rootful: run `podman machine stop`, then " +
	"`podman machine set --rootful=false`, then `podman machine start`")

// macMachineSize refuses a machine too small for the check boxes.
func macMachineSize(ctx context.Context) error {
	out, err := podman(ctx, "info", "--format", "{{.Host.CPUs}}")
	if n, aerr := strconv.Atoi(out); err == nil && aerr == nil && n < minMachineCPUs {
		return fmt.Errorf("the podman machine has %d CPUs and checks need %d: run `podman machine stop`, then "+
			"`podman machine set --cpus %d`, then `podman machine start`", n, minMachineCPUs, minMachineCPUs)
	}
	return nil
}

// alive reports whether a process with this pid is there at all, ours or another user's.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// psID is procID where there is no /proc: the pid and the start time ps reports, in one time zone and language so that two
// processes read the same text. The time is kept as seconds: the id is part of the proxy folder's name, and the path of the
// socket in it may hold only 104 bytes.
func psID(pid int) string {
	c := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	c.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC0")
	out, err := c.Output()
	start := strings.Join(strings.Fields(string(out)), "_")
	if err != nil || start == "" {
		return ""
	}
	if at, perr := time.Parse("Mon Jan 2 15:04:05 2006", strings.ReplaceAll(start, "_", " ")); perr == nil {
		start = strconv.FormatInt(at.Unix(), 10)
	}
	return strconv.Itoa(pid) + ":" + start
}

// loginPaths is every folder no box may see, under the person's home uh.
func loginPaths(uh string) []string {
	list := loginFolders
	if onMac() {
		list = append(append([]string(nil), loginFolders...), macLoginFolders...)
	}
	out := make([]string, len(list))
	for i, l := range list {
		out[i] = filepath.Join(uh, l)
	}
	return out
}
