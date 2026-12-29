package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A kept session from before the token stayed on the host may hold it; it is cut out before the folder goes back into a box.
func TestCutTokenFromAKeptSession(t *testing.T) {
	sess := t.TempDir()
	const tok = "sk-ant-oat01-secret-value"
	deep := filepath.Join(sess, "projects", "x")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(sess, "a.jsonl"): "env: CLAUDE_CODE_OAUTH_TOKEN=" + tok + "\nagain " + tok + "\n",
		filepath.Join(deep, "b.jsonl"): "nothing here\n",
		filepath.Join(deep, "c.json"):  `{"t":"` + tok + `"}`,
	}
	for p, b := range files {
		if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := cutToken(sess, tok); err != nil {
		t.Fatal(err)
	}
	for p, was := range files {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), tok) {
			t.Errorf("%s still holds the token", p)
		}
		if !strings.Contains(was, tok) && string(b) != was {
			t.Errorf("%s changed though it held no token", p)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(sess, "a.jsonl")); strings.Count(string(b), "[removed]") != 2 {
		t.Errorf("want both copies replaced, got %q", b)
	}
	if err := cutToken(sess, ""); err != nil {
		t.Fatal(err)
	}
}

// The saved token may have been replaced since the session was kept; the old one, whole or cut off, goes too.
func TestCutAReplacedTokenFromAKeptSession(t *testing.T) {
	sess := t.TempDir()
	// Put together at run time so no scanner takes this file for a leak.
	old := "sk-ant-oat01-" + strings.Repeat("Ab1_-", 19)
	p := filepath.Join(sess, "a.jsonl")
	line := `{"out":"TOKEN=` + old + `\nshort ` + old[:40] + `","keep":"sk-ant-oat is the prefix"}` + "\n"
	if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cutToken(sess, "sk-ant-oat01-"+strings.Repeat("new", 30)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if want := `{"out":"TOKEN=[removed]\nshort [removed]","keep":"sk-ant-oat is the prefix"}` + "\n"; string(b) != want {
		t.Errorf("got %q", b)
	}
}
