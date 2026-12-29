package box

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// The pinned containers.conf gives boxes no capabilities; the image build must still get podman's usual set,
// or apt fails at setgroups on a fresh machine. Boxes themselves keep --cap-drop=ALL (TestReadOnlyRootAndWritableTmp checks CapEff).
func TestImageBuildGetsUsualCaps(t *testing.T) {
	args := buildArgs("/tmp/x")
	if args[0] != "build" {
		t.Fatalf("not a build: %v", args)
	}
	var caps []string
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--cap-add="); ok {
			caps = append(caps, strings.Split(v, ",")...)
		}
	}
	slices.Sort(caps)
	want := []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "NET_BIND_SERVICE", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}
	if !slices.Equal(caps, want) {
		t.Errorf("build caps = %v, want exactly podman's default %v", caps, want)
	}
}

func TestParseStep(t *testing.T) {
	for _, c := range []struct {
		line      string
		n, of     int
		instr     string
		ok        bool
		summarize string
	}{
		{"STEP 1/11: FROM docker.io/library/golang:1.27 AS go", 1, 11, "FROM docker.io/library/golang:1.27 AS go", true, "getting the base image"},
		{"STEP 4/12: RUN apt-get update && apt-get install -y git", 4, 12, "RUN apt-get update && apt-get install -y git", true, "installing system packages"},
		{"[2/2] STEP 7/9: RUN npm install -g pnpm", 7, 9, "RUN npm install -g pnpm", true, "installing tools"},
		{"STEP 5/11: COPY --from=go /usr/local/go /usr/local/go", 5, 11, "COPY --from=go /usr/local/go /usr/local/go", true, "copying files"},
		{"STEP 9/11: USER node\r", 9, 11, "USER node", true, "setting up the image"},
		{"STEP 6/11: ARG NODE_VERSION=22", 6, 11, "ARG NODE_VERSION=22", true, "setting up the image"},
		{"Setting up libc6 (2.41) ...", 0, 0, "", false, ""},
		{"--> Using cache abc", 0, 0, "", false, ""},
	} {
		_, _, n, of, instr, ok := parseStep(c.line)
		if n != c.n || of != c.of || instr != c.instr || ok != c.ok {
			t.Errorf("parseStep(%q) = %d, %d, %q, %v", c.line, n, of, instr, ok)
		}
		if ok {
			if got := stepSummary(instr); got != c.summarize {
				t.Errorf("stepSummary(%q) = %q, want %q", instr, got, c.summarize)
			}
		}
	}
}

// podman's noise goes to the log file, and the person sees the log path and one line per step.
func TestBuildImageKeepsNoiseInTheLog(t *testing.T) {
	as(t, "linux")
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	old := beatEvery
	beatEvery = time.Hour
	t.Cleanup(func() { beatEvery = old })
	fakePodman(t, `if [ "$1" = build ]; then
echo "STEP 1/3: FROM docker.io/library/node:22"
echo "Getting image source signatures noisy-line-1"
echo "STEP 2/3: RUN apt-get update"
echo "debconf: unable to initialize frontend noisy-line-2" >&2
printf 'STEP 3/3: COPY a b'
fi`)
	var out bytes.Buffer
	if err := BuildImage(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	shown := out.String()
	if strings.Contains(shown, "noisy-line") {
		t.Errorf("podman's output reached the terminal:\n%s", shown)
	}
	for _, want := range []string{
		"Building the image: step 1 of 3, getting the base image, ",
		"Building the image: step 2 of 3, installing system packages, ",
		"Building the image: step 3 of 3, copying files, ",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("missing %q in:\n%s", want, shown)
		}
	}
	logs, _ := filepath.Glob(filepath.Join(core.Home(), "logs", "image-build-*.log"))
	if len(logs) != 1 {
		t.Fatalf("logs = %v", logs)
	}
	if !strings.Contains(shown, "Full build output: "+logs[0]) {
		t.Errorf("the log path is not shown:\n%s", shown)
	}
	b, _ := os.ReadFile(logs[0])
	for _, want := range []string{"noisy-line-1", "noisy-line-2", "STEP 3/3: COPY a b"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("log lacks %q:\n%s", want, b)
		}
	}
	if fi, _ := os.Stat(logs[0]); fi.Mode().Perm() != 0o600 {
		t.Errorf("log mode = %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(logs[0])); fi.Mode().Perm() != 0o700 {
		t.Errorf("log dir mode = %v", fi.Mode().Perm())
	}
}

