//go:build linux

package cli_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A token with no short repeats, so that any piece of it on the screen is told.
var madeToken = func() string {
	var b strings.Builder
	b.WriteString("sk-ant-oat01-")
	for i := 0; b.Len() < 113; i++ {
		fmt.Fprintf(&b, "%dQz_", i*7)
	}
	return b.String()[:113]
}()

func startCapture(t *testing.T, ctx context.Context, claude string) *onTerminal {
	master, terminal := openPTY(t)
	o := &onTerminal{setupRig: newSetupRig(t), master: master, terminal: terminal, done: make(chan int, 1)}
	o.login, o.imageReady = "own", true
	o.fake("claude", `[ "$1" = setup-token ] || exit 1
`+claude)
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: 80, Row: 24}); err != nil {
		t.Fatal(err)
	}
	o.app.In, o.app.Out, o.app.Err, o.app.TTY, o.app.Screen = terminal, &o.said, &o.said, true, &o.said
	go func() { o.done <- o.app.Run(ctx, []string{"setup"}) }()
	return o
}

// unseen fails when 20 characters of the token in a row were shown, with escapes and line breaks between them or not.
func (o *onTerminal) unseen() {
	o.t.Helper()
	all := o.said.String()
	flat := strings.NewReplacer("\x1b[1B", "", "\x1b[32m", "", "\x1b[0m", "", "\r", "", "\n", "", " ", "").Replace(all)
	for i := 0; i+20 <= len(madeToken); i++ {
		if piece := madeToken[i : i+20]; strings.Contains(all, piece) || strings.Contains(flat, piece) {
			o.t.Fatalf("the token was shown:\n%q", all)
		}
	}
}

