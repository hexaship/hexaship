package github

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGitData answers the git data calls. FAKE_REF=none makes the pictures branch missing.
const fakeGitData = `#!/bin/sh
{ echo "CFG=$GH_CONFIG_DIR TOKEN=${GH_TOKEN:-unset} $*"; [ "$6" = "-" ] && cat | head -c 300; echo; } >> "$FAKE_LOG"
case "$3 $4" in
"POST repos/acme/app/git/blobs") echo '{"sha":"b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1"}' ;;
"GET repos/acme/app/git/ref/heads/hexaship-pictures")
  if [ "$FAKE_REF" = none ]; then echo "gh: Not Found (HTTP 404)" >&2; exit 1; fi
  echo '{"object":{"sha":"a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0"}}' ;;
"GET repos/acme/app/git/commits/a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0") echo '{"tree":{"sha":"7777777777777777777777777777777777777777"}}' ;;
"POST repos/acme/app/git/trees") echo '{"sha":"7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e"}' ;;
"POST repos/acme/app/git/commits") echo '{"sha":"c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0"}' ;;
"POST repos/acme/app/git/refs"|"PATCH repos/acme/app/git/refs/heads/hexaship-pictures"|"PATCH repos/acme/app/pulls/9") echo '{}' ;;
*) echo "unexpected $*" >&2; exit 1 ;;
esac
`

func fakeGitAPI(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "gh"), []byte(fakeGitData), 0o755)
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	log := filepath.Join(d, "log")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("GH_TOKEN", "person-token-must-not-be-used")
	return log
}

func pngFile(t *testing.T, n int) string {
	p := filepath.Join(t.TempDir(), "x.png")
	os.WriteFile(p, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, n)...), 0o600)
	return p
}

func TestPicturesExistingBranch(t *testing.T) {
	log := fakeGitAPI(t)
	urls, err := New().Pictures(context.Background(), "acme/app", "/login", "j1/abc1234", []string{pngFile(t, 10), pngFile(t, 20)})
	if err != nil {
		t.Fatal(err)
	}
	want := "https://github.com/acme/app/raw/c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0/j1/abc1234/02.png"
	if len(urls) != 2 || urls[1] != want {
		t.Fatalf("%v", urls)
	}
	l := logText(log)
	for _, w := range []string{"CFG=/login TOKEN=unset", "PATCH repos/acme/app/git/refs/heads/hexaship-pictures", `"base_tree":"7777`, `"parents":["a0a0`, `"force":false`} {
		if !strings.Contains(l, w) {
			t.Fatalf("missing %q in\n%s", w, l)
		}
	}
	if strings.Contains(l, "person-token") || strings.Contains(l, "heads/main") || strings.Contains(l, "pulls") {
		t.Fatal(l)
	}
}

func TestPicturesOrphanBranch(t *testing.T) {
	log := fakeGitAPI(t)
	t.Setenv("FAKE_REF", "none")
	if _, err := New().Pictures(context.Background(), "acme/app", "/login", "j1/abc1234", []string{pngFile(t, 10)}); err != nil {
		t.Fatal(err)
	}
	l := logText(log)
	if !strings.Contains(l, `"ref":"refs/heads/hexaship-pictures"`) || strings.Contains(l, "base_tree") || !strings.Contains(l, `"parents":[]`) {
		t.Fatal(l)
	}
}

func TestPicturesRefuses(t *testing.T) {
	log := fakeGitAPI(t)
	c := New()
	bad := filepath.Join(t.TempDir(), "n.png")
	os.WriteFile(bad, []byte("GIF89a....."), 0o600)
	big := filepath.Join(t.TempDir(), "b.png")
	os.WriteFile(big, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 1<<20)...), 0o600)
	five := []string{pngFile(t, 1), pngFile(t, 1), pngFile(t, 1), pngFile(t, 1), pngFile(t, 1)}
	for name, tc := range map[string]struct {
		remote, prefix string
		files          []string
	}{
		"not png": {"acme/app", "j1/abc", []string{bad}}, "too big": {"acme/app", "j1/abc", []string{big}},
		"five": {"acme/app", "j1/abc", five}, "none": {"acme/app", "j1/abc", nil},
		"dotdot": {"acme/app", "j1/..", []string{pngFile(t, 1)}}, "bad remote": {"acme/app;x", "j1/abc", []string{pngFile(t, 1)}},
	} {
		if _, err := c.Pictures(context.Background(), tc.remote, "/login", tc.prefix, tc.files); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if logText(log) != "" {
		t.Fatalf("called gh for refused input:\n%s", logText(log))
	}
}

func TestSetPR(t *testing.T) {
	log := fakeGitAPI(t)
	if err := New().SetPR(context.Background(), "acme/app", 9, "", "new body", "/login"); err != nil {
		t.Fatal(err)
	}
	l := logText(log)
	if !strings.Contains(l, "PATCH repos/acme/app/pulls/9") || !strings.Contains(l, `{"body":"new body"}`) || !strings.Contains(l, "CFG=/login") {
		t.Fatal(l)
	}
}
