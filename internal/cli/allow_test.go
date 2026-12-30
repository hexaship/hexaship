//go:build linux

package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
)

// After a no at a terminal the advice does not repeat the reason.
func TestNotBuiltAdviceAfterANo(t *testing.T) {
	s := newSetupRig(t)
	s.tty = true
	s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, bool) error {
		return &box.NotBuilt{Why: errors.New("ghcr.io refused the download"), Told: true}
	}
	s.run("doctor", "--install")
	all := s.out.String() + s.errb.String()
	if !strings.Contains(all, "--build-image") || !strings.Contains(all, "nothing was built") || strings.Contains(all, "ghcr.io refused") ||
		strings.Contains(all, "gh auth") {
		t.Errorf("said:\n%s", all)
	}
}

// Setup installs again over an image built from an older recipe, though the containers check passes.
func TestSetupReplacesAnOldImage(t *testing.T) {
	for _, old := range []bool{false, true} {
		s := newSetupRig(t)
		s.tty, s.login, s.saved, s.app.Prepare, s.imageReady = true, "own", "x", nil, true
		if err := os.WriteFile(filepath.Join(s.repo, ".hexaship.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		installed := false
		s.app.OldImage = func(context.Context) bool { return old }
		s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, bool) error {
			installed = true
			return nil
		}
		s.app.In = strings.NewReader("y\n")
		s.run("setup")
		if installed != old {
			t.Errorf("old %v: installed %v\n%s%s", old, installed, s.out.String(), s.errb.String())
		}
	}
}

// The image is built here only on a typed yes at a terminal, or with --build-image; else the command stops and says why
// and what to run.
func TestBuildOnlyWhenAsked(t *testing.T) {
	for name, c := range map[string]struct {
		args  []string
		tty   bool
		typed string
		built bool
		says  string
	}{
		"doctor, yes":            {args: []string{"doctor", "--install"}, tty: true, typed: "y\n", built: true},
		"doctor, Enter":          {args: []string{"doctor", "--install"}, tty: true, typed: "\n", says: "run `hexaship doctor --install --build-image`"},
		"doctor, nobody":         {args: []string{"doctor", "--install"}, says: "run `hexaship doctor --install --build-image`"},
		"doctor, json":           {args: []string{"doctor", "--install", "--json"}, tty: true, typed: "y\n", says: "nothing was built"},
		"doctor, flag":           {args: []string{"doctor", "--install", "--build-image"}, built: true},
		"doctor, the flag alone": {args: []string{"doctor", "--build-image"}, built: true},
		"setup, yes":             {args: []string{"setup"}, tty: true, typed: "y\ny\n", built: true},
		"setup, no":              {args: []string{"setup"}, tty: true, typed: "y\nn\n", says: "run `hexaship setup --build-image`"},
		"setup, flag":            {args: []string{"setup", "--build-image"}, tty: true, typed: "y\n", built: true},
	} {
		s := newSetupRig(t)
		s.tty, s.login, s.saved, s.app.Prepare = c.tty, "own", "x", nil
		if err := os.WriteFile(filepath.Join(s.repo, ".hexaship.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		built := false
		s.app.Install = func(ctx context.Context, _ io.Writer, askBuild func(context.Context) bool, build bool) error {
			if !build && (askBuild == nil || !askBuild(ctx)) {
				return &box.NotBuilt{Why: errors.New("ghcr.io could not be reached")}
			}
			built, s.imageReady = true, true
			return nil
		}
		s.app.In = strings.NewReader(c.typed)
		s.run(c.args...)
		all := s.out.String() + s.errb.String()
		if built != c.built || !strings.Contains(all, c.says) || !c.built && !strings.Contains(all, "ghcr.io could not be reached") {
			t.Errorf("%s: built %v\n%s", name, built, all)
		}
	}
}

// An old image that stays after a no, or with nobody to ask, does not fail setup or doctor --install: they say it is kept.
func TestOldImageKept(t *testing.T) {
	for name, c := range map[string]struct {
		args []string
		no   box.NotBuilt
		says []string
	}{
		"setup, no": {args: []string{"setup"}, no: box.NotBuilt{Told: true, Kept: true},
			says: []string{"Keeping the image built here before: jobs go on using it. To update it, run `hexaship setup --build-image`"}},
		"doctor, nobody": {args: []string{"doctor", "--install"}, no: box.NotBuilt{Kept: true, Downloaded: true},
			says: []string{"Keeping the image downloaded before", "ghcr.io could not be reached", "`hexaship doctor --install --build-image`"}},
		"doctor, json": {args: []string{"doctor", "--install", "--json"}, no: box.NotBuilt{Kept: true},
			says: []string{"Keeping the image built here before", "`hexaship doctor --install --build-image`"}},
	} {
		s := newSetupRig(t)
		s.tty, s.login, s.saved, s.imageReady = name != "doctor, nobody", "own", "x", true
		if err := os.WriteFile(filepath.Join(s.repo, ".hexaship.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		no := c.no
		no.Why = errors.New("ghcr.io could not be reached")
		s.app.OldImage = func(context.Context) bool { return true }
		s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, bool) error {
			return &no
		}
		s.app.In = strings.NewReader("y\n")
		code := s.run(c.args...)
		all := s.out.String() + s.errb.String()
		if code != 0 || s.prepares != 1 || strings.Contains(all, "not installed") {
			t.Errorf("%s: exit %d, %d prepares\n%s", name, code, s.prepares, all)
		}
		for _, want := range c.says {
			if !strings.Contains(all, want) {
				t.Errorf("%s: want %q:\n%s", name, want, all)
			}
		}
		if slices.Contains(c.args, "--json") {
			var got struct {
				ImageNote string `json:"image_note"`
			}
			if err := json.Unmarshal(s.out.Bytes(), &got); err != nil || !strings.Contains(got.ImageNote, "Keeping the image built here before") {
				t.Errorf("%s: the JSON does not say the old image was kept (%v):\n%s", name, err, s.out.String())
			}
		}
	}
}

// Plain doctor notes an older image and does not fail for it.
func TestDoctorNotesAnOldImage(t *testing.T) {
	for _, old := range []bool{false, true} {
		for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}} {
			s := newSetupRig(t)
			s.imageReady = true
			s.app.OldImage = func(context.Context) bool { return old }
			code := s.run(args...)
			all := s.out.String() + s.errb.String()
			if code != 0 || strings.Count(all, "older than the one this version") != map[bool]int{true: 1}[old] {
				t.Errorf("old %v %v: exit %d\n%s", old, args, code, all)
			}
		}
	}
}
