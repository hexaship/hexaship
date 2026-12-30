//go:build linux

package cli_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/cli"
)

// layoutRun runs setup at a terminal with the layout on, like setup_test's TestSetup, and returns what was printed.
func layoutRun(t *testing.T, env ...string) (string, *setupRig) {
	return layoutRunWith(t, nil, env...)
}

// layoutRunCodex is layoutRun with Codex installed too.
func layoutRunCodex(t *testing.T, env ...string) string {
	s := newSetupRig(t)
	s.fake("codex", "exit 1")
	s.h.Work.Profile = ""
	s.app.OutTTY = true
	s.envVar = append([]string{"HEXASHIP_PATH_ADD=/h/.local/bin"}, env...)
	s.app.In = strings.NewReader("both\n" + fakeToken + "\n\ny\nmaybe\nOwn\n")
	t.Setenv("CODEX_HOME", t.TempDir()) // both: codex must be signed in
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "auth.json"), []byte(chatGPTLogin), 0o600); err != nil {
		t.Fatal(err)
	}
	s.code(0, "setup")
	return s.out.String()
}

// layoutRunWith is layoutRun with a different Install, which is given the screen writer and what a terminal run gives it.
func layoutRunWith(t *testing.T, install func(s *setupRig, ctx context.Context, out io.Writer) error, env ...string) (string, *setupRig) {
	s := newSetupRig(t)
	if install != nil {
		s.app.Install = func(ctx context.Context, out io.Writer, _ func(context.Context) bool, _ bool) error {
			s.builds++
			return install(s, ctx, out)
		}
	}
	s.h.Work.Profile = ""
	s.app.OutTTY = true
	s.envVar = append([]string{"HEXASHIP_PATH_ADD=/h/.local/bin"}, env...)
	s.app.In = strings.NewReader("both\n" + fakeToken + "\n\ny\nmaybe\nOwn\n")
	t.Setenv("CODEX_HOME", t.TempDir()) // both: codex must be signed in
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "auth.json"), []byte(chatGPTLogin), 0o600); err != nil {
		t.Fatal(err)
	}
	s.code(0, "setup")
	return s.out.String(), s
}

