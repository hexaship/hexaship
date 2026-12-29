package box

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	boxfile "github.com/hexaship/hexaship/build/box"
)

// prebuiltRepo is the package the ready-made box image is published to (scripts/publish-box-image.sh). The package is
// public, so the image downloads with no sign-in; a gh sign-in is only tried if ghcr.io refuses that.
const (
	prebuiltHost = "ghcr.io"
	prebuiltRepo = prebuiltHost + "/hexaship/hexaship-box"
)

// The pin, the gh binary, and how often a running download says it is still going; tests set their own.
var (
	pinFor    = boxfile.PinFor
	pins      = boxfile.Pins
	ghBin     = "gh"
	beatEvery = 30 * time.Second
)

// What a person whose gh sign-in may not read packages is told. At a terminal scopeOffer is followed by the question
// whether to run the command; with nobody to ask, scopeNoTerminal says how to run it in time when a build was asked for,
// and NotBuilt carries it otherwise.
const (
	ScopeCommand = "gh auth refresh -h github.com -s read:packages"
	scopeOffer   = "To download the ready-made image instead of building it (about 15 minutes saved), run: " + ScopeCommand
	// A build that finishes is kept and never replaced by a download, so the command helps only before it does.
	scopeNoTerminal = "Press Ctrl-C now, run `" + ScopeCommand + "`, then run `hexaship setup` again; " +
		"otherwise it is built here (about 15 minutes)."
)

// NotBuilt is why InstallImage stopped with no new image: the ready-made one could not be used, and nobody asked for a build.
type NotBuilt struct {
	Why     error
	NoScope bool // the gh sign-in may not read packages: ScopeCommand may be all it takes
	Told    bool // Why was already said to the person, before they were asked whether to build
	// Kept says an image from before is still there and jobs go on using it; Downloaded that it is a downloaded one.
	Kept, Downloaded bool
}

func (e *NotBuilt) Error() string {
	return fmt.Sprintf("the ready-made image cannot be used (%v), and nothing was built", e.Why)
}

func (e *NotBuilt) Unwrap() error { return e.Why }

// Access says what stood between the person and the ready-made image, for a message that names one fix.
type Access int

const (
	AccessOther     Access = iota // no network, a bad digest, nothing published for this processor: not about the sign-in
	AccessNoGH                    // gh is not signed in, or is not there
	AccessNoScope                 // the sign-in lacks read:packages
	AccessNoAccount               // the sign-in has the permission and still does not see the package
	AccessUnclear                 // ghcr.io refused, and GitHub did not say which of the above
)

// Access classifies why the download did not happen.
func (e *NotBuilt) Access() Access {
	var h hidden
	switch {
	case errors.Is(e.Why, errNoGH):
		return AccessNoGH
	case e.NoScope:
		return AccessNoScope
	case errors.As(e.Why, &h) && h.scope == scopeHeld:
		return AccessNoAccount
	case errors.As(e.Why, &h), errors.Is(e.Why, errRefused), errors.Is(e.Why, errMissing):
		return AccessUnclear
	}
	return AccessOther
}

// Reason is why the ready-made image could not be used, in a sentence with no full stop.
func (e *NotBuilt) Reason() string { return strings.TrimSuffix(e.Why.Error(), ".") }

// What ghcr.io answers to a person it will not give the image to.
var (
	errRefused = errors.New("ghcr.io refused your gh sign-in: it needs access to the package and the read:packages permission")
	// ghcr.io answers "manifest unknown" both when the image is not there and when the sign-in may not read the package
	// (seen 25-12 with a signed-in account that has no access, 26-12 with a sign-in without read:packages). On its own it
	// cannot say which; after an anonymous refusal hiddenFromSignIn says which it is.
	errMissing = errors.New("ghcr.io has no such image, or your gh sign-in may not read that package")
)

// hidden is errMissing with words that say which of its meanings applies. scope is what GitHub said of the sign-in's
// permission to read packages, so download does not ask again and get another answer.
type hidden struct {
	msg   string
	scope scopeAnswer
}

func (e hidden) Error() string        { return e.msg }
func (e hidden) Is(target error) bool { return target == errMissing }

