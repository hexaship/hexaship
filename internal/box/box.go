// Package box runs one command in a rootless Podman container, the only place Hexaship lets an agent, a build or a test run.
// On macOS the containers are in the podman machine VM and the way out is a unix socket made by a relay container in a volume (macos.go, way.go).
//
// Always on: no capabilities, no-new-privileges, read-only root, tmpfs /tmp and HOME, a seccomp profile, memory, cpu and process
// limits, the person's own user id, no host environment, no host home folders. Only the folders in Spec.Mounts are visible.
//
// Network: none by default. NetPackages and NetAgent lead to a small allow-list proxy that runs inside this process (see
// proxy.go), reached as 127.0.0.1:3128 through socat in the image: on Linux over a unix socket, with no network card in the
// container; on macOS the same socket, made by a relay container in a volume the box mounts, and still no network (way.go).
// The proxy tunnels only to the listed host names on port 443, checks the TLS server name, and refuses private addresses, so
// the container cannot reach localhost services, the LAN or any other site. npm, PyPI and crates.io take uploads, so there is
// no tunnel to them: the proxy fetches their packages itself, GET and HEAD only (registry.go, and goproxy.go for Go). A
// host a person allowed for the repo is fetched the same way, for build and test boxes only (hosts.go). An
// agent's box also gets a Relay on the same address: the only way to its AI provider.
//
// Known limits: what a box asks for is itself sent out (a package name reaches the registry); the kernel is shared with the host (rootless, seccomp and dropped capabilities are the
// protection); the Go, npm and pip caches are shared by boxes of one repo, so one box can poison a later one of the same repo.
//
// Secrets never go on a command line: Env travels in a private file that is deleted once the container exists.
package box

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/explain"
)

// DefaultImage is built from build/box/Containerfile.
const DefaultImage = "localhost/hexaship-box:2"

const (
	NamePrefix    = "hexaship-box-"
	LabelBox      = "hexaship.box"
	LabelDeadline = "hexaship.deadline"
	LabelOwner    = "hexaship.owner" // pid:start time of the process that made the box
	labelMount    = "hexaship.m."    // + a hash of each folder the box mounts
	homeDir       = "/home/hexaship"
	grace         = 10 * time.Second
	// userNS is the user mapping every box is made with (one that joins another takes that one's). Prepare must use the same.
	userNS = "--userns=keep-id"
	// SweepGrace is how long past its deadline a leftover must be before Sweep removes it.
	sweepGrace = 60 * time.Second
)

// Net says what a box may reach.
type Net int

const (
	NetNone     Net = iota // nothing
	NetPackages            // Go, npm, PyPI and crates packages, to download
	NetAgent               // packages, plus the relay to the AI provider when Spec.Relay is set
)

type Mount struct {
	Host  string // absolute host folder or file; a bare name (no slash) is a named volume
	Path  string // absolute path inside the box
	Write bool
}

type Spec struct {
	Image  string // default DefaultImage
	Mounts []Mount
	Dir    string // working folder inside the box
	Env    map[string]string
	Cmd    []string
	Net    Net
	Relay  http.Handler // served to the box at RelayAddr; needs NetAgent
	NetOf  string       // join the network of this running box instead (shares its localhost); Net is then ignored
	// Repo, "owner/name", gives a NetPackages box the files of the hosts a person allowed for that repo (hosts.go). Any
	// other box, an agent's above all, gets none whatever this says.
	Repo string
	// Blocks, when set, is told what the box asked for and did not get.
	Blocks   *Blocks
	Name     string        // container name; random when empty
	Timeout  time.Duration // how long the box may run, counted from when it is made
	MemoryMB int
	CPUs     int
	// OnTimeout, when set, is called when Command's box is removed because its Timeout ran out. A call is over by the time the
	// command's Wait returns.
	OnTimeout func()
	// Keep leaves Command's box in place after its program ends, so that OOMKilled can ask about it; cleanup removes it.
	Keep bool
}

