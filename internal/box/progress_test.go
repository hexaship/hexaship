package box

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type updates struct {
	mu sync.Mutex
	l  []string
}

func (u *updates) add(s string) { u.mu.Lock(); u.l = append(u.l, s); u.mu.Unlock() }
func (u *updates) all() string  { u.mu.Lock(); defer u.mu.Unlock(); return strings.Join(u.l, "\n") }

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{612_000_000: "612 MB", 1_200_000_000: "1.2 GB", 40_000: "40 kB"} {
		if got := Size(n); got != want {
			t.Errorf("%d: %q want %q", n, got, want)
		}
	}
}

// stubSizes keeps the tests off the network.
func stubSizes(t *testing.T, n int64) {
	t.Helper()
	old := layerSizes
	t.Cleanup(func() { layerSizes = old })
	layerSizes = func(context.Context, string) (int64, error) { return n, nil }
}

// At a terminal podman's lines go to the log, never to the writer for the screen, and the moving line names the whole size,
// with no fraction: through a pipe podman 5.7 prints "Copying blob" once per layer at the start and never says how far it is.
func TestPullAtATerminalKeepsPodmanOutOfTheScreen(t *testing.T) {
	stubSizes(t, 1_200_000_000)
	var log bytes.Buffer
	var u updates
	said, _, _, err := pullCase{prog: &Progress{Log: &log, Update: u.add},
		pull: `echo "Trying to pull x"; echo "Getting image source signatures"; echo "Copying blob sha256:aaaaaaaaaaaa1111"; sleep 0.3; echo "Copying blob sha256:bbbbbbbbbbbb2222"; echo "Copying config sha256:cccccccccccc"; echo "Writing manifest to image destination"`,
	}.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(said, "Copying") || strings.Contains(said, "Trying to pull") || strings.Contains(said, "still downloading") {
		t.Errorf("podman's output reached the screen:\n%s", said)
	}
	if !strings.Contains(said, "Downloading the ready-made image") {
		t.Errorf("Hexaship's own sentence is gone:\n%s", said)
	}
	if !strings.Contains(log.String(), "Copying blob sha256:aaaaaaaaaaaa1111") || !strings.Contains(log.String(), "Writing manifest") {
		t.Errorf("the log lacks podman's lines:\n%s", log.String())
	}
	got := u.all()
	if !strings.Contains(got, "Downloading the box · 1.2 GB") || !strings.Contains(got, "Downloaded, checking the box") || strings.Contains(got, " of ") {
		t.Errorf("moving line:\n%s", got)
	}
}

// A size that comes back only after the pull ended (the lookup was slow) never reaches the line: the pull waits for the
// lookup to stop, so nothing changes the line once it returns, for example into a build's.
func TestLateSizeNeverChangesTheLineAfterThePull(t *testing.T) {
	old := layerSizes
	t.Cleanup(func() { layerSizes = old })
	var finished sync.WaitGroup
	finished.Add(1)
	var returned bool
	var mu sync.Mutex
	layerSizes = func(ctx context.Context, _ string) (int64, error) {
		defer finished.Done()
		<-ctx.Done()
		mu.Lock()
		returned = true
		mu.Unlock()
		return 1_200_000_000, nil
	}
	var u updates
	_, _, _, err := pullCase{prog: &Progress{Log: io.Discard, Update: u.add},
		pull: `echo "Copying blob sha256:aaaaaaaaaaaa1111"; echo "Copying config sha256:cccccccccccc"; echo "Writing manifest to image destination"`,
	}.run(t)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	done := returned
	mu.Unlock()
	if !done {
		t.Fatal("the pull returned before the size lookup stopped")
	}
	finished.Wait()
	if got := u.all(); strings.Contains(got, "1.2 GB") {
		t.Errorf("a late size reached the line:\n%s", got)
	}
}

func TestPullWatchEndsOnTheConfig(t *testing.T) {
	var u updates
	w := newPullWatch(u.add)
	w.Write([]byte("Copying blob sha256:1a2b3c4d5e6f\rCopying blob sha256:9a8b7c6d5e4f\n"))
	w.setTotal(40_000_000)
	w.Write([]byte("Copying config sha256:abc\n"))
	got := strings.Split(u.all(), "\n")
	if got[0] != "Downloading the box" || got[len(got)-2] != "Downloading the box · 40 MB" || got[len(got)-1] != "Downloaded, checking the box" {
		t.Errorf("%q", got)
	}
}