// hiddenFromSignIn says why ghcr.io answered "manifest unknown" to a signed-in download after refusing an anonymous one.
// Without the read:packages permission that answer is all a sign-in ever gets, even for
// a published image (checked 26-12 against the pinned digest), so the missing permission is named; with it, the package is
// not public or this version names an image that was never published. When GitHub does not say, any of these is possible.
func hiddenFromSignIn(ctx context.Context) error {
	switch scope := packageScope(ctx); scope {
	case scopeLacking:
		return hidden{"ghcr.io hides the image from your gh sign-in because the sign-in lacks the " +
			"read:packages permission (ghcr.io then says \"manifest unknown\", even for a public package); the image may also not be published or not public", scope}
	case scopeHeld:
		return hidden{"ghcr.io does not show the image to your gh sign-in: the image this version names was not published, " +
			"or the package is not public", scope}
	default:
		return hidden{"ghcr.io does not show the image to your gh sign-in: the sign-in may lack the read:packages permission, " +
			"the package may not be public, or the image this version names was not published", scope}
	}
}

var errNoGH = errors.New("gh is not signed in to GitHub, or did not answer")

var digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// InstallImage makes DefaultImage available: the ready-made one when it can be downloaded and is the one this version of
// Hexaship names by digest. It never builds one here unless asked to: build says it was asked for up front, or askBuild
// asks the person once the download has failed, after one line that says why. Else it returns a *NotBuilt. An image built
// here before from this version's Containerfile is kept as it is, and built again only when build says so. An older one,
// built or downloaded, is replaced; when that does not happen it stays, and NotBuilt says so.
//
// allow asks the person at the terminal whether gh may add the permission to read packages, adds it and says whether it
// did; the download is then tried once more. allow and askBuild are nil when there is nobody to ask.
func InstallImage(ctx context.Context, out io.Writer, allow, askBuild func(context.Context) bool, build bool) error {
	if err := startStopped(ctx, out); err != nil {
		return err
	}
	// An image built here from this recipe stays: a download does not replace it.
	was := localImage(ctx)
	switch {
	case was.old && was.pulled:
		fmt.Fprintln(out, "The box image downloaded before is from an older version of Hexaship.")
	case was.old && was.unrecorded:
		fmt.Fprintln(out, "The box image built here before is from an older recipe, or from before Hexaship recorded it.")
	case was.old:
		fmt.Fprintln(out, "The box image built here before is from an older recipe.")
	case was.have && !was.pulled:
		if !build {
			fmt.Fprintln(out, "Keeping the image built here before. To build it again: hexaship doctor --install --build-image")
			return nil
		}
		return BuildImage(ctx, out)
	}
	why, noScope := download(ctx, out, allow, build)
	if why == nil || ctx.Err() != nil {
		return ctx.Err()
	}
	if build {
		fmt.Fprintf(out, "Not using the ready-made image: %v. Building it here instead.\n", why)
		return BuildImage(ctx, out)
	}
	told := askBuild != nil
	if told {
		fmt.Fprintf(out, "Not using the ready-made image: %v.\n", why)
		yes := askBuild(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if yes {
			return BuildImage(ctx, out)
		}
	}
	return &NotBuilt{Why: why, NoScope: noScope, Told: told, Kept: was.have, Downloaded: was.pulled}
}

// download gets the ready-made image. When it did not, it gives why, and whether the gh sign-in's missing permission to
// read packages may be the reason.
func download(ctx context.Context, out io.Writer, allow func(context.Context) bool, build bool) (why error, noScope bool) {
	why = pullImage(ctx, out)
	if why == nil || ctx.Err() != nil {
		return why, false
	}
	scope := scopeUnknown
	var h hidden
	if errors.As(why, &h) {
		scope = h.scope
	} else if errors.Is(why, errRefused) || errors.Is(why, errMissing) {
		scope = packageScope(ctx)
	}
	if (errors.Is(why, errRefused) || errors.Is(why, errMissing)) && scope == scopeLacking {
		if allow == nil {
			if build {
				fmt.Fprintln(out, scopeNoTerminal)
			}
			return why, true
		}
		fmt.Fprintln(out, scopeOffer)
		if !allow(ctx) {
			return why, true
		}
		why = pullImage(ctx, out)
	}
	return why, false
}

// recipe is the sha256 of the Containerfile this version builds: what boxfile.PinFor is compared with, and what an image
// built here is labelled with.
func recipe() string {
	sum := sha256.Sum256(boxfile.Containerfile)
	return hex.EncodeToString(sum[:])
}

// labelRecipe is the label of an image built here that says which Containerfile it was built from.
const labelRecipe = "hexaship.recipe"

// imageState is what is known about DefaultImage on this computer.
type imageState struct {
	have, pulled bool // it is there; it is one that was downloaded
	// old: built here from another Containerfile than this version's, or downloaded and not the one pinned for this
	// processor. unrecorded: built here with no label to say from which.
	old, unrecorded bool
}

func localImage(ctx context.Context) imageState {
	_, digests, _, err := inspectImage(ctx, DefaultImage)
	if err != nil {
		return imageState{}
	}
	if slices.ContainsFunc(digests, func(d string) bool { return strings.HasPrefix(d, prebuiltRepo+"@") }) {
		digest, pinned := pin()
		return imageState{have: true, pulled: true, old: pinned && !slices.Contains(digests, prebuiltRepo+"@"+digest)}
	}
	label := ""
	if c, err := podmanCmd(ctx, "image", "inspect", "--format", `{{index .Labels "`+labelRecipe+`"}}`, DefaultImage); err == nil {
		if b, err := c.Output(); err == nil {
			label = strings.TrimSpace(string(b))
		}
	}
	return imageState{have: true, old: label != recipe(), unrecorded: label == ""}
}

// pin is the digest of the ready-made image for this version and this processor, and whether there is one.
func pin() (digest string, ok bool) {
	digest = pins[runtime.GOARCH]
	return digest, pinFor == recipe() && digestRe.MatchString(digest)
}

// OldImage reports whether DefaultImage is an older one that InstallImage would replace.
func OldImage(ctx context.Context) bool { return localImage(ctx).old }

func inspectImage(ctx context.Context, image string) (id string, repoDigests []string, arch string, err error) {
	c, err := podmanCmd(ctx, "image", "inspect", "--format", "{{.Id}} {{.Architecture}} {{json .RepoDigests}}", image)
	if err != nil {
		return "", nil, "", err
	}
	out, err := c.Output() // stdout alone: a warning on stderr must not be read as part of the answer
	if err != nil {
		return "", nil, "", err
	}
	f := strings.SplitN(strings.TrimSpace(string(out)), " ", 3)
	if len(f) != 3 || f[0] == "" {
		return "", nil, "", errors.New("podman did not describe the image")
	}
	if err := json.Unmarshal([]byte(f[2]), &repoDigests); err != nil {
		return "", nil, "", errors.New("podman did not describe the image")
	}
	return f[0], repoDigests, f[1], nil
}

// pullImage downloads the pinned image and tags it DefaultImage. The error says, in words for the person, why it did not.
// Nothing is tagged, so nothing can run, unless podman shows the image under exactly the pinned digest.
func pullImage(ctx context.Context, out io.Writer) error {
	digest, ok := pin()
	if !ok {
		return fmt.Errorf("none is published for this version of Hexaship on %s", runtime.GOARCH)
	}
	ref := prebuiltRepo + "@" + digest
	before, _, _, _ := inspectImage(ctx, DefaultImage)
	if _, err := podman(ctx, "image", "exists", ref); err != nil { // else downloaded before: no network needed
		fmt.Fprintln(out, "Downloading the ready-made image, a few GB; on a slow line this takes 20 minutes or more")
		if err := pullEitherWay(ctx, out, ref); err != nil {
			return err
		}
	}
	id, digests, arch, err := inspectImage(ctx, ref)
	if err != nil {
		return errors.New("podman could not show what was downloaded")
	}
	if !slices.Contains(digests, ref) {
		return errors.New("what was downloaded does not have the expected digest, so it is not used")
	}
	if arch != runtime.GOARCH {
		podman(ctx, "rmi", ref) // of no use here; left behind it would be taken for downloaded
		return fmt.Errorf("it is made for %s and this computer is %s", arch, runtime.GOARCH)
	}
	if o, err := podman(ctx, "tag", id, DefaultImage); err != nil {
		return fmt.Errorf("podman could not name it (%s)", firstLine(o))
	}
	removeReplaced(ctx, out, before)
	return nil
}

// pullEitherWay downloads ref, saying every so often that it is still at it: podman, with no terminal, is silent for as
// long as the layers take.
func pullEitherWay(ctx context.Context, out io.Writer, ref string) error {
	l := &locked{w: out} // podman's lines and ours come from different goroutines
	if p := ProgressFrom(ctx); p != nil {
		// At a terminal podman's lines go to the log, and the screen has one line with the figure so far.
		w := newPullWatch(p.Update)
		ctx = context.WithValue(ctx, watchKey{}, w)
		// The size lookup stops when the pull ends, and reads layerSizes once here, not after this returns.
		fetch := layerSizes
		sizeCtx, stopSizes := context.WithCancel(ctx)
		done := make(chan struct{})
		defer func() { stopSizes(); <-done }() // a late size cannot change the line after the pull, e.g. into a build's
		go func() {
			defer close(done)
			if n, err := fetch(sizeCtx, ref); err == nil && n > 0 && sizeCtx.Err() == nil {
				w.setTotal(n)
			}
		}()
	} else {
		defer heartbeat(ctx, l)()
	}
	// Without a sign-in first: a public image needs none, so gh is not asked for a token. Only a refusal leads to the
	// token; any other failure, such as no network, would be the same with it.
	err := pullAnonymous(ctx, l, ref)
	switch {
	case errors.Is(err, errRefused):
		err = pullSignedIn(ctx, l, ref)
		if errors.Is(err, errMissing) {
			return hiddenFromSignIn(ctx)
		}
		return err
	case errors.Is(err, errMissing): // nobody signed in, so no permission of theirs is in question
		return errors.New("ghcr.io has no such image")
	}
	return err
}

type watchKey struct{}

// heartbeat writes how long the download has run every beatEvery, until stop is called or ctx ends. Nothing more is
// written once stop has returned.
func heartbeat(ctx context.Context, out *locked) (stop func()) {
	quit, gone := make(chan struct{}), make(chan struct{})
	start, t := time.Now(), time.NewTicker(beatEvery)
	go func() {
		defer close(gone)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				out.line("  still downloading, " + elapsed(time.Since(start)))
			}
		}
	}()
	return func() { close(quit); <-gone }
}