// createLimit is how long making a box may take, apart from the box's own Timeout: the first box of an image waits while
// podman re-owns the whole image for the person's user, many minutes on a small machine. Only tests change it.
var createLimit = 45 * time.Minute

// Podman is the podman binary; tests may point it elsewhere.
var Podman = "podman"

//go:embed seccomp.json
var seccompJSON []byte

//go:embed containers.conf
var containersConf []byte

var (
	envKey    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	volumeRe  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	nameRe    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	errNoPath = errors.New("box: mount paths must be absolute")
)

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// underHomeOK reports whether rel, a path inside Hexaship's Home, is exactly one of a job's own folders: a work folder, an
// agent session folder or a check folder. Or, only to read, a downloaded runtime (package runtimes), which every box of this
// computer shares and none may change. Never its config, database or keys.
func underHomeOK(rel string, write bool) bool {
	p := strings.Split(rel, "/")
	switch p[0] {
	case "work", "agent", "checks":
		return len(p) >= 2
	case "runtimes":
		return len(p) == 2 && !write
	}
	return false
}

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func within(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// loginFolders are places that hold logins, keys or history, relative to the person's home. A box may never see one, nor a
// folder that contains one.
var loginFolders = []string{".ssh", ".config/gh", ".gnupg", ".aws", ".docker", ".kube", ".claude", ".codex", ".azure", ".config/gcloud",
	".config/op", ".password-store", ".local/share/keyrings", ".config/google-chrome", ".config/chromium", ".mozilla",
	".npmrc", ".netrc", ".git-credentials", ".bash_history", ".zsh_history", ".claude.json"}

// checkMount refuses what a box must never see and returns the host path to mount: the real path, with no symlink left in it.
func checkMount(m Mount) (string, error) {
	if !filepath.IsAbs(m.Path) {
		return "", errNoPath
	}
	if strings.ContainsAny(m.Host+m.Path, ",\"\n\r\x00") {
		return "", fmt.Errorf("box: path %q has a character podman mounts cannot take", m.Host)
	}
	if !strings.Contains(m.Host, "/") { // named volume
		if !volumeRe.MatchString(m.Host) {
			return "", fmt.Errorf("box: bad volume name %q", m.Host)
		}
		return m.Host, nil
	}
	if !filepath.IsAbs(m.Host) {
		return "", errNoPath
	}
	host := filepath.Clean(m.Host)
	inside := func(p, root string) bool { _, ok := where(p, root); return ok }
	named := within // by the names alone
	if onMac() {
		named = withinFold
	}
	home := resolve(core.Home())
	h := resolve(host)
	if fi, err := os.Stat(h); err != nil {
		return "", fmt.Errorf("box: cannot mount %s: %w", m.Host, err)
	} else if fi.Mode()&os.ModeSocket != 0 {
		return "", fmt.Errorf("box: never mount a socket (%s)", m.Host)
	}
	if onMac() { // no rule below can be trusted for a path that is not fully followed, or comes in by another door
		if _, err := filepath.EvalSymlinks(host); err != nil {
			return "", fmt.Errorf("box: cannot follow %s to where it leads: %w", m.Host, err)
		}
		if macAlias(host) || macAlias(h) {
			return "", fmt.Errorf("box: %s is not a plain path", m.Host)
		}
	}
	if strings.Contains(h, "docker.sock") || strings.Contains(h, "podman.sock") {
		return "", fmt.Errorf("box: never mount a socket (%s)", m.Host)
	}
	// Inside Home a symlink in any component below it could point a job folder at something else.
	homeL, base := filepath.Clean(core.Home()), ""
	switch {
	case named(host, homeL):
		base = homeL
	case named(host, home):
		base = home
	case inside(h, home):
		return "", fmt.Errorf("box: %s goes through a symlink", m.Host)
	}
	if base != "" {
		rel, _ := where(host, base)
		parts := strings.Split(rel, "/")
		cur := host // walk down from base, spelled as host spells it
		for _, part := range parts {
			if part != "." {
				cur = filepath.Dir(cur)
			}
		}
		for _, part := range parts {
			if part == "." {
				continue
			}
			cur = filepath.Join(cur, part)
			if fi, err := os.Lstat(cur); err != nil || fi.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("box: %s goes through a symlink", m.Host)
			}
		}
	}
	uh, _ := os.UserHomeDir()
	uh = resolve(uh)
	if h == "/" || h == uh || inside(uh, h) {
		return "", fmt.Errorf("box: never mount a whole home folder (%s)", m.Host)
	}
	bad := append([]string{home}, loginPaths(uh)...)
	if d := core.GHConfigDir(); d != "" { // gh's folder may have been moved out of ~/.config
		bad = append(bad, resolve(d))
	}
	if onMac() { // a login folder that is a link: what it points to is just as private
		for _, b := range bad {
			if r := resolve(b); r != b {
				bad = append(bad, r)
			}
		}
	}
	for _, b := range bad {
		if b == home && inside(h, home) {
			continue // Home's own job folders are checked next
		}
		if inside(h, b) || inside(b, h) {
			return "", fmt.Errorf("box: %s is, holds or sits inside a login or key folder", m.Host)
		}
	}
	system := []string{"/run", "/var/run", "/proc", "/sys", "/dev", "/etc"}
	if onMac() {
		system = append(system, macSystemFolders...)
	}
	for _, b := range system {
		if inside(h, b) {
			return "", fmt.Errorf("box: never mount %s", m.Host)
		}
	}
	if rel, ok := where(h, home); ok {
		if onMac() {
			rel = strings.ToLower(rel)
		}
		if !underHomeOK(rel, m.Write) {
			return "", fmt.Errorf("box: %s is not one of a job's own folders", m.Host)
		}
	} else if inside(home, h) {
		return "", fmt.Errorf("box: %s holds Hexaship's private folder", m.Host)
	}
	return h, nil
}

