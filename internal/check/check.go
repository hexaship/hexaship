// Package check builds the change, starts it, uses it in a browser and runs the repo's own tests.
// Anything that was not tested counts as failed.
package check

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/boxsize"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/explain"
	"github.com/hexaship/hexaship/internal/runtimes"
)

//go:embed run.cjs
var runScript []byte

const (
	// MaxRun is the longest one check run of a change may take.
	MaxRun      = 10 * time.Minute
	parallel    = 4
	scenarioMax = 170 * time.Second
)

type Scenario struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // passed, failed, not_tested
	Reason     string `json:"reason"`
	Screenshot string `json:"screenshot"`
	// NoBox says nothing ran because a box could not be made: Reason is Hexaship's own, and nothing the change did.
	NoBox bool `json:"no_box,omitempty"`
	// Seconds is how long the check ran; 0 when it did not.
	Seconds float64 `json:"seconds,omitempty"`
}

type Result struct {
	Passed    int        `json:"passed"`
	Failed    int        `json:"failed"`
	NotTested int        `json:"not_tested"`
	Scenarios []Scenario `json:"scenarios"`
	Build     string     `json:"build"` // passed, failed, not_tested, none
	Tests     string     `json:"tests"`
	// Migrate is the migrations check as a whole: passed, failed, not_tested, or none when the settings have no migrate command
	// (then it is not a line and not a failure; the receipt says it was not checked). Migrations are its steps.
	Migrate    string      `json:"migrate,omitempty"`
	Migrations []Migration `json:"migrations,omitempty"`
	Head       string      `json:"head"`
	// TestSeconds is how long the repo's own tests ran.
	TestSeconds  float64 `json:"test_seconds,omitempty"`
	BuildSeconds float64 `json:"build_seconds,omitempty"`
	// OutOfMemory says, when the build or the tests were killed for lack of memory, what to change.
	OutOfMemory string `json:"out_of_memory,omitempty"`
	// Blocked says why nothing could be run at all, when no change to the code would mend it: the Node the main branch
	// asks for cannot be had.
	Blocked string `json:"blocked,omitempty"`
	// Why says in plain words what stopped the build or the tests, or kept boxes from running, and what to do (package
	// explain).
	Why *explain.Failure `json:"why,omitempty"`
	// BlockedHosts are the hosts a build or tests that did not pass asked for and were not given (blocked.go).
	BlockedHosts []Blocked `json:"blocked_hosts,omitempty"`
}

type step struct {
	Name  string          `json:"name"`
	Steps json.RawMessage `json:"steps"`
}

// ReadNeeds is what the repository's files ask of the check boxes. files must be a copy of the default branch.
func ReadNeeds(files fs.FS) core.Needs {
	return core.Needs{Node: runtimes.ReadNode(files), BoxMemory: boxsize.Propose(files)}
}

// Prepare writes everything one check run needs into dir and returns the script the gate runs from inside a copy of the change.
// needs is ReadNeeds of the default branch.
func Prepare(dir string, p core.Profile, checks json.RawMessage, hexaship string, needs core.Needs) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(checks)) == 0 {
		checks = json.RawMessage(`{"scenarios":[]}`)
	}
	pj, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	nj, err := json.Marshal(needs)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "needs.json"), nj, 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "checks.json"), checks, 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.json"), pj, 0o600); err != nil {
		return "", err
	}
	// Which repo's allowed hosts the boxes get. From the host, never from a file of the change.
	if err := os.WriteFile(filepath.Join(dir, repoName), []byte(p.Repo), 0o600); err != nil {
		return "", err
	}
	script := filepath.Join(dir, "check.sh")
	body := "#!/bin/sh\nexec " + quote(hexaship) + " run-check " + quote(dir) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		return "", err
	}
	return script, os.Chmod(script, 0o700)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func ReadResult(dir string) (Result, error) {
	var r Result
	b, err := os.ReadFile(filepath.Join(dir, "result.json"))
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// tail keeps the end of what a command printed.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 16<<10 {
		t.b = t.b[len(t.b)-8<<10:]
	}
	return len(p), nil
}