// elapsed is d to the nearest second, as "30 s", "3 min" or "3 min 30 s".
func elapsed(d time.Duration) string {
	n := int(d.Round(time.Second) / time.Second)
	switch {
	case n < 60:
		return fmt.Sprintf("%d s", n)
	case n%60 == 0:
		return fmt.Sprintf("%d min", n/60)
	}
	return fmt.Sprintf("%d min %d s", n/60, n%60)
}

// locked lets one write at a time through to w.
type locked struct {
	mu  sync.Mutex
	w   io.Writer
	mid bool // the last write did not end a line
}

func (l *locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(p) > 0 {
		l.mid = p[len(p)-1] != '\n'
	}
	return l.w.Write(p)
}

// line writes s on a line of its own.
func (l *locked) line(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.mid {
		s = "\n" + s
	}
	l.mid = false
	io.WriteString(l.w, s+"\n")
}

// pullAnonymous downloads ref with no sign-in. The sign-in file it hands podman is empty, so a login podman or docker
// already keeps is not used. What podman says is held back until layers start to arrive or the pull ends, and dropped on
// a refusal, which is not yet the person's concern.
func pullAnonymous(ctx context.Context, out io.Writer, ref string) error {
	auth, done, err := authFile(map[string]any{})
	if err != nil {
		return err
	}
	defer done()
	w := &held{out: out}
	err = pullWith(ctx, w, auth, ref)
	if !errors.Is(err, errRefused) {
		w.release()
	}
	return err
}

