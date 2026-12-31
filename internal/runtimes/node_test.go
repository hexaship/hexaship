package runtimes

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

func TestChoose(t *testing.T) {
	if BoxNode() != "22.23.3" {
		t.Fatalf("the box's Node is read as %q; update this test with the Containerfile", BoxNode())
	}
	defer func(old string) { arch = old }(arch)
	arch = "amd64"
	ask := func(v string) core.NodeWant { return core.NodeWant{Version: v, From: ".nvmrc"} }
	for _, fine := range []string{"", "22", ">=18", "^22.12", "22.23.3", "*", "lts/jod"} {
		if r, note, err := Choose(ask(fine)); r != nil || note != "" || err != nil {
			t.Errorf("%q should keep the box's Node: %v %v", fine, r, err)
		}
	}
	for want, version := range map[string]string{"24": "24.24.0", "v24.24.0": "24.24.0", ">=23": "24.24.0", "20": "20.20.2", "lts/*": "24.24.0", "22.24.0": "22.24.0"} {
		r, note, err := Choose(ask(want))
		if err != nil || note != "" || r == nil || r.Version != version || r.sha == "" {
			t.Errorf("%q: got %+v %v, want %s", want, r, err, version)
		}
	}
	for _, c := range []struct{ want, message string }{
		{"26", "This repository asks for Node 26 (.nvmrc), and the box has 22.23.3 and Hexaship has no verified download for it. Update Hexaship, or change .nvmrc to 24, 22 or 20."},
		{"banana", "This repository asks for Node banana (.nvmrc), which Hexaship cannot read as a version; the box has 22.23.3 and Hexaship has no verified download for it. Update Hexaship, or change .nvmrc to 24, 22 or 20."},
	} {
		r, _, err := Choose(ask(c.want))
		if r != nil || err == nil || err.Error() != c.message {
			t.Errorf("%q: %v %v", c.want, r, err)
		}
	}
	_, _, err := Choose(core.NodeWant{Version: "18", From: "package.json engines.node"})
	if err == nil || !strings.Contains(err.Error(), "change engines.node in package.json to 24, 22 or 20") {
		t.Errorf("%v", err)
	}
}

// A version written out in full that nothing has is met by a newer one of its major: the box's own first.
func TestChooseForAnExactVersion(t *testing.T) {
	defer func(old string) { arch = old }(arch)
	arch = "amd64"
	for _, c := range []struct{ want, download, note string }{
		{"22.12.0", "", "Node: asked 22.12.0, used 22.23.3: same major (.nvmrc)"},
		{"v22.0.0", "", "Node: asked v22.0.0, used 22.23.3: same major (.nvmrc)"},
		{"20.11.1", "20.20.2", "Node: asked 20.11.1, used 20.20.2: same major (.nvmrc)"},
		{"=24.1.0", "24.24.0", "Node: asked =24.1.0, used 24.24.0: same major (.nvmrc)"},
		{"22.23.4", "22.24.0", "Node: asked 22.23.4, used 22.24.0: same major (.nvmrc)"}, // newer than the box's
	} {
		r, note, err := Choose(core.NodeWant{Version: c.want, From: ".nvmrc"})
		got := ""
		if r != nil {
			got = r.Version
		}
		if err != nil || got != c.download || note != c.note {
			t.Errorf("%s: %q %q %v", c.want, got, note, err)
		}
	}
	// Newer than everything of its major, or a major there is none of.
	for _, none := range []string{"22.24.1", "20.99.0", "24.99.0", "18.20.0", "26.0.0"} {
		if r, note, err := Choose(core.NodeWant{Version: none, From: ".nvmrc"}); r != nil || note != "" || err == nil {
			t.Errorf("%s: %v %q %v", none, r, note, err)
		}
	}
}