// last is the end of what a command printed, as one short line with nothing in it that could steer a terminal.
func (t *tail) last() string {
	var keep []string
	for _, l := range strings.Split(string(t.b), "\n") {
		if l = strings.TrimSpace(explain.Clean(l)); l != "" {
			keep = append(keep, l)
		}
	}
	if len(keep) > 3 {
		keep = keep[len(keep)-3:]
	}
	s := strings.Join(keep, " | ")
	if len(s) > 240 {
		s = strings.ToValidUTF8(s[len(s)-240:], "")
	}
	return s
}

// reason turns command output into one short plain line.
func (t *tail) reason(what string) string {
	if s := t.last(); s != "" {
		return what + " failed: " + s
	}
	return what + " failed"
}

type runner struct {
	dir, cwd, tmp, src, out, vol string
	head                         string // set for a plain export: no git is run there
	prof                         core.Profile
	needs                        core.Needs
	migrationsSaid               bool   // the migrations check ran, or said why it did not
	main                         string // a plain export of the main branch, for the migrations check; empty when none was given
	node                         string // the folder of a downloaded Node the boxes use; empty for the box's own
	nodeNote                     string // which Node ran, when it is not the very one asked for
	memory, free                 int    // MB: the limit of the build and test box, and what the computer had free; 0 not known
	res                          Result
	w                            io.Writer

	mu     sync.Mutex
	appErr error // why an app's box could not be made
}

// Doctor says in plain words why checks cannot run on this machine.
func Doctor() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return ready(ctx)
}

// Run is the hidden run-check command. 0 all passed, 1 something failed, 2 could not test.
func Run(ctx context.Context, dir string, out io.Writer) int { return runIn(ctx, dir, "", out) }

// MainEnv names the variable by which the gate gives the check script a plain export of the main branch.
const MainEnv = "HEXASHIP_CHECK_MAIN"

// runIn is Run on the change in cwd; an empty cwd means the working folder.
func runIn(ctx context.Context, dir, cwd string, out io.Writer) int {
	ctx, cancel := context.WithTimeout(ctx, MaxRun)
	defer cancel()
	r := &runner{dir: dir, cwd: cwd, main: os.Getenv(MainEnv), w: out, res: Result{Build: "none", Tests: "none", Scenarios: []Scenario{}}}
	code := r.run(ctx)
	if b, err := json.MarshalIndent(r.res, "", "  "); err == nil {
		os.WriteFile(filepath.Join(dir, "result.json"), b, 0o600)
	}
	fmt.Fprintf(out, "%d passed, %d failed, %d not tested\n", r.res.Passed, r.res.Failed, r.res.NotTested)
	return code
}

func (r *runner) line(status, name, reason string) {
	// One result is one line: the gate reads them back, and neither a name nor a reason may start another.
	name, reason = explain.Clean(name), explain.Clean(reason)
	switch status {
	case "passed":
		r.res.Passed++
		fmt.Fprintf(r.w, "PASS  %s\n", name)
	case "failed":
		r.res.Failed++
		fmt.Fprintf(r.w, "FAIL  %s: %s\n", name, reason)
	default:
		r.res.NotTested++
		fmt.Fprintf(r.w, "NOT TESTED  %s: %s\n", name, reason)
	}
}

func (r *runner) code() int {
	switch {
	case r.res.Failed > 0:
		return 1
	case r.res.NotTested > 0:
		return 2
	}
	return 0
}

func (r *runner) run(ctx context.Context) int {
	code := r.runChecks(ctx)
	// A run that ended early, for whatever reason, said nothing about the migrations. With a migrate command in the settings
	// that is a NOT TESTED line, never silence: the receipt would say the settings name no migrate command.
	if !r.migrationsSaid && r.prof.Migrate != "" {
		r.migrationsSkipped("the check ended before the migrations could be tried")
		code = r.code()
	}
	return code
}

