package box

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	boxfile "github.com/hexaship/hexaship/build/box"
)

var (
	testDigest = "sha256:" + strings.Repeat("a", 64)
	testRef    = prebuiltRepo + "@" + testDigest
)

type pullCase struct {
	local  string // RepoDigests of DefaultImage; empty: there is none
	label  string // the recipe DefaultImage is labelled with; empty: none
	cached bool   // the pinned image was downloaded before
	pull   string // what the fake pull does; empty: succeeds
	shown  string // RepoDigests of what was pulled; empty: the pinned one
	noPin  bool
	arch   string                     // of what was pulled; empty: this computer's
	ask    func(context.Context) bool // whether to build; nil: no terminal
	build  bool                       // --build-image
	// rebuilt: a build gives DefaultImage a new ID. tags are then the old image's other names; inUse refuses to remove it.
	rebuilt, inUse bool
	tags           string
	moves          bool      // a tag moves DefaultImage to what was downloaded
	prog           *Progress // at a terminal: podman's output goes to its Log
}

// run calls InstallImage against a fake podman, and returns what the person saw, what podman was asked, and the
// sign-in file the pull was handed. err is InstallImage's own.
func (c pullCase) run(t *testing.T) (said, asked, auth string, err error) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	saved := filepath.Join(dir, "auth-seen")
	if c.pull == "" {
		c.pull = "exit 0"
	}
	if c.shown == "" {
		c.shown = `["` + testRef + `"]`
	}
	if c.arch == "" {
		c.arch = runtime.GOARCH
	}
	inspectLocal := "exit 125"
	if c.local != "" {
		inspectLocal = "echo 'localid " + runtime.GOARCH + " " + c.local + "'"
	}
	exists := "exit 1"
	if c.cached {
		exists = "exit 0"
	}
	rmi := "exit 0"
	if c.inUse {
		rmi = "exit 2"
	}
	if c.tags == "" {
		c.tags = "[]"
	}
	afterBuild, afterTag := "", ""
	if c.moves {
		inspectLocal = "if [ -f '" + saved + "-tagged' ]; then echo 'pulledid " + runtime.GOARCH + " []'; else " + inspectLocal + "; fi"
		afterTag = "touch '" + saved + "-tagged'"
	}
	if c.rebuilt {
		newID := "echo 'newid " + runtime.GOARCH + " []'"
		inspectLocal = "if [ -f '" + saved + "-built' ]; then " + newID + "; else " + inspectLocal + "; fi"
		afterBuild = "touch '" + saved + "-built'"
	}
	log := fakePodman(t, `case "$1" in
build) `+afterBuild+` ;;
tag) `+afterTag+` ;;
rmi) `+rmi+` ;;
esac
case "$1 $2" in
"image inspect") case "$4" in
  *RepoTags*) echo '`+c.tags+`' ;;
  *Labels*) echo '`+c.label+`' ;;
  *) case "$5" in
  `+DefaultImage+`) `+inspectLocal+` ;;
  *) echo 'pulledid `+c.arch+` `+c.shown+`' ;;
  esac ;;
  esac ;;
"image exists") `+exists+` ;;
"pull --authfile") cp "$3" '`+saved+`'; `+c.pull+` ;;
esac`)

	oldFor, oldPins := pinFor, pins
	t.Cleanup(func() { pinFor, pins = oldFor, oldPins })
	sum := sha256.Sum256(boxfile.Containerfile)
	pinFor, pins = hex.EncodeToString(sum[:]), map[string]string{runtime.GOARCH: testDigest}
	if c.noPin {
		pinFor = strings.Repeat("0", 64) // the Containerfile has changed since the image was published
	}

	var out bytes.Buffer
	ctx := context.Background()
	if c.prog != nil {
		ctx = WithProgress(ctx, c.prog)
	}
	err = InstallImage(ctx, &out, c.ask, c.build)
	var no *NotBuilt
	if err != nil && !errors.As(err, &no) {
		t.Fatalf("InstallImage: %v\n%s", err, out.String())
	}
	b, _ := os.ReadFile(log)
	a, _ := os.ReadFile(saved)
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, _ error) error {
		if d != nil && d.Name() == "auth.json" {
			t.Errorf("the sign-in file was left behind: %s", p)
		}
		return nil
	})
	return out.String(), string(b), string(a), err
}

func built(asked string) bool {
	return strings.Contains(asked, "\nbuild ") || strings.HasPrefix(asked, "build ")
}
func tagged(asked string) bool { return strings.Contains(asked, "tag pulledid "+DefaultImage) }