// pullSignedIn downloads ref with the person's gh sign-in.
func pullSignedIn(ctx context.Context, out io.Writer, ref string) error {
	auth, done, err := registryAuth(ctx)
	if err != nil {
		return err
	}
	defer done()
	return pullWith(ctx, out, auth, ref)
}

// pullWith runs one podman pull with the sign-ins in the file auth, showing what podman says on out.
func pullWith(ctx context.Context, out io.Writer, auth, ref string) error {
	c, err := podmanCmd(ctx, "pull", "--authfile", auth, ref)
	if err != nil {
		return err
	}
	var said tail
	w := io.MultiWriter(out, &said) // one writer for both, so podman's lines are not written over each other
	if p := ProgressFrom(ctx); p != nil {
		w = io.MultiWriter(p.Log, &said)
		if pw, ok := ctx.Value(watchKey{}).(*pullWatch); ok {
			w = io.MultiWriter(p.Log, &said, pw)
		}
	}
	c.Stdout, c.Stderr = w, w
	if err := c.Run(); err != nil {
		return pullError(said.String(), err)
	}
	return nil
}

// held keeps what is written to it until podman starts copying layers, and passes everything through from then on.
type held struct {
	out  io.Writer
	b    bytes.Buffer
	open bool
}

func (h *held) Write(p []byte) (int, error) {
	if h.open {
		return h.out.Write(p)
	}
	h.b.Write(p)
	if bytes.Contains(h.b.Bytes(), []byte("Copying ")) {
		h.release()
	}
	return len(p), nil
}

