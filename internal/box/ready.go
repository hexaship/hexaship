package box

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	boxfile "github.com/hexaship/hexaship/build/box"
	"github.com/hexaship/hexaship/internal/core"
)

// ErrNoImage is what Ready wraps when podman works and only the box image is not built.
var ErrNoImage = errors.New("the box image is not built")

type noImage struct{}

func (noImage) Error() string {
	return fmt.Sprintf("the box image %s is missing: run `hexaship doctor --install` to get it", DefaultImage)
}
func (noImage) Is(target error) bool { return target == ErrNoImage }

// Ready checks that boxes can run: podman is installed, rootless, and the image is there.
func Ready(ctx context.Context) error {
	if _, err := exec.LookPath(Podman); err != nil {
		if onMac() {
			return errors.New("podman is not installed: run `brew install podman`, so agents, builds and tests can run in a container")
		}
		return errors.New("podman is not installed: install it so agents, builds and tests can run in a container")
	}
	out, err := podman(ctx, "info", "--format", "{{.Host.Security.Rootless}}")
	if err != nil {
		if onMac() {
			return macInfoError(ctx, out)
		}
		return fmt.Errorf("podman does not work for this user: %s", firstLine(out))
	}
	if out != "true" {
		if onMac() {
			return errRootfulMachine
		}
		return errors.New("podman is not rootless: run Hexaship as your normal user, not as root")
	}
	if onMac() {
		if err := macMachineSize(ctx); err != nil {
			return err
		}
	}
	if _, err := podman(ctx, "image", "exists", DefaultImage); err != nil {
		return noImage{}
	}
	return nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// startStopped starts a stopped podman machine (macOS only).
func startStopped(ctx context.Context, out io.Writer) error {
	if !MachineStopped(ctx) {
		return nil
	}
	fmt.Fprintln(out, "Starting the podman machine...")
	if p := ProgressFrom(ctx); p != nil {
		return StartMachine(ctx, p.Log)
	}
	return StartMachine(ctx, out)
}

// BuildImage builds DefaultImage from the embedded Containerfile, writing a line per step to out and podman's full output to a log file.
func BuildImage(ctx context.Context, out io.Writer) error {
	if err := startStopped(ctx, out); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "hexaship-image-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "Containerfile"), boxfile.Containerfile, 0o600); err != nil {
		return err
	}
	c, err := podmanCmd(ctx, buildArgs(dir)...)
	if err != nil {
		return err
	}
	l := &locked{w: out}
	prog := ProgressFrom(ctx)
	var logw io.Writer = io.Discard
	f, logPath, err := openBuildLog()
	if err != nil {
		if prog == nil {
			l.line(fmt.Sprintf("Could not write a build log (%v); only the last lines are kept if the build fails.", err))
		}
	} else {
		defer f.Close()
		logw = f
		if prog == nil {
			l.line("Full build output: " + logPath)
		}
	}
	b := &buildOutput{out: l, log: logw, start: time.Now()}
	if prog != nil { // at a terminal: one moving line, and podman's output in the setup log as well
		b.log = io.MultiWriter(logw, prog.Log)
		b.update = prog.Update
		prog.Update("Building the box here: starting")
	}
	c.Stdout, c.Stderr = b, b
	before, _, _, _ := inspectImage(ctx, DefaultImage)
	stop := func() {}
	if prog == nil {
		stop = b.beat(ctx)
	}
	err = c.Run()
	stop()
	tail := b.finish()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // stopped: podman's words are in the log, and not what went wrong
		}
		return &BuildFailed{Err: err, Log: logPath, Tail: tail}
	}
	removeReplaced(ctx, out, before)
	return nil
}