func TestPullWithMatchingDigest(t *testing.T) {
	c := pullCase{}
	said, asked, auth, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, testRef) || strings.Count(asked, "pull --authfile") != 1 || !tagged(asked) || built(asked) {
		t.Errorf("want one pull by digest, a tag and no build:\n%s", asked)
	}
	if strings.Contains(said, "Building it here") {
		t.Errorf("said: %s", said)
	}
	// The image is public: podman is handed a sign-in file with no logins in it.
	if auth != `{"auths":{}}` {
		t.Errorf("sign-in file: %s", auth)
	}
	c.shown = `["` + prebuiltRepo + `@sha256:` + strings.Repeat("b", 64) + `"]`
	_, asked, _, err = c.run(t)
	if err == nil || !strings.Contains(err.Error(), "expected digest") || tagged(asked) {
		t.Errorf("want another digest turned away: %v\n%s", err, asked)
	}
}

func TestSignOfLifeStartsItsOwnLine(t *testing.T) {
	var out bytes.Buffer
	l := &locked{w: &out}
	l.Write([]byte("Copying blob"))
	l.line("still")
	l.line("still")
	if got := out.String(); got != "Copying blob\nstill\nstill\n" {
		t.Errorf("%q", got)
	}
}

// What podman says is shown.
func TestPodmanLinesAreShown(t *testing.T) {
	said, _, _, err := pullCase{pull: `echo "Trying to pull x"; echo "Copying blob 1"; echo "Writing manifest"`}.run(t)
	if err != nil || !strings.Contains(said, "Trying to pull x\nCopying blob 1\nWriting manifest\n") {
		t.Errorf("want podman's lines: %v\n%s", err, said)
	}
}

// A long pull says it is still going, and says no more once it has ended.
func TestDownloadSaysItIsStillGoing(t *testing.T) {
	old := beatEvery
	t.Cleanup(func() { beatEvery = old })
	beatEvery = 20 * time.Millisecond
	for name, end := range map[string]string{"success": "exit 0", "failure": `echo "no space left on device" >&2; exit 125`} {
		said, _, _, _ := pullCase{pull: "sleep 0.5; " + end}.run(t)
		first, beat := strings.Index(said, "a few GB; on a slow line"), strings.Index(said, "  still downloading, ")
		if first < 0 || beat < first {
			t.Errorf("%s: want the size line, then signs of life:\n%s", name, said)
		}
	}

	var out bytes.Buffer
	l := &locked{w: &out}
	ctx, cancel := context.WithCancel(context.Background())
	stop := heartbeat(ctx, l)
	cancel()
	stop()
	n := out.Len()
	time.Sleep(3 * beatEvery)
	if out.Len() != n {
		t.Errorf("written after stop: %s", out.String())
	}
}

