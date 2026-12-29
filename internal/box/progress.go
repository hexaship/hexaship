package box

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Progress is how setup at a terminal takes the image download, the local build and the one-time prepare: what podman
// says goes to Log, and the screen gets only what Update is given, one line that says what is happening. Without a
// Progress in the context (no terminal) everything is written to the caller's writer as before.
type Progress struct {
	Log    io.Writer
	Update func(text string)
}

type progressKey struct{}

// WithProgress has InstallImage keep podman's own output out of the writer it is given.
func WithProgress(ctx context.Context, p *Progress) context.Context {
	return context.WithValue(ctx, progressKey{}, p)
}

// ProgressFrom is the Progress in ctx, with a Log and an Update that can always be called; nil when there is none.
func ProgressFrom(ctx context.Context) *Progress {
	p, _ := ctx.Value(progressKey{}).(*Progress)
	if p == nil {
		return nil
	}
	q := *p
	if q.Log == nil {
		q.Log = io.Discard
	}
	if q.Update == nil {
		q.Update = func(string) {}
	}
	return &q
}

// Size is n bytes as "612 MB" or "1.2 GB".
func Size(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%d MB", n/1_000_000)
	}
	return fmt.Sprintf("%d kB", n/1000)
}

var (
	blobRe = regexp.MustCompile(`Copying blob `)
	endRe  = regexp.MustCompile(`^(Copying config|Writing manifest)`)
)

// pullWatch reads podman pull's lines. Through a pipe podman 5.7 prints "Copying blob sha256:..." once per layer when it
// starts, then "Copying config" and "Writing manifest", and never says how far a layer has come, so no fraction is claimed:
// the line says what is happening, with the whole size when the registry's manifest gave it (the time is the caller's), and
// that the download is complete once podman writes the config.
type pullWatch struct {
	update func(string)

	mu      sync.Mutex
	partial []byte
	total   int64
	started int
	ended   bool
}

func newPullWatch(update func(string)) *pullWatch {
	w := &pullWatch{update: update}
	w.say()
	return w
}

// setTotal is called when the manifest has been read.
func (w *pullWatch) setTotal(n int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.total = n
	w.say()
}

func (w *pullWatch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexAny(w.partial, "\r\n")
		if i < 0 {
			if len(w.partial) > 4096 {
				w.partial = nil
			}
			return len(p), nil
		}
		w.take(string(w.partial[:i]))
		w.partial = w.partial[i+1:]
	}
}

func (w *pullWatch) take(line string) {
	switch {
	case blobRe.MatchString(line):
		w.started++
	case endRe.MatchString(line):
		w.ended = true
	default:
		return
	}
	w.say()
}

// say shows the line. The caller holds mu.
func (w *pullWatch) say() {
	switch {
	case w.ended:
		w.update("Downloaded, checking the box")
	case w.total > 0:
		w.update("Downloading the box · " + Size(w.total))
	default:
		w.update("Downloading the box")
	}
}

// layerSizes reads the sizes of the layers of ref from the registry; tests replace it.
var layerSizes = registryTotalSize

// ghcrBase is the registry's address; tests point it at their own.
var ghcrBase = "https://" + prebuiltHost

// statusError is the registry's answer when it was not 200.
type statusError int

func (e statusError) Error() string { return fmt.Sprintf("registry answered %d", int(e)) }

// registryTotalSize asks ghcr.io for the manifest of the pinned image and returns the size of its layers added up. It asks
// without a sign-in first, as the download does: the gh token is sent, to ghcr.io alone, only after a refusal.
func registryTotalSize(ctx context.Context, ref string) (int64, error) {
	n, err := manifestSize(ctx, ref, "")
	var st statusError
	if errors.As(err, &st) && (st == 401 || st == 403 || st == 404) {
		if t := askGH(ctx, "auth", "token", "--hostname", "github.com"); t != "" {
			return manifestSize(ctx, ref, "x-access-token:"+t)
		}
	}
	return n, err
}

func manifestSize(ctx context.Context, ref, basic string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	repoPath := strings.TrimPrefix(prebuiltRepo, prebuiltHost+"/")
	digest := ref[strings.Index(ref, "@")+1:]
	get := func(u, auth, accept string, limit int64) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, statusError(resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, limit))
	}
	auth := ""
	if basic != "" {
		auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(basic))
	}
	b, err := get(ghcrBase+"/token?service="+prebuiltHost+"&scope="+url.QueryEscape("repository:"+repoPath+":pull"), auth, "", 1<<20)
	if err != nil {
		return 0, err
	}
	var tok struct{ Token string }
	if json.Unmarshal(b, &tok) != nil || tok.Token == "" {
		return 0, errors.New("no registry token")
	}
	b, err = get(ghcrBase+"/v2/"+repoPath+"/manifests/"+digest, "Bearer "+tok.Token,
		"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json", 4<<20)
	if err != nil {
		return 0, err
	}
	var m struct {
		Layers []struct{ Size int64 }
	}
	if json.Unmarshal(b, &m) != nil || len(m.Layers) == 0 {
		return 0, errors.New("no layers in the manifest")
	}
	var total int64
	for _, l := range m.Layers {
		total += l.Size
	}
	return total, nil
}
