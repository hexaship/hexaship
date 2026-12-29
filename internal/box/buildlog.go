package box

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// tailLines is how many of podman's last lines a failed build carries in its error.
const tailLines = 10

// BuildFailed is a podman build that ran and failed. Everything podman said is in Log; Tail is its last lines.
type BuildFailed struct {
	Err  error
	Log  string // the file with podman's full output; empty when it could not be written
	Tail []string
}

func (e *BuildFailed) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "podman build failed (%v)", e.Err)
	if len(e.Tail) > 0 {
		b.WriteString(". Its last lines:")
		for _, l := range e.Tail {
			b.WriteString("\n  " + l)
		}
	}
	if e.Log != "" {
		b.WriteString("\nFull build output: " + e.Log)
	}
	return b.String()
}

func (e *BuildFailed) Unwrap() error { return e.Err }

var stepRe = regexp.MustCompile(`^(?:\[(\d+)/(\d+)\] )?STEP (\d+)/(\d+): (.*)$`)

// parseStep reads podman's "[2/2] STEP 3/10: RUN ..." lines: the stage and how many there are (1 of 1 when the
// Containerfile has one), the step in that stage and how many it has, and the instruction.
func parseStep(line string) (stage, stages, n, of int, instr string, ok bool) {
	m := stepRe.FindStringSubmatch(strings.TrimRight(line, "\r"))
	if m == nil {
		return 0, 0, 0, 0, "", false
	}
	stage, stages = 1, 1
	if m[1] != "" {
		fmt.Sscan(m[1], &stage)
		fmt.Sscan(m[2], &stages)
	}
	fmt.Sscan(m[3], &n)
	fmt.Sscan(m[4], &of)
	return stage, stages, n, of, strings.TrimSpace(m[5]), true
}

// stepSummary says in a few plain words what a Containerfile instruction does.
func stepSummary(instr string) string {
	word, rest, _ := strings.Cut(strings.TrimSpace(instr), " ")
	rest = strings.TrimSpace(rest)
	switch strings.ToUpper(word) {
	case "FROM":
		return "getting the base image"
	case "COPY", "ADD":
		return "copying files"
	case "RUN":
		switch {
		case strings.Contains(rest, "apt-get") || strings.Contains(rest, "apt "):
			return "installing system packages"
		case strings.Contains(rest, "npm") || strings.Contains(rest, "pnpm"):
			return "installing tools"
		}
		return "running a setup command"
	}
	return "setting up the image" // ARG, ENV, USER, WORKDIR and the like: not words for a person
}

// commitRe is podman writing the finished image.
var commitRe = regexp.MustCompile(`^(?:\[\d+/\d+\] )?COMMIT `)

// maxLine is how much of one of podman's lines a failure message keeps.
const maxLine = 300

// buildOutput takes podman build's output: all of it goes to the log, and out gets one line per step, repeated every
// beatEvery while a step runs.
type buildOutput struct {
	out    *locked
	log    io.Writer
	update func(string) // at a terminal: the one moving line, in place of a line of output per step
	start  time.Time

	mu      sync.Mutex
	partial []byte
	tail    []string
	early   bool // in a stage before the last: podman says how many steps a stage has only when it starts
	n, of   int
	what    string
}

func (b *buildOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.log.Write(p)
	b.partial = append(b.partial, p...)
	for {
		i := bytes.IndexByte(b.partial, '\n')
		if i < 0 {
			return len(p), nil
		}
		b.take(string(b.partial[:i]))
		b.partial = b.partial[i+1:]
	}
}

// take handles one line. The caller holds mu.
func (b *buildOutput) take(line string) {
	line = strings.TrimRight(line, "\r")
	if strings.TrimSpace(line) != "" {
		short := line
		if len(short) > maxLine {
			short = short[:maxLine] + "..."
		}
		b.tail = append(b.tail, short)
		if len(b.tail) > tailLines {
			b.tail = b.tail[1:]
		}
	}
	if stage, stages, n, of, instr, ok := parseStep(line); ok {
		b.early, b.n, b.of, b.what = stage < stages, n, of, stepSummary(instr)
		b.say()
	} else if commitRe.MatchString(line) && b.n > 0 && !b.early {
		b.what = "saving the image"
		b.say()
	}
}

// say shows the progress line. The caller holds mu.
func (b *buildOutput) say() {
	if b.update != nil {
		b.update(b.moving())
		return
	}
	b.out.line(b.progress())
}

// moving is the text of the moving line, which has the elapsed time of its own.
func (b *buildOutput) moving() string {
	switch {
	case b.n == 0:
		return "Building the box here: starting"
	case b.early:
		return "Building the box here: getting the base images"
	}
	return fmt.Sprintf("Building the box here: step %d of %d, %s", b.n, b.of, b.what)
}

// progress is the line for the step now running. The caller holds mu.
func (b *buildOutput) progress() string {
	switch {
	case b.n == 0:
		return "Building the image: starting, " + elapsed(time.Since(b.start))
	case b.early:
		return "Building the image: getting the base images, " + elapsed(time.Since(b.start))
	}
	return fmt.Sprintf("Building the image: step %d of %d, %s, %s", b.n, b.of, b.what, elapsed(time.Since(b.start)))
}

// finish handles a last line that had no newline, and returns the lines podman ended with.
func (b *buildOutput) finish() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.partial) > 0 {
		b.take(string(b.partial))
		b.partial = nil
	}
	return append([]string(nil), b.tail...)
}

// beat repeats the progress line every beatEvery until stop is called or ctx ends. Nothing is written after stop returns.
func (b *buildOutput) beat(ctx context.Context) (stop func()) {
	quit, gone := make(chan struct{}), make(chan struct{})
	t := time.NewTicker(beatEvery)
	go func() {
		defer close(gone)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				b.mu.Lock()
				b.out.line(b.progress())
				b.mu.Unlock()
			}
		}
	}()
	return func() { close(quit); <-gone }
}

// openBuildLog makes the file podman's build output goes to, under Home/logs. When it cannot, the output is dropped,
// except for its last lines, and path is empty.
func openBuildLog() (f *os.File, path string, err error) {
	dir := filepath.Join(core.Home(), "logs")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	path = filepath.Join(dir, "image-build-"+time.Now().Format("20060102-150405.000")+".log")
	f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", err
	}
	return f, path, nil
}
