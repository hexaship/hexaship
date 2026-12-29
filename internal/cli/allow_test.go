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
	"time"

	"github.com/hexaship/hexaship/internal/box"
)

// The permission to read packages is added only on a typed yes from a person at a terminal.
func TestAllowPackagesAsksFirst(t *testing.T) {
	for _, c := range []struct {
		typed       string
		exit        string // of the fake gh
		ran, worked bool
	}{
		{typed: "yes\n", exit: "0", ran: true, worked: true},
		{typed: "y\n", exit: "0", ran: true, worked: true},
		{typed: "yes\n", exit: "1", ran: true}, // gh did not add it
		{typed: "no\n", exit: "0"},
		{typed: "\n", exit: "0"},
		{typed: "", exit: "0"},
	} {
		s := newSetupRig(t)
		log := filepath.Join(s.home, "gh-log")
		s.fake("gh", `echo "$*" >>'`+log+`'; exit `+c.exit)
		did := false
		s.app.Install = func(ctx context.Context, _ io.Writer, allow, _ func(context.Context) bool, _ bool) error {
			if allow == nil {
				t.Fatal("nobody to ask at a terminal")
			}
			did = allow(ctx)
			return nil
		}
		s.app.In = strings.NewReader(c.typed)
		s.app.Prepare = nil
		s.run("doctor", "--install")
		b, _ := os.ReadFile(log)
		ran := strings.Contains(string(b), "auth refresh -h github.com -s read:packages\n")
		if ran != c.ran || did != c.worked || !strings.Contains(s.errb.String(), "Run it now? Type yes: ") {
			t.Errorf("typed %q: ran %v did %v\n%s", c.typed, ran, did, s.errb.String())
		}
	}
}

func TestAllowPackagesNeedsAPerson(t *testing.T) {
	for name, set := range map[string]func(*setupRig) []string{
		"no terminal": func(s *setupRig) []string { s.tty = false; return []string{"doctor", "--install"} },
		"json":        func(*setupRig) []string { return []string{"doctor", "--install", "--json"} },
		"an agent": func(s *setupRig) []string {
			s.envVar = append(s.envVar, "HEXASHIP_AGENT=1")
			return []string{"doctor", "--install"}
		},
	} {
		s := newSetupRig(t)
		args := set(s)
		called := false
		s.app.Install = func(_ context.Context, _ io.Writer, allow, _ func(context.Context) bool, _ bool) error {
			called = true
			if allow != nil {
				t.Errorf("%s: would ask", name)
			}
			return nil
		}
		s.app.Prepare = nil
		s.run(args...)
		if !called {
			t.Errorf("%s: the image was not installed\n%s", name, s.errb.String())
		}
	}
}

// After a no at a terminal the advice still names the command for the permission, and does not repeat the reason.
func TestNotBuiltAdviceAfterANo(t *testing.T) {
	s := newSetupRig(t)
	s.tty = true
	s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, func(context.Context) bool, bool) error {
		return &box.NotBuilt{Why: errors.New("ghcr.io refused"), NoScope: true, Told: true}
	}
	s.run("doctor", "--install")
	all := s.out.String() + s.errb.String()
	if !strings.Contains(all, box.ScopeCommand) || !strings.Contains(all, "nothing was built") || strings.Contains(all, "ghcr.io refused") {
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
		s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, func(context.Context) bool, bool) error {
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
		s.app.Install = func(ctx context.Context, _ io.Writer, _, askBuild func(context.Context) bool, build bool) error {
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
		"setup, no permission": {args: []string{"setup"}, no: box.NotBuilt{Told: true, Kept: true, NoScope: true},
			says: []string{box.ScopeCommand, "then `hexaship setup` again", "`hexaship setup --build-image`"}},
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
		s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, func(context.Context) bool, bool) error {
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

// A gh sign-in saved under an account's old name cannot be refreshed: setup says so and gives the one line that fixes it.
func TestAllowPackagesRenamedAccount(t *testing.T) {
	s := newSetupRig(t)
	s.fake("gh", `echo "error refreshing credentials for old-login, received credentials for new-login, did you use the correct account in the browser?" >&2; exit 1`)
	did := true
	s.app.Install = func(ctx context.Context, _ io.Writer, allow, _ func(context.Context) bool, _ bool) error {
		did = allow(ctx)
		return nil
	}
	s.app.In = strings.NewReader("yes\n")
	s.app.Prepare = nil
	s.run("doctor", "--install")
	all := s.out.String() + s.errb.String()
	for _, want := range []string{"saved sign-in is for old-login", "the browser signed in as new-login",
		"gh auth login -h github.com -s read:packages", "sign in as old-login in the browser"} {
		if !strings.Contains(all, want) {
			t.Errorf("want %q:\n%s", want, all)
		}
	}
	if did || strings.Contains(all, "gh did not add the permission.") {
		t.Errorf("did %v:\n%s", did, all)
	}
	if !strings.Contains(s.screen.String(), "error refreshing credentials for old-login") { // gh's own words still shown
		t.Errorf("screen:\n%s", s.screen.String())
	}
}

// A browser that gh starts keeps gh's stderr open after gh is done: setup does not wait for it.
func TestAllowPackagesDoesNotWaitForTheBrowser(t *testing.T) {
	s := newSetupRig(t)
	s.fake("gh", `sleep 5 >&2 & exit 0`)
	did := false
	s.app.Install = func(ctx context.Context, _ io.Writer, allow, _ func(context.Context) bool, _ bool) error {
		did = allow(ctx)
		return nil
	}
	s.app.In = strings.NewReader("yes\n")
	s.app.Prepare = nil
	start := time.Now()
	s.run("doctor", "--install")
	if took := time.Since(start); !did || took > 4*time.Second {
		t.Errorf("did %v, took %v\n%s", did, took, s.errb.String())
	}
}
