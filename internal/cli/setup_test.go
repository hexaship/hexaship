//go:build linux

package cli_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/cli"
	"github.com/hexaship/hexaship/internal/core"

	"golang.org/x/sys/unix"
)

var fakeToken = "sk-ant-oat01-" + strings.Repeat("Ab3_", 24)

// setupRig is a rig with fake claude and gh on PATH, a temporary home and a checkout of acme/app.
type setupRig struct {
	*rig
	bin, home, repo   string
	screen            strings.Builder
	saved, login      string
	uses              []string
	builds, prepares  int
	imageReady, ready bool
}

func newSetupRig(t *testing.T) *setupRig {
	s := &setupRig{rig: newRig(t), bin: t.TempDir(), home: t.TempDir()}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(s.bin, "git")); err != nil {
		t.Fatal(err)
	}
	s.fake("claude", `[ "$1" = setup-token ] && echo "your token: `+fakeToken+`"`)
	s.fake("gh", `[ "$1 $2" = "repo clone" ] || exit 1
git init -q "$4" && git -C "$4" remote add origin "https://github.com/$3.git"`)
	t.Setenv("PATH", s.bin+":/bin:/usr/sbin")
	t.Setenv("HOME", s.home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(s.home, ".gitconfig"))
	s.repo = filepath.Join(s.home, "app")
	s.git("init", "-q", s.repo)
	s.git("-C", s.repo, "remote", "add", "origin", "git@github.com:acme/app.git")
	s.tty = true
	s.app.Cwd, s.app.Screen = s.repo, &s.screen
	s.app.ClaudeToken = func() (string, error) {
		if s.saved == "" {
			return "", fmt.Errorf("none")
		}
		return "/h/claude.token", nil
	}
	s.app.SaveToken = func(in io.Reader) (string, error) {
		b, err := io.ReadAll(in)
		s.saved = string(b)
		return "/h/claude.token", err
	}
	s.app.GitHubLogin = func() (string, error) { return s.login, nil }
	s.app.UseGitHub = func(_ context.Context, login string) (string, error) {
		s.login = login
		s.uses = append(s.uses, login+" in "+s.app.Cwd)
		return "", nil
	}
	s.app.Doctor = func() []cli.Tool {
		return []cli.Tool{{Name: "containers", OK: s.imageReady}}
	}
	s.app.GitHubStatus = func(context.Context) cli.RepoState { // a login that can push: nothing stands in the way of a job
		return cli.RepoState{Message: "Ready: the Hexaship App is installed on acme/app.", Ready: true}
	}
	s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, func(context.Context) bool, bool) error {
		s.builds++
		s.imageReady = true
		return nil
	}
	s.app.Prepare = func(context.Context) error { s.prepares++; return nil }
	return s
}

