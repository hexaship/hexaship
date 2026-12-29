package box

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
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

const token = "gho_secretTOKEN123"

var (
	testDigest = "sha256:" + strings.Repeat("a", 64)
	testRef    = prebuiltRepo + "@" + testDigest
)

type pullCase struct {
	gh     string // the fake gh; empty: signed in
	local  string // RepoDigests of DefaultImage; empty: there is none
	label  string // the recipe DefaultImage is labelled with; empty: none
	cached bool   // the pinned image was downloaded before
	pull   string // what the fake pull with the gh sign-in does; empty: succeeds
	anon   string // what the fake pull without one does; empty: refused, as when the package is not public
	shown  string // RepoDigests of what was pulled; empty: the pinned one
	noPin  bool
	arch   string                     // of what was pulled; empty: this computer's
	scopes string                     // of the gh sign-in, as GitHub names them; empty: GitHub does not say
	allow  func(context.Context) bool // nil: no terminal
	ask    func(context.Context) bool // whether to build; nil: no terminal
	build  bool                       // --build-image
	// rebuilt: a build gives DefaultImage a new ID. tags are then the old image's other names; inUse refuses to remove it.
	rebuilt, inUse bool
	tags           string
	moves          bool      // a tag moves DefaultImage to what was downloaded
	prog           *Progress // at a terminal: podman's output goes to its Log
}

// run calls InstallImage against a fake podman and gh, and returns what the person saw, what podman was asked, and the
// sign-in file the pull was handed. err is InstallImage's own.
func (c pullCase) run(t *testing.T) (said, asked, auth string, err error) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	saved := filepath.Join(dir, "auth-seen")
	if c.pull == "" {
		c.pull = "exit 0"
	}
	if c.anon == "" {
		c.anon = `echo "Trying to pull"; echo "Error: unable to retrieve auth token: unauthorized" >&2; exit 125`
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
"pull --authfile") if grep -q ghcr.io "$3"; then cp "$3" '`+saved+`'; `+c.pull+`; else cp "$3" '`+saved+`-anon'; `+c.anon+`; fi ;;
esac`)

	gh := c.gh
	if gh == "" {
		scopes := ""
		if c.scopes != "" {
			scopes = "echo 'X-Oauth-Scopes: " + c.scopes + "'"
		}
		gh = `case "$1 $2" in
