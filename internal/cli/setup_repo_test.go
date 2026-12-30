//go:build linux

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoSetup is a setup rig past every step but the repo, run from the home folder so the repo is asked for.
func repoSetup(t *testing.T) *setupRig {
	s := newSetupRig(t)
	s.login, s.saved, s.imageReady = "own", "x", true
	s.app.Cwd = s.home
	return s
}

// checkoutIn makes a checkout of repo under the home folder at rel.
func (s *setupRig) checkoutIn(rel, repo string) string {
	dir := filepath.Join(s.home, rel)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		s.t.Fatal(err)
	}
	s.git("init", "-q", dir)
	s.git("-C", dir, "remote", "add", "origin", "https://github.com/"+repo+".git")
	return dir
}

const cloneAs = `[ "$1 $2" = "repo clone" ] && { git init -q "$4" && git -C "$4" remote add origin "https://github.com/$3.git"; exit; }
`

func TestSetupShortNameInCode(t *testing.T) {
	s := repoSetup(t)
	dir := s.checkoutIn("code/widget", "owner/widget")
	s.app.In = strings.NewReader("WIDGET\n")
	s.code(0, "setup")
	if !strings.Contains(s.out.String(), "✓ Repository      owner/widget, in "+dir) {
		t.Fatal(s.out.String())
	}
}

func TestSetupShortNameInThisFolder(t *testing.T) {
	s := repoSetup(t)
	other := s.checkoutIn("work/widget", "me/widget")
	s.checkoutIn("code/widget", "owner/widget")
	s.app.Cwd = filepath.Join(s.home, "work")
	s.app.In = strings.NewReader("widget\n")
	s.code(0, "setup")
	if !strings.Contains(s.out.String(), "✓ Repository      me/widget, in "+other) {
		t.Fatal(s.out.String())
	}
}

// Two folders hold the same repo (a second working copy, say): which one is asked, not taken in silence.
func TestSetupShortNameTwoFolders(t *testing.T) {
	s := repoSetup(t)
	first := s.checkoutIn("code/widget", "owner/widget")
	live := s.checkoutIn("code/widget-live", "owner/widget")
	s.checkoutIn("code/other", "owner/other")
	for i := range 16 { // more checkouts sorting before owner/widget than the numbered list shows
		s.checkoutIn(fmt.Sprintf("code/a%02d", i), fmt.Sprintf("aaa/r%02d", i))
	}
	s.app.In = strings.NewReader("widget\n9\n2\n")
	s.code(0, "setup")
	out := s.out.String()
	for _, want := range []string{"More than one folder holds owner/widget:", "  1  " + first, "  2  " + live, "Type a number from 1 to 2.",
		"✓ Repository      owner/widget, in " + live} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if list := out[strings.Index(out, "More than one folder"):strings.Index(out, "Type a number")]; strings.Contains(list, "other") {
		t.Fatal(out) // another repo's folder is no choice here
	}
}

func TestSetupShortNameFromGitHub(t *testing.T) {
	s := repoSetup(t)
	s.fake("gh", cloneAs+`[ "$1 $2" = "repo list" ] && { echo '[{"nameWithOwner":"sam/other"},{"nameWithOwner":"sam/widget"}]'; exit; }
exit 1`)
	s.app.In = strings.NewReader("Widget\n")
	s.code(0, "setup")
	if want := filepath.Join(s.home, "code", "widget"); !strings.Contains(s.out.String(), "✓ Repository      sam/widget, in "+want) {
		t.Fatal(s.out.String())
	}

	// Beyond the first 200 repos, the person's own login with that name is tried.
	s = repoSetup(t)
	s.fake("gh", cloneAs+`case "$1 $2 $3" in
"repo list --json") echo '[]' ;;
"api user --jq") echo sam ;;
"api repos/sam/widget --jq") echo sam/widget ;;
*) exit 1 ;;
esac`)
	s.app.In = strings.NewReader("widget\n")
	s.code(0, "setup")
	if want := filepath.Join(s.home, "code", "widget"); !strings.Contains(s.out.String(), "✓ Repository      sam/widget, in "+want) {
		t.Fatal(s.out.String())
	}
}

