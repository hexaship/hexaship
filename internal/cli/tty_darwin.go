package cli

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// macOS's terminal calls. Run on one M3 so far. readHidden repeats tty_linux.go's but waits with select: macOS's
// poll does not work on terminals (it answers POLLNVAL for them).

// isTerminal asks the kernel. Being a character device is not enough: /dev/null is one too.
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TIOCGETA)
	return err == nil
}

// hideInput stops the terminal showing what is typed and hands keys over as they come. restore puts it back and drops what is
// still unread.
func hideInput(f *os.File) (restore func(), err error) {
	old, err := unix.IoctlGetTermios(int(f.Fd()), unix.TIOCGETA)
	if err != nil {
		return nil, err
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON
	quiet.Lflag |= unix.ISIG
	quiet.Iflag |= unix.ICRNL
	quiet.Cc[unix.VMIN], quiet.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(int(f.Fd()), unix.TIOCSETAF, &quiet); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(int(f.Fd()), unix.TIOCSETAF, old) }, nil
}

// flushInput drops what was typed and not yet read. It does nothing to what is not a terminal.
func flushInput(f *os.File) {
	const fread = 1 // FREAD from <sys/fcntl.h>: the input side
	_ = unix.IoctlSetPointerInt(int(f.Fd()), unix.TIOCFLUSH, fread)
}

var errTypingStopped = errors.New("Stopped. Run `hexaship setup` again to go on.")

// readHidden reads from a terminal hideInput made quiet, until an Enter is followed by silence, and returns every line.
func readHidden(ctx context.Context, f *os.File) (string, error) {
	const pasteQuiet = 300 * time.Millisecond
	fd := int(f.Fd())
	if fd >= unix.FD_SETSIZE {
		return "", errTypingStopped
	}
	var got []byte
	var last time.Time
	buf := make([]byte, 256)
	for ctx.Err() == nil {
		var set unix.FdSet
		set.Set(fd)
		wait := unix.NsecToTimeval((50 * time.Millisecond).Nanoseconds()) // select may change it, so each turn makes its own
		ready, err := unix.Select(fd+1, &set, nil, nil, &wait)
		switch {
		case err == unix.EINTR:
			continue
		case err != nil:
			return "", err
		case ready == 0:
			if len(got) > 0 && got[len(got)-1] == '\n' && time.Since(last) >= pasteQuiet {
				return string(got), nil
			}
			continue
		}
		n, err := unix.Read(fd, buf)
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil || n <= 0 {
			return "", errTypingStopped
		}
		last = time.Now()
		for _, c := range buf[:n] {
			switch c { // the line editing the terminal no longer does
			case 4: // Ctrl-D
				return "", errTypingStopped
			case 8, 127:
				if len(got) > 0 {
					got = got[:len(got)-1]
				}
			case 21: // Ctrl-U
				got = got[:0]
			default:
				got = append(got, c)
			}
		}
		if len(got) > 4096 { // far too long to be a token: stop reading and let the check refuse it
			return string(got), nil
		}
	}
	return "", errTypingStopped
}

// readKey waits for what one key press sends to a terminal hideInput made quiet (an arrow key is several bytes).
func readKey(ctx context.Context, f *os.File) ([]byte, error) {
	fd := int(f.Fd())
	if fd >= unix.FD_SETSIZE {
		return nil, errTypingStopped
	}
	buf := make([]byte, 16)
	for ctx.Err() == nil {
		var set unix.FdSet
		set.Set(fd)
		wait := unix.NsecToTimeval((50 * time.Millisecond).Nanoseconds())
		ready, err := unix.Select(fd+1, &set, nil, nil, &wait)
		switch {
		case err == unix.EINTR || err == nil && ready == 0:
			continue
		case err != nil:
			return nil, err
		}
		n, err := unix.Read(fd, buf)
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil || n <= 0 {
			return nil, errTypingStopped
		}
		return buf[:n], nil
	}
	return nil, ctx.Err()
}