func TestSetupLayoutAtATerminal(t *testing.T) {
	out, s := layoutRun(t, "NO_COLOR=1")
	s.noToken()
	for _, want := range []string{"┌", "Hexaship 1.2.3 · Setup", "Step 1 of 5 · Coding agent sign-in", "Step 2 of 5 · Repository",
		"Step 3 of 5 · GitHub login", "Step 4 of 5 · The box", "Step 5 of 5 · Check settings", "✓ Claude sign-in", "✓ Ready in ", "Use it from your agent (easiest)", "/hexaship <what you want>", "claude plugin install hexaship", "Or from the command line", "hexaship inbox", "Dashboard  run `hexaship dashboard`, then open the link it prints (port 7410)", "Full log   "} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	// The moving line redraws in place on a terminal; that is the only escape code NO_COLOR leaves.
	if strings.Contains(strings.ReplaceAll(out, "\r\x1b[2K", ""), "\x1b") {
		t.Fatalf("NO_COLOR, yet colour codes:\n%q", out)
	}
	// Each step has a blank line before it.
	if strings.Count(out, "\n\n  Step ") != 5 {
		t.Fatalf("a step has no blank line before it:\n%s", out)
	}
	// The log is named, exists, and has what the install said.
	i := strings.Index(out, "Full log   ")
	path := strings.TrimSpace(out[i+len("Full log   "):])
	if !strings.HasPrefix(path, filepath.Join(s.home, ".local/state/hexaship")+"/setup-") {
		t.Fatal(path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "Ab3_Ab3_") {
		t.Fatal("the token is in the log")
	}
}

// The Ready screen shows only what is real: connect lines for an agent that is not connected, none for one that is, no Codex
// lines when Codex is not installed.
func TestReadyScreenAtATerminal(t *testing.T) {
	out, _ := layoutRun(t, "NO_COLOR=1")
	if strings.Contains(out, "Codex") || strings.Contains(out, "Ready. Next:") {
		t.Fatalf("codex is not installed here:\n%s", out)
	}
	for _, cmd := range []string{"hexaship build", "hexaship plan", "hexaship status", "hexaship show", "hexaship dashboard", "hexaship inbox", "hexaship approve", "hexaship reject", "hexaship doctor", "hexaship resume"} {
		if !strings.Contains(out, cmd) {
			t.Fatalf("no %q:\n%s", cmd, out)
		}
	}
	if !strings.Contains(out, "First, run:") || !strings.Contains(out, `export PATH="/h/.local/bin:$PATH"`) {
		t.Fatalf("the steps before the first job are gone:\n%s", out)
	}
	cod := layoutRunCodex(t, "NO_COLOR=1")
	for _, want := range []string{`Codex, in `, `"Use Hexaship to <what you want>"`, "codex mcp add hexaship -- hexaship mcp"} {
		if !strings.Contains(cod, want) {
			t.Fatalf("no %q:\n%s", want, cod)
		}
	}
	cli.SetConnected(func(context.Context, string) bool { return true })
	defer cli.SetConnected(nil)
	out, _ = layoutRun(t, "NO_COLOR=1")
	if strings.Contains(out, "Connect Claude Code once") {
		t.Fatalf("says to connect a connected agent:\n%s", out)
	}
}

// The dashboard offer: asked once at a terminal, default no. Only yes starts it and says it runs until Ctrl-C; Enter, no or
// no answer leaves it off and prints the command. Without a terminal nothing is asked.
func TestSetupOffersTheDashboardAtATerminal(t *testing.T) {
	for name, c := range map[string]struct {
		answer  string
		started bool
	}{"no by default": {"\n", false}, "yes": {"y\n", true}, "no": {"n\n", false}, "no answer": {"", false}} {
		started := false
		defer cli.SetDashboard(func(context.Context) (int, error) { started = true; return 0, nil })()
		s := newSetupRig(t)
		s.h.Work.Profile = ""
		s.app.OutTTY = true
		s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n" + c.answer)
		s.code(0, "setup")
		out := s.out.String()
		if !strings.Contains(out+s.errb.String(), "Open the dashboard now? It keeps this terminal until Ctrl-C. [y/N]") {
			t.Fatalf("%s: not asked:\n%s", name, out)
		}
		if started != c.started || strings.Contains(out, "until you press Ctrl-C") != c.started {
			t.Fatalf("%s: started=%v\n%s", name, started, out)
		}
		if !c.started && c.answer != "" && !strings.Contains(out, "Start the dashboard any time with: hexaship dashboard") {
			t.Fatalf("%s: no command printed:\n%s", name, out)
		}
	}
	started := false
	defer cli.SetDashboard(func(context.Context) (int, error) { started = true; return 0, nil })()
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\ny\n")
	s.code(0, "setup")
	if started || strings.Contains(s.out.String()+s.errb.String(), "Open the dashboard now?") {
		t.Fatal("asked or started without a terminal")
	}
}

// The proposed check settings are said in words, with where they are saved; the JSON is not printed, and a command with an
// & in it is never written as \u0026.
func TestSetupSummarisesTheCheckSettings(t *testing.T) {
	b, _ := cli.JSONIndent(map[string]string{"start": "a && b < c"})
	if !strings.Contains(string(b), "a && b < c") || strings.Contains(string(b), `\u`) || strings.HasSuffix(string(b), "\n") {
		t.Fatalf("%s", b)
	}
	out, _ := layoutRun(t, "NO_COLOR=1")
	for _, want := range []string{"Proposed check settings:", "build   make", "start   make run", "tests   make test", "Saved to /", "profiles/acme/app.json (test values only in env",
		"If this is wrong, edit that file, or delete it and run `hexaship init` to propose again."} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `"build":`) || strings.Contains(out, "{") {
		t.Fatalf("raw JSON on the screen:\n%s", out)
	}
}

func TestSetupBoxPreparedLine(t *testing.T) {
	out, _ := layoutRun(t, "NO_COLOR=1")
	if !strings.Contains(out, "✓ Box already prepared for your user") || strings.Contains(out, "about 15 minutes on a small machine") {
		t.Fatalf("%s", out)
	}
	defer cli.SetPrepareSlow(0)()
	out, _ = layoutRun(t, "NO_COLOR=1")
	if !strings.Contains(out, "✓ Box prepared for your user") {
		t.Fatalf("%s", out)
	}
}

// The check list is shown once, with or without the layout.
func TestSetupShowsTheCheckListOnce(t *testing.T) {
	for _, tty := range []bool{false, true} {
		s := newSetupRig(t)
		s.h.Work.Profile = ""
		s.app.OutTTY = tty
		s.envVar = []string{"NO_COLOR=1"}
		s.app.Doctor = func() []cli.Tool {
			return []cli.Tool{{Name: "git", OK: true, Detail: "2.5"}, {Name: "GitHub sign-in", OK: true, Detail: "x"}, {Name: "containers", OK: s.imageReady}, {Name: "coding tools", OK: true, Detail: "claude"}}
		}
		s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n")
		s.code(0, "setup")
		if n := strings.Count(s.out.String(), "✓ Git "); n != 1 {
			t.Fatalf("tty=%v: %d times:\n%s", tty, n, s.out)
		}
	}
}