// release is a made-up Node download: the file names and links the real one has.
func release(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, h := range entries {
		body := ""
		if h.Typeflag == tar.TypeReg {
			body = "#!/bin/sh\n"
			h.Size = int64(len(body))
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	w.Close()
	gz.Close()
	return b.Bytes()
}

// serve answers every download with body and pins version 99.0.0 to sum, or to body's own sha256 when sum is empty.
func serve(t *testing.T, body []byte, sum string) (asked *[]string) {
	t.Helper()
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	asked = new([]string)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL.Path)
		w.Write(body)
	}))
	oldPins, oldURL, oldArch := pins, baseURL, arch
	t.Cleanup(func() { s.Close(); pins, baseURL, arch = oldPins, oldURL, oldArch })
	if sum == "" {
		h := sha256.Sum256(body)
		sum = hex.EncodeToString(h[:])
	}
	pins, baseURL, arch = []pin{{"99.0.0", map[string]string{"amd64": sum}}}, s.URL, "amd64"
	return asked
}

const top = "node-v99.0.0-linux-x64/"

func TestFetch(t *testing.T) {
	asked := serve(t, release(t,
		tar.Header{Name: top, Typeflag: tar.TypeDir, Mode: 0o755},
		tar.Header{Name: top + "lib/npm-cli.js", Typeflag: tar.TypeReg, Mode: 0o755},
		tar.Header{Name: top + "bin/npm", Typeflag: tar.TypeSymlink, Linkname: "../lib/npm-cli.js"},
	), "")
	r, _, err := Choose(core.NodeWant{Version: "99", From: ".nvmrc"})
	if err != nil || r.Have() {
		t.Fatal(r, err)
	}
	dir, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(core.Home(), "runtimes", "node-v99.0.0-linux-x64") {
		t.Fatal(dir)
	}
	fi, err := os.Stat(filepath.Join(dir, "bin", "npm"))
	if err != nil || fi.Mode()&0o100 == 0 {
		t.Fatal("npm is not there to run:", err)
	}
	if _, err := r.Fetch(context.Background()); err != nil || len(*asked) != 1 || (*asked)[0] != "/v99.0.0/node-v99.0.0-linux-x64.tar.gz" {
		t.Fatal("asked for", *asked, err)
	}
}

