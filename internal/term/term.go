// Package term is how Hexaship's installer and setup look: a boxed header, numbered steps, one line per item with the
// mark at the left and the time at the right, a fix set apart after a blank line, and one moving line for long work.
//
// Colour is only for a terminal without NO_COLOR, and never carries meaning alone: every colour sits on a mark or a word.
// Without a terminal nothing here moves or is coloured, and a long piece of work is one line when it is done.
package term

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Mark is the sign at the left of an item.
type Mark struct{ Sign, colour string }

var (
	Pass  = Mark{"✓", "32"} // green
	Warn  = Mark{"!", "33"} // amber
	Fail  = Mark{"✕", "31"} // red
	Plain = Mark{" ", ""}   // an item with nothing to say about success
)

const (
	dimCode  = "2"
	boldCode = "1"
)

// Width is the width of the header box and of the column the times sit at on a wide enough terminal. On a narrower one the
// renderer uses cols-5, so nothing wraps; under MinMoving columns the moving line is not drawn at all.
const Width = 64

// MinMoving is the narrowest terminal that gets a moving line: a line that wraps cannot be redrawn in place.
const MinMoving = 40

const indent = "  "

// Options builds a Renderer.
type Options struct {
	// Out gets every word. Raw gets only the escape codes and the moving line's redraws; it may be the same writer
	// as Out, or the terminal under a filter that would drop them. Nil Raw means Out.
	Out, Raw io.Writer
	// Color is true for a terminal with no NO_COLOR. Moving is true for a terminal: the working line redraws.
	Color, Moving bool
	Now           func() time.Time // nil: time.Now
	Tick          time.Duration    // how often the working line redraws; 0 is 200 ms
	Cols          int              // the terminal's width; 0 when not known, taken as wide enough
	ColsNow       func() int       // the width now, read on each redraw so a narrowed window does not wrap the line; nil or 0: Cols
}

// Renderer writes the layout. It is safe to use from more than one goroutine.
type Renderer struct {
	o    Options
	w    int // the width of the box and of the column for times
	mu   sync.Mutex
	work *Work
}

func New(o Options) *Renderer {
	if o.Raw == nil {
		o.Raw = o.Out
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Tick == 0 {
		o.Tick = 200 * time.Millisecond
	}
	r := &Renderer{o: o, w: Width}
	if o.Cols > 0 && o.Cols < Width+5 {
		r.w = max(o.Cols-5, 20)
	}
	if o.Cols > 0 && o.Cols < MinMoving {
		r.o.Moving = false // it would wrap, and a wrapped line cannot be redrawn in place: only the finished item is shown
	}
	return r
}

// paint wraps text in a colour code when colour is on. The code goes to Raw and the text to Out.
func (r *Renderer) paint(code, s string) {
	if !r.o.Color || code == "" {
		io.WriteString(r.o.Out, s)
		return
	}
	io.WriteString(r.o.Raw, "\x1b["+code+"m")
	io.WriteString(r.o.Out, s)
	io.WriteString(r.o.Raw, "\x1b[0m")
}

// Header writes the boxed header: the first line is the title, the others are secondary and dimmed.
func (r *Renderer) Header(title string, lines ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWork()
	bar := strings.Repeat("─", r.w)
	r.put(indent + "┌" + bar + "┐\n")
	r.boxLine(title, boldCode)
	for _, l := range lines {
		r.boxLine(l, dimCode)
	}
	r.put(indent + "└" + bar + "┘\n")
}

func (r *Renderer) boxLine(s, code string) {
	s = clip(s, r.w-4)
	pad := strings.Repeat(" ", r.w-4-utf8.RuneCountInString(s))
	r.put(indent + "│  ")
	r.paint(code, s)
	r.put(pad + "  │\n")
}

func (r *Renderer) put(s string) { io.WriteString(r.o.Out, s) }

// Step starts a step: a blank line, then "Step N of M · Title".
func (r *Renderer) Step(n, of int, title string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWork()
	r.put("\n" + indent)
	r.paint(boldCode, fmt.Sprintf("Step %d of %d · %s", n, of, title))
	r.put("\n")
}

// Item writes one line: the mark, the text, and, when d is a second or more, how long it took at the right. detail is
// secondary and dimmed.
func (r *Renderer) Item(m Mark, text, detail string, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWork()
	r.item(m, text, detail, d)
}

func (r *Renderer) item(m Mark, text, detail string, d time.Duration) {
	r.put(indent + "   ")
	r.paint(m.colour, m.Sign)
	r.put(" ")
	used := 3 + 2 + utf8.RuneCountInString(text)
	r.put(text)
	if detail != "" {
		r.put("  ")
		r.paint(dimCode, detail)
		used += 2 + utf8.RuneCountInString(detail)
	}
	if t := Elapsed(d); t != "" {
		gap := r.w + 2 - used - utf8.RuneCountInString(t)
		if gap < 2 {
			gap = 2
		}
		r.put(strings.Repeat(" ", gap))
		r.paint(dimCode, t)
	}
	r.put("\n")
}

// Note writes a line of secondary text under a step, dimmed and aligned with the items.
func (r *Renderer) Note(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWork()
	r.put(indent + "     ")
	r.paint(dimCode, text)
	r.put("\n")
}

// Fix writes what to do about the item above: a blank line, then each line indented. The blank line sets it apart
// from the next check.
func (r *Renderer) Fix(lines ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWork()
	r.put("\n")
	for _, l := range lines {
		r.put(indent + "     " + l + "\n")
	}
}

// Rule writes the line above the last screen.
func (r *Renderer) Rule() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWork()
	r.put("\n" + indent + strings.Repeat("─", r.w) + "\n")
}

// Line writes a line as it is, indented like the rest.
func (r *Renderer) Line(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWork()
	r.put(indent + s + "\n")
}

// Blank writes an empty line.
func (r *Renderer) Blank() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearWork()
	r.put("\n")
}

// Elapsed is d as "6 s", "3 min" or "4 min 12 s"; "" under a second, as a time that short is not worth a column.
func Elapsed(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	switch {
	case s < 1:
		return ""
	case s < 60:
		return fmt.Sprintf("%d s", s)
	case s%60 == 0:
		return fmt.Sprintf("%d min", s/60)
	}
	return fmt.Sprintf("%d min %d s", s/60, s%60)
}

func clip(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