func (r *runner) runChecks(ctx context.Context) int {
	var cs struct {
		Scenarios []step `json:"scenarios"`
	}
	if b, err := os.ReadFile(filepath.Join(r.dir, "checks.json")); err == nil {
		if err := json.Unmarshal(b, &cs); err != nil {
			r.line("not_tested", "checks", "the checks file is not readable")
		}
	}
	pb, err := os.ReadFile(filepath.Join(r.dir, "profile.json"))
	if err == nil {
		err = json.Unmarshal(pb, &r.prof)
	}
	if err != nil {
		r.line("not_tested", "profile", "the build profile is not readable")
		return 2
	}
	if b, err := os.ReadFile(filepath.Join(r.dir, "needs.json")); err == nil && json.Unmarshal(b, &r.needs) != nil {
		r.line("not_tested", "everything", "what the repository needs is not readable")
		return 2
	}
	// Without it the boxes get no allowed hosts, which is the safe side.
	if b, err := os.ReadFile(filepath.Join(r.dir, repoName)); err == nil {
		r.prof.Repo = strings.TrimSpace(string(b))
	}
	p := r.prof
	if p.Migrate == "" {
		r.res.Migrate = "none" // said at once: the receipt tells "no migrate command" from a run that ended before the migrations
	}
	if p.Build == "" && p.Test == "" && p.Start == "" && p.Migrate == "" && len(cs.Scenarios) == 0 {
		r.line("not_tested", "everything", "nothing to build, test or run was set up")
		return 2
	}
	if err := ready(ctx); err != nil {
		why := explain.NotReady(err)
		r.res.Why = &why
		r.line("not_tested", "everything", err.Error())
		return 2
	}
	if r.cwd == "" {
		if r.cwd, err = os.Getwd(); err != nil {
			return 2
		}
	}
	if r.head != "" {
		r.res.Head = r.head
	} else {
		r.res.Head = checkHead(r.cwd)
	}
	if err := r.useNode(ctx); err != nil {
		r.res.Blocked = err.Error()
		r.stopAll(r.res.Blocked, cs.Scenarios)
		return 2
	}
	r.sizeBox(ctx)
	// The copy goes on real disk, not the temp folder: on many Linux systems /tmp is a RAM disk of a few GB, and a big
	// pnpm monorepo puts its store and node_modules next to the project, so the install fills it (ENOSPC) and, that disk
	// being memory, then gets killed. Sweep removes a folder whose run was killed hard.
	if r.tmp, err = box.WorkDir(box.CheckPrefix); err != nil {
		r.line("not_tested", "everything", "could not make a work folder: "+err.Error())
		return 2
	}
	defer box.RemoveAll(r.tmp)
	r.seedCache(ctx)
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		box.RemoveVolume(c, r.vol)
	}()
	// The change runs from a throwaway copy, never the original.
	r.src, r.out = filepath.Join(r.tmp, "src"), filepath.Join(r.tmp, "out")
	os.Mkdir(r.out, 0o700)
	os.Mkdir(filepath.Join(r.out, filepath.Base(outPath)), 0o700)
	if b, err := exec.CommandContext(ctx, "cp", "-a", r.cwd, r.src).CombinedOutput(); err != nil {
		r.line("not_tested", "everything", "could not copy the change: "+strings.TrimSpace(string(b)))
		return 2
	}
	if p.Build != "" {
		r.stage(ctx, "build", &r.res.Build, p.Build)
		if r.res.Build == "failed" || r.res.Why != nil && r.res.Why.Box {
			why, noBox := "the app did not build", r.res.Why != nil && r.res.Why.Box
			if noBox {
				why = "the box for the build could not be made, so the app was not started"
			}
			for _, s := range cs.Scenarios {
				r.line("not_tested", s.Name, why)
				r.res.Scenarios = append(r.res.Scenarios, Scenario{Name: s.Name, Status: "not_tested", Reason: why, NoBox: noBox})
			}
			skip := "the build failed, so nothing after it ran"
			if noBox {
				skip = "the box for the build could not be made, so the migrations were not tried"
			}
			r.migrationsSkipped(skip)
			return r.code()
		}
	}
	if p.Test != "" {
		r.stage(ctx, "tests", &r.res.Tests, p.Test)
	}
	list := cs.Scenarios
	if len(list) == 0 && p.Start != "" {
		// No scenarios: at least prove the app starts and answers without a server error (see "starts" in run.cjs).
		list = []step{{Name: "the app starts", Steps: json.RawMessage(`[{"do":"starts","path":"/"}]`)}}
	}
	if len(list) > 0 {
		r.scenarios(ctx, list)
	}
	// After the app was used: what a migrate command leaves in the change's folder must not reach the app that was started.
	r.migrations(ctx)
	if r.res.Failed == 0 && r.res.NotTested == 0 && r.res.Passed == 0 {
		r.line("not_tested", "everything", "nothing was tested")
	}
	return r.code()
}

