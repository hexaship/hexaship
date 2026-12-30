package box

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// Making the box can take longer than the box may run (the first one re-owns the image): the box's time starts after it.
func TestMakingTheBoxIsNotCountedAsItsTime(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	log := fakePodman(t, `[ "$1" != create ] || exec sleep 1`)
	late := false
	cmd, cleanup, err := Command(context.Background(), Spec{Cmd: []string{"true"}, Timeout: 500 * time.Millisecond,
		OnTimeout: func() { late = true }})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := cmd.Run(); err != nil || late {
		t.Fatalf("run %v, timed out %v", err, late)
	}
	// Sweep must not take the box for a leftover, however long making it took.
	b, _ := os.ReadFile(log)
	_, label, _ := strings.Cut(string(b), LabelDeadline+"=")
	label, _, _ = strings.Cut(label, " ")
	if d, err := strconv.ParseInt(label, 10, 64); err != nil || d < time.Now().Add(createLimit).Unix() {
		t.Fatalf("deadline label %q", label)
	}
}

func TestABoxOutOfTimeSaysSoAndIsRemoved(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	log := fakePodman(t, `[ "$1" != start ] || exec sleep 20`)
	late := false
	cmd, cleanup, err := Command(context.Background(), Spec{Name: "slow", Cmd: []string{"true"}, Timeout: 200 * time.Millisecond,
		OnTimeout: func() { late = true }})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := cmd.Run(); err == nil || !late {
		t.Fatalf("run %v, timed out %v", err, late)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "rm -f --time 0 slow\n") {
		t.Fatalf("the box was not removed:\n%s", b)
	}
}

// A box stopped by its caller did not run out of its own time.
func TestAStoppedBoxIsNotOutOfTime(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	fakePodman(t, `[ "$1" != start ] || exec sleep 20`)
	ctx, cancel := context.WithCancel(context.Background())
	late := false
	cmd, cleanup, err := Command(ctx, Spec{Cmd: []string{"true"}, OnTimeout: func() { late = true }})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	time.AfterFunc(200*time.Millisecond, cancel)
	if err := cmd.Run(); err == nil || late {
		t.Fatalf("run %v, timed out %v", err, late)
	}
}

// podman that does not make the box in its own time is told apart from a box that ran too long, and nothing is left.
func TestMakingTheBoxHasItsOwnLimit(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	log := fakePodman(t, `[ "$1" != create ] || exec sleep 20`)
	old := createLimit
	createLimit = 200 * time.Millisecond
	t.Cleanup(func() { createLimit = old })
	_, _, err := Command(context.Background(), Spec{Name: "stuck", Cmd: []string{"true"}})
	var late *core.TimeoutError
	if !errors.As(err, &late) || !late.Making || late.After != createLimit {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "rm -f --time 0 stuck\n") {
		t.Fatalf("the box was not removed:\n%s", b)
	}
	// Its caller giving up is not that.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	createLimit = time.Minute
	if _, _, err := Command(ctx, Spec{Cmd: []string{"true"}}); errors.As(err, &late) && late.Making || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}

