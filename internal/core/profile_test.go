package core

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestResolveProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	main, mine := []byte(`{"test":"main"}`), []byte("{\"test\":\"mine\"}\r\n")

	// Neither.
	c, err := ResolveProfile("Acme/App", nil, false)
	if err != nil || c.Raw != nil || c.Local != "" || LocalFingerprint("acme/app") != "none" {
		t.Fatalf("neither: %+v %v", c, err)
	}
	// Main only.
	if c, err = ResolveProfile("acme/app", main, true); err != nil || string(c.Raw) != string(main) || c.Local != "" || c.Ignored != "" {
		t.Fatalf("main only: %+v %v", c, err)
	}
	path, err := SaveLocalProfile("Acme/App", mine)
	if err != nil || path != filepath.Join(home, "profiles", "acme", "app.json") {
		t.Fatal(path, err)
	}
	if _, err := SaveLocalProfile("acme/app", main); err == nil {
		t.Fatal("wrote over the person's file")
	}
	// Local only, byte for byte, however the repo's name is typed.
	if c, err = ResolveProfile("acme/APP", nil, false); err != nil || string(c.Raw) != string(mine) || c.Local != path {
		t.Fatalf("local only: %+v %v", c, err)
	}
	if fp := LocalFingerprint("acme/app"); len(fp) != 64 {
		t.Fatal(fp)
	}
	// Both: main's wins, the file is named as ignored.
	if c, err = ResolveProfile("acme/app", main, true); err != nil || string(c.Raw) != string(main) || c.Local != "" || c.Ignored != path {
		t.Fatalf("both: %+v %v", c, err)
	}
	// An empty file on main is still main's.
	if c, err = ResolveProfile("acme/app", []byte{}, true); err != nil || c.Raw == nil || len(c.Raw) != 0 || c.Local != "" {
		t.Fatalf("empty main: %+v %v", c, err)
	}
}

// What cannot be used is an error, never "there is none" and never another repo's.
func TestALocalProfileThatCannotBeUsed(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	var bad *LocalProfileError
	// Names that would make one file name if joined with a dash keep their own.
	if _, err := SaveLocalProfile("a-b/c", []byte(`{"test":"true"}`)); err != nil {
		t.Fatal(err)
	}
	if c, err := ResolveProfile("a/b-c", nil, false); err != nil || c.Raw != nil {
		t.Fatalf("another repo's settings: %+v %v", c, err)
	}
	if _, err := SaveLocalProfile("broken/json", []byte(`{`)); err != nil {
		t.Fatal(err)
	}
	if c, err := ResolveProfile("broken/json", nil, false); !errors.As(err, &bad) || c.Raw != nil {
		t.Fatalf("broken: %+v %v", c, err)
	}
	pipe, _ := LocalProfilePath("x/pipe")
	os.MkdirAll(filepath.Dir(pipe), 0o700)
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveProfile("x/pipe", nil, false); !errors.As(err, &bad) {
		t.Fatal("a pipe was taken:", err)
	}
	path, _ := LocalProfilePath("x/y")
	elsewhere := filepath.Join(t.TempDir(), "p.json")
	os.WriteFile(elsewhere, []byte(`{}`), 0o600)
	if err := os.Symlink(elsewhere, path); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveProfile("x/y", nil, false); !errors.As(err, &bad) || LocalFingerprint("x/y") != "unreadable" {
		t.Fatal("a link was taken:", err)
	}
	for _, remote := range []string{"", "a", "a/..", "../a", "./a", "a/b/c", "../x/y", "a/b\\c"} {
		if p, err := LocalProfilePath(remote); err == nil {
			t.Fatal(remote, p)
		}
	}
}
