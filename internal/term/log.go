package term

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Log is the file the raw output of programs goes to, so the screen has only what Hexaship says about it.
type Log struct {
	f    *os.File
	Path string
}

// OpenLog makes setup-YYYY-MM-DD.log in dir (created, private to the user) and appends to it, so a second run on one day
// adds to the first. It returns nil, and no error to act on, when the file cannot be made: a log is never a reason to stop.
func OpenLog(dir string, day time.Time) *Log {
	if os.MkdirAll(dir, 0o700) != nil {
		return nil
	}
	p := filepath.Join(dir, "setup-"+day.Format("2006-01-02")+".log")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	f.Chmod(0o600) // a log made by an older run may have had looser rights
	fmt.Fprintf(f, "\n--- setup started %s ---\n", day.Format("2006-01-02 15:04:05"))
	return &Log{f: f, Path: p}
}

// Writer is w with a copy of everything written to it going to the log. A nil log is w itself.
func (l *Log) Writer(w io.Writer) io.Writer {
	if l == nil {
		return w
	}
	return io.MultiWriter(w, quiet{l.f})
}

// quiet is a writer whose failure is nobody's concern: a full disk must not fail the program whose output is being logged.
type quiet struct{ w io.Writer }

func (q quiet) Write(p []byte) (int, error) { q.w.Write(p); return len(p), nil }

// Only is the log by itself, for output that must not reach the screen. A nil log drops it.
func (l *Log) Only() io.Writer {
	if l == nil {
		return io.Discard
	}
	return quiet{l.f}
}

// Close closes the file.
func (l *Log) Close() {
	if l != nil {
		l.f.Close()
	}
}

// StateDir is where logs go: $XDG_STATE_HOME/hexaship, else ~/.local/state/hexaship.
func StateDir(env func(string) string, home string) string {
	if d := env("XDG_STATE_HOME"); d != "" && filepath.IsAbs(d) {
		return filepath.Join(d, "hexaship")
	}
	return filepath.Join(home, ".local", "state", "hexaship")
}