// A cleanup by another job must not take the folders of a box that is still there. What is left over goes: of a process that
// is gone, even when its pid is in use again, and anything too old to be in use.
func TestSweepOfPrivateFolders(t *testing.T) {
	t.Setenv("TMPDIR", shortDir(t))
	useShortTemp(t)
	ownName()
	fakePodman(t, `echo "[]"`)
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dead := strconv.Itoa(gone.Process.Pid) + ".1"
	reused := strconv.Itoa(os.Getpid()) + ".1" // this pid, another start time

	px, err := startProxy(nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer px.Close()
	_, envDir, err := writeEnvFile(nil)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name string) string {
		d := filepath.Join(os.TempDir(), name)
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	const day = 24 * time.Hour
	stays := map[string]time.Duration{px.dir: 13 * day, envDir: createLimit}
	goes := map[string]time.Duration{
		mk(Owned(proxyPrefix) + "old"):  15 * day,
		mk(Owned(envPrefix) + "old"):    createLimit + 6*time.Minute,
		mk(proxyPrefix + dead + "-1"):   time.Hour,
		mk(envPrefix + dead + "-1"):     time.Hour,
		mk(proxyPrefix + reused + "-1"): time.Hour,
		mk(envPrefix + reused + "-1"):   time.Hour,
		mk(proxyPrefix + "12345"):       time.Hour, // as an older version named them
		mk(envPrefix + "12345"):         time.Hour,
	}
	for _, folders := range []map[string]time.Duration{stays, goes} {
		for d, age := range folders {
			at := time.Now().Add(-age)
			if err := os.Chtimes(d, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	for d := range stays {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("a live folder was removed: %v", err)
		}
	}
	for d := range goes {
		if _, err := os.Stat(d); err == nil {
			t.Errorf("a leftover stayed: %s", d)
		}
	}
}

// ownName forgets the cached owner id: a test that ran as macOS may have named this process that system's way.
func ownName() { ownerOnce = sync.Once{} }

// useShortTemp keeps a test's Sweep and proxy out of the real /tmp.
func useShortTemp(t *testing.T) string {
	old := shortTemp
	shortTemp = shortDir(t)
	t.Cleanup(func() { shortTemp = old })
	return shortTemp
}

// A socket's path has a small limit, so under a long TMPDIR the proxy goes to a short folder, and cleanup finds it there.
func TestProxyUnderALongTempFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		// The Mac's 104-byte room is checked by the darwin pass above and by TestMacOwnerID.
		t.Skip("this test pretends to be Linux, which names the owner from /proc, and a Mac has no /proc")
	}
	long := filepath.Join(shortDir(t), strings.Repeat("x", 100))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	short := useShortTemp(t)
	fakePodman(t, `echo "[]"`)

	for _, system := range []string{"linux", "darwin"} {
		as(t, system)
		if got := proxyBase(); got != short {
			t.Fatalf("%s: %s", system, got)
		}
	}
	as(t, "linux")
	ownName()
	px, err := startProxy(nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer px.Close()
	if filepath.Dir(px.dir) != short || !InUse(filepath.Base(px.dir), proxyPrefix) {
		t.Fatalf("proxy folder %s", px.dir)
	}
	c, err := net.Dial("unix", filepath.Join(px.dir, "p.sock"))
	if err != nil {
		t.Fatal(err)
	}
	c.Close()

	left := filepath.Join(short, proxyPrefix+"999999999.1-1")
	if err := os.Mkdir(left, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for _, d := range []string{left, px.dir} {
		if err := os.Chtimes(d, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(px.dir); err != nil {
		t.Errorf("the live proxy folder was removed: %v", err)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("a leftover in the short folder stayed")
	}

	// A temp folder a socket fits in is used as it is.
	fits := shortDir(t)
	t.Setenv("TMPDIR", fits)
	if got := proxyBase(); got != fits {
		t.Fatal(got)
	}
}

// Prepare must map users as the boxes do, or podman re-owns the image again for the first of them.
func TestPrepareMapsUsersAsTheBoxesDo(t *testing.T) {
	log := fakePodman(t, "")
	if err := Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	create, rest, _ := strings.Cut(string(b), "\n")
	for _, want := range []string{"create --pull=never ", " " + userNS + " ", " " + DefaultImage + " true", LabelDeadline + "="} {
		if !strings.Contains(create, want) {
			t.Fatalf("%q is not in: %s", want, create)
		}
	}
	if !strings.HasPrefix(rest, "rm -f ") || strings.Contains(string(b), "start") {
		t.Fatalf("it is removed and never started:\n%s", b)
	}

	fakePodman(t, `[ "$1" != create ] || { echo "no space left"; exit 125; }`)
	if err := Prepare(context.Background()); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Prepare(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