// A refused anonymous pull at a terminal shows nothing of what podman said; the log has it.
func TestRefusedPullAtATerminalIsQuiet(t *testing.T) {
	stubSizes(t, 0)
	var log bytes.Buffer
	said, _, _, _ := pullCase{prog: &Progress{Log: &log}}.run(t)
	if strings.Contains(said, "unauthorized") || strings.Contains(said, "Trying to pull") {
		t.Errorf("screen:\n%s", said)
	}
	if !strings.Contains(log.String(), "unauthorized") {
		t.Errorf("log:\n%s", log.String())
	}
}

// A build at a terminal is one moving line; podman's output goes to the setup log as well as the build log.
func TestBuildAtATerminalIsOneMovingLine(t *testing.T) {
	as(t, "linux")
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	fakePodman(t, `if [ "$1" = build ]; then
echo "STEP 1/3: FROM docker.io/library/node:22"
echo "Getting image source signatures noisy-line-1"
echo "STEP 2/3: RUN apt-get update"
echo "debconf: unable to initialize frontend noisy-line-2" >&2
fi`)
	var out, log bytes.Buffer
	var u updates
	if err := BuildImage(WithProgress(context.Background(), &Progress{Log: &log, Update: u.add}), &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("the screen got:\n%s", out.String())
	}
	if !strings.Contains(log.String(), "noisy-line-2") {
		t.Errorf("log:\n%s", log.String())
	}
	if got := u.all(); !strings.Contains(got, "Building the box here: step 2 of 3, installing system packages") || strings.Contains(got, "noisy") {
		t.Errorf("moving line:\n%s", got)
	}
}

// Each way the download fails is told apart, so a message can name the one fix.
func TestNotBuiltAccess(t *testing.T) {
	fail := func(msg string) string { return `echo "` + msg + `" >&2; exit 125` }
	for name, c := range map[string]struct {
		pullCase
		want Access
	}{
		"no gh":             {pullCase{gh: "exit 1"}, AccessNoGH},
		"no scope":          {pullCase{scopes: "repo", pull: fail("Error: denied")}, AccessNoScope},
		"no access":         {pullCase{scopes: "read:packages", pull: fail("Error: reading manifest: manifest unknown")}, AccessNoAccount},
		"scopes not said":   {pullCase{pull: fail("Error: reading manifest: manifest unknown")}, AccessUnclear},
		"no network":        {pullCase{pull: fail("Error: dial tcp: lookup ghcr.io: no such host")}, AccessOther},
		"nothing published": {pullCase{noPin: true}, AccessOther},
	} {
		_, _, _, err := c.pullCase.run(t)
		var no *NotBuilt
		if !errors.As(err, &no) || no.Access() != c.want {
			t.Errorf("%s: %v, want access %d", name, err, c.want)
		}
	}
}

// The manifest is asked for without the gh token first; the token goes only after a refusal.
func TestManifestSizeAsksAnonymouslyFirst(t *testing.T) {
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/token"):
			auths = append(auths, r.Header.Get("Authorization"))
			if r.Header.Get("Authorization") == "" && os.Getenv("PRIVATE") != "" {
				w.WriteHeader(401)
				return
			}
			io.WriteString(w, `{"token":"t"}`)
		default:
			io.WriteString(w, `{"layers":[{"size":600},{"size":400}]}`)
		}
	}))
	defer srv.Close()
	oldBase, oldGH := ghcrBase, ghBin
	t.Cleanup(func() { ghcrBase, ghBin = oldBase, oldGH })
	ghcrBase = srv.URL
	bin := filepath.Join(t.TempDir(), "gh")
	os.WriteFile(bin, []byte("#!/bin/sh\necho tok\n"), 0o700)
	ghBin = bin
	ref := prebuiltRepo + "@" + testDigest
	if n, err := registryTotalSize(context.Background(), ref); err != nil || n != 1000 || len(auths) != 1 || auths[0] != "" {
		t.Fatalf("public: %d %v %q", n, err, auths)
	}
	auths = nil
	t.Setenv("PRIVATE", "1")
	if n, err := registryTotalSize(context.Background(), ref); err != nil || n != 1000 || len(auths) != 2 || auths[0] != "" || auths[1] == "" {
		t.Fatalf("private: %d %v %q", n, err, auths)
	}
}
