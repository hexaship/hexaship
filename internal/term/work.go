package term

import (
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Work is one moving line for something that takes a while: a spinner, what is happening, and how long it has run.
// On a terminal the line redraws in place; without one nothing is drawn until Done, which writes the one line.
type Work struct {
	r      *Renderer
	text   string
	start  time.Time
	n      int
	live   bool // a redraw is on the screen
	paused bool // the line is off the screen for a question, and its time still runs
	stop   chan struct{}
	done   chan struct{}
}

// Begin starts a moving line. Only one runs at a time: a second ends the first without a result.
func (r *Renderer) Begin(text string) *Work {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.endWork()
	w := &Work{r: r, text: text, start: r.o.Now(), stop: make(chan struct{}), done: make(chan struct{})}
	r.work = w
	if r.o.Moving {
		w.draw()
		go w.loop()
	} else {
		close(w.done)
	}
	return w
}

func (w *Work) loop() {
	defer close(w.done)
	t := time.NewTicker(w.r.o.Tick)
	defer t.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-t.C:
			w.r.mu.Lock()
			if w.r.work == w && !w.paused {
				w.draw()
			}
			w.r.mu.Unlock()
		}
	}
}

// draw rewrites the line. The caller holds the lock.
func (w *Work) draw() {
	w.n++
	line := fmt.Sprintf("%s %s", frames[w.n%len(frames)], w.text)
	t := Elapsed(w.r.o.Now().Sub(w.start))
	room := w.r.w + 2 - 3 - utf8.RuneCountInString(t) - 2
	if f := w.r.o.ColsNow; f != nil { // the window may have narrowed since setup began: keep the line on one row
		if n := f(); n > 0 && n < MinMoving { // too narrow to redraw in place, as in New: off until it widens
			if w.live {
				io.WriteString(w.r.o.Raw, "\r\x1b[2K")
				w.live = false
			}
			return
		} else if n > 0 {
			if over := utf8.RuneCountInString(indent) + 3 + room + 2 + utf8.RuneCountInString(t) - (n - 1); over > 0 {
				room = max(room-over, 0)
			}
		}
	}
	line = clip(line, room)
	gap := room - utf8.RuneCountInString(line) + 2
	io.WriteString(w.r.o.Raw, "\r\x1b[2K")
	io.WriteString(w.r.o.Raw, indent+"   ")
	io.WriteString(w.r.o.Out, line+strings.Repeat(" ", gap)+t)
	w.live = true
}

// Update changes what the line says.
func (w *Work) Update(text string) {
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	w.text = text
}

// Done ends the line and writes it as an item with how long it took. Nothing on the screen is left but that item.
func (w *Work) Done(m Mark, text, detail string) {
	w.r.mu.Lock()
	if w.r.work != w {
		w.r.mu.Unlock()
		return
	}
	d := w.r.o.Now().Sub(w.start)
	w.r.endWork()
	w.r.item(m, text, detail, d)
	w.r.mu.Unlock()
}

// Pause takes the line off the screen for a question or a program that draws on the terminal, and keeps the time running.
// Resume puts it back.
func (w *Work) Pause() {
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	if w.r.work != w || w.paused {
		return
	}
	w.paused = true
	if w.live {
		io.WriteString(w.r.o.Raw, "\r\x1b[2K")
		w.live = false
	}
	if w.r.o.Moving {
		w.r.mu.Unlock()
		close(w.stop)
		<-w.done
		w.r.mu.Lock()
	}
}

// Resume redraws a paused line.
func (w *Work) Resume() {
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	if w.r.work != w || !w.paused {
		return
	}
	w.paused = false
	if w.r.o.Moving {
		w.stop, w.done = make(chan struct{}), make(chan struct{})
		w.draw()
		go w.loop()
	}
}

// Cancel ends the line and writes nothing in its place, as before a question that needs the screen.
func (w *Work) Cancel() {
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	if w.r.work == w {
		w.r.endWork()
	}
}

// clearWork is called before anything else is written: a moving line gives way to it.
func (r *Renderer) clearWork() {
	if r.work != nil && r.work.live {
		io.WriteString(r.o.Raw, "\r\x1b[2K")
		r.work.live = false
	}
}

// endWork stops the loop and wipes the line. The caller holds the lock.
func (r *Renderer) endWork() {
	w := r.work
	if w == nil {
		return
	}
	r.work = nil
	if w.live {
		io.WriteString(r.o.Raw, "\r\x1b[2K")
	}
	if r.o.Moving && !w.paused {
		r.mu.Unlock()
		close(w.stop)
		<-w.done
		r.mu.Lock()
	}
}
