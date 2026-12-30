package cli

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/scrub"
	"github.com/hexaship/hexaship/internal/term"
)

// problem is a setup error a person can do something about: what happened, one fix, one alternative. The log has the rest.
type problem struct {
	What string // one sentence: what happened
	Fix  []string
	Alt  []string
}

// shownError is an error setup has already written to the screen in full, so the caller prints nothing more. Its text is
// what plain setup says.
type shownError struct{ err error }

func (e *shownError) Error() string { return e.err.Error() }
func (e *shownError) Unwrap() error { return e.err }

// fail writes p in the layout, and returns plain for the caller to return. Without the layout, or when the person stopped
// setup (its words would mislead), the error is plain, as it was.
func (a *App) fail(ctx context.Context, plain error, p problem) error {
	if a.ui == nil || ctx.Err() != nil {
		return plain
	}
	a.problemLines(p)
	return &shownError{plain}
}

// problemLines is p on the screen: a ✕ line, then after a blank line the fix, the alternative and the log, indented.
func (a *App) problemLines(p problem) {
	a.ui.Item(term.Fail, p.What, "", 0)
	lines := append(append([]string{}, p.Fix...), p.Alt...)
	if a.uiLog != nil {
		lines = append(lines, "Log:  "+a.uiLog.Path)
		a.logNamed = true
	}
	a.ui.Fix(lines...)
	a.lastItem = time.Now()
}

const buildAlt = "Or build it here instead, about 15 minutes:  hexaship setup --build-image"

// imageProblem is what a person is told when the box image could not be got. Why a download failed is in the words of the
// download itself (box.NotBuilt.Reason).
func (a *App) imageProblem(err error) (problem, bool) {
	var failed *box.BuildFailed
	var no *box.NotBuilt
	switch {
	case errors.As(err, &failed):
		fix := []string{"Fix:  read the last lines of the build log for what failed, fix that, then run:  hexaship setup"}
		if failed.Log != "" {
			fix = append(fix, "Build log:  "+failed.Log)
		} else {
			tail := failed.Tail
			if len(tail) > 5 {
				tail = tail[len(tail)-5:]
			}
			for _, l := range tail {
				fix = append(fix, "  "+scrub.String(dropControls(l)))
			}
		}
		return problem{
			What: "The box did not build here: " + firstSentence(failed.Err.Error()) + ".",
			Fix:  fix,
			Alt:  []string{"Or see what else is off:  hexaship doctor"},
		}, true
	case !errors.As(err, &no):
		return problem{
			What: "The box could not be set up: " + firstSentence(err.Error()) + ".",
			Fix:  []string{"Fix:  check that podman works (run `podman info`), then run:  hexaship setup"},
			Alt:  []string{"Or see what else is off:  hexaship doctor"},
		}, true
	}
	fix := "Fix:  check the internet works, then run:  hexaship setup"
	if errors.Is(no.Why, box.ErrLimited) {
		fix = "Fix:  wait a while, then run:  hexaship setup"
	}
	return problem{
		What: "Can't download the box: " + no.Reason() + ".",
		Fix:  []string{fix},
		Alt:  []string{buildAlt},
	}, true
}

// firstSentence is the first line of s, which is where a wrapped error puts what went wrong.
func firstSentence(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSuffix(s, ".")
}

// lastLine keeps the last line a program wrote, scrubbed of tokens, so a failure can say what the program said.
type lastLine struct {
	mu   sync.Mutex
	line string
	part string
}

func (l *lastLine) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.part += string(p)
	for {
		i := strings.IndexAny(l.part, "\r\n")
		if i < 0 {
			break
		}
		if s := strings.TrimSpace(l.part[:i]); s != "" {
			l.line = s
		}
		l.part = l.part[i+1:]
	}
	if len(l.part) > 4096 {
		l.part = l.part[len(l.part)-4096:]
	}
	return len(p), nil
}

// or is the last line written, else err's first sentence.
func (l *lastLine) or(err error) string {
	l.mu.Lock()
	s := l.line
	if t := strings.TrimSpace(l.part); t != "" {
		s = t
	}
	l.mu.Unlock()
	if s == "" {
		return firstSentence(err.Error())
	}
	return firstSentence(scrub.String(dropControls(s)))
}
