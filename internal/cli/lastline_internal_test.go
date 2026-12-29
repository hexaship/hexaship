package cli

import (
	"errors"
	"testing"
)

// A failed clone says what gh said last, not "exit status 1"; with nothing said, the error's own words.
func TestLastLineIsWhatTheProgramSaidLast(t *testing.T) {
	l := &lastLine{}
	l.Write([]byte("Cloning into 'app'...\n"))
	l.Write([]byte("fatal: destination path 'app' already exists and is not an empty directory.\n\n"))
	if got := l.or(errors.New("exit status 128")); got != "fatal: destination path 'app' already exists and is not an empty directory" {
		t.Fatalf("%q", got)
	}
	l.Write([]byte("GraphQL: Could not resolve to a Repository\rpartial"))
	if got := l.or(nil); got != "partial" {
		t.Fatalf("%q", got)
	}
	if got := (&lastLine{}).or(errors.New("exit status 1")); got != "exit status 1" {
		t.Fatalf("%q", got)
	}
}