func (s *Spec) check() error {
	if len(s.Cmd) == 0 {
		return errors.New("box: no command")
	}
	if s.Dir != "" && !filepath.IsAbs(s.Dir) {
		return errors.New("box: Dir must be an absolute path inside the box")
	}
	if s.Name != "" && !nameRe.MatchString(s.Name) {
		return fmt.Errorf("box: bad name %q", s.Name)
	}
	if s.Relay != nil && (s.Net != NetAgent || s.NetOf != "") {
		return errors.New("box: a relay needs the box's own agent network")
	}
	if s.NetOf != "" && !nameRe.MatchString(s.NetOf) {
		return fmt.Errorf("box: bad NetOf %q", s.NetOf)
	}
	for k, v := range s.Env {
		if !envKey.MatchString(k) || strings.ContainsAny(v, "\n\r\x00") {
			return fmt.Errorf("box: bad environment entry %q", k)
		}
	}
	return nil
}

// neverInABox are AI keys and tokens that a tool would quietly use instead of the login it was meant to have. Whatever the caller
// asked, a repo's own settings included, no box gets them.
var neverInABox = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS", "CLAUDE_CODE_OAUTH_REFRESH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "AWS_BEARER_TOKEN_BEDROCK", "OPENAI_API_KEY",
	"CODEX_API_KEY", "CODEX_ACCESS_TOKEN"}

// prepared is a created, not yet started container.
type prepared struct {
	name    string
	cleanup func()
	cancel  context.CancelFunc
	ctx     context.Context
}