// The box Containerfile has two stages: the first one's steps are not counted, so the count never goes back, and the last
// stage shows "step N of M" with plain words, then saving the image.
func TestBuildImageTwoStages(t *testing.T) {
	as(t, "linux")
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	old := beatEvery
	beatEvery = time.Hour
	t.Cleanup(func() { beatEvery = old })
	fakePodman(t, `if [ "$1" = build ]; then
echo "[1/2] STEP 1/1: FROM docker.io/library/golang:1.27 AS go"
echo "[2/2] STEP 1/3: FROM docker.io/library/node:22"
echo "[2/2] STEP 2/3: ARG NODE_VERSION"
echo "[2/2] STEP 3/3: WORKDIR /work"
echo "[2/2] COMMIT localhost/hexaship-box:2"
fi`)
	var out bytes.Buffer
	if err := BuildImage(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	shown := out.String()
	for _, want := range []string{
		"Building the image: getting the base images, ",
		"Building the image: step 1 of 3, getting the base image, ",
		"Building the image: step 2 of 3, setting up the image, ",
		"Building the image: step 3 of 3, saving the image, ",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("missing %q in:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "of 1,") || strings.Contains(shown, "workdir") || strings.Contains(shown, "arg") {
		t.Errorf("shown:\n%s", shown)
	}
}

// A stopped build returns the stop, not podman's exit, so nobody is sent to read output that is not on screen.
func TestBuildImageStopped(t *testing.T) {
	as(t, "linux")
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	fakePodman(t, `if [ "$1" = build ]; then echo "STEP 1/2: FROM x"; sleep 5; fi`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	var out bytes.Buffer
	if err := BuildImage(ctx, &out); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

// A failed build says where the log is and shows the end of what podman said.
func TestBuildImageFailureCarriesTheTailAndLog(t *testing.T) {
	as(t, "linux")
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	fakePodman(t, `if [ "$1" = build ]; then
echo "STEP 1/2: FROM x"
for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do echo "line $i"; done
echo "Error: no network" >&2
exit 125
fi`)
	var out bytes.Buffer
	err := BuildImage(context.Background(), &out)
	var failed *BuildFailed
	if !errors.As(err, &failed) {
		t.Fatalf("err = %v", err)
	}
	if failed.Log == "" || len(failed.Tail) != 10 || failed.Tail[9] != "Error: no network" || failed.Tail[0] != "line 7" {
		t.Errorf("failed = %+v", failed)
	}
	msg := err.Error()
	if !strings.Contains(msg, "Error: no network") || !strings.Contains(msg, "Full build output: "+failed.Log) || strings.Contains(msg, "line 6") {
		t.Errorf("message = %s", msg)
	}
	if strings.Contains(out.String(), "line 12") {
		t.Errorf("podman's output reached the terminal:\n%s", out.String())
	}
}

// While one step runs, the progress line comes again every beatEvery.
func TestBuildImageBeats(t *testing.T) {
	as(t, "linux")
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	old := beatEvery
	beatEvery = 50 * time.Millisecond
	t.Cleanup(func() { beatEvery = old })
	fakePodman(t, `if [ "$1" = build ]; then echo "STEP 1/2: RUN npm i"; sleep 1; fi`)
	var out bytes.Buffer
	if err := BuildImage(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "step 1 of 2, installing tools"); n < 3 {
		t.Errorf("progress lines = %d:\n%s", n, out.String())
	}
}

// A check copies the change, with its installed packages, under <Home>/work, never into the temp folder, which is a small
// RAM disk on many Linux systems (a big pnpm monorepo's install filled it). A folder of a run that was killed goes when the
// next one starts; a live run's folder, and one too young to judge, stays.
func TestWorkDirOnDiskAndSweptWhenItsRunIsGone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	ownName()
	mine, err := WorkDir(CheckPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(mine) != filepath.Join(home, "work") || !strings.HasPrefix(filepath.Base(mine), Owned(CheckPrefix)) {
		t.Fatalf("work folder %s, want under %s/work named %s*", mine, home, Owned(CheckPrefix))
	}
	if fi, err := os.Stat(mine); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("work folder must be private: %v %v", fi, err)
	}
	old := time.Now().Add(-time.Hour)
	dead := filepath.Join(home, "work", CheckPrefix+"999999999.1-x") // no such pid
	young := filepath.Join(home, "work", CheckPrefix+"999999999.1-y")
	other := filepath.Join(home, "work", "plan-1")
	for _, d := range []string{dead, young, other} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The code under test can make its folders read-only; the sweep still removes them.
	if err := os.MkdirAll(filepath.Join(dead, "src", "node_modules"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(dead, "src", "node_modules"), 0o500)
	os.Chmod(filepath.Join(dead, "src"), 0o500)
	for _, d := range []string{mine, dead, other} {
		os.Chtimes(d, old, old)
	}
	next, err := WorkDir(CheckPrefix)
	if err != nil {
		t.Fatal(err)
	}
	for d, want := range map[string]bool{mine: true, dead: false, young: true, other: true, next: true} {
		if _, err := os.Stat(d); (err == nil) != want {
			t.Errorf("%s: kept=%v, want %v", filepath.Base(d), err == nil, want)
		}
	}
}

// A relative HEXASHIP_HOME still gives an absolute work folder: a box refuses a mount that is not.
func TestWorkRootIsAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HEXASHIP_HOME", "rel-home")
	if r := WorkRoot(); !filepath.IsAbs(r) {
		t.Fatal(r)
	}
}