func TestElapsed(t *testing.T) {
	for d, want := range map[time.Duration]string{30 * time.Second: "30 s", 3*time.Minute + time.Millisecond: "3 min", 90 * time.Second: "1 min 30 s"} {
		if got := elapsed(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

// Whatever keeps the ready-made image from being used, nothing is built without a yes or --build-image.
func TestNoBuildUnlessAsked(t *testing.T) {
	fail := func(msg string) string { return `echo "` + msg + `" >&2; exit 125` }
	other := `["` + prebuiltRepo + `@sha256:` + strings.Repeat("b", 64) + `"]`
	for name, c := range map[string]struct {
		pullCase
		why    string
		noPull bool
	}{
		"digest refused by podman": {pullCase: pullCase{pull: fail("Error: manifest does not match provided manifest digest " + testDigest)}, why: "expected digest"},
		"another digest came down": {pullCase: pullCase{shown: other}, why: "expected digest"},
		"refused":                  {pullCase: pullCase{pull: fail("Error: unable to retrieve auth token: unauthorized")}, why: "ghcr.io refused the download"},
		"404":                      {pullCase: pullCase{pull: fail("Error: reading manifest: manifest unknown")}, why: "ghcr.io has no such image"},
		"rate limited":             {pullCase: pullCase{pull: fail("Error: initializing source: toomanyrequests: retry later")}, why: "limiting downloads"},
		"offline":                  {pullCase: pullCase{pull: fail("Error: dial tcp: lookup ghcr.io: no such host")}, why: "could not be reached"},
		"anything else":            {pullCase: pullCase{pull: fail("Error: no space left on device")}, why: "no space left on device"},
		"wrong processor":          {pullCase: pullCase{arch: "riscv64"}, why: "riscv64"},
		"none for this version":    {pullCase: pullCase{noPin: true}, why: "none is published", noPull: true},
	} {
		t.Run(name, func(t *testing.T) {
			for _, by := range []struct {
				how         string
				answer      string // at a terminal; empty: nobody to ask
				flag, build bool
			}{
				{how: "nobody to ask"},
				{how: "no", answer: "n"},
				{how: "yes", answer: "y", build: true},
				{how: "flag", flag: true, build: true},
			} {
				why, noPull := c.why, c.noPull
				c, asks := c.pullCase, 0
				c.build = by.flag
				if by.answer != "" {
					c.ask = func(context.Context) bool { asks++; return by.answer == "y" }
				}
				said, asked, _, err := c.run(t)
				if c.arch != "" && !strings.Contains(asked, "rmi "+testRef) {
					t.Errorf("%s: want the unusable download removed:\n%s", by.how, asked)
				}
				if built(asked) != by.build || tagged(asked) {
					t.Errorf("%s: want a build %v and no tag:\n%s", by.how, by.build, asked)
				}
				if noPull && strings.Contains(asked, "pull ") {
					t.Errorf("%s: want no pull:\n%s", by.how, asked)
				}
				if want := map[string]int{"n": 1, "y": 1}[by.answer]; asks != want {
					t.Errorf("%s: asked %d times", by.how, asks)
				}
				var no *NotBuilt
				if !by.build && (!errors.As(err, &no) || !strings.Contains(err.Error(), why) || !strings.Contains(err.Error(), "nothing was built")) {
					t.Errorf("%s: want to stop saying %q, got %v", by.how, why, err)
				}
				if by.build && err != nil {
					t.Errorf("%s: %v", by.how, err)
				}
				var lines []string
				for _, l := range strings.Split(said, "\n") {
					if strings.HasPrefix(l, "Not using the ready-made image: ") {
						lines = append(lines, l)
					}
				}
				want := 1
				if by.how == "nobody to ask" {
					want = 0 // the error says it
				}
				if len(lines) != want || want == 1 && !strings.Contains(lines[0], why) {
					t.Errorf("%s: want %d lines saying %q, got:\n%s", by.how, want, why, said)
				}
			}
		})
	}
}

func TestImageBuiltHereIsKept(t *testing.T) {
	c := pullCase{local: `["localhost/hexaship-box@` + testDigest + `"]`, label: recipe(), ask: func(context.Context) bool { t.Error("asked"); return true }}
	said, asked, _, err := c.run(t)
	if err != nil || built(asked) || strings.Contains(asked, "pull ") || tagged(asked) || !strings.Contains(said, "Keeping the image") {
		t.Errorf("want it left alone: %v\n%s\n%s", err, said, asked)
	}
	c.build = true
	_, asked, _, _ = c.run(t)
	if !built(asked) || strings.Contains(asked, "pull ") || tagged(asked) {
		t.Errorf("want the cached build alone:\n%s", asked)
	}
}

// An image built here from another Containerfile, or with no record of it, does not count as there.
func TestImageFromAnOlderRecipe(t *testing.T) {
	local := `["localhost/hexaship-box@` + testDigest + `"]`
	for name, label := range map[string]string{"another recipe": strings.Repeat("0", 64), "no label": ""} {
		older := "The box image built here before is from an older recipe.\n"
		if label == "" {
			older = "The box image built here before is from an older recipe, or from before Hexaship recorded it.\n"
		}
		t.Run(name, func(t *testing.T) {
			c := pullCase{local: local, label: label}
			said, asked, _, err := c.run(t)
			if err != nil || strings.Count(said, older) != 1 || !tagged(asked) || built(asked) {
				t.Errorf("want it replaced by the download: %v\n%s\n%s", err, said, asked)
			}
			c.noPin = true
			said, asked, _, err = c.run(t)
			var no *NotBuilt
			if !errors.As(err, &no) || !no.Kept || no.Downloaded || strings.Count(said, older) != 1 || built(asked) {
				t.Errorf("want to stop with no build: %v\n%s\n%s", err, said, asked)
			}
			c.build = true
			if _, asked, _, _ = c.run(t); !built(asked) || !strings.Contains(asked, "--label="+labelRecipe+"="+recipe()) {
				t.Errorf("want a labelled build:\n%s", asked)
			}
		})
	}
}

// At a terminal both questions can follow each other: no to the permission, then no to the build.
func TestDownloadedImageNeedsNoNetworkAgain(t *testing.T) {
	said, asked, _, _ := pullCase{local: `["` + testRef + `"]`, cached: true}.run(t)
	if built(asked) || strings.Contains(asked, "pull ") || !tagged(asked) {
		t.Errorf("want the tag alone:\n%s\n%s", asked, said)
	}
}

func TestOlderDownloadedImageIsReplaced(t *testing.T) {
	old := `["` + prebuiltRepo + `@sha256:` + strings.Repeat("c", 64) + `"]`
	said, asked, _, err := pullCase{local: old, ask: func(context.Context) bool { t.Error("asked"); return true }}.run(t)
	if err != nil || !strings.Contains(asked, "pull ") || !tagged(asked) || built(asked) || !strings.Contains(said, "downloaded before is from an older version") {
		t.Errorf("want the newly pinned image: %v\n%s\n%s", err, said, asked)
	}
	// The download fails: it stays, and nothing is built without a yes.
	_, asked, _, err = pullCase{local: old, pull: "exit 125"}.run(t)
	var no *NotBuilt
	if !errors.As(err, &no) || !no.Kept || !no.Downloaded || built(asked) {
		t.Errorf("want the old download kept: %v\n%s", err, asked)
	}
}

// Setup asks OldImage whether to install again.
func TestOldImage(t *testing.T) {
	ghcr := func(c string) string { return `["` + prebuiltRepo + `@sha256:` + strings.Repeat(c, 64) + `"]` }
	for name, c := range map[string]struct {
		pullCase
		old bool
	}{
		"the pinned download":     {pullCase: pullCase{local: ghcr("a")}},
		"an older download":       {pullCase: pullCase{local: ghcr("c")}, old: true},
		"no pin for this version": {pullCase: pullCase{local: ghcr("c"), noPin: true}},
		"built from this recipe":  {pullCase: pullCase{local: "[]", label: recipe()}},
		"built from another":      {pullCase: pullCase{local: "[]", label: "x"}, old: true},
		"none":                    {},
	} {
		c.run(t) // sets the fakes up
		// run leaves the fake podman and pin in place until the test ends; an install may have changed nothing in them.
		if got := OldImage(context.Background()); got != c.old {
			t.Errorf("%s: old %v", name, got)
		}
	}
}

func TestNoImageKeptWhenThereIsNone(t *testing.T) {
	_, _, _, err := pullCase{noPin: true}.run(t)
	var no *NotBuilt
	if !errors.As(err, &no) || no.Kept {
		t.Errorf("want no image kept: %v", err)
	}
}

func TestBuildRemovesTheImageItReplaces(t *testing.T) {
	const notRemoved, removed = "The older box image was left in place", "Removed the older box image"
	for name, c := range map[string]struct {
		pullCase
		rmi, says bool
	}{
		"replaced":       {pullCase: pullCase{rebuilt: true}, rmi: true},
		"in use":         {pullCase: pullCase{rebuilt: true, inUse: true}, rmi: true, says: true},
		"another name":   {pullCase: pullCase{rebuilt: true, tags: `["localhost/mine:1"]`}, says: true},
		"the same image": {},
	} {
		c.local, c.label, c.build, c.noPin = "[]", "x", true, true
		said, asked, _, err := c.run(t)
		if err != nil || !built(asked) || strings.Contains(asked, "rmi localid") != c.rmi || strings.Contains(said, notRemoved) != c.says ||
			strings.Contains(said, removed) != (c.rmi && !c.says) {
			t.Errorf("%s: %v\n%s\n%s", name, err, said, asked)
		}
	}
}

func TestDownloadRemovesTheImageItReplaces(t *testing.T) {
	const notRemoved, removed = "The older box image was left in place", "Removed the older box image"
	old := `["` + prebuiltRepo + `@sha256:` + strings.Repeat("c", 64) + `"]`
	for name, c := range map[string]struct {
		pullCase
		rmi, says bool
	}{
		"an older download":        {pullCase: pullCase{local: old}, rmi: true},
		"an older build here":      {pullCase: pullCase{local: "[]", label: "x"}, rmi: true},
		"downloaded before":        {pullCase: pullCase{local: old, cached: true}, rmi: true},
		"in use":                   {pullCase: pullCase{local: old, inUse: true}, rmi: true, says: true},
		"another name":             {pullCase: pullCase{local: old, tags: `["localhost/mine:1"]`}, says: true},
		"none before":              {},
		"the download fails":       {pullCase: pullCase{local: old, pull: "exit 125"}},
		"another digest came down": {pullCase: pullCase{local: old, shown: old}},
	} {
		c.moves = c.local != ""
		said, asked, _, _ := c.run(t)
		if strings.Contains(asked, "rmi localid") != c.rmi || strings.Contains(said, notRemoved) != c.says ||
			strings.Contains(said, removed) != (c.rmi && !c.says) {
			t.Errorf("%s:\n%s\n%s", name, said, asked)
		}
	}
}

// What is committed must be a pin the code accepts: none, or digests for a known Containerfile.
func TestCommittedPin(t *testing.T) {
	if len(boxfile.Pins) == 0 {
		return
	}
	if len(boxfile.PinFor) != 64 {
		t.Errorf("PinFor = %q", boxfile.PinFor)
	}
	for arch, d := range boxfile.Pins {
		if !digestRe.MatchString(d) {
			t.Errorf("%s: bad digest %q", arch, d)
		}
	}
}