func hostEnv() ([]string, error) {
	env := []string{"PATH=" + os.Getenv("PATH")}
	for _, k := range []string{"HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if onMac() {
		for _, k := range macHostEnv {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	conf, err := assetPath("containers.conf", containersConf)
	if err != nil {
		return nil, err
	}
	return append(env, "CONTAINERS_CONF="+conf, "CONTAINERS_CONF_OVERRIDE="+conf), nil
}

func podmanCmd(ctx context.Context, args ...string) (*exec.Cmd, error) {
	env, err := hostEnv()
	if err != nil {
		return nil, err
	}
	c := exec.CommandContext(ctx, Podman, args...)
	c.Env = env
	c.WaitDelay = 3 * time.Second
	return c, nil
}

func podman(ctx context.Context, args ...string) (string, error) {
	c, err := podmanCmd(ctx, args...)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err = c.Run()
	return strings.TrimSpace(out.String()), err
}

func removeContainer(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	podman(ctx, "rm", "-f", "--time", "0", name)
}

func writeEnvFile(env map[string]string) (file, dir string, err error) {
	dir, err = os.MkdirTemp("", Owned(envPrefix)+"*")
	if err != nil {
		return "", "", err
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + env[k] + "\n")
	}
	file = filepath.Join(dir, "env")
	if err := os.WriteFile(file, []byte(b.String()), 0o600); err != nil {
		os.RemoveAll(dir)
		return "", "", err
	}
	return file, dir, nil
}

// create makes the container (not started) and returns what is needed to start and clean it up.
func create(ctx context.Context, s Spec, rm, quiet bool) (*prepared, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	if s.Image == "" {
		s.Image = DefaultImage
	}
	if s.Timeout <= 0 {
		s.Timeout = 15 * time.Minute
	}
	if s.MemoryMB <= 0 {
		s.MemoryMB = 4096
	}
	if s.CPUs <= 0 {
		s.CPUs = 2
	}
	name := s.Name
	if name == "" {
		name = NamePrefix + randHex(6)
	}
	cancel := context.CancelFunc(func() {}) // set once the box is made and its time starts
	var undo []func()
	cleanup := func() {
		cancel()
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}
	fail := func(err error) (*prepared, error) { cleanup(); return nil, err }

	env := map[string]string{}
	for k, v := range s.Env {
		env[k] = v
	}
	for _, k := range neverInABox {
		delete(env, k)
	}
	env["HOME"] = homeDir
	env["HEXASHIP_BOX"] = "1"
	var mounts []Mount
	for _, m := range s.Mounts {
		h, err := checkMount(m)
		if err != nil {
			return fail(err)
		}
		mounts = append(mounts, Mount{Host: h, Path: m.Path, Write: m.Write})
	}
	// One limit for making the way out and the box: the sweep's deadlines count on it.
	mkCtx, mkCancel := context.WithTimeout(ctx, createLimit)
	defer mkCancel()
	timedOut := func(err error) error {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return &core.TimeoutError{After: createLimit, Making: true}
		}
		return err
	}
	cmd := s.Cmd
	network, userns := "none", userNS
	level := "" // the SELinux level the relay of this run has, on macOS (way.go)
	switch {
	case s.NetOf != "":
		// Joining another box's network needs its user namespace too, or the kernel refuses to mount /sys.
		network, userns = "container:"+s.NetOf, "--userns=container:"+s.NetOf
	case s.Net != NetNone:
		var allowed []string
		if s.Net == NetPackages { // build and test boxes only: an agent reads text anyone may have written, and gets no new way out
			allowed = allowedFor(s.Repo)
		}
		px, err := startProxy(hostsFor(s.Net), allowed, s.Relay, s.Blocks)
		if err != nil {
			return fail(err)
		}
		undo = append(undo, px.Close)
		if !onMac() {
			mounts = append(mounts, Mount{Host: px.dir, Path: wayDir, Write: true})
		}
		for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
			env[k] = "http://127.0.0.1:3128"
		}
		env["NO_PROXY"], env["no_proxy"] = "localhost,127.0.0.1", "localhost,127.0.0.1"
		if env["GOPROXY"] == "" {
			env["GOPROXY"] = goEnv
		}
		pointAtRegistry(env, s.Net)
		to := "UNIX-CONNECT:" + wayDir + "/p.sock"
		if onMac() { // no network: a relay container makes the socket, in a volume this box mounts as Linux mounts its folder
			vol, lvl, remove, err := startWay(mkCtx, name, px.port(), s.Timeout+grace)
			if err != nil {
				return fail(timedOut(err))
			}
			undo = append(undo, remove) // after the box is gone: undo runs last first
			level = lvl
			// Read-only: connecting to the socket needs no write, and the box can neither remove it nor fill the VM's disk.
			mounts = append(mounts, Mount{Host: vol, Path: wayDir})
			to += ",retry=20,interval=0.1" // the relay may not have made the socket yet
		}
		wrap := `socat TCP-LISTEN:3128,bind=127.0.0.1,fork,reuseaddr ` + to + ` >/dev/null 2>&1 & ` + listenWait(3128, 50) + `exec "$@"`
		cargo, err := assetPath("cargo.toml", cargoConfig)
		if err != nil {
			return fail(err)
		}
		mounts = append(mounts, Mount{Host: cargo, Path: cargoConfigPath})
		cmd = append([]string{"sh", "-c", cargoSetup + wrap, "sh"}, s.Cmd...)
	}

	seccomp, err := assetPath("seccomp.json", seccompJSON)
	if err != nil {
		return fail(err)
	}
	envFile, envDir, err := writeEnvFile(env)
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(envDir) // podman create has read it by then
	life := s.Timeout + grace  // podman counts --timeout from the start of the box
	// Labels cannot change later, so the deadline for Sweep allows for the slowest create there can be.
	deadline := time.Now().Add(createLimit + life + sweepGrace + time.Minute).Unix()
	args := []string{"create", "--interactive", "--init", "--pull=never", "--name", name, "--timeout", strconv.Itoa(int(life.Seconds() + 0.999)),
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--security-opt", "seccomp=" + seccomp,
		"--read-only", userns,
		"--tmpfs", "/tmp:rw,nosuid,nodev,mode=1777,size=512m",
		"--tmpfs", homeDir + ":rw,nosuid,nodev,mode=1777,size=512m",
		"--ulimit", "core=0",
		"--memory", strconv.Itoa(s.MemoryMB) + "m", "--memory-swap", strconv.Itoa(s.MemoryMB) + "m",
		"--cpus", strconv.Itoa(s.CPUs), "--pids-limit", "512",
		"--network", network, "--env-file", envFile,
		"--label", LabelBox + "=1", "--label", LabelDeadline + "=" + strconv.FormatInt(deadline, 10),
		"--label", LabelOwner + "=" + ownerID(),
	}
	if quiet { // output is piped to the caller, so the container's own log would only fill the disk
		args = append(args, "--log-driver", "none")
	} else {
		args = append(args, "--log-opt", "max-size=5m")
	}
	if rm {
		args = append(args, "--rm")
	}
	if onMac() { // else podman may copy the VM's proxy settings, passwords included, into the box
		args = append(args, "--http-proxy=false")
	}
	if level != "" {
		args = append(args, "--security-opt", "label=level:"+level)
	}
	// Without one, the box starts in its own HOME, not in the image's folder: that one belongs to the image's user, and a
	// person with another user id (501 on a Mac) cannot read it.
	dir := s.Dir
	if dir == "" {
		dir = homeDir
	}
	args = append(args, "--workdir", dir)
	// Shorter paths first, so a file mounted inside a folder lands on top of it.
	sort.SliceStable(mounts, func(i, j int) bool { return len(mounts[i].Path) < len(mounts[j].Path) })
	for _, m := range mounts {
		typ, ro := "bind", ",readonly"
		if m.Write {
			ro = ""
		}
		if !strings.Contains(m.Host, "/") {
			typ = "volume"
		}
		args = append(args, "--mount", "type="+typ+",source="+m.Host+",destination="+m.Path+ro)
		if typ == "bind" {
			args = append(args, "--label", labelMount+mountHash(m.Host)+"=1")
		}
	}
	args = append(args, s.Image)
	args = append(args, cmd...)
	if err = makeBox(mkCtx, name, args); err != nil {
		return fail(timedOut(err))
	}
	runCtx, cancel := context.WithTimeout(ctx, s.Timeout)
	undo = append(undo, func() { removeContainer(name) })
	return &prepared{name: name, cleanup: cleanup, cancel: cancel, ctx: runCtx}, nil
}