// sizeBox settles the memory of the build and test box, before anything else of this run takes some.
func (r *runner) sizeBox(ctx context.Context) {
	set := core.ReadSettings().Check.MemoryMB
	r.free = box.FreeMemoryMB(ctx)
	var why string
	r.memory, why = boxsize.Limit(r.needs.BoxMemory, set, r.free)
	if r.prof.Build != "" || r.prof.Test != "" {
		fmt.Fprintf(r.w, "Memory for the build and tests: %d MB (%s)\n", r.memory, why)
	}
}

// useNode gets the Node the repository asks for, when the box's own will not do. Nothing runs without it.
func (r *runner) useNode(ctx context.Context) error {
	rel, note, err := runtimes.Choose(r.needs.Node)
	if err != nil {
		return err
	}
	if note != "" {
		r.nodeNote = note
		fmt.Fprintln(r.w, note)
	}
	if rel == nil {
		return nil
	}
	if !rel.Have() {
		fmt.Fprintf(r.w, "Downloading Node %s: the repository asks for Node %s (%s).\n", rel.Version, r.needs.Node.Version, r.needs.Node.From)
	}
	if r.node, err = rel.Fetch(ctx); err != nil {
		return fmt.Errorf("Could not get Node %s, which %s asks for: %v. Check the internet connection and run it again.", rel.Version, r.needs.Node.From, err)
	}
	return nil
}

// stopAll marks everything this run would have done as not tested.
func (r *runner) stopAll(why string, scenarios []step) {
	if r.prof.Build != "" {
		r.res.Build = "not_tested"
		r.line("not_tested", "build", why)
	}
	if r.prof.Test != "" {
		r.res.Tests = "not_tested"
		r.line("not_tested", "tests", why)
	}
	r.migrationsSkipped(why)
	for _, s := range scenarios {
		r.line("not_tested", s.Name, why)
		r.res.Scenarios = append(r.res.Scenarios, Scenario{Name: s.Name, Status: "not_tested", Reason: why})
	}
	if r.res.NotTested == 0 { // only a page to start
		r.line("not_tested", "everything", why)
	}
}

// withNode gives a box the downloaded Node, when there is one: its folder, read-only, and a command that finds it first.
func (r *runner) withNode(mounts []box.Mount, cmdline string) ([]box.Mount, string) {
	if r.node == "" {
		return mounts, cmdline
	}
	return append(mounts, box.Mount{Host: r.node, Path: runtimes.Path}), "PATH=" + runtimes.Path + "/bin:$PATH; export PATH\n" + cmdline
}

const (
	// outMount is the run's private folder, mounted into the boxes. {out} and $OUT name outPath, a plain folder inside it: a
	// build may delete and remake its output folder (expo export does, with rmdir), which a mount point refuses (EROFS).
	outMount = "/out"
	outPath  = outMount + "/app"
	maxShot  = 20 << 20 // a screenshot written by the box is read only up to this size
)

// image is the box image; empty means box.DefaultImage. Only tests change it.
var image string

// freeDisk asks how full this computer is, after a failure. Only tests change it.
var freeDisk = box.FreeDiskMB

func ready(ctx context.Context) error {
	if image == "" {
		return box.Ready(ctx)
	}
	return exec.CommandContext(ctx, "podman", "image", "exists", image).Run()
}

// Package caches: every run gets its own empty cache volume, filled from a read-only seed and removed when the run ends. Nothing
// the change under test (or an agent) writes there reaches a later run, another job or another repository.
// The seed holds only the Go standard library build, made by a box that sees no repository code and no network.
func (r *runner) cacheMounts() []box.Mount {
	return []box.Mount{{Host: r.vol, Path: "/cache", Write: true}}
}