func TestSetupLayoutColourKeepsTheWords(t *testing.T) {
	coloured, _ := layoutRun(t)
	if !strings.Contains(coloured, "\x1b[32m✓\x1b[0m") {
		t.Fatalf("no green mark:\n%q", coloured)
	}
	plain, _ := layoutRun(t, "NO_COLOR=1")
	strip := func(s string) string {
		var b strings.Builder
		in := false
		for _, c := range s {
			switch {
			case c == '\x1b':
				in = true
			case in && c == 'm':
				in = false
			case !in:
				b.WriteRune(c)
			}
		}
		return b.String()
	}
	norm := func(s string) string { // the log path has a date and the two runs have different homes
		i := strings.Index(s, "Full log")
		return s[:i]
	}
	// The homes differ, so compare up to the log line and drop the path words that carry them.
	redraw := func(s string) string { return strings.ReplaceAll(s, "\r\x1b[2K", "") }
	a, b := norm(strip(redraw(coloured))), norm(redraw(plain))
	if len(a) == 0 || strings.Count(a, "\n") != strings.Count(b, "\n") {
		t.Fatalf("colour changes the lines:\n%s\n---\n%s", a, b)
	}
}

func TestSetupWithoutTerminalOutputIsAsBefore(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n")
	s.code(0, "setup")
	out := s.out.String()
	if strings.Contains(out, "Step 1 of") || strings.Contains(out, "┌") || strings.Contains(out, "Full log") || strings.Contains(out, "\x1b") {
		t.Fatalf("the layout is on without a terminal:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(s.home, ".local/state/hexaship")); err == nil {
		t.Fatal("a log was made without the layout")
	}
}

// HEXASHIP_TRANSCRIPT=<dir> go test ./internal/cli -run SetupTranscript keeps what a run looks like, with and without colour.
func TestSetupTranscript(t *testing.T) {
	defer transcriptS3S5(t)
	dir := os.Getenv("HEXASHIP_TRANSCRIPT")
	if dir == "" {
		t.Skip("set HEXASHIP_TRANSCRIPT to a folder to keep one")
	}
	for name, env := range map[string][]string{"setup-colour.ansi.txt": nil, "setup-plain.txt": {"NO_COLOR=1"}} {
		out, _ := layoutRun(t, env...)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// downloadsLikePodman is an Install that says what the real one says at a terminal: Hexaship's sentence to out, podman's
// lines to the log, and the figure so far to the moving line.
func downloadsLikePodman(s *setupRig, ctx context.Context, out io.Writer) error {
	p := box.ProgressFrom(ctx)
	if p == nil {
		panic("no progress at a terminal")
	}
	io.WriteString(out, "Downloading the ready-made image, a few GB; on a slow line this takes 20 minutes or more\n")
	// What podman 5.7 prints through a pipe: one line per layer at the start, then the config and the manifest.
	io.WriteString(p.Log, "Trying to pull ghcr.io/x@sha256:abc\nGetting image source signatures\nCopying blob sha256:aaaaaaaaaaaa\n")
	p.Update("Downloading the box · 1.2 GB")
	time.Sleep(450 * time.Millisecond)
	io.WriteString(p.Log, "Copying config sha256:bbbbbbbbbbbb\nWriting manifest to image destination\n")
	s.imageReady = true
	return nil
}

func TestSetupBoxStepAtATerminal(t *testing.T) {
	out, s := layoutRunWith(t, downloadsLikePodman, "NO_COLOR=1")
	for _, raw := range []string{"Trying to pull", "Copying blob", "Writing manifest"} {
		if strings.Contains(out, raw) {
			t.Fatalf("podman's %q reached the screen:\n%s", raw, out)
		}
	}
	for _, want := range []string{"Downloading the ready-made image, a few GB", "Getting the box", "Downloading the box · 1.2 GB", "✓ Box ready"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	i := strings.Index(out, "Full log   ")
	b, err := os.ReadFile(strings.TrimSpace(out[i+len("Full log   "):]))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Copying blob sha256:aaaaaaaaaaaa", "Writing manifest"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("the log lacks %q:\n%s", want, b)
		}
	}
	_ = s
}

// Without a terminal podman's lines and the plain text are as they were: the writer Install gets has everything.
func TestSetupBoxStepWithoutATerminalKeepsTheOutput(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.app.Install = func(ctx context.Context, out io.Writer, _ func(context.Context) bool, _ bool) error {
		if box.ProgressFrom(ctx) != nil {
			t.Error("progress without a terminal")
		}
		io.WriteString(out, "Copying blob x\n")
		s.imageReady = true
		return nil
	}
	s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n")
	s.code(0, "setup")
	if !strings.Contains(s.errb.String(), "Copying blob x") {
		t.Fatalf("podman's line is gone:\n%s\n%s", s.errb.String(), s.out.String())
	}
}

// errorRun runs setup at a terminal with an Install that fails with err, and returns the screen, the exit code and the rig.
func errorRun(t *testing.T, err error, env ...string) (string, *setupRig) {
	t.Helper()
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.app.OutTTY = true
	s.envVar = append([]string{"NO_COLOR=1"}, env...)
	s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, bool) error {
		return err
	}
	s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n")
	s.code(1, "setup")
	return s.out.String() + s.errb.String(), s
}

// wantProblem checks the shape rules 7 and 8 ask for: what happened, a blank line, the fix indented, an alternative, the log.
func wantProblem(t *testing.T, out string, what string, fix ...string) {
	t.Helper()
	i := strings.Index(out, "✕ "+what)
	if i < 0 {
		t.Fatalf("no %q in:\n%s", what, out)
	}
	rest := out[i:]
	if !strings.Contains(rest, "\n\n       Fix") {
		t.Fatalf("the fix is not set apart after a blank line:\n%s", rest)
	}
	for _, f := range append(fix, "Log:  ") {
		if !strings.Contains(rest, "     "+f) {
			t.Fatalf("missing indented %q in:\n%s", f, rest)
		}
	}
	if strings.Contains(out, "podman said above") || strings.Contains(out, "Read what") {
		t.Fatalf("points at output that is not on the screen:\n%s", out)
	}
	if strings.Count(out, what) != 1 {
		t.Fatalf("said twice:\n%s", out)
	}
}

func TestSetupErrorDownloadRefused(t *testing.T) {
	out, _ := errorRun(t, &box.NotBuilt{Why: errors.New("ghcr.io refused the download")})
	wantProblem(t, out, "Can't download the box: ghcr.io refused the download.",
		"Fix:  check the internet works", "Or build it here instead, about 15 minutes:  hexaship setup --build-image")
	if strings.Contains(out, "gh auth") || strings.Contains(out, "private") || strings.Contains(out, "read:packages") {
		t.Fatalf("sign-in advice for a public image:\n%s", out)
	}
}

func TestSetupErrorOffline(t *testing.T) {
	out, _ := errorRun(t, &box.NotBuilt{Why: errors.New("ghcr.io could not be reached")})
	wantProblem(t, out, "Can't download the box: ghcr.io could not be reached.", "Fix:  check the internet works", "Or build it here instead")
}

func TestSetupErrorRateLimited(t *testing.T) {
	out, _ := errorRun(t, &box.NotBuilt{Why: box.ErrLimited})
	wantProblem(t, out, "Can't download the box: ghcr.io is limiting downloads", "Fix:  wait a while, then run:  hexaship setup", "Or build it here instead")
	if strings.Contains(out, "check the internet") {
		t.Fatal(out)
	}
}

func TestSetupErrorBuildFailed(t *testing.T) {
	out, _ := errorRun(t, &box.BuildFailed{Err: errors.New("exit status 125"), Tail: []string{"E: Unable to locate package x"}})
	// No build log file: its last lines are on the screen, so the cause is never lost.
	wantProblem(t, out, "The box did not build here: exit status 125.", "Fix:  read the last lines of the build log", "  E: Unable to locate package x", "Or see what else is off:  hexaship doctor")
	out, _ = errorRun(t, &box.BuildFailed{Err: errors.New("exit status 125"), Log: "/l/build.log", Tail: []string{"E: Unable to locate package x"}})
	wantProblem(t, out, "The box did not build here: exit status 125.", "Build log:  /l/build.log")
}

func TestSetupErrorOther(t *testing.T) {
	out, _ := errorRun(t, errors.New("podman is not installed"))
	wantProblem(t, out, "The box could not be set up: podman is not installed.", "Fix:  check that podman works", "Or see what else is off")
}

func TestSetupErrorPrepareFailed(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.app.OutTTY = true
	s.envVar = []string{"NO_COLOR=1"}
	s.app.Prepare = func(context.Context) error { return errors.New("box: podman create: Error: no space left on device") }
	s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n")
	s.code(1, "setup")
	out := s.out.String() + s.errb.String()
	// The cause is on the screen, not a guess at it.
	wantProblem(t, out, "The box could not be made ready for your user: box: podman create: Error: no space left on device.", "Fix:  fix what it says", "Or see what else is off")
	i := strings.Index(out, "Log:  ")
	b, _ := os.ReadFile(strings.TrimSpace(strings.SplitN(out[i+len("Log:  "):], "\n", 2)[0]))
	if !strings.Contains(string(b), "no space left on device") {
		t.Fatalf("the log lacks what podman said:\n%s", b)
	}
}

// Without the layout the words are the ones setup always said.
func TestSetupErrorWithoutTerminalIsAsBefore(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.app.Install = func(context.Context, io.Writer, func(context.Context) bool, bool) error {
		return &box.NotBuilt{Why: errors.New("ghcr.io refused the download")}
	}
	s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n")
	s.code(1, "setup")
	if !strings.Contains(s.errb.String(), "The image was not installed:") || strings.Contains(s.out.String()+s.errb.String(), "✕") {
		t.Fatalf("%s%s", s.out.String(), s.errb.String())
	}
}

// transcriptS3S5 keeps the box step with its moving line and one error, as plain text: the redraws are shown as lines.
func transcriptS3S5(t *testing.T) {
	dir := os.Getenv("HEXASHIP_TRANSCRIPT")
	if dir == "" {
		return
	}
	shown := func(s string) string { return strings.ReplaceAll(s, "\r\x1b[2K", "\n") }
	out, _ := layoutRunWith(t, downloadsLikePodman, "NO_COLOR=1")
	if err := os.WriteFile(filepath.Join(dir, "setup-plain-s3.txt"), []byte(shown(out)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ = errorRun(t, &box.NotBuilt{Why: errors.New("ghcr.io refused the download")})
	out, _, _ = strings.Cut(out, "Paste the token here") // what the test's reader leaves after the exit is not on a screen
	if err := os.WriteFile(filepath.Join(dir, "error-s5.txt"), []byte(shown(out)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// On a narrow terminal nothing is wider than the screen, or the moving line's redraw would leave rows behind.
func TestSetupLayoutOnANarrowTerminal(t *testing.T) {
	out, _ := layoutRunWith(t, downloadsLikePodman, "NO_COLOR=1", "COLUMNS=50")
	for _, seg := range strings.Split(out, "\r\x1b[2K")[1:] { // each redraw, up to the next one
		first, _, _ := strings.Cut(seg, "\n")
		if strings.Contains(first, "Downloading the box") || strings.Contains(first, "Preparing") {
			if n := len([]rune(first)); n > 49 {
				t.Fatalf("a moving line of %d columns on a 50 column terminal: %q", n, first)
			}
		}
	}
	if !strings.Contains(out, "┌") || strings.Contains(out, "┌"+strings.Repeat("─", 64)) {
		t.Fatalf("the box is not fitted:\n%s", out)
	}
}

func TestSetupLayoutOnAVeryNarrowTerminalHasNoMovingLine(t *testing.T) {
	out, _ := layoutRunWith(t, downloadsLikePodman, "NO_COLOR=1", "COLUMNS=30")
	if strings.Contains(out, "\r\x1b[2K") || strings.Contains(out, "Downloading the box ·") {
		t.Fatalf("a moving line on 30 columns:\n%q", out)
	}
	if !strings.Contains(out, "✓ Box ready") {
		t.Fatalf("no finished line:\n%s", out)
	}
}

// A setup that stops on an error still says where the log is, once.
func TestSetupErrorNamesTheLogOnce(t *testing.T) {
	s := newSetupRig(t)
	s.h.Work.Profile = ""
	s.app.OutTTY = true
	s.envVar = []string{"NO_COLOR=1"}
	s.app.GitHubLogin = func() (string, error) { return "", errors.New("gh broke") }
	s.app.In = strings.NewReader(fakeToken + "\n\ny\nmaybe\nOwn\n")
	s.code(1, "setup")
	out := s.out.String() + s.errb.String()
	if strings.Count(out, "Full log   ") != 1 || !strings.Contains(out, "gh broke") || strings.Index(out, "gh broke") > strings.Index(out, "Full log") {
		t.Fatalf("%s", out)
	}
}

func TestSetupProposalIsIndentedAndRowsAreNotRepeated(t *testing.T) {
	out, _ := layoutRun(t, "NO_COLOR=1")
	if strings.Contains(out, "\n{\n") || strings.Contains(out, "\nFile: ") || strings.Contains(out, "\nProposed ") {
		t.Fatalf("text at the left edge of the layout:\n%s", out)
	}
	i := strings.Index(out, "Step 5 of 5")
	if strings.Contains(out[i:], "Containers") {
		t.Fatalf("step 5 repeats the container row:\n%s", out[i:])
	}
}