// makeBox runs `podman create` and leaves nothing behind when it fails.
func makeBox(ctx context.Context, name string, args []string) error {
	out, err := podman(ctx, args...)
	if err == nil {
		return nil
	}
	removeContainer(name)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &NotMade{Step: "create", Said: out}
}

// NotMade is podman failing to make or start a box: nothing ran in it. Said is what podman said, nothing a box printed.
type NotMade struct{ Step, Said string }

// Error is plain words and what to do for the causes known, and podman's own line; else all of what podman said.
func (e *NotMade) Error() string {
	if _, text, ok := explain.PodmanSaid(e.Said); ok {
		return text + " podman said: " + explain.Quote(e.Said)
	}
	return "box: podman " + e.Step + ": " + e.Said
}

// PodmanOutput is what podman said, for package explain.
func (e *NotMade) PodmanOutput() string { return e.Said }

// Prepare does ahead of the first job the one slow thing podman does the first time it makes a box from the image: it
// re-owns the whole image for the person's user (minutes on a small machine) and keeps that copy with the image for every
// later box with the same mapping. It makes a box and removes it without starting it. Later calls take seconds. It has no
// time limit of its own: a person is waiting and can end ctx.
func Prepare(ctx context.Context) error { return prepare(ctx, DefaultImage) }