var seedMu sync.Mutex

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func seedName() string {
	img := image
	if img == "" {
		img = box.DefaultImage
	}
	sum := sha256.Sum256([]byte(img))
	return "hx-seed-" + hex.EncodeToString(sum[:6])
}

// seedCache makes the per-run cache volume and copies the trusted seed into it, making the seed first when it does not exist.
// The seed volume only exists once it is complete: it is filled in a temporary volume and copied over. Failing here only costs
// speed: the build then starts from an empty cache.
func (r *runner) seedCache(ctx context.Context) {
	r.vol = "hx-" + randHex(8) + "-check"
	seed := seedName()
	run := func(spec box.Spec) error {
		spec.Image, spec.Net, spec.MemoryMB, spec.CPUs, spec.Timeout = image, box.NetNone, 2048, 4, 3*time.Minute
		cmd, done, err := box.Command(ctx, spec)
		if err != nil {
			return err
		}
		defer done()
		return cmd.Run()
	}
	seedMu.Lock()
	if exec.CommandContext(ctx, box.Podman, "volume", "exists", seed).Run() != nil {
		tmp := "hx-" + randHex(8) + "-seedtmp"
		defer func() {
			c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			box.RemoveVolume(c, tmp)
		}()
		// no repository code, no network: only the standard library is built
		_ = run(box.Spec{Dir: "/tmp", Env: map[string]string{"LANG": "C.UTF-8", "GOCACHE": "/s/go", "GOMODCACHE": "/tmp/gomod", "GOPROXY": "off", "GOTOOLCHAIN": "local"},
			Mounts: []box.Mount{{Host: tmp, Path: "/s", Write: true}},
			Cmd:    []string{"sh", "-c", `if command -v go >/dev/null; then go build std || exit 1; fi; touch /s/.done`}})
		if run(box.Spec{Mounts: []box.Mount{{Host: tmp, Path: "/s"}, {Host: seed, Path: "/seed", Write: true}},
			Cmd: []string{"sh", "-c", `[ -f /s/.done ] && cp -a /s/. /seed/`}}) != nil {
			box.RemoveVolume(ctx, seed) // never leave half a seed behind
		}
	}
	seedMu.Unlock()
	run(box.Spec{Mounts: []box.Mount{{Host: seed, Path: "/seed"}, {Host: r.vol, Path: "/cache", Write: true}},
		Cmd: []string{"sh", "-c", `[ -d /seed/go ] && cp -a /seed/go /cache/go; exit 0`}})
}

// cacheEnv points every package manager's cache at the per-run cache volume. The box's HOME is a 512 MB tmpfs, and pnpm keeps
// its package cache in $HOME/.cache/pnpm: an Expo project alone fills it (546 MB) and the build dies with ENOSPC. XDG_CACHE_HOME
// moves that, and the cache of anything else that follows the XDG rule, to the volume. pnpm 9, which a repo may pin with
// packageManager, also keeps its package store in $HOME/.local/share/pnpm/store, and the pnpm it downloads to switch to
// beside it: a big monorepo fills HOME with it and dies with ERR_PNPM_ENOSPC. XDG_DATA_HOME moves both to the volume.
// Turborepo 2 runs each task with only the variables its turbo.json names, so a task that runs pnpm (prisma generate before
// the tests) lost these and the registry settings, and pnpm went to the internet, which a box cannot reach. TURBO_ENV_MODE
// loose lets the box's own settings through; the box is a throwaway copy with nothing of the person's in its environment.
// A profile that sets TURBO_ENV_MODE itself, strict to match its CI, keeps its own.
func (r *runner) cacheEnv() map[string]string {
	extra := map[string]string{"GOCACHE": "/cache/go", "GOMODCACHE": "/cache/gomod", "npm_config_cache": "/cache/npm",
		"XDG_CACHE_HOME": "/cache/xdg", "XDG_DATA_HOME": "/cache/xdg-data", "TURBO_ENV_MODE": "loose"}
	if _, ok := r.prof.Env["TURBO_ENV_MODE"]; ok {
		delete(extra, "TURBO_ENV_MODE")
	}
	return r.env(extra)
}

