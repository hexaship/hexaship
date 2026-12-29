package cli

import (
	"bytes"
	"os"
	"testing"
)

func TestPlainWriter(t *testing.T) {
	var b bytes.Buffer
	in := "a\x1b[2Jb\r\u009bc\u202ed\n\té"
	if n, err := (plainWriter{&b}).Write([]byte(in)); err != nil || n != len(in) {
		t.Fatal(n, err)
	}
	if b.String() != "a[2Jbcd\n\té" {
		t.Fatalf("%q", b.String())
	}
}

func TestNullIsNoTerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Fatal("/dev/null counted as a terminal")
	}
}

// On a real terminal the marks keep their colour through plainWriter, which strips every other escape code.
func TestColourPassesPlainWriterOnlyForTheMarks(t *testing.T) {
	var b bytes.Buffer
	a := &App{Out: plainWriter{&b}, OutTTY: true}
	a.row(passed, "Repository", "a\x1b[2Jb")
	if want := "\x1b[32m✓\x1b[0m Repository      a[2Jb\n"; b.String() != want {
		t.Fatalf("%q", b.String())
	}
}

// In a command the marks go through the scrubber and plainWriter both, and keep their colour.
func TestColourPassesTheScrubberAndPlainWriter(t *testing.T) {
	var b bytes.Buffer
	a := &App{Out: &scrubbed{plainWriter{&b}}, OutTTY: true}
	a.row(passed, "Repository", "a\x1b[2Jb")
	if want := "\x1b[32m✓\x1b[0m Repository      a[2Jb\n"; b.String() != want {
		t.Fatalf("%q", b.String())
	}
}
