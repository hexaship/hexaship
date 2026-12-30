package work

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportBaseIsRawAndLeavesTheRepoAlone(t *testing.T) {
	repo, _, home := setup(t)
	marker := filepath.Join(t.TempDir(), "ran")
	run(t, repo, "config", "filter.evil.smudge", "touch "+marker)
	run(t, repo, "config", "filter.evil.clean", "cat")
	write(t, filepath.Join(repo, ".gitattributes"), "* filter=evil\nv.txt export-subst\n")
	write(t, filepath.Join(repo, "v.txt"), "$Format:%H$\n")
	write(t, filepath.Join(repo, ".gitignore"), ".env\n")
	run(t, repo, "-c", "core.hooksPath=/dev/null", "add", "-A")
	run(t, repo, "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "more")
	run(t, repo, "push", "-q", "origin", "HEAD:main")
	write(t, filepath.Join(repo, ".env"), "SECRET=1\n")
	write(t, filepath.Join(repo, "untracked.txt"), "u\n")
	write(t, filepath.Join(repo, "a.txt"), "changed\n")
	os.Remove(marker)
	refs := run(t, repo, "for-each-ref")
	want := run(t, repo, "rev-parse", "HEAD")
	dir := filepath.Join(home, "work", "plan-x")
	sha, err := Export(context.Background(), repo, "main", dir)
	if err != nil || sha != want {
		t.Fatalf("%q %v", sha, err)
	}
	for _, n := range []string{".env", "untracked.txt", ".git"} {
		if exists(filepath.Join(dir, n)) {
			t.Errorf("%s was exported", n)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\n" {
		t.Errorf("a.txt=%q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "v.txt")); string(b) != "$Format:%H$\n" {
		t.Errorf("v.txt=%q", b)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", fi.Mode())
	}
	if exists(marker) {
		t.Error("a filter ran")
	}
	if got := run(t, repo, "for-each-ref"); got != refs {
		t.Errorf("refs changed:\n%s\n%s", refs, got)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(b) != "changed\n" {
		t.Error("the person's file changed")
	}
	// Only a new folder inside Home/work.
	for _, bad := range []string{dir, filepath.Join(t.TempDir(), "x"), filepath.Join(home, "work"), filepath.Join(home, "x")} {
		if _, err := Export(context.Background(), repo, "main", bad); err == nil {
			t.Errorf("exported into %s", bad)
		}
	}
	if _, err := ExportHead(context.Background(), repo, filepath.Join(os.TempDir(), "hx-nope")); err == nil {
		t.Error("exported HEAD outside Home/work")
	}
}

func TestExportHeadHidesIgnoredAndUntrackedFiles(t *testing.T) {
	repo, _, home := setup(t)
	write(t, filepath.Join(repo, ".gitignore"), ".env\n")
	run(t, repo, "add", "-A")
	run(t, repo, "commit", "-q", "-m", "ignore")
	write(t, filepath.Join(repo, ".env"), "SECRET=1\n")
	write(t, filepath.Join(repo, "untracked.txt"), "u\n")
	write(t, filepath.Join(repo, "a.txt"), "changed\n")
	dir := filepath.Join(home, "work", "p")
	sha, err := ExportHead(context.Background(), repo, dir)
	if err != nil || sha != run(t, repo, "rev-parse", "HEAD") {
		t.Fatalf("%q %v", sha, err)
	}
	if exists(filepath.Join(dir, ".env")) || exists(filepath.Join(dir, "untracked.txt")) || exists(filepath.Join(dir, ".git")) {
		t.Fatal("a hidden file was exported")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\n" {
		t.Fatalf("a.txt=%q", b)
	}
}

func TestExportFromALinkedWorktree(t *testing.T) {
	repo, _, home := setup(t)
	wt := filepath.Join(t.TempDir(), "wt")
	run(t, repo, "worktree", "add", "-q", "-b", "side", wt)
	write(t, filepath.Join(wt, "side.txt"), "s\n")
	run(t, wt, "add", "-A")
	run(t, wt, "commit", "-q", "-m", "side")
	write(t, filepath.Join(wt, ".env"), "SECRET=1\n")
	dir := filepath.Join(home, "work", "base")
	if _, err := Export(context.Background(), wt, "main", dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\n" || exists(filepath.Join(dir, "side.txt")) {
		t.Fatal("not the base branch")
	}
	dir2 := filepath.Join(home, "work", "head")
	sha, err := ExportHead(context.Background(), wt, dir2)
	if err != nil || sha != run(t, wt, "rev-parse", "HEAD") || !exists(filepath.Join(dir2, "side.txt")) || exists(filepath.Join(dir2, ".env")) {
		t.Fatalf("%q %v", sha, err)
	}
}

type ent struct{ mode, name, blob string }

func blobIn(t *testing.T, bare, content string) string {
	t.Helper()
	c := exec.Command("git", "--git-dir="+bare, "hash-object", "-w", "--stdin")
	c.Stdin = strings.NewReader(content)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func subtreeIn(t *testing.T, bare string, es ...ent) string {
	t.Helper()
	var b bytes.Buffer
	for _, e := range es {
		raw, err := hex.DecodeString(e.blob)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s %s\x00", e.mode, e.name)
		b.Write(raw)
	}
	c := exec.Command("git", "--git-dir="+bare, "hash-object", "-w", "-t", "tree", "--literally", "--stdin")
	c.Stdin = &b
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitOf makes a commit in bare whose root tree has the entries; build blobs and subtrees first with blobIn and subtreeIn.
func commitOf(t *testing.T, bare string, es ...ent) string {
	t.Helper()
	root := subtreeIn(t, bare, es...)
	c := exec.Command("git", "--git-dir="+bare, "hash-object", "-w", "-t", "commit", "--literally", "--stdin")
	c.Stdin = strings.NewReader("tree " + root + "\nauthor t <t@t> 1 +0000\ncommitter t <t@t> 1 +0000\n\nx\n")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func newBare(t *testing.T) string {
	bare := filepath.Join(t.TempDir(), "r.git")
	run(t, filepath.Dir(bare), "init", "-q", "--bare", bare)
	return bare
}

func TestExportRefusesATreeThatWritesOutside(t *testing.T) {
	outside := t.TempDir()
	cases := map[string]func(bare string) []ent{
		"symlink a and folder a": func(bare string) []ent {
			sub := subtreeIn(t, bare, ent{"100644", "evil", blobIn(t, bare, "pwned\n")})
			return []ent{{"120000", "a", blobIn(t, bare, outside)}, {"40000", "a", sub}}
		},
		"folder a and symlink a": func(bare string) []ent {
			sub := subtreeIn(t, bare, ent{"100644", "evil", blobIn(t, bare, "pwned\n")})
			return []ent{{"40000", "a", sub}, {"120000", "a", blobIn(t, bare, outside)}}
		},
		"same file twice": func(bare string) []ent {
			b := blobIn(t, bare, "x")
			return []ent{{"100644", "f", b}, {"100644", "f", b}}
		},
		"absolute link":     func(bare string) []ent { return []ent{{"120000", "l", blobIn(t, bare, outside)}} },
		"link climbing out": func(bare string) []ent { return []ent{{"120000", "l", blobIn(t, bare, "../x")}} },
		"deeper link climbing": func(bare string) []ent {
			sub := subtreeIn(t, bare, ent{"120000", "l", blobIn(t, bare, "../../x")})
			return []ent{{"40000", "d", sub}}
		},
		"link through a link": func(bare string) []ent { return []ent{{"120000", "l", blobIn(t, bare, "d/../..")}} },
		"git folder": func(bare string) []ent {
			sub := subtreeIn(t, bare, ent{"100644", "config", blobIn(t, bare, "x")})
			return []ent{{"40000", ".git", sub}}
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			bare := newBare(t)
			commit := commitOf(t, bare, mk(bare)...)
			dir := filepath.Join(t.TempDir(), "out")
			err := ExportCommit(context.Background(), bare, commit, dir)
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), "git ") || strings.Contains(err.Error(), "exit status") {
				t.Fatalf("refused for the wrong reason: %v", err)
			}
			if exists(filepath.Join(outside, "evil")) {
				t.Fatal("wrote outside the folder")
			}
		})
	}
}

// These trees only clash on a disk that ignores case, so the answer of the probe is forced.
func TestExportRefusesCaseTwinsOnACaseInsensitiveDisk(t *testing.T) {
	old := foldsCase
	foldsCase = func(string) (bool, error) { return true, nil }
	defer func() { foldsCase = old }()
	cases := map[string]struct {
		mk   func(bare string) []ent
		want []string // paths the message must name
	}{
		"names equal in case": {func(bare string) []ent {
			b := blobIn(t, bare, "x")
			return []ent{{"100644", "F", b}, {"100644", "f", b}}
		}, []string{`"F"`, `"f"`}},
		"folders equal in case": {func(bare string) []ent {
			sub := subtreeIn(t, bare, ent{"100644", "x", blobIn(t, bare, "x")})
			return []ent{{"40000", "D", sub}, {"40000", "d", sub}}
		}, []string{`"D/x"`, `"d/x"`}},
		"file below a file's case twin": {func(bare string) []ent {
			b := blobIn(t, bare, "x")
			sub := subtreeIn(t, bare, ent{"100644", "x", b})
			return []ent{{"100644", "DOCS", b}, {"40000", "docs", sub}}
		}, []string{`"DOCS"`, `"docs"`}},
		"folder first, then the file": {func(bare string) []ent {
			b := blobIn(t, bare, "x")
			sub := subtreeIn(t, bare, ent{"100644", "x", b})
			return []ent{{"40000", "a", sub}, {"100644", "A", b}}
		}, []string{`"A"`, `"a"`}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			bare := newBare(t)
			commit := commitOf(t, bare, c.mk(bare)...)
			err := ExportCommit(context.Background(), bare, commit, filepath.Join(t.TempDir(), "out"))
			if err == nil {
				t.Fatal("accepted")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%q does not name %s", err, w)
				}
			}
			if !strings.Contains(err.Error(), "differ only in case") {
				t.Errorf("%q", err)
			}
		})
	}
}

// On a disk that tells case apart a file DOCS and a folder docs sit side by side, as they do in a real repo.
func TestExportKeepsCaseTwinsOnACaseSensitiveDisk(t *testing.T) {
	if folds, err := probeFoldsCase(t.TempDir()); err != nil {
		t.Fatal(err)
	} else if folds {
		t.Skip("the temp disk folds case, so DOCS and docs cannot sit side by side on it")
	}
	bare := newBare(t)
	up, low := blobIn(t, bare, "upper\n"), blobIn(t, bare, "lower\n")
	sub := subtreeIn(t, bare, ent{"100644", "x.md", low})
	commit := commitOf(t, bare, ent{"100644", "DOCS", up}, ent{"40000", "docs", sub})
	dir := filepath.Join(t.TempDir(), "out")
	old := foldsCase
	foldsCase = func(string) (bool, error) { return false, nil } // as on Linux; the real probe is tested below
	defer func() { foldsCase = old }()
	if err := ExportCommit(context.Background(), bare, commit, dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "DOCS")); string(b) != "upper\n" {
		t.Errorf("DOCS=%q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "docs", "x.md")); string(b) != "lower\n" {
		t.Errorf("docs/x.md=%q", b)
	}
}

// With the real probe: Linux temp folders are case sensitive, so the same tree exports. Skipped where the disk folds case.
func TestExportCaseTwinsWithTheRealProbe(t *testing.T) {
	probeDir := t.TempDir()
	if fold, err := probeFoldsCase(probeDir); err != nil || fold {
		t.Skipf("this disk folds case or cannot be probed: %v %v", fold, err)
	}
	if entries, _ := os.ReadDir(probeDir); len(entries) != 0 {
		t.Fatalf("the probe left %v behind", entries)
	}
	bare := newBare(t)
	b := blobIn(t, bare, "x")
	sub := subtreeIn(t, bare, ent{"100644", "x.md", b})
	commit := commitOf(t, bare, ent{"100644", "DOCS", b}, ent{"40000", "docs", sub})
	dir := filepath.Join(t.TempDir(), "out")
	if err := ExportCommit(context.Background(), bare, commit, dir); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(dir, "DOCS")) || !exists(filepath.Join(dir, "docs", "x.md")) {
		t.Fatal("not both written")
	}
	if exists(filepath.Join(dir, ".hexaship-case-probe")) {
		t.Fatal("the probe file is in the export")
	}
}

// Whatever the disk, a name that is exactly both a file and a folder is refused, and says which.
func TestExportRefusesExactClashesOnAnyDisk(t *testing.T) {
	old := foldsCase
	defer func() { foldsCase = old }()
	for _, fold := range []bool{false, true} {
		foldsCase = func(string) (bool, error) { return fold, nil }
		bare := newBare(t)
		b := blobIn(t, bare, "x")
		sub := subtreeIn(t, bare, ent{"100644", "x", b})
		commit := commitOf(t, bare, ent{"100644", "docs", b}, ent{"40000", "docs", sub})
		err := ExportCommit(context.Background(), bare, commit, filepath.Join(t.TempDir(), "out"))
		if err == nil || !strings.Contains(err.Error(), `"docs" as both a file and a folder`) {
			t.Errorf("fold=%v: %v", fold, err)
		}
	}
}

func TestExportKeepsGoodLinksAndModes(t *testing.T) {
	bare := newBare(t)
	f := blobIn(t, bare, "one\n")
	sub := subtreeIn(t, bare,
		ent{"100755", "run.sh", blobIn(t, bare, "#!/bin/sh\n")},
		ent{"120000", "up", blobIn(t, bare, "../a.txt")})
	commit := commitOf(t, bare, ent{"100644", "a.txt", f}, ent{"120000", "link", blobIn(t, bare, "sub/run.sh")}, ent{"40000", "sub", sub})
	dir := filepath.Join(t.TempDir(), "out")
	if err := ExportCommit(context.Background(), bare, commit, dir); err != nil {
		t.Fatal(err)
	}
	if tgt, err := os.Readlink(filepath.Join(dir, "sub", "up")); err != nil || tgt != "../a.txt" {
		t.Fatalf("%q %v", tgt, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "link")); err != nil || string(b) != "#!/bin/sh\n" {
		t.Fatalf("%q %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "sub", "run.sh")); fi == nil || fi.Mode().Perm() != 0o755 {
		t.Fatal("mode")
	}
	for _, bad := range []string{"", "/etc/x", "../x", "a/../x", ".git/config", "a/.GIT/x", "a//b"} {
		if safePath(bad) {
			t.Errorf("safePath(%q)", bad)
		}
	}
}