func (r *runner) env(extra map[string]string) map[string]string {
	e := map[string]string{"LANG": "C.UTF-8", "OUT": outPath}
	for k, v := range r.prof.Env {
		e[k] = v
	}
	for k, v := range extra {
		e[k] = v
	}
	return e
}

// stage runs the build or the repo's tests in one box that may fetch packages.
func (r *runner) stage(ctx context.Context, name string, into *string, cmdline string) {
	t := &tail{}
	mounts, script := r.withNode(append(r.cacheMounts(), box.Mount{Host: r.src, Path: "/work", Write: true}, box.Mount{Host: r.out, Path: outMount, Write: true}),
		strings.ReplaceAll(cmdline, "{out}", outPath))
	boxName := box.NamePrefix + randHex(6)
	oom := false
	blocks := &box.Blocks{}
	cmd, done, err := box.Command(ctx, box.Spec{
		Image: image, Dir: "/work", Env: r.cacheEnv(), Net: box.NetPackages, MemoryMB: r.memory, CPUs: 4,
		Name: boxName, Keep: true, // asked about below, before done removes it
		Repo: r.prof.Repo, Blocks: blocks,
		Mounts: mounts,
		Cmd:    []string{"sh", "-c", script},
	})
	notMade := err
	if err == nil {
		defer done()
		cmd.Stdout, cmd.Stderr = t, t
		start := time.Now()
		err = cmd.Run()
		if name == "tests" {
			r.res.TestSeconds = time.Since(start).Seconds()
		} else {
			r.res.BuildSeconds = time.Since(start).Seconds()
		}
		if err != nil && ctx.Err() == nil {
			// Only podman knows that the kernel ran out: a tool may report a killed part of its own with any code. 137 alone
			// says something was killed, not why, so it stays an ordinary failure with a hint.
			oom = box.OOMKilled(ctx, boxName)
		}
	}
	logFile := filepath.Join(r.dir, name+".log")
	log := t.b
	if r.nodeNote != "" { // at the top, so it is never taken for the command's last words
		log = append([]byte(r.nodeNote+"\n"), log...)
	}
	os.WriteFile(logFile, log, 0o600)
	switch {
	case err == nil:
		*into = "passed"
		r.line("passed", name, "")
	case ctx.Err() != nil:
		*into = "not_tested"
		r.line("not_tested", name, "ran out of time")
	case notMade != nil: // nothing ran, so there is no output and nothing for the change to mend
		*into = "not_tested"
		why := explain.NotMade(name, notMade, r.ran(name))
		r.res.Why = &why
		r.line("not_tested", name, why.String())
	default:
		*into = "failed"
		f := explain.Facts{Stage: name, Node: r.nodeNote, Output: string(t.b), Log: logFile, Earlier: r.ran(name)}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			f.Exit = exit.ExitCode()
		}
		for _, b := range blocks.List() {
			f.Refused = append(f.Refused, b.Host)
		}
		if oom {
			r.res.OutOfMemory = boxsize.OutOfMemory(name, r.memory, r.free)
			f.OutOfMemory = r.res.OutOfMemory
		} else {
			f.FreeDiskMB, f.DiskKnown = freeDisk(ctx, r.src)
		}
		why := explain.Stage(f)
		r.res.Why = &why
		said := why.String()
		if last := t.last(); last != "" && !oom { // the command's own words come last, and are named as such
			said += " The output ended: " + last
		}
		r.line("failed", name, said)
	}
	if err != nil { // a step that passed did without what it was refused
		r.blocked(name, cmdline, blocks.List())
	}
}

// ran is what of this run had already run the change's own commands before step: they may have filled the disk.
func (r *runner) ran(step string) string {
	switch {
	case step != "build" && r.res.Build != "none":
		return "the build"
	case (step == "app" || step == "migrations") && r.res.Tests != "none":
		return "the tests"
	}
	return ""
}