func TestSetupShortNameAmbiguous(t *testing.T) {
	s := repoSetup(t)
	s.fake("gh", cloneAs+`[ "$1 $2" = "repo list" ] && { echo '[{"nameWithOwner":"sam/widget"},{"nameWithOwner":"acme/widget"}]'; exit; }
exit 1`)
	s.app.In = strings.NewReader("widget\nx\n2\n")
	s.code(0, "setup")
	out := s.out.String()
	for _, want := range []string{"More than one repo is named widget:", "  1  sam/widget", "  2  acme/widget", "Type a number from 1 to 2.",
		"✓ Repository      acme/widget, in " + filepath.Join(s.home, "code", "widget")} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestSetupPicksFromDetectedRepos(t *testing.T) {
	s := repoSetup(t)
	dir := s.checkoutIn("code/widget", "owner/widget")
	if err := os.MkdirAll(filepath.Join(s.home, "code", "notes"), 0o755); err != nil { // a folder that is no checkout is not offered
		t.Fatal(err)
	}
	s.app.In = strings.NewReader("7\n2\n")
	s.code(0, "setup")
	out := s.out.String()
	i, j := strings.Index(out, "  1  acme/app  "+s.repo), strings.Index(out, "  2  owner/widget  "+dir)
	if i < 0 || j < i || strings.Contains(out, "notes") || !strings.Contains(out, "✓ Repository      owner/widget, in "+dir) {
		t.Fatal(out)
	}
	if !strings.Contains(out, "Type a number from 1 to 2") || !strings.Contains(s.errb.String(), "Number from the list") {
		t.Fatalf("%s\n%s", out, s.errb)
	}
}

func TestSetupUnknownShortName(t *testing.T) {
	s := repoSetup(t)
	s.fake("gh", `[ "$1 $2" = "repo list" ] && { echo '[]'; exit; }
exit 1`)
	s.app.In = strings.NewReader("nope\nnope\nnope\n")
	s.code(1, "setup")
	if !strings.Contains(s.out.String(), "There is no checkout called nope here or in ~/code, and no repo named nope in your GitHub repos.") {
		t.Fatal(s.out.String())
	}
	if !strings.Contains(s.errb.String(), "No repo chosen") {
		t.Fatal(s.errb.String())
	}
}

// With gh absent or signed out, the message says gh could not be asked, not that no repo has the name.
func TestSetupShortNameWithoutGH(t *testing.T) {
	s := repoSetup(t)
	s.fake("gh", "exit 1")
	s.app.In = strings.NewReader("nope\nnope\nnope\n")
	s.code(1, "setup")
	if !strings.Contains(s.out.String(), "gh could not list your GitHub repos") {
		t.Fatal(s.out.String())
	}
}

// A bare name that is a folder inside the current checkout is not taken for that checkout, and nothing is cloned.
func TestSetupShortNameIsASubfolder(t *testing.T) {
	s := repoSetup(t)
	log := filepath.Join(s.home, "gh-log")
	s.fake("gh", `echo "$*" >>'`+log+`'; exit 1`)
	if err := os.Mkdir(filepath.Join(s.repo, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.app.Cwd = s.repo // inside acme/app, which is turned down
	s.app.In = strings.NewReader("n\nweb\nweb\nweb\n")
	s.code(1, "setup")
	if !strings.Contains(s.out.String(), "web is not the top of a git checkout") || strings.Contains(s.out.String(), "✓ Repository") {
		t.Fatal(s.out.String())
	}
	if b, _ := os.ReadFile(log); strings.Contains(string(b), "clone") {
		t.Fatalf("cloned: %s", b)
	}
}
