//go:build linux || darwin

package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// capturedQuiet is how long claude may stay open, silent, once its token is read, before it is ended.
const capturedQuiet = 3 * time.Second

// captureToken runs `claude setup-token` on a new pseudo terminal. Keys typed on in go to it, what it prints goes to out until
// the token, and the token is returned. errCannotCapture means claude was not started.
func captureToken(ctx context.Context, claude string, in *os.File, out io.Writer) (string, error) {
	fd := int(in.Fd())
	old, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return "", errCannotCapture
	}
	master, terminal, err := openPty()
	if err != nil {
		return "", errCannotCapture
	}
	defer unix.Close(master)
	defer terminal.Close()

	resize := func() {
		size, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
		if err != nil || size.Col == 0 || size.Row == 0 {
			size = &unix.Winsize{Col: 80, Row: 24}
		}
		_ = unix.IoctlSetWinsize(master, unix.TIOCSWINSZ, size)
	}
	resize()
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)

	// Raw: every key, Ctrl-C too, is claude's to read on its own terminal. Put back on every way out.
	raw := *old
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, setTermios, &raw); err != nil {
		return "", errCannotCapture
	}
	defer func() { _ = unix.IoctlSetTermios(fd, setTermios, old) }()

	c := exec.Command(claude, "setup-token")
	c.Stdin, c.Stdout, c.Stderr = terminal, terminal, terminal
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true} // Ctty 0: its standard input
	if err := c.Start(); err != nil {
		return "", errCannotCapture
	}
	terminal.Close() // claude has its own: reading ends when it is gone
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	running := true
	var exit error
	defer func() {
		if running {
			endGroup(c.Process.Pid)
			<-exited
		}
	}()
	_ = unix.SetNonblock(master, true)

	var shown screen
	var printed, typed []byte
	var token string
	defer func() {
		if running || shown.hidden { // what claude turned on, it may not have been seen to turn off
			_, _ = io.WriteString(out, "\x1b[?25h\x1b[?2004l\x1b[?1004l\x1b[<u\x1b[0m")
		}
	}()
	last := time.Now()
	buf := make([]byte, 4096)
	open, looked := true, false
	for open {
		if ctx.Err() != nil {
			return "", errStopped
		}
		select {
		case <-resized:
			resize()
		case exit = <-exited:
			running = false
		default:
		}
		ready, err := waitReadable([]int{master, fd})
		if err != nil {
			return "", errStopped
		}
		if ready[1] {
			n, err := unix.Read(fd, buf)
			switch {
			case n > 0:
				typed = append(typed, buf[:n]...)
			case err == unix.EINTR || err == unix.EAGAIN:
			default: // the terminal went away
				return "", errStopped
			}
		}
		if len(typed) > 0 {
			if n, err := unix.Write(master, typed); n > 0 {
				typed = typed[n:]
			} else if err != unix.EAGAIN && err != unix.EINTR {
				typed = nil
			}
		}
		if ready[0] {
			n, err := unix.Read(master, buf)
			switch {
			case n > 0:
				last, looked = time.Now(), false
				printed = append(printed, buf[:n]...)
				if len(printed) > 1<<18 {
					printed = printed[len(printed)-1<<17:]
				}
				_, _ = out.Write(shown.filter(append([]byte(nil), buf[:n]...)))
			case err == unix.EINTR || err == unix.EAGAIN:
			default: // EIO on Linux, end of file on macOS: nothing has claude's terminal open
				open = false
			}
			continue
		}
		switch quiet := time.Since(last); {
		case !running && quiet > 200*time.Millisecond: // something claude started may still hold its terminal
			open = false
		case running && shown.hidden && !looked && quiet > capturedQuiet:
			looked = true
			if token = findToken(printed); token == "" {
				return "", errHidden // hidden but in doubt while claude stays open: the defer ends it, and setup opens it once more
			}
			open = false
		}
	}
	if token == "" {
		token = findToken(printed)
		if running {
			select {
			case exit = <-exited:
				running = false
			case <-ctx.Done():
				return "", errStopped
			case <-time.After(capturedQuiet):
				if token == "" {
					return "", errClaudeFailed
				}
			}
		}
	}
	switch {
	case token != "":
		return token, nil
	case exit != nil:
		return "", errClaudeFailed
	case shown.hidden:
		return "", errHidden
	}
	return "", errNoToken
}

// endGroup ends claude and what it started, which share a process group: asked first, killed about a second later.
func endGroup(pid int) {
	_ = unix.Kill(-pid, unix.SIGTERM)
	for range 100 {
		if unix.Kill(-pid, 0) == unix.ESRCH { // nobody left; any other answer means somebody is
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = unix.Kill(-pid, unix.SIGKILL)
}
