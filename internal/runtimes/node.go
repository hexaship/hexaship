package runtimes

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	boxfile "github.com/hexaship/hexaship/build/box"
	"github.com/hexaship/hexaship/internal/core"
)

// Path is where a downloaded Node is seen in a box.
const Path = "/opt/hexaship-node"

// Folder is the folder in Home that holds the downloads.
const Folder = "runtimes"

// pin is one official release: the sha256 of its linux .tar.gz for each processor, from the release's SHASUMS256.txt.
type pin struct {
	version string
	sha     map[string]string // by Go's name for the processor
}

// pins are the newest release of each Node line Hexaship offers, newest first. Only tests change them.
var pins = []pin{
	{"24.24.0", map[string]string{
		"amd64": "dde10a3a9dc4b3a942ecd0aef322dd9ed3ad869eebe7988cfba8101efd6ea937",
		"arm64": "b6f6681e3560e4d61ffbcd6686e25640624276f4b6b28015647bbeee0fb9a5a8"}},
	{"22.24.0", map[string]string{
		"amd64": "041b90ba23e6cdf953295aa9eb437e4eba1e161eb492d52b63c1860ae428a463",
		"arm64": "c43161714546e5d65752727747aa2cec49248b03429bc26d406a8c1b097cee85"}},
	{"20.20.2", map[string]string{
		"amd64": "19e56f0825510207dd904f087fe52faa0a4eb6b2aab5f0ea7a33830d04888b8b",
		"arm64": "47ef73d543ecf6eb19435f6c03a0ac4809b3bf0dd6b26c7c571efc2a6572a74d"}},
}

// Only tests change these.
var (
	baseURL = "https://nodejs.org/dist"
	arch    = runtime.GOARCH // the box's processor is this computer's, on a Mac too: the podman machine is the same kind

	// Far more than a Node release is, packed and unpacked.
	maxDownload int64 = 200 << 20
	maxUnpacked int64 = 1 << 30
)

var boxNodeLine = regexp.MustCompile(`(?m)^ARG NODE_VERSION=([0-9]+\.[0-9]+\.[0-9]+)\s*$`)