func prepare(ctx context.Context, image string) error {
	name := NamePrefix + "prepare-" + randHex(6)
	defer removeContainer(name)
	// The labels let Sweep remove it should this process be killed. The deadline is no limit on preparing: it only covers
	// such a leftover, when its owner cannot be named.
	deadline := time.Now().Add(createLimit + sweepGrace + time.Minute).Unix()
	return makeBox(ctx, name, []string{"create", "--pull=never", "--network=none", userNS, "--name", name,
		"--label", LabelBox + "=1", "--label", LabelDeadline + "=" + strconv.FormatInt(deadline, 10),
		"--label", LabelOwner + "=" + ownerID(), image, "true"})
}

// Command returns a command that runs the box in the foreground: the caller wires stdin, stdout and stderr and starts it.
// The exit code is the program's own. When ctx ends the container is removed. Call cleanup after Wait.
func Command(ctx context.Context, s Spec) (*exec.Cmd, func(), error) {
	p, err := create(ctx, s, !s.Keep, true)
	if err != nil {
		return nil, nil, err
	}
	cmd, err := podmanCmd(p.ctx, "start", "--attach", "--interactive", "--detach-keys=", p.name) // no detach keys: a key sequence typed or printed must not let go of the box
	if err != nil {
		p.cleanup()
		return nil, nil, err
	}
	cmd.Cancel = func() error {
		if s.OnTimeout != nil && ctx.Err() == nil && errors.Is(p.ctx.Err(), context.DeadlineExceeded) {
			s.OnTimeout()
		}
		removeContainer(p.name)
		return cmd.Process.Kill()
	}
	return cmd, p.cleanup, nil
}

// Box is a background container.
type Box struct {
	Name    string
	cleanup func()
}

// Start runs the box in the background and returns once it is started. The box is kept, not removed, if its program ends:
// Logs still reads what it printed (why an app died at start), and Stop removes it.
func Start(ctx context.Context, s Spec) (*Box, error) {
	p, err := create(ctx, s, false, false)
	if err != nil {
		return nil, err
	}
	if out, err := podman(p.ctx, "start", p.name); err != nil {
		p.cleanup()
		return nil, &NotMade{Step: "start", Said: out}
	}
	return &Box{Name: p.name, cleanup: p.cleanup}, nil
}

