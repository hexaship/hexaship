package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/term"
)

// setupStepCount is how many steps `hexaship setup` shows today. The installer's steps join it later, and this becomes 8.
const setupStepCount = 5

// startLayout turns on the boxed layout for this run when stdout is a terminal. Anywhere else, or when it is already on, setup
// prints what it always did, so scripts and tests that read it see no change.
func (a *App) startLayout(now time.Time) {
	if !a.OutTTY || a.ui != nil {
		return
	}
	raw := unwrapRaw(a.Out)
	a.uiStart = now
	var colsNow func() int
	if f, ok := raw.(*os.File); ok {
		colsNow = func() int { return winCols(f) }
	}
	a.ui = term.New(term.Options{Out: a.Out, Raw: raw, Color: a.coloured(a.Out), Moving: true, Cols: a.columns(raw), ColsNow: colsNow})
	if home, err := os.UserHomeDir(); err == nil {
		a.uiLog = term.OpenLog(term.StateDir(a.getenv, home), now)
	}
	host, _ := os.Hostname()
	a.ui.Header("Hexaship "+strings.TrimPrefix(a.Version, "v")+" · Setup",
		strings.Join(nonEmpty(host, osName(), "about 10 minutes the first time"), " · "))
}

// winCols asks the terminal how wide it is; tests replace it.
var winCols = terminalColumns

// unwrapRaw is the writer under the ones that drop control characters: the terminal itself, which is what has a width.
func unwrapRaw(w io.Writer) io.Writer {
	for {
		switch p := w.(type) {
		case plainWriter:
			w = p.w
		case *scrubbed:
			w = p.w
		default:
			return w
		}
	}
}

// columns is the width of the terminal: what it says, else $COLUMNS, else 0 for "wide enough".
func (a *App) columns(raw io.Writer) int {
	if f, ok := raw.(*os.File); ok {
		if n := winCols(f); n > 0 {
			return n
		}
	}
	n, _ := strconv.Atoi(a.getenv("COLUMNS"))
	return max(n, 0)
}

func (a *App) getenv(key string) string {
	for _, kv := range a.Env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return os.Getenv(key)
}

func nonEmpty(s ...string) []string {
	var out []string
	for _, x := range s {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// osName is "Ubuntu 26.04" on Linux, from os-release, and "macOS" or the plain GOOS elsewhere.
func osName() string {
	if runtime.GOOS == "darwin" {
		return "macOS"
	}
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	var name, ver string
	for _, l := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(l, "=")
		v = strings.Trim(v, `"`)
		switch k {
		case "NAME":
			name = v
		case "VERSION_ID":
			ver = v
		}
	}
	return strings.TrimSpace(name + " " + ver)
}

// step starts the next step of setup under its title. Without the layout it prints nothing: the lines that follow say it.
func (a *App) step(title string) {
	a.stepNo++
	a.lastItem = time.Now()
	if a.ui != nil {
		a.ui.Step(a.stepNo, setupStepCount, title)
	}
}

// say writes a line of explanation. With the layout it sits dimmed under the step; without, plain says what it always did.
func (a *App) say(plain, layout string) {
	if a.ui != nil {
		a.ui.Note(layout)
		return
	}
	fmt.Fprintln(a.Out, plain)
}

// uiMark is the layout's mark for one of style.go's.
func uiMark(m mark) term.Mark {
	switch m {
	case passed:
		return term.Pass
	case failed:
		return term.Fail
	}
	return term.Warn
}

// item writes one line in the layout, with how long it took since the last one when that was a second or more.
func (a *App) item(m mark, text, detail string) {
	now := time.Now()
	a.ui.Item(uiMark(m), text, detail, now.Sub(a.lastItem))
	a.lastItem = now
}

// finishLayout names the log at the end of a run that finished.
func (a *App) finishLayout() {
	if a.ui == nil || a.logShown {
		return
	}
	a.logShown = true
	if a.uiLog != nil && !a.logNamed {
		a.ui.Line("Full log   " + a.uiLog.Path)
	}
	a.uiLog.Close()
}

// stopLayout ends a setup that stopped on an error or Ctrl-C: the words that would have gone to the error stream are
// written in the layout, then the log is named, so the person always knows where to look. The error is returned as shown.
func (a *App) stopLayout(err error) error {
	if a.ui == nil || a.logShown {
		return err
	}
	var shown *shownError
	if !errors.As(err, &shown) {
		a.ui.Blank()
		for _, l := range strings.Split(err.Error(), "\n") {
			a.ui.Line("   " + l)
		}
		err = &shownError{err}
	}
	a.ui.Blank()
	a.finishLayout()
	return err
}

// logged is where the raw output of a program goes: the screen as before, and a copy in the log.
func (a *App) logged(w io.Writer) io.Writer {
	if a.ui == nil || a.uiLog == nil {
		return w
	}
	return io.MultiWriter(w, &scrubbed{a.uiLog.Only()})
}

// blank is the empty line that set a group of rows apart before the layout; the layout has one before every step.
func (a *App) blank() {
	if a.ui == nil {
		fmt.Fprintln(a.Out)
	}
}

// logLine writes a line of Hexaship's own to the setup log, for what the screen only summarises.
func (a *App) logLine(format string, args ...any) {
	if a.uiLog != nil {
		fmt.Fprintf(&scrubbed{a.uiLog.Only()}, format+"\n", args...)
	}
}

// showProposal writes a heading and a block of text under it: as it always was, or in the layout indented under the step.
func (a *App) showProposal(heading, text string) {
	if a.ui == nil {
		fmt.Fprintf(a.Out, "%s\n%s\n", heading, text)
		return
	}
	a.ui.Blank()
	a.ui.Note(strings.TrimSpace(heading))
	for _, l := range strings.Split(text, "\n") {
		a.ui.Line("     " + l)
	}
}

// noteLine writes a line of secondary text: plain as it was, or dimmed under the step in the layout.
func (a *App) noteLine(plain, layout string) {
	if a.ui != nil {
		a.ui.Note(layout)
		return
	}
	fmt.Fprintln(a.Out, plain)
}

// nextLine writes a line of the closing "Next" screen, indented with the rest of the layout when it is on.
func (a *App) nextLine(s string) {
	if a.ui != nil {
		a.ui.Line(s)
		return
	}
	fmt.Fprintln(a.Out, s)
}