func TestSetupCapturesTheToken(t *testing.T) {
	head, tail := madeToken[:80], madeToken[80:]
	after := `
printf '\n\nStore this token securely.\n'`
	for name, claude := range map[string]string{
		"one line":                      `printf 'Your OAuth token:\n\n%s\n' ` + madeToken + after,
		"no heading":                    `printf '\033[32m%s\033[0m\n' ` + madeToken + after,
		"wrapped":                       fmt.Sprintf(`printf '\033[32m%%s\033[0m\n\033[32m%%s\033[0m\n' %s %s`, head, tail) + after,
		"wrapped by cursor moves":       fmt.Sprintf(`printf '%%s\r\033[1B%%s\r\033[1B\r\033[1BStore\033[1Cthis\n' %s %s`, head, tail),
		"split over reads":              fmt.Sprintf(`printf 'sk-a'; sleep 0.2; printf 'nt-oat01-%%s' %s; sleep 0.2; printf '%%s\n' %s`, head[13:], tail) + after,
		"drawn twice":                   fmt.Sprintf(`printf '%%s\r%%s\r\n' %s %s`, madeToken, madeToken) + after,
		"said again, wrapped otherwise": fmt.Sprintf(`printf '%%s\n\nexport CLAUDE_CODE_OAUTH_TOKEN=%%s\n%%s\n' %s %s %s`, madeToken, madeToken[:50], madeToken[50:]) + after,
		"left open": `printf '%s\n' ` + madeToken + `
sleep 60 & echo $! > "$HOME/child"
trap '' TERM
sleep 60`,
	} {
		t.Run(name, func(t *testing.T) {
			o := startCapture(t, ctx, `echo "Open https://claude.test/oauth and type the code:"
read code
[ "$code" = 1234 ] || exit 1
[ "$(stty size)" = "24 80" ] || exit 1
`+claude)
			o.waitFor("type the code", 1)
			o.typeIn("1234\r")
			o.waitFor("Work on acme/app", 1)
			o.typeIn("y\n")
			o.ends(0)
			o.unseen()
			if o.saved != madeToken {
				t.Fatalf("saved %q", o.saved)
			}
			if said := o.said.String(); !strings.Contains(said, "[token captured]") || !strings.Contains(said, "saved in /h/claude.token") || strings.Contains(said, paste) {
				t.Fatalf("%q", said)
			}
			if b, err := os.ReadFile(filepath.Join(o.home, "child")); err == nil { // what claude started is ended with it
				pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
				for i := 0; alive(pid); i++ {
					if i == 200 {
						t.Fatalf("process %d is still running", pid)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		})
	}
}

// alive says a process is running: a dead one waiting to be collected is not.
func alive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return err == nil && !strings.Contains(string(b), ") Z ")
}

// Window titles, clipboard writes and the like are never mirrored, whatever is in them.
func TestSetupCaptureDropsStrings(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(madeToken))
	o := startCapture(t, ctx, fmt.Sprintf(`printf 'before\033]0;%%s\007\033]52;c;%%s\033\\' %[1]s %[2]s
printf '\033'; sleep 0.2; printf ']0;%%s\007' %[1]s
printf '\033\033]0;%%s\007\033P%%s\033\\\033_%%s\033\\\033^%%s\007after\n' %[1]s %[1]s %[1]s %[1]s
printf '%%s\n' %[1]s`, madeToken, encoded))
	o.waitFor("Work on acme/app", 1)
	o.typeIn("y\n")
	o.ends(0)
	o.unseen()
	said := o.said.String()
	if o.saved != madeToken || !strings.Contains(said, "beforeafter") || strings.Contains(said, encoded[:20]) ||
		strings.Contains(said, "\x1b]") || strings.Contains(said, "\x1bP") || strings.Contains(said, "\x1b_") || strings.Contains(said, "\x1b^") {
		t.Fatalf("saved %q\n%q", o.saved, said)
	}
}

// A token that may be cut, or two that differ, are not saved: the paste is asked for.
func TestSetupCaptureInDoubt(t *testing.T) {
	long := madeToken + strings.Repeat("Wx9-", 10)[:37]
	other := madeToken[:100] + "ZZZZZZZZZZZZZ"
	for name, claude := range map[string]string{
		"a word on the row below":     fmt.Sprintf(`printf '%%s\n%%s\nDone\n' %s %s`, madeToken[:54], madeToken[54:]),
		"longer, in 40 columns":       fmt.Sprintf(`printf '%%s\n%%s\n%%s\n%%s\n' %s %s %s %s`, long[:40], long[40:80], long[80:120], long[120:]),
		"in doubt, claude stays open": fmt.Sprintf(`printf '%%s\n%%s\nDone\n' %s %s; trap '' TERM; sleep 60`, madeToken[:54], madeToken[54:]),
		"longer, its end beside text": fmt.Sprintf(`printf '%%s\n%%s\n%%s  Store this token\n' %s %s %s`, long[:60], long[60:120], long[120:]),
		"two that differ":             fmt.Sprintf(`printf '%%s\n\nexport CLAUDE_CODE_OAUTH_TOKEN=%%s\n%%s\n' %s %s %s`, madeToken, other[:50], other[50:]),
	} {
		t.Run(name, func(t *testing.T) {
			o := startCapture(t, ctx, `if [ -e "$HOME/again" ]; then exit 0; fi
: > "$HOME/again"
`+claude)
			o.waitFor(paste, 1)
			o.unseen()
			if o.saved != "" || !strings.Contains(o.said.String(), "opens once more") {
				t.Fatalf("saved %q\n%q", o.saved, o.said.String())
			}
			o.typeIn(madeToken + "\n")
			o.waitFor("Work on acme/app", 1)
			o.typeIn("y\n")
			o.ends(0)
			o.unseen()
			if o.saved != madeToken {
				t.Fatalf("saved %q", o.saved)
			}
		})
	}
}

// A stray escape that takes the token's first letter does not let the rest show.
func TestSetupCaptureStrayEscape(t *testing.T) {
	for name, before := range map[string]string{"bare": `\033`, "bracket": `\033[`} {
		t.Run(name, func(t *testing.T) {
			o := startCapture(t, ctx, `if [ -e "$HOME/again" ]; then exit 0; fi
: > "$HOME/again"
printf '`+before+`%s\n' `+madeToken)
			o.waitFor(paste, 1)
			o.unseen()
			if said := o.said.String(); !strings.Contains(said, "[token captured]") || !strings.Contains(said, "opens once more") {
				t.Fatalf("%q", said)
			}
			o.typeIn(madeToken + "\n")
			o.waitFor("Work on acme/app", 1)
			o.typeIn("y\n")
			o.ends(0)
			o.unseen()
		})
	}
}

// A token Hexaship hid and cannot read is never shown: claude is run again the plain way and the paste asked for.
func TestSetupCaptureCutShort(t *testing.T) {
	o := startCapture(t, ctx, `if [ -e "$HOME/again" ]; then exit 0; fi
: > "$HOME/again"
printf 'Your OAuth token:\n\n%s\n' `+madeToken[:60])
	o.waitFor(paste, 1)
	o.unseen()
	if !strings.Contains(o.said.String(), "opens once more") {
		t.Fatal(o.said.String())
	}
	o.typeIn(madeToken + "\n")
	o.waitFor("Work on acme/app", 1)
	o.typeIn("y\n")
	o.ends(0)
	o.unseen()
	if o.saved != madeToken {
		t.Fatalf("saved %q", o.saved)
	}
}

func TestSetupCaptureFallsBackToPaste(t *testing.T) {
	o := startCapture(t, ctx, `echo "signed in, no token here"`)
	o.waitFor(paste, 1)
	if !strings.Contains(o.said.String(), "could not read a token") || !strings.Contains(o.said.String(), "signed in, no token here") {
		t.Fatal(o.said.String())
	}
	o.typeIn(madeToken + "\n")
	o.waitFor("Work on acme/app", 1)
	o.typeIn("y\n")
	o.ends(0)
	o.unseen()
	if o.saved != madeToken {
		t.Fatalf("saved %q", o.saved)
	}
}

func TestSetupCaptureClaudeFails(t *testing.T) {
	o := startCapture(t, ctx, `exit 3`)
	o.ends(1)
	if o.saved != "" || !strings.Contains(o.said.String(), "did not finish") {
		t.Fatalf("saved %q\n%s", o.saved, o.said.String())
	}
}

// Ctrl-C is claude's to read; a signal to Hexaship ends claude. Either way the terminal is put back (ends checks it).
func TestSetupCaptureStopped(t *testing.T) {
	o := startCapture(t, ctx, `echo waiting; exec sleep 60`)
	o.waitFor("waiting", 1)
	o.typeIn("\x03")
	o.ends(1)

	stopped, cancel := context.WithCancel(ctx)
	defer cancel()
	o = startCapture(t, stopped, `echo waiting; exec sleep 60`)
	o.waitFor("waiting", 1)
	cancel()
	o.ends(1)
	if o.saved != "" || !strings.Contains(o.said.String(), "Stopped") {
		t.Fatalf("saved %q\n%s", o.saved, o.said.String())
	}
}