// removeReplaced removes the image that was DefaultImage before a build or a download, several GB, when the new one
// replaced it and no other name points at it. It is never forced: podman refuses while a box uses it, and then it stays.
func removeReplaced(ctx context.Context, out io.Writer, before string) {
	if before == "" {
		return
	}
	if now, _, _, err := inspectImage(ctx, DefaultImage); err != nil || now == before {
		return
	}
	tags, err := podman(ctx, "image", "inspect", "--format", "{{json .RepoTags}}", before)
	if err == nil && (tags == "[]" || tags == "null") {
		if _, err = podman(ctx, "rmi", before); err == nil {
			fmt.Fprintln(out, "Removed the older box image, which the new one replaces.")
			return
		}
	}
	fmt.Fprintln(out, "The older box image was left in place: podman did not remove it (it may have another name or be in use). `podman image prune` removes unused ones.")
}

// buildCaps is podman's usual default set (copied from podman 5.x). The pinned containers.conf drops every capability so a box gets none,
// but it also applies to the image build, where apt drops to its _apt user (setgroups) and npm changes owners:
// on a fresh machine the build then fails at apt-get with "setgroups 65534 failed". Only the build gets these.
const buildCaps = "CHOWN,DAC_OVERRIDE,FOWNER,FSETID,KILL,NET_BIND_SERVICE,SETFCAP,SETGID,SETPCAP,SETUID,SYS_CHROOT"

func buildArgs(dir string) []string {
	return []string{"build", "--cap-add=" + buildCaps, "--label=" + labelRecipe + "=" + recipe(), "-t", DefaultImage, "-f", filepath.Join(dir, "Containerfile"), dir}
}

type labelled struct {
	ID     string            `json:"Id"`
	Labels map[string]string `json:"Labels"`
}

// Sweep removes boxes whose owner process is gone or whose deadline has passed: what a dead run left behind. Boxes of live owners stay.
func Sweep(ctx context.Context) error {
	out, err := podman(ctx, "ps", "-a", "--format", "json", "--filter", "label="+LabelBox+"=1")
	if err != nil {
		return err
	}
	var cs []labelled
	if err := json.Unmarshal([]byte(out), &cs); err != nil {
		return nil
	}
	now := time.Now().Unix()
	for _, c := range cs {
		d, err := strconv.ParseInt(c.Labels[LabelDeadline], 10, 64)
		pastDeadline := err == nil && d < now
		ownerGone := c.Labels[LabelOwner] != "" && !ownerAlive(c.Labels[LabelOwner])
		if pastDeadline || ownerGone {
			podman(ctx, "rm", "-f", "--time", "0", c.ID)
		}
	}
	sweepVolumes(ctx)
	// Private folders of runs that were killed hard. One of a live process stays: its box may run for hours.
	for _, prefix := range []string{envPrefix, proxyPrefix, authPrefix} {
		dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), prefix+"*"))
		if prefix == proxyPrefix && filepath.Clean(os.TempDir()) != shortTemp { // see proxyBase
			short, _ := filepath.Glob(filepath.Join(shortTemp, prefix+"*"))
			dirs = append(dirs, short...)
		}
		for _, d := range dirs {
			fi, err := os.Stat(d)
			if err != nil {
				continue
			}
			age := time.Since(fi.ModTime())
			// An environment folder holds a box's environment and is removed once its box is made, so one older than making a
			// box can take is left over, whoever made it.
			over := age > folderAge || prefix == envPrefix && age > createLimit+5*time.Minute
			if over || age > youngFolder && !InUse(filepath.Base(d), prefix) {
				os.RemoveAll(d)
			}
		}
	}
	return nil
}

// CheckPrefix begins the name of the folder, under WorkRoot, that one check run copies the change into.
const CheckPrefix = "hx-check-"

// youngFolder is how old a private folder must be before a sweep may judge it: its maker's name may not be checkable yet.
const youngFolder = 10 * time.Minute

// WorkRoot is <Home>/work: folders that may grow to gigabytes (a repository with its installed packages) live there, never
// in the temp folder, which is a small RAM disk on many Linux systems. It is absolute, as a box mount must be.
func WorkRoot() string {
	r, err := filepath.Abs(filepath.Join(core.Home(), "work"))
	if err != nil {
		return filepath.Join(core.Home(), "work")
	}
	return r
}