func (h *held) release() {
	h.open = true
	h.out.Write(h.b.Bytes())
	h.b.Reset()
}

// askGH runs gh and returns what it printed, or nothing when it failed or did not answer in time.
func askGH(ctx context.Context, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, ghBin, args...)
	c.WaitDelay = time.Second
	b, err := c.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// scopeAnswer is what GitHub says of the gh sign-in's permission to read packages.
type scopeAnswer int

const (
	scopeUnknown scopeAnswer = iota // gh failed, or GitHub names no scopes (as for a fine-grained token)
	scopeLacking
	scopeHeld
)

// packageScope asks GitHub whether the gh sign-in may read packages.
func packageScope(ctx context.Context) scopeAnswer {
	for _, line := range strings.Split(askGH(ctx, "api", "--include", "--hostname", "github.com", "rate_limit"), "\n") {
		if name, scopes, ok := strings.Cut(line, ":"); ok && strings.EqualFold(name, "X-Oauth-Scopes") {
			if strings.Contains(scopes, "read:packages") || strings.Contains(scopes, "write:packages") {
				return scopeHeld
			}
			return scopeLacking
		}
	}
	return scopeUnknown
}

// registryAuth writes the person's gh sign-in to a private file for this one download, so the token is never on a command
// line, on screen or in podman's own login file. done removes it.
func registryAuth(ctx context.Context) (file string, done func(), err error) {
	token := askGH(ctx, "auth", "token", "--hostname", "github.com")
	if token == "" {
		return "", nil, errNoGH
	}
	return authFile(map[string]any{
		prebuiltHost: map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))},
	})
}

// authFile writes a sign-in file for podman that holds auths, in a private directory of its own. done removes it.
func authFile(auths map[string]any) (file string, done func(), err error) {
	dir, err := os.MkdirTemp("", Owned(authPrefix)+"*") // 0700; Sweep removes it if this process is killed
	if err != nil {
		return "", nil, err
	}
	done = func() { os.RemoveAll(dir) }
	b, err := json.Marshal(map[string]any{"auths": auths})
	file = filepath.Join(dir, "auth.json")
	if err == nil {
		err = os.WriteFile(file, b, 0o600)
	}
	if err != nil {
		done()
		return "", nil, err
	}
	return file, done, nil
}

// pullError puts what podman said about a failed download in plain words.
func pullError(said string, err error) error {
	s := strings.ToLower(said)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(s, w) })
	}
	switch {
	// Refusals first: ghcr.io words a missing permission as a token that "does not match expected scopes".
	case has("unauthorized", "denied", "403 forbidden", "authentication required", "invalid username/password"):
		return errRefused
	case has("digest") && has("does not match", "mismatch"):
		return errors.New("what was downloaded does not have the expected digest, so it is not used")
	case has("manifest unknown", "name unknown", "404 not found", "status code 404"):
		return errMissing
	case has("no such host", "dial tcp", "i/o timeout", "connection refused", "connection reset", "network is unreachable", "tls handshake"):
		return errors.New("ghcr.io could not be reached")
	}
	lines := strings.Split(strings.TrimSpace(said), "\n")
	if last := lines[len(lines)-1]; last != "" {
		return fmt.Errorf("the download failed (%s)", last)
	}
	return fmt.Errorf("the download failed (%v)", err)
}

// tail keeps the end of what was written to it.
type tail struct{ b bytes.Buffer }

func (t *tail) Write(p []byte) (int, error) {
	t.b.Write(p)
	if n := t.b.Len(); n > 8192 {
		t.b.Next(n - 4096)
	}
	return len(p), nil
}

func (t *tail) String() string { return t.b.String() }