// Stop removes the box and its proxy.
func (b *Box) Stop() {
	if b.cleanup != nil {
		b.cleanup()
	}
}

// Logs returns what the box printed so far.
func (b *Box) Logs(ctx context.Context) (string, error) {
	return podman(ctx, "logs", b.Name)
}

func mountHash(path string) string {
	sum := sha256.Sum256([]byte(resolve(path)))
	return hex.EncodeToString(sum[:8])
}

var (
	ownerOnce sync.Once
	ownerVal  string
)

// ownerID names this process for the labels: its pid and start time, so a reused pid is not mistaken for it.
func ownerID() string {
	ownerOnce.Do(func() { ownerVal = procID(os.Getpid()) })
	return ownerVal
}

func procID(pid int) string {
	if onMac() {
		return psID(pid)
	}
	return linuxID(pid)
}

// linuxID is a process's id as Linux names it, by /proc.
func linuxID(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	// The command name may hold spaces and brackets; fields count from after the last ")".
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if len(f) < 20 {
		return strconv.Itoa(pid)
	}
	return strconv.Itoa(pid) + ":" + f[19]
}

// ownerAlive reports whether the process that made a box is still the same live process.
func ownerAlive(id string) bool {
	pid, _, _ := strings.Cut(id, ":")
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 0 {
		return false
	}
	now := procID(n)
	if now == "" && onMac() { // ps did not answer: a process that is there is not called dead, and its box stays
		return alive(n)
	}
	if now == id {
		return true
	}
	// A run of the tests takes the macOS paths on Linux (HEXASHIP_TEST_GOOS) and names its boxes the macOS way, by ps. A
	// Sweep of another run on the same podman must not take the other kind's boxes for a dead owner's and remove them: on
	// Linux, whichever way this run names them, the other form counts too.
	if runtime.GOOS != "linux" {
		return false
	}
	if onMac() {
		return linuxID(n) == id
	}
	return psID(n) == id
}

// Clear removes every box that mounts dir (a job's folder), live or not, and returns once they are gone. Call it before host code
// reads or runs git on a folder an agent could have written to: a box must not be able to change it behind our back.
func Clear(ctx context.Context, dir string) error {
	if _, err := exec.LookPath(Podman); err != nil {
		return nil // no podman, no boxes
	}
	out, err := Mounting(ctx, dir)
	if err != nil { // not knowing is not the same as none
		return fmt.Errorf("box: could not list the boxes that mount %s: %s", dir, firstLine(out))
	}
	for _, id := range strings.Fields(out) {
		if o, err := podman(ctx, "rm", "-f", "--time", "0", id); err != nil && !strings.Contains(o, "no such") {
			return fmt.Errorf("box: could not remove a box that mounts %s: %s", dir, firstLine(o))
		}
	}
	return nil
}

// Mounting lists the boxes, running or not, that mount dir.
func Mounting(ctx context.Context, dir string) (string, error) {
	return podman(ctx, "ps", "-a", "-q", "--filter", "label="+labelMount+mountHash(dir)+"=1")
}

// listenWait is shell that waits up to tries tenths of a second for a program of this box to listen on 127.0.0.1:port,
// so the command that follows does not ask before the in-box socat is ready. It reads /proc/net/tcp, which makes no
// connection of its own. Not listening in time is not an error: the command runs, and fails as it would have.
func listenWait(port, tries int) string {
	return fmt.Sprintf(`i=0; while [ $i -lt %d ] && ! grep -q ' 0100007F:%04X 00000000:0000 0A ' /proc/net/tcp 2>/dev/null; do sleep 0.1; i=$((i+1)); done; `, tries, port)
}
