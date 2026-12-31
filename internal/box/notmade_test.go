package box

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// A box podman cannot make says why and what to do for the causes known, with podman's own line.
func TestABoxThatCannotBeMadeSaysWhy(t *testing.T) {
	for said, want := range map[string]string{
		"Error: localhost/x: image not known": "The box image is missing. Run `hexaship doctor --install` to get it, then run it again. " +
			"podman said: Error: localhost/x: image not known",
		"Error: something odd": "box: podman create: Error: something odd",
	} {
		fakePodman(t, `if [ "$1" = create ]; then echo "`+said+`"; exit 125; fi; exit 0`)
		_, _, err := Command(context.Background(), Spec{Cmd: []string{"true"}, Net: NetNone})
		var nm *NotMade
		if !errors.As(err, &nm) || nm.PodmanOutput() != said || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%q: %v", said, err)
		}
	}
}

func TestFreeDiskIsTheLeastOfTheFolders(t *testing.T) {
	if onMac() {
		// On a Mac podman's store is inside the podman machine, so only the folders given are asked, and podman never is.
		log := fakePodman(t, "exit 1")
		if mb, ok := FreeDiskMB(context.Background(), t.TempDir()); !ok || mb <= 0 {
			t.Fatal(mb, ok)
		}
		if _, ok := FreeDiskMB(context.Background(), "/nowhere/at/all"); ok {
			t.Fatal("a folder that is not there was asked")
		}
		if b, _ := os.ReadFile(log); len(b) != 0 {
			t.Fatalf("podman was asked on a Mac: %s", b)
		}
		return
	}
	store := t.TempDir()
	if onMac() { // podman's store is inside the machine: only the folders are asked, and podman is not
		log := fakePodman(t, "echo /nowhere/at/all")
		if mb, ok := FreeDiskMB(context.Background(), store); !ok || mb <= 0 {
			t.Fatal(mb, ok)
		}
		if b, _ := os.ReadFile(log); len(b) != 0 {
			t.Fatalf("podman was called: %s", b)
		}
		return
	}
	fakePodman(t, "echo "+store)
	if mb, ok := FreeDiskMB(context.Background(), "/nowhere/at/all"); !ok || mb <= 0 {
		t.Fatal(mb, ok)
	}
	fakePodman(t, "exit 1")
	if mb, ok := FreeDiskMB(context.Background(), "/nowhere/at/all"); ok {
		t.Fatal(mb)
	}
}