// WorkDir makes a private folder under WorkRoot whose name carries Owned(prefix), first removing check folders whose maker
// is gone. Without an owner id a sweep could not tell the folder is in use, so none is made.
func WorkDir(prefix string) (string, error) {
	if ownerID() == "" {
		return "", errors.New("this process cannot name itself, so its work folder could be swept while in use")
	}
	if err := os.MkdirAll(WorkRoot(), 0o700); err != nil {
		return "", err
	}
	sweepWork()
	return os.MkdirTemp(WorkRoot(), Owned(prefix)+"*")
}

// sweepWork removes the check folders of runs that were killed hard; one of a live run stays. A maker in another pid
// namespace, or on another computer sharing this home folder, looks gone (see Owned).
func sweepWork() {
	dirs, _ := filepath.Glob(filepath.Join(WorkRoot(), CheckPrefix+"*"))
	for _, d := range dirs {
		fi, err := os.Stat(d)
		if err != nil || time.Since(fi.ModTime()) < youngFolder {
			continue
		}
		if time.Since(fi.ModTime()) > folderAge || !InUse(filepath.Base(d), CheckPrefix) {
			RemoveAll(d)
		}
	}
}

// RemoveAll removes a folder a box may have made read-only: the code under test runs as the person's own user and can take
// the write bit off what it made. Failing to remove it is an error.
func RemoveAll(p string) error {
	if _, err := os.Lstat(p); err != nil {
		return nil
	}
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(q, 0o700)
		}
		return nil
	})
	if err := os.RemoveAll(p); err != nil {
		return err
	}
	if _, err := os.Lstat(p); err == nil {
		return fmt.Errorf("could not remove %s", p)
	}
	return nil
}

// folderAge is when a private folder goes even though its maker is still there.
const folderAge = 14 * 24 * time.Hour

// The names, in the temp folder, of the private folders of a box's environment file and proxy socket.
const (
	envPrefix   = "hexaship-env-"
	proxyPrefix = "hexaship-px-"
	authPrefix  = "hexaship-auth-" // the sign-in file for one image download
)

// Owned is how the name of a folder made by this process begins: the prefix and the owner id of the box labels (pid and
// start time, so that a reused pid is not taken for the maker), with "." for ":". It is in the name because a box may write
// inside a folder it has mounted. Whoever reads it must be in the same pid namespace: from another one, a live maker
// looks gone.
func Owned(prefix string) string { return prefix + strings.ReplaceAll(ownerID(), ":", ".") + "-" }

// InUse reports whether name is a folder made with Owned(prefix) by a process that is still there.
func InUse(name, prefix string) bool {
	rest, ok := strings.CutPrefix(name, prefix)
	id, _, dash := strings.Cut(rest, "-")
	return ok && dash && ownerAlive(strings.ReplaceAll(id, ".", ":"))
}

// throwaway names the volumes that live for one check run (its cache, and the Postgres of its migrations check). A run that is killed hard cannot remove its own.
// The shorter form is what an earlier version made for each job and never removed.
var throwaway = regexp.MustCompile(`^hx-[0-9a-f]{12}([0-9a-f]{4})?-(check|seedtmp|pg)$`)

// volumeAge is well over the longest check run, so a volume this old that no box uses was left behind.
const volumeAge = time.Hour

func sweepVolumes(ctx context.Context) {
	out, err := podman(ctx, "volume", "ls", "--filter", "dangling=true", "--format", "json")
	if err != nil {
		return
	}
	var vs []struct {
		Name      string
		CreatedAt time.Time
	}
	if json.Unmarshal([]byte(out), &vs) != nil {
		return
	}
	for _, v := range vs {
		if throwaway.MatchString(v.Name) && !v.CreatedAt.IsZero() && time.Since(v.CreatedAt) > volumeAge {
			podman(ctx, "volume", "rm", v.Name) // without -f: one that is in use stays
		}
	}
}