func TestFetchRefusesAndKeepsNothing(t *testing.T) {
	good := tar.Header{Name: top + "bin/node", Typeflag: tar.TypeReg, Mode: 0o755}
	for name, c := range map[string]struct {
		entries []tar.Header
		sum     string
		says    string
	}{
		"another sha256":   {[]tar.Header{good}, strings.Repeat("0", 64), "sha256 differs"},
		"a link outside":   {[]tar.Header{good, {Name: top + "bin/x", Typeflag: tar.TypeSymlink, Linkname: "../../x"}}, "", "outside"},
		"an absolute link": {[]tar.Header{{Name: top + "x", Typeflag: tar.TypeSymlink, Linkname: "/etc"}}, "", "outside"},
		"a file outside":   {[]tar.Header{{Name: top + "../x", Typeflag: tar.TypeReg}}, "", "bad name"},
		"another folder":   {[]tar.Header{{Name: "other/x", Typeflag: tar.TypeReg}}, "", "outside"},
		"a hard link":      {[]tar.Header{good, {Name: top + "bin/x", Typeflag: tar.TypeLink, Linkname: top + "bin/node"}}, "", "not a file"},
		// Each target looks harmless on its own; through the link to "." it leads out.
		"a link through a link": {[]tar.Header{
			{Name: top + "b", Typeflag: tar.TypeSymlink, Linkname: "."},
			{Name: top + "x", Typeflag: tar.TypeSymlink, Linkname: "b/.."}}, "", "outside"},
		"a link through a later link": {[]tar.Header{
			{Name: top + "x", Typeflag: tar.TypeSymlink, Linkname: "b/../evil"},
			{Name: top + "b", Typeflag: tar.TypeSymlink, Linkname: "."}}, "", "outside"},
		"a link inside a linked folder": {[]tar.Header{
			{Name: top + "a", Typeflag: tar.TypeSymlink, Linkname: "."},
			{Name: top + "a/x", Typeflag: tar.TypeSymlink, Linkname: "../evil"}}, "", "could not be unpacked"},
		"links in a circle": {[]tar.Header{
			{Name: top + "a", Typeflag: tar.TypeSymlink, Linkname: "b"},
			{Name: top + "b", Typeflag: tar.TypeSymlink, Linkname: "a"}}, "", "outside"},
	} {
		serve(t, release(t, c.entries...), c.sum)
		r, _, err := Choose(core.NodeWant{Version: "99", From: ".nvmrc"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Fetch(context.Background()); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
		if left, _ := os.ReadDir(filepath.Join(core.Home(), "runtimes")); r.Have() || len(left) != 0 {
			t.Errorf("%s: left %v behind", name, left)
		}
	}
}

// Links that stay inside are kept, those that pass through another link included.
func TestFetchKeepsLinksThatStayInside(t *testing.T) {
	serve(t, release(t,
		tar.Header{Name: top + "lib/bin/cli.js", Typeflag: tar.TypeReg, Mode: 0o755},
		tar.Header{Name: top + "bin/npm", Typeflag: tar.TypeSymlink, Linkname: "../lib/bin/cli.js"},
		tar.Header{Name: top + "current", Typeflag: tar.TypeSymlink, Linkname: "lib"},
		tar.Header{Name: top + "bin/other", Typeflag: tar.TypeSymlink, Linkname: "../current/bin/cli.js"},
	), "")
	r, _, err := Choose(core.NodeWant{Version: "99", From: ".nvmrc"})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bin/npm", "bin/other"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
}

func TestFetchHasASizeLimit(t *testing.T) {
	body := release(t, tar.Header{Name: top + "bin/node", Typeflag: tar.TypeReg, Mode: 0o755})
	defer func(d, u int64) { maxDownload, maxUnpacked = d, u }(maxDownload, maxUnpacked)
	for name, c := range map[string]struct {
		download, unpacked int64
		says               string
	}{
		"packed":   {int64(len(body)) - 1, 1 << 30, "not the pinned release"},
		"unpacked": {1 << 20, 3, "far bigger than Node"},
	} {
		serve(t, body, "")
		maxDownload, maxUnpacked = c.download, c.unpacked
		r, _, err := Choose(core.NodeWant{Version: "99", From: ".nvmrc"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Fetch(context.Background()); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
		if left, _ := os.ReadDir(filepath.Join(core.Home(), "runtimes")); r.Have() || len(left) != 0 {
			t.Errorf("%s: left %v behind", name, left)
		}
	}
}

// Two checks that want the same Node at once both get it, and one folder is left.
func TestTwoFetchesAtOnce(t *testing.T) {
	body := release(t, tar.Header{Name: top + "bin/node", Typeflag: tar.TypeReg, Mode: 0o755})
	serve(t, body, "")
	// Neither download is answered until both have asked, so both find nothing there and both unpack.
	var both sync.WaitGroup
	both.Add(2)
	held := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		both.Done()
		both.Wait()
		w.Write(body)
	}))
	defer held.Close()
	baseURL = held.URL // put back by serve's cleanup
	r, _, err := Choose(core.NodeWant{Version: "99", From: ".nvmrc"})
	if err != nil {
		t.Fatal(err)
	}
	var done sync.WaitGroup
	for range 2 {
		done.Go(func() {
			if dir, err := r.Fetch(context.Background()); err != nil || dir != r.Dir() {
				t.Error(dir, err)
			}
		})
	}
	done.Wait()
	left, _ := os.ReadDir(filepath.Join(core.Home(), "runtimes"))
	if _, err := os.Stat(filepath.Join(r.Dir(), "bin", "node")); err != nil || len(left) != 1 {
		t.Fatal(err, left)
	}
}

func TestNote(t *testing.T) {
	work := filepath.Join(t.TempDir(), "job")
	want := core.NodeWant{Version: "24", From: ".nvmrc"}
	if err := Note(work, want); err != nil || Noted(work) != want {
		t.Fatal(Noted(work), err)
	}
	for range 2 {
		if err := Note(work, core.NodeWant{}); err != nil || Noted(work) != (core.NodeWant{}) {
			t.Fatal(Noted(work), err)
		}
	}
}