"auth token") echo ` + token + ` ;;
"api --include") echo 'HTTP/2.0 200 OK'; echo 'X-Accepted-Oauth-Scopes: '; ` + scopes + ` ;;
*) exit 1 ;;
esac`
	}
	bin := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+gh+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldGH, oldFor, oldPins := ghBin, pinFor, pins
	t.Cleanup(func() { ghBin, pinFor, pins = oldGH, oldFor, oldPins })
	sum := sha256.Sum256(boxfile.Containerfile)
	ghBin, pinFor, pins = bin, hex.EncodeToString(sum[:]), map[string]string{runtime.GOARCH: testDigest}
	if c.noPin {
		pinFor = strings.Repeat("0", 64) // the Containerfile has changed since the image was published
	}

	var out bytes.Buffer
	ctx := context.Background()
	if c.prog != nil {
		ctx = WithProgress(ctx, c.prog)
	}
	err = InstallImage(ctx, &out, c.allow, c.ask, c.build)
	var no *NotBuilt
	if err != nil && !errors.As(err, &no) {
		t.Fatalf("InstallImage: %v\n%s", err, out.String())
	}
	b, _ := os.ReadFile(log)
	a, _ := os.ReadFile(saved)
	if strings.Contains(out.String(), token) || strings.Contains(string(b), token) {
		t.Fatalf("the token was shown or put on a command line:\n%s\n%s", out.String(), b)
	}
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
	said, asked, auth, err := pullCase{}.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, testRef) || !strings.Contains(asked, "pull --authfile") || !tagged(asked) || built(asked) {
		t.Errorf("want a pull by digest, a tag and no build:\n%s", asked)
	}
	if strings.Contains(said, "Building it here") {
		t.Errorf("said: %s", said)
	}
	if want := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token)); !strings.Contains(auth, want) || !strings.Contains(auth, "ghcr.io") {
		t.Errorf("sign-in file: %s", auth)
	}
}

// A public image comes down with no sign-in: gh is not asked for anything and nothing is offered.
func TestPullWithoutASignIn(t *testing.T) {
	ghLog := filepath.Join(t.TempDir(), "gh-asked")
	c := pullCase{anon: "exit 0", scopes: "repo", gh: `echo "$*" >>'` + ghLog + `'; exit 1`, allow: func(context.Context) bool {
		t.Error("asked for the permission")
		return false
	}}
	said, asked, auth, err := c.run(t)
	if err != nil || strings.Count(asked, "pull ") != 1 || !tagged(asked) || built(asked) || !strings.Contains(asked, testRef) {
		t.Errorf("want one pull by digest and a tag: %v\n%s\n%s", err, said, asked)
	}
	if b, _ := os.ReadFile(ghLog); len(b) != 0 {
		t.Errorf("gh was asked: %s", b)
	}
	if auth != "" || strings.Contains(said, "gh auth") {
		t.Errorf("sign-in %q, said:\n%s", auth, said)
	}
	// The digest is checked as strictly as with a sign-in.
	c.shown = `["` + prebuiltRepo + `@sha256:` + strings.Repeat("b", 64) + `"]`
	_, asked, _, err = c.run(t)
	if err == nil || !strings.Contains(err.Error(), "expected digest") || tagged(asked) {
		t.Errorf("want another digest turned away: %v\n%s", err, asked)
	}
}

// The try without a sign-in hands podman a file with no logins in it, and its refusal is not shown.
func TestRefusalWithoutASignInIsQuiet(t *testing.T) {
	var anon string
	c := pullCase{}
	said, asked, _, err := c.run(t)
	if m, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "auth-seen-anon")); len(m) == 1 {
		b, _ := os.ReadFile(m[0])
		anon = string(b)
	}
	if err != nil || anon != `{"auths":{}}` || strings.Count(asked, "pull ") != 2 || !tagged(asked) {
		t.Errorf("want an empty sign-in file first, then the token: %v %q\n%s", err, anon, asked)
	}
	if strings.Contains(said, "Error") || strings.Contains(said, "Trying to pull") || strings.Contains(said, "unauthorized") {
		t.Errorf("the refusal was shown:\n%s", said)
	}
}

// A failure that is no refusal would be the same with a sign-in: the token is not read, and podman's lines are shown.
func TestNetworkFailureWithoutASignIn(t *testing.T) {
	ghLog := filepath.Join(t.TempDir(), "gh-asked")
	said, asked, _, err := pullCase{anon: `echo "Error: dial tcp: no such host" >&2; exit 125`,
		gh: `echo "$*" >>'` + ghLog + `'; exit 1`}.run(t)
	if err == nil || !strings.Contains(err.Error(), "could not be reached") || strings.Count(asked, "pull ") != 1 {
		t.Errorf("want one pull and the network named: %v\n%s", err, asked)
	}
	if b, _ := os.ReadFile(ghLog); len(b) != 0 || !strings.Contains(said, "dial tcp") {
		t.Errorf("gh asked %q, said:\n%s", b, said)
	}
}

// With nobody signed in, "manifest unknown" means the image is not there: no token is read and nothing is offered.
func TestMissingWithoutASignIn(t *testing.T) {
	ghLog := filepath.Join(t.TempDir(), "gh-asked")
	said, asked, _, err := pullCase{anon: `echo "Error: reading manifest: manifest unknown" >&2; exit 125`, scopes: "repo",
		gh: `echo "$*" >>'` + ghLog + `'; exit 1`, allow: func(context.Context) bool { t.Error("asked for the permission"); return false }}.run(t)
	if err == nil || !strings.Contains(err.Error(), "has no such image") || strings.Contains(err.Error(), "gh sign-in") || strings.Count(asked, "pull ") != 1 {
		t.Errorf("want one pull and the image named missing: %v\n%s", err, asked)
	}
	if b, _ := os.ReadFile(ghLog); len(b) != 0 || !strings.Contains(said, "manifest unknown") {
		t.Errorf("gh asked %q, said:\n%s", b, said)
	}
}

// What was held is shown after a success with no layers to copy.
func TestHeldLinesAreShownOnSuccess(t *testing.T) {
	said, _, _, err := pullCase{anon: `echo "Trying to pull x"`}.run(t)
	if err != nil || !strings.Contains(said, "Trying to pull x\n") {
		t.Errorf("want podman's line: %v\n%s", err, said)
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

// Progress is shown once layers start to arrive.
func TestProgressWithoutASignInIsShown(t *testing.T) {
	said, _, _, err := pullCase{anon: `echo "Trying to pull x"; echo "Copying blob 1"; echo "Writing manifest"`}.run(t)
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
		said, _, _, _ := pullCase{anon: "sleep 0.5; " + end}.run(t)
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
		"not signed in":            {pullCase: pullCase{gh: "exit 1"}, why: "gh is not signed in"},
		"refused, scopes unknown": {pullCase: pullCase{pull: fail("Error: denied: permission_denied: The token provided does not match expected scopes.")},
			why: "refused your gh sign-in"},
		"refused with the scope": {pullCase: pullCase{scopes: "read:packages, repo", pull: fail("Error: denied")}, why: "needs access to the package"},
		"unauthorized":           {pullCase: pullCase{pull: fail("Error: unable to retrieve auth token: unauthorized")}, why: "refused your gh sign-in"},
		"404":                    {pullCase: pullCase{pull: fail("Error: reading manifest: manifest unknown")}, why: "the sign-in may lack the read:packages permission, the package may not be public"},
		"404 with the scope": {pullCase: pullCase{scopes: "read:packages, repo", pull: fail("Error: reading manifest: manifest unknown")},
			why: "ghcr.io does not show the image to your gh sign-in: the image this version names was not published, or the package is not public"},
		// What a test machine saw 26-12: ghcr.io hides a published image from a sign-in without read:packages.
		"404 without the scope": {pullCase: pullCase{scopes: "repo, gist", pull: fail("Error: reading manifest " + testDigest + ": manifest unknown")},
			why: "lacks the read:packages permission"},
		"offline":               {pullCase: pullCase{pull: fail("Error: dial tcp: lookup ghcr.io: no such host")}, why: "could not be reached"},
		"anything else":         {pullCase: pullCase{pull: fail("Error: no space left on device")}, why: "no space left on device"},
		"wrong processor":       {pullCase: pullCase{arch: "riscv64"}, why: "riscv64"},
		"none for this version": {pullCase: pullCase{noPin: true}, why: "none is published", noPull: true},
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

const (
	offerAsk    = "To download the ready-made image instead of building it (about 15 minutes saved), run: gh auth refresh -h github.com -s read:packages"
	offerNoTerm = "Press Ctrl-C now, run `gh auth refresh -h github.com -s read:packages`, then run `hexaship setup` again; otherwise it is built here (about 15 minutes)."
)

func TestOfferWithoutATerminal(t *testing.T) {
	for _, said := range []string{"Error: denied", "Error: reading manifest: manifest unknown"} {
		c := pullCase{scopes: "gist, read:org, repo", pull: `echo "` + said + `" >&2; exit 125`}
		out, asked, _, err := c.run(t)
		var no *NotBuilt
		if !errors.As(err, &no) || !no.NoScope || built(asked) || strings.Contains(out, "Press Ctrl-C") {
			t.Errorf("%s: want to stop for want of the permission: %v\n%s\n%s", said, err, out, asked)
		}
		c.build = true
		out, asked, _, _ = c.run(t)
		if strings.Count(out, offerNoTerm+"\n") != 1 {
			t.Errorf("%s: want the offer:\n%s", said, out)
		}
		if !built(asked) || tagged(asked) || strings.Count(asked, "pull ") != 2 {
			t.Errorf("%s: want one try without a sign-in and one with, a build and no tag:\n%s", said, asked)
		}
	}
	// Nothing to offer: none is published, it is not a refusal, or the sign-in already may.
	for name, c := range map[string]pullCase{
		"none published": {scopes: "repo", noPin: true},
		"offline":        {scopes: "repo", pull: `echo "dial tcp: no such host" >&2; exit 125`},
		"may read":       {scopes: "repo, write:packages", pull: `echo denied >&2; exit 125`},
		"downloaded":     {scopes: "repo"},
	} {
		c.allow = func(context.Context) bool { t.Errorf("%s: asked", name); return false }
		if out, _, _, _ := c.run(t); strings.Contains(out, "gh auth refresh") {
			t.Errorf("%s: want no offer:\n%s", name, out)
		}
	}
}

func TestOfferAtATerminal(t *testing.T) {
	for name, c := range map[string]struct {
		yes, helps bool
		pulls      int // without and with the sign-in
		why        string
		hidden     bool // the signed-in pull says "manifest unknown", as on a test machine 26-12, not "denied"
	}{
		"yes, and the download works":         {yes: true, helps: true, pulls: 4},
		"hidden, yes, and the download works": {yes: true, helps: true, pulls: 4, hidden: true},
		"yes, but still refused":              {yes: true, pulls: 4, why: "Not using the ready-made image: ghcr.io refused"},
		"no":                                  {pulls: 2, why: "Not using the ready-made image: ghcr.io refused"},
	} {
		t.Run(name, func(t *testing.T) {
			allowed, asks := filepath.Join(t.TempDir(), "allowed"), 0
			pull := `echo "Error: denied" >&2; exit 125`
			if c.hidden {
				pull = `echo "Error: reading manifest: manifest unknown" >&2; exit 125`
			}
			if c.helps { // refused until the permission is there
				pull = `[ -f '` + allowed + `' ] || { ` + pull + `; }`
			}
			out, asked, _, _ := pullCase{scopes: "repo", pull: pull, build: true, allow: func(context.Context) bool {
				asks++
				if c.yes {
					os.WriteFile(allowed, nil, 0o600)
				}
				return c.yes
			}}.run(t)
			if asks != 1 || strings.Count(out, offerAsk+"\n") != 1 || strings.Contains(out, "Press Ctrl-C") {
				t.Errorf("want the offer and one question (%d):\n%s", asks, out)
			}
			if got := strings.Count(asked, "pull "); got != c.pulls {
				t.Errorf("%d pulls, want %d:\n%s", got, c.pulls, asked)
			}
			if tagged(asked) != c.helps || built(asked) == c.helps {
				t.Errorf("want the download %v, else a build:\n%s", c.helps, asked)
			}
			if c.why != "" && !strings.Contains(out, c.why) {
				t.Errorf("want %q:\n%s", c.why, out)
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
func TestNoToThePermissionAndToTheBuild(t *testing.T) {
	var questions []string
	no := func(q string) func(context.Context) bool {
		return func(context.Context) bool { questions = append(questions, q); return false }
	}
	_, asked, _, err := pullCase{scopes: "repo", pull: `echo denied >&2; exit 125`, allow: no("allow"), ask: no("build")}.run(t)
	var stop *NotBuilt
	if !errors.As(err, &stop) || !stop.NoScope || !stop.Told || built(asked) || strings.Join(questions, " ") != "allow build" {
		t.Errorf("want both asked and a stop for want of the permission: %v %v\n%s", err, questions, asked)
	}
}

func TestDownloadedImageNeedsNoNetworkAgain(t *testing.T) {
	said, asked, _, _ := pullCase{local: `["` + testRef + `"]`, cached: true, gh: "exit 1"}.run(t)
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