func (r *runner) scenarios(ctx context.Context, list []step) {
	res := make([]Scenario, len(list))
	for i, s := range list {
		res[i] = Scenario{Name: s.Name, Status: "not_tested", Reason: "no way to start the app is set up"}
	}
	if r.prof.Start != "" {
		os.MkdirAll(filepath.Join(r.dir, "shots"), 0o700)
		sem := make(chan struct{}, parallel)
		var wg sync.WaitGroup
		for i := range list {
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
				}
				start := time.Now()
				res[i] = r.one(ctx, i, list[i])
				res[i].Seconds = time.Since(start).Seconds()
			}()
		}
		wg.Wait()
	}
	if r.appErr != nil && r.res.Why == nil {
		why := explain.NotMade("app", r.appErr, r.ran("app"))
		r.res.Why = &why
	}
	for _, s := range res {
		r.line(s.Status, s.Name, s.Reason)
	}
	r.res.Scenarios = append(r.res.Scenarios, res...)
}

type segment struct {
	env   map[string]string
	steps []json.RawMessage
}

// split cuts a scenario at each restart step: every piece gets a fresh app (with the new env) and a fresh browser.
func split(raw json.RawMessage) []segment {
	var steps []json.RawMessage
	json.Unmarshal(raw, &steps)
	segs := []segment{{}}
	for _, s := range steps {
		var x struct {
			Do  string            `json:"do"`
			Env map[string]string `json:"env"`
		}
		json.Unmarshal(s, &x)
		if x.Do == "restart" {
			segs = append(segs, segment{env: x.Env})
			continue
		}
		last := &segs[len(segs)-1]
		last.steps = append(last.steps, s)
	}
	var out []segment
	for i, s := range segs {
		if len(s.steps) > 0 || (i == len(segs)-1 && len(out) == 0) {
			out = append(out, s)
		}
	}
	return out
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 8080
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func (r *runner) one(ctx context.Context, n int, s step) Scenario {
	sc := Scenario{Name: s.Name, Status: "not_tested", Reason: "ran out of time"}
	for k, seg := range split(s.Steps) {
		if ctx.Err() != nil { // a part after a restart never ran, so what passed before it does not count
			sc.Status, sc.Reason = "not_tested", "ran out of time"
			return sc
		}
		st, reason, shot, err := r.segment(ctx, fmt.Sprintf("%d-%d", n, k), s.Name, seg)
		sc.Status, sc.Reason = st, reason
		if err != nil {
			sc.NoBox = true
			r.mu.Lock()
			r.appErr = err
			r.mu.Unlock()
		}
		if shot != "" {
			dst := filepath.Join("shots", fmt.Sprintf("%02d.png", n+1))
			if b, err := box.ReadFile(shot, maxShot); err == nil && os.WriteFile(filepath.Join(r.dir, dst), b, 0o600) == nil {
				sc.Screenshot = dst
			}
		}
		if st != "passed" {
			break
		}
	}
	return sc
}

// segment starts the app in its own box with no network, then a browser box on that box's network. noBox is why the app's
// box could not be made.
func (r *runner) segment(ctx context.Context, id, name string, seg segment) (status, reason, shot string, noBox error) {
	checkDir, shotDir := filepath.Join(r.tmp, "check-"+id), filepath.Join(r.tmp, "shots-"+id)
	os.MkdirAll(checkDir, 0o700)
	os.MkdirAll(shotDir, 0o777)
	os.Chmod(shotDir, 0o777)
	port := freePort()
	cfg, _ := json.Marshal(map[string]any{
		"scenario": map[string]any{"name": name, "steps": seg.steps}, "base": "http://127.0.0.1:" + strconv.Itoa(port),
		"shot": "/shots/shot.png", "result": "/shots/result.json", "timeoutMs": scenarioMax.Milliseconds() - 15000,
	})
	os.WriteFile(filepath.Join(checkDir, "scenario.json"), cfg, 0o644)
	os.WriteFile(filepath.Join(checkDir, "run.cjs"), runScript, 0o644)
	env := r.env(seg.env)
	env["PORT"] = strconv.Itoa(port)
	dir := "/work" // nothing is built: the app runs from its source, as it always did
	if r.prof.Build != "" {
		dir = outPath
	}
	mounts, start := r.withNode([]box.Mount{{Host: r.src, Path: "/work"}, {Host: r.out, Path: outMount}}, strings.ReplaceAll(r.prof.Start, "{out}", outPath))
	app, err := box.Start(ctx, box.Spec{
		// With a build, the start command runs from {out}, as the profile is told (plan.go): a static server that serves its
		// working folder must find the build there, not the source.
		Image: image, Dir: dir, Env: env, Net: box.NetNone, MemoryMB: 512, CPUs: 1,
		Mounts: mounts,
		Cmd:    []string{"sh", "-c", start},
	})
	if err != nil {
		var nm *box.NotMade
		if errors.As(err, &nm) {
			return "not_tested", "the app could not be started in a box: " + explain.Quote(nm.Error()), "", nm
		}
		return "not_tested", "the app stopped right after starting", "", nil
	}
	defer app.Stop()
	t := &tail{}
	cmd, done, err := box.Command(ctx, box.Spec{
		Image: image, NetOf: app.Name, MemoryMB: 1536, CPUs: 2, Timeout: scenarioMax,
		Mounts: []box.Mount{{Host: checkDir, Path: "/check"}, {Host: shotDir, Path: "/shots", Write: true}},
		Cmd:    []string{"node", "/check/run.cjs", "/check/scenario.json"},
	})
	if err == nil {
		defer done()
		cmd.Stdout, cmd.Stderr = t, t
		cmd.Run()
	}
	if fi, err := os.Lstat(filepath.Join(shotDir, "shot.png")); err == nil && fi.Mode().IsRegular() {
		shot = filepath.Join(shotDir, "shot.png")
	}
	var got struct{ Status, Reason string }
	b, err := box.ReadFile(filepath.Join(shotDir, "result.json"), 1<<20)
	if err != nil || json.Unmarshal(b, &got) != nil {
		if ctx.Err() == nil {
			if said := appSaid(app); said != "" {
				return "not_tested", "the app stopped or the browser could not start: " + t.reason("check") + " (" + r.tried(port, dir) + "); the app printed: " + said, shot, nil
			}
			return "not_tested", "the app stopped or the browser could not start: " + t.reason("check"), shot, nil
		}
		return "not_tested", "ran out of time", shot, nil
	}
	got.Reason = explain.Line(got.Reason) // the browser box wrote it, and the pages it opened are the change's
	if got.Status != "passed" && got.Reason == "the app never answered" {
		// Say what the app printed, so the person and the builder see why it never answered (a crash, a wrong folder).
		got.Reason += " (" + r.tried(port, dir) + ", waited 15 s)"
		if said := appSaid(app); said != "" {
			got.Reason += "; it printed: " + said
		} else {
			got.Reason += "; it printed nothing"
		}
	}
	return got.Status, got.Reason, shot, nil
}

// tried says how the app was started, for a reason that says why it did not answer.
func (r *runner) tried(port int, dir string) string {
	cmd := []rune(strings.Join(strings.Fields(r.prof.Start), " "))
	if len(cmd) > 80 {
		cmd = append(cmd[:77], []rune("...")...)
	}
	where := "the build output folder"
	if dir == "/work" {
		where = "the project folder"
	}
	return "started with `" + string(cmd) + "` in " + where + ", on port " + strconv.Itoa(port)
}

// appSaid is the last lines the app's box printed, "" when it printed nothing or they cannot be read.
func appSaid(app *box.Box) string {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	logs, err := app.Logs(c)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimPrefix((&tail{b: []byte(logs)}).reason(""), " failed"), ": ")
}

// checkHead names the commit being checked. The gate re-runs the check on a plain export of the pushed commit and names
// that commit in HEXASHIP_CHECK_HEAD; then no git runs at all. The export holds the agent's files, and a commit can put
// HEAD, objects, refs and config at its top so that git takes the folder for a repository and reads that config.
func checkHead(dir string) string {
	if h := os.Getenv("HEXASHIP_CHECK_HEAD"); h != "" {
		return h
	}
	return gitHead(dir)
}

// gitHead asks only dir's own .git, which a commit cannot contain, with no system or user config.
func gitHead(dir string) string {
	gitDir := filepath.Join(dir, ".git")
	if _, err := os.Lstat(gitDir); err != nil {
		return ""
	}
	cmd := exec.Command("git", "--git-dir="+gitDir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"rev-parse", "HEAD")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_REPLACE_OBJECTS=1"}
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