// BoxNode is the Node version the box image holds.
func BoxNode() string {
	m := boxNodeLine.FindSubmatch(boxfile.Containerfile)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// Release is a Node to download.
type Release struct{ Version, sha, arch string }

// StopError says a repository asks for a Node version there is no way to give it. It is the whole message for the person.
type StopError struct{ Msg string }

func (e *StopError) Error() string { return e.Msg }

func supported() string {
	var lines []string
	for _, p := range pins {
		major, _, _ := strings.Cut(p.version, ".")
		lines = append(lines, major)
	}
	if len(lines) == 1 {
		return lines[0]
	}
	return strings.Join(lines[:len(lines)-1], ", ") + " or " + lines[len(lines)-1]
}

func stop(w core.NodeWant, why string) error {
	change := w.From
	if change == "package.json engines.node" {
		change = "engines.node in package.json"
	}
	return &StopError{fmt.Sprintf("This repository asks for Node %s (%s), %s the box has %s and Hexaship has no verified download for it. "+
		"Update Hexaship, or change %s to %s.", w.Version, w.From, why, BoxNode(), change, supported())}
}

// A version written out in full.
var inFull = regexp.MustCompile(`^(?:=\s*)?v?[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

// Choose says which download a box needs for w: nil when the box's own Node will do or nothing is asked for, a *StopError
// when nothing Hexaship has will do. A version written out in full that nothing has is met by a newer one of the same major
// line: note then says which runs and why, and is empty otherwise.
func Choose(w core.NodeWant) (rel *Release, note string, err error) {
	if w.Version == "" {
		return nil, "", nil
	}
	want, ok := parse(w.Version)
	if !ok {
		return nil, "", stop(w, "which Hexaship cannot read as a version;")
	}
	have, ok := exact(BoxNode())
	if ok && want.has(have) {
		return nil, "", nil
	}
	if r := newest(want.has); r != nil {
		return r, "", nil
	}
	if inFull.MatchString(w.Version) {
		asked := want[0].lo
		near := func(v version) bool { return v[0] == asked[0] && !v.less(asked) }
		why := func(used string) string {
			return fmt.Sprintf("Node: asked %s, used %s: same major (%s)", w.Version, used, w.From)
		}
		if ok && near(have) {
			return nil, why(BoxNode()), nil
		}
		if r := newest(near); r != nil {
			return r, why(r.Version), nil
		}
	}
	return nil, "", stop(w, "and")
}

// newest is the newest pinned release for this processor that fits, nil when none does.
func newest(fits func(version) bool) *Release {
	for _, p := range pins { // newest first
		if v, ok := exact(p.version); ok && fits(v) && p.sha[arch] != "" {
			return &Release{Version: p.version, sha: p.sha[arch], arch: arch}
		}
	}
	return nil
}

func exact(s string) (version, bool) {
	w, ok := parse(s)
	if !ok {
		return version{}, false
	}
	return w[0].lo, true
}

// name is the release's own name, as its download and folder are called.
func (r *Release) name() string {
	cpu := r.arch
	if cpu == "amd64" {
		cpu = "x64"
	}
	return "node-v" + r.Version + "-linux-" + cpu
}

// Dir is where the release is kept on this computer, whether it is there yet or not.
func (r *Release) Dir() string { return filepath.Join(core.Home(), Folder, r.name()) }

// Have says whether the release is already downloaded. A folder is there only once it was checked and unpacked whole.
func (r *Release) Have() bool {
	fi, err := os.Lstat(r.Dir())
	return err == nil && fi.IsDir()
}

// Fetch downloads the release, unless it is here, and returns its folder. Nothing is unpacked unless the download is the
// pinned one, and nothing is left behind when it is not.
func (r *Release) Fetch(ctx context.Context) (string, error) {
	final := r.Dir()
	if r.Have() {
		return final, nil
	}
	root := filepath.Dir(final)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", errors.New("could not make the folder for downloads")
	}
	tmp, err := os.CreateTemp(root, "download-*")
	if err != nil {
		return "", errors.New("could not write the download")
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v"+r.Version+"/"+r.name()+".tar.gz", nil)
	if err != nil {
		return "", errors.New("could not ask for the download")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("the download failed (%w)", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the download failed (%s)", res.Status)
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(res.Body, maxDownload+1))
	if err != nil {
		return "", fmt.Errorf("the download failed (%w)", err)
	}
	if n > maxDownload || hex.EncodeToString(sum.Sum(nil)) != r.sha {
		return "", errors.New("the download is not the pinned release (its sha256 differs), so it was deleted and not used")
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return "", errors.New("could not read the download")
	}
	work, err := os.MkdirTemp(root, "unpack-*")
	if err != nil {
		return "", errors.New("could not unpack the download")
	}
	defer os.RemoveAll(work)
	if err := unpack(tmp, work, r.name()+"/"); err != nil {
		return "", fmt.Errorf("the download could not be unpacked (%w)", err)
	}
	if err := os.Rename(work, final); err != nil && !r.Have() { // another check may have put it there first
		return "", errors.New("could not keep the download")
	}
	return final, nil
}

// unpack writes the files of a .tar.gz under dir, without the top folder, which every entry must be in. Writes go through
// os.Root and links come last, so nothing can land outside dir.
func unpack(r io.Reader, dir, top string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	type link struct{ name, target string }
	var links []link
	var total int64
	for t := tar.NewReader(gz); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name, ok := strings.CutPrefix(h.Name, top)
		if !ok {
			return errors.New("a file is outside its folder")
		}
		if name = strings.TrimSuffix(name, "/"); name == "" {
			continue
		}
		if !fs.ValidPath(name) {
			return errors.New("a file has a bad name")
		}
		if d := path.Dir(name); d != "." {
			if err := root.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if total += h.Size; total > maxUnpacked {
				return errors.New("it is far bigger than Node")
			}
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fs.FileMode(h.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, t)
			if err := errors.Join(err, f.Close()); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if to := path.Join(path.Dir(name), h.Linkname); path.IsAbs(h.Linkname) || to == ".." || strings.HasPrefix(to, "../") {
				return errors.New("a link points outside its folder")
			}
			links = append(links, link{name, h.Linkname})
		default:
			return errors.New("it holds something that is not a file")
		}
	}
	for _, l := range links {
		if err := root.Symlink(l.target, l.name); err != nil {
			return err
		}
	}
	// Asked once all are made: where one leads can change with a link made after it (x -> b/.. and then b -> .).
	for _, l := range links {
		var at []string
		if d := path.Dir(l.name); d != "." {
			at = strings.Split(d, "/")
		}
		hops := 0
		if _, ok := follow(root, at, l.target, &hops); !ok {
			return errors.New("a link points outside its folder")
		}
	}
	return nil
}

// follow walks target from the folder at, a real one inside root, through every link on the way, and says where it ends up.
// ok is false when the walk steps above root, starts again from /, or goes round too long.
func follow(root *os.Root, at []string, target string, hops *int) (end []string, ok bool) {
	if path.IsAbs(target) {
		return nil, false
	}
	for _, part := range strings.Split(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if len(at) == 0 {
				return nil, false
			}
			at = at[:len(at)-1]
		default:
			next := append(at[:len(at):len(at)], part)
			to, err := root.Readlink(strings.Join(next, "/"))
			if err != nil { // not a link
				at = next
				continue
			}
			if *hops++; *hops > 40 {
				return nil, false
			}
			if at, ok = follow(root, at, to, hops); !ok {
				return nil, false
			}
		}
	}
	return at, true
}

// An agent's box learns the version from a note beside the job's work folder, where no box can write: the folder itself is
// all a box mounts.
func notePath(work string) string { return filepath.Clean(work) + ".node" }

// Note keeps what the job's repository asks for beside its work folder.
func Note(work string, w core.NodeWant) error {
	if w.Version == "" {
		err := os.Remove(notePath(work))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	b, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return os.WriteFile(notePath(work), b, 0o600)
}

// Noted is what Note kept for the work folder; empty when nothing was.
func Noted(work string) (w core.NodeWant) {
	b, err := os.ReadFile(notePath(work))
	if err != nil || json.Unmarshal(b, &w) != nil {
		return core.NodeWant{}
	}
	return w
}