func (s *setupRig) fake(name, body string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func (s *setupRig) git(args ...string) {
	s.t.Helper()
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		s.t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// noToken fails when any telling part of the token is in what Hexaship itself printed.
func (s *setupRig) noToken() {
	s.t.Helper()
	if all := s.out.String() + s.errb.String(); strings.Contains(all, "Ab3_Ab3_") {
		s.t.Fatalf("the token was printed:\n%s", all)
	}
}

func TestSetup(t *testing.T) {
	s := newSetupRig(t)
	s.envVar = []string{"HEXASHIP_PATH_ADD=/h/.local/bin"}
	s.h.Work.Profile = ""                                           // a repo whose main has no .hexaship.json
	s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n") // token, a bare Enter, yes this repo, not a login, own
	s.code(0, "setup")
	s.noToken()
	if s.saved != fakeToken || !strings.Contains(s.screen.String(), "your token:") {
		t.Fatalf("saved %q, screen %q", s.saved, s.screen.String())
	}
	if strings.Join(s.uses, ",") != "own in "+s.repo || s.builds != 1 || s.prepares != 1 {
		t.Fatalf("uses %v builds %d prepares %d", s.uses, s.builds, s.prepares)
	}
	if !strings.Contains(s.errb.String(), "Preparing the image for your user (once; about 15 minutes on a small machine)...") {
		t.Fatal(s.errb.String())
	}
	// Nothing to commit: the settings are saved on this computer, proposed from main's files, not the checked-out branch's.
	if _, err := os.Stat(filepath.Join(s.repo, ".hexaship.json")); err == nil {
		t.Fatal("written into the checkout")
	}
	path, _ := core.LocalProfilePath("acme/app")
	if _, err := os.Stat(path); err != nil || strings.Join(s.h.Plan.ProfileBase, ",") != "main" {
		t.Fatal(err, s.h.Plan.ProfileBase)
	}
	out := s.out.String()
	for _, want := range []string{"about 15 minutes", "Ready. Next:", path, "Saved your check settings on this computer. Jobs use them until .hexaship.json is on main; the first job's pull request adds it.",
		"hexaship build \"what you want\"", `export PATH="/h/.local/bin:$PATH"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	if strings.Contains(out, "git add") || strings.Contains(out, "git config") || strings.Contains(out, "Commit .hexaship.json") {
		t.Fatalf("asked for a commit:\n%s", out)
	}

	// Again: every step is done, so only the repo is confirmed, nothing is built and the login is tried on the repo.
	s.app.In, s.envVar = strings.NewReader("y\n"), nil
	s.screen.Reset()
	s.code(0, "setup")
	if s.builds != 1 || s.prepares != 2 || strings.Join(s.uses, ",") != "own in "+s.repo+",own in "+s.repo || s.screen.Len() != 0 ||
		s.errb.String() != "Work on acme/app in "+s.repo+"? [y/n]   Containers      Preparing the image for your user (once; about 15 minutes on a small machine)...\n" {
		t.Fatalf("builds %d prepares %d uses %v screen %q err %q", s.builds, s.prepares, s.uses, s.screen.String(), s.errb)
	}
	for _, want := range []string{"already saved", "already chosen (own)", "already built", "Your check settings are saved on this computer."} {
		if !strings.Contains(s.out.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, s.out)
		}
	}
}

func TestSetupAsksForTheRepo(t *testing.T) {
	s := newSetupRig(t)
	s.login, s.saved, s.imageReady = "own", "x", true
	s.app.Cwd = s.home
	s.app.In = strings.NewReader("\n~/app\n") // an empty answer is asked again
	s.code(0, "setup")
	if !strings.Contains(s.out.String(), "✓ Repository      acme/app, in "+s.repo) || !strings.Contains(s.out.String(), `cd "`+s.repo+`"`) {
		t.Fatal(s.out.String())
	}

	// owner/name is cloned into ~/code with gh.
	clone := filepath.Join(s.home, "code", "tool")
	s.app.Cwd, s.app.In = s.home, strings.NewReader("acme/tool\n")
	s.code(0, "setup")
	if !strings.Contains(s.out.String(), "✓ Repository      acme/tool, in "+clone) {
		t.Fatal(s.out.String())
	}
	// In a checkout, a no goes on to the question.
	s.app.Cwd, s.app.In = s.repo, strings.NewReader("n\nacme/tool\n")
	s.code(0, "setup")
	if !strings.Contains(s.out.String(), "✓ Repository      acme/tool, in "+clone) || strings.Contains(s.out.String(), "✓ Repository      acme/app") {
		t.Fatal(s.out.String())
	}

	// Named again, the clone that is there is used.
	s.app.Cwd, s.app.In = s.home, strings.NewReader("acme/tool\n")
	s.code(0, "setup")
	s.app.Cwd, s.app.In = s.home, strings.NewReader("other/tool\nnot a repo\n../x\n")
	s.code(1, "setup")
	if !strings.Contains(s.out.String(), "already exists and is not a checkout of other/tool") {
		t.Fatal(s.out.String())
	}
}

// An image built earlier, by hand or before an update, is prepared too.
func TestSetupPreparesABuiltImage(t *testing.T) {
	s := newSetupRig(t)
	s.saved, s.login, s.imageReady, s.app.In = "x", "own", true, strings.NewReader("y\n")
	s.code(0, "setup")
	if s.builds != 0 || s.prepares != 1 {
		t.Fatalf("builds %d prepares %d", s.builds, s.prepares)
	}
	s.app.Prepare = func(context.Context) error { return errors.New("no space left") }
	// Built before or just now, the failure is told as it is, without blaming the internet.
	for _, built := range []bool{true, false} {
		s.imageReady, s.app.In = built, strings.NewReader("y\n")
		s.code(1, "setup")
		got := s.errb.String()
		if !strings.Contains(got, "could not be prepared for your user: no space left. Run `hexaship setup` again.") || strings.Contains(got, "internet") {
			t.Fatalf("built %v: %s", built, got)
		}
	}
}

func TestSetupWithTheApp(t *testing.T) {
	s := newSetupRig(t)
	s.saved, s.imageReady, s.app.In = "x", true, strings.NewReader("y\napp\n")
	created := false
	s.app.SetupApp = func(context.Context, func(string)) error { created = true; return nil }
	s.app.UseGitHub = func(context.Context, string) (string, error) { return "https://github.test/install", nil }
	s.code(0, "setup")
	before, after, _ := strings.Cut(s.out.String(), "Not ready. Next:")
	if !strings.HasPrefix(after, "\n  install the Hexaship App on this repo (the link is above)\n") || strings.Contains(s.out.String(), "\nReady. Next") {
		t.Errorf("the ending says Ready with the App not installed:\n%s", s.out)
	}
	if !created || !strings.Contains(before, "! Install the App on this repo: https://github.test/install") {
		t.Fatalf("created %v\n%s", created, s.out)
	}
}

func TestSetupTriesTheChosenLogin(t *testing.T) {
	s := newSetupRig(t)
	s.saved, s.imageReady, s.login = "x", true, "app"
	s.app.UseGitHub = func(context.Context, string) (string, error) { return "https://github.test/install", nil }
	s.app.In = strings.NewReader("y\n")
	s.code(0, "setup")
	before, after, _ := strings.Cut(s.out.String(), "Not ready. Next:")
	if !strings.Contains(after, "install the Hexaship App on this repo") {
		t.Errorf("the ending says Ready with the App not installed:\n%s", s.out)
	}
	if !strings.Contains(before, "! Install the App on this repo: https://github.test/install") || strings.Contains(s.errb.String(), "own or app") {
		t.Fatalf("%s %s", s.out, s.errb)
	}

	s.login = "own"
	s.app.UseGitHub = func(context.Context, string) (string, error) { return "", errors.New("sam cannot push to acme/app") }
	s.app.In = strings.NewReader("y\n")
	s.code(1, "setup")
	if !strings.Contains(s.errb.String(), "sam cannot push to acme/app") {
		t.Fatal(s.errb.String())
	}
}

func TestSetupRefuses(t *testing.T) {
	s := newSetupRig(t)
	s.tty = false
	s.code(2, "setup")
	if !strings.Contains(s.errb.String(), "run it in a terminal") {
		t.Fatal(s.errb.String())
	}
	s.tty, s.envVar = true, []string{"HEXASHIP_AGENT=1"}
	s.code(1, "setup")
	s.envVar = nil
	s.code(2, "setup", "--json")

	// A cut token is not saved, however long, and what was typed is never repeated.
	s.app.In = strings.NewReader(fakeToken[:60] + "\n" + fakeToken[:100] + "\n" + fakeToken[:107] + "\n")
	s.code(1, "setup")
	s.noToken()
	if s.saved != "" || !strings.Contains(s.errb.String(), "No token was saved") {
		t.Fatalf("%q %s", s.saved, s.errb)
	}

	// Ctrl-C at a question ends it.
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer write.Close()
	s.saved = "x"
	s.app.In = io.Reader(struct{ io.Reader }{read})
	stopped, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	s.errb.Reset()
	if code := s.app.Run(stopped, []string{"setup"}); code != 1 || !strings.Contains(s.errb.String(), "Stopped") {
		t.Fatalf("%d %s", code, s.errb)
	}
}

// shared is a buffer a test can watch while setup writes to it.
type shared struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *shared) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *shared) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// onTerminal runs setup with a real terminal as its input, far enough along that the token is the first thing asked.
type onTerminal struct {
	*setupRig
	master, terminal *os.File
	said             shared
	done             chan int
}

func startOnTerminal(t *testing.T, ctx context.Context) *onTerminal {
	master, terminal := openPTY(t)
	// The check can see an echo: typed with echo on, it comes back.
	if _, err := master.WriteString("seen\n"); err != nil {
		t.Fatal(err)
	}
	if got := drain(master); !strings.Contains(got, "seen") {
		t.Skipf("this terminal does not echo: %q", got)
	}
	if _, err := terminal.Read(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	o := &onTerminal{setupRig: newSetupRig(t), master: master, terminal: terminal, done: make(chan int, 1)}
	o.login, o.imageReady = "own", true
	o.fake("claude", `echo "signed in"`) // no token to read: the paste is asked for
	o.app.In, o.app.Out, o.app.Err, o.app.TTY = terminal, &o.said, &o.said, true
	go func() { o.done <- o.app.Run(ctx, []string{"setup"}) }()
	return o
}

// waitFor waits until setup has said text n times.
func (o *onTerminal) waitFor(text string, n int) {
	o.t.Helper()
	for range 1000 {
		if strings.Count(o.said.String(), text) >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	o.t.Fatalf("never said %q %d times:\n%s", text, n, o.said.String())
}

func (o *onTerminal) typeIn(s string) {
	o.t.Helper()
	if _, err := o.master.WriteString(s); err != nil {
		o.t.Fatal(err)
	}
}

// ends waits for setup and checks the token was never shown and the terminal echoes again.
func (o *onTerminal) ends(code int) {
	o.t.Helper()
	select {
	case got := <-o.done:
		if got != code {
			o.t.Fatalf("exit %d, want %d\n%s", got, code, o.said.String())
		}
	case <-time.After(20 * time.Second):
		o.t.Fatalf("setup did not end:\n%s", o.said.String())
	}
	if got := drain(o.master); strings.Contains(got, "Ab3_") {
		o.t.Fatalf("echoed: %q", got)
	}
	if strings.Contains(o.said.String(), "Ab3_Ab3_") {
		o.t.Fatalf("the token was printed:\n%s", o.said.String())
	}
	tio, err := unix.IoctlGetTermios(int(o.terminal.Fd()), unix.TCGETS)
	if err != nil || tio.Lflag&unix.ECHO == 0 || tio.Lflag&unix.ICANON == 0 {
		o.t.Fatalf("the terminal was not put back: %v", err)
	}
}

const paste = "Paste the token"

// On a real terminal the token is not echoed, and one that broke over two lines is read whole.
func TestSetupTokenPasted(t *testing.T) {
	for name, typed := range map[string][]string{
		"one line":              {fakeToken + "\n"},
		"wrapped":               {fakeToken[:100] + "\n" + fakeToken[100:] + "\n"},
		"wrapped, Enter later":  {fakeToken[:100] + "\n  " + fakeToken[100:], "\n"},
		"wrapped, with returns": {fakeToken[:50] + "\r" + fakeToken[50:] + "\r"},
		"bracketed paste":       {"\x1b[200~" + fakeToken + "\x1b[201~\n"},
		"a slip rubbed out":     {"x\x7f" + fakeToken + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			o := startOnTerminal(t, ctx)
			o.waitFor(paste, 1)
			for i, part := range typed {
				if i > 0 {
					time.Sleep(500 * time.Millisecond) // longer than the silence that ends a paste
				}
				o.typeIn(part)
			}
			o.waitFor("Work on acme/app", 1)
			o.typeIn("y\n")
			o.ends(0)
			if o.saved != fakeToken {
				t.Fatalf("saved %q", o.saved)
			}
		})
	}
}

func TestSetupTokenCutShortOnATerminal(t *testing.T) {
	o := startOnTerminal(t, ctx)
	for i := range 3 {
		o.waitFor(paste, i+1)
		o.typeIn(fakeToken[:100] + "\n")
	}
	o.ends(1)
	if o.saved != "" {
		t.Fatalf("saved %q", o.saved)
	}
}

// The Enter a person presses a second after pasting, when the next question is already up, answers nothing.
func TestSetupStrayEnterDoesNotChooseTheRepo(t *testing.T) {
	o := startOnTerminal(t, ctx)
	o.waitFor(paste, 1)
	o.typeIn(fakeToken + "\n")
	time.Sleep(time.Second)
	o.waitFor("Work on acme/app", 1)
	o.typeIn("\n")
	o.waitFor("Work on acme/app", 2) // asked again
	time.Sleep(500 * time.Millisecond)
	if len(o.done) != 0 || strings.Contains(o.said.String(), "✓ Repository      acme/app") {
		t.Fatalf("the Enter chose the repo:\n%s", o.said.String())
	}
	o.typeIn("y\n")
	o.ends(0)
}

func TestSetupTokenRefusedThenPasted(t *testing.T) {
	o := startOnTerminal(t, ctx)
	o.waitFor(paste, 1)
	o.typeIn(fakeToken[:100] + "\n")
	o.waitFor(paste, 2)
	if !strings.Contains(o.said.String(), "hexaship init --claude-token-file -") {
		t.Fatalf("no other way offered:\n%s", o.said.String())
	}
	o.typeIn(fakeToken + "\n")
	o.waitFor("Work on acme/app", 1)
	o.typeIn("y\n")
	o.ends(0)
	if o.saved != fakeToken {
		t.Fatalf("saved %q", o.saved)
	}
}

func TestSetupCtrlDAtTheToken(t *testing.T) {
	o := startOnTerminal(t, ctx)
	o.waitFor(paste, 1)
	o.typeIn(fakeToken[:40] + "\x04")
	o.ends(1)
	if o.saved != "" || !strings.Contains(o.said.String(), "Stopped") {
		t.Fatalf("saved %q\n%s", o.saved, o.said.String())
	}
}

// Ctrl-C, Ctrl-\ and a closed window cancel the context (cmd/hexaship): the terminal must echo again after.
func TestSetupStoppedAtTheTokenPutsEchoBack(t *testing.T) {
	stopped, cancel := context.WithCancel(ctx)
	defer cancel()
	o := startOnTerminal(t, stopped)
	o.waitFor(paste, 1)
	if tio, err := unix.IoctlGetTermios(int(o.terminal.Fd()), unix.TCGETS); err != nil || tio.Lflag&unix.ECHO != 0 {
		t.Fatalf("echo is on at the prompt: %v", err)
	}
	o.typeIn(fakeToken[:40])
	cancel()
	o.ends(1)
	if o.saved != "" {
		t.Fatalf("saved %q", o.saved)
	}
}

func openPTY(t *testing.T) (master, terminal *os.File) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("no pseudo terminal here: %v", err)
	}
	master = os.NewFile(uintptr(fd), "ptmx")
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { terminal.Close() })
	return master, terminal
}

// drain reads what the terminal has sent back so far.
func drain(master *os.File) string {
	var all strings.Builder
	b := make([]byte, 4096)
	for {
		_ = master.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, err := master.Read(b)
		all.Write(b[:n])
		if err != nil {
			return all.String()
		}
	}
}

// Ctrl-C says how to carry on, not "context canceled" or advice to read what podman said. Only a stop at gh's question or
// device code, where nothing has changed yet, says that nothing was changed.
func TestSetupStopped(t *testing.T) {
	for name, atGH := range map[string]bool{"at gh's device code": true, "downloading": false} {
		s := newSetupRig(t)
		s.login, s.saved = "own", "x"
		c, cancel := context.WithCancel(context.Background())
		s.app.Install = func(ctx context.Context, _ io.Writer, allow, _ func(context.Context) bool, _ bool) error {
			if atGH {
				s.fake("gh", "sleep 0.3; exit 130") // the device code, until Ctrl-C reaches gh too
				go func() { time.Sleep(100 * time.Millisecond); cancel() }()
				allow(ctx)
			} else {
				cancel()
			}
			<-ctx.Done()
			return ctx.Err()
		}
		s.app.In = strings.NewReader("y\nyes\n")
		s.out.Reset()
		s.errb.Reset()
		s.app.TTY = true
		code := s.app.Run(c, []string{"setup"})
		cancel()
		all := s.out.String() + s.errb.String()
		if code == 0 || !strings.Contains(all, "To carry on, run: hexaship setup") || strings.Contains(all, "context canceled") ||
			strings.Contains(all, "podman said") || strings.Contains(all, "Nothing was changed") != atGH {
			t.Errorf("%s: exit %d, said:\n%s", name, code, all)
		}
	}
}
