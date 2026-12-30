package cli

import (
	"context"
	"os"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// isTerminal asks the kernel. Being a character device is not enough: /dev/null is one too.
func isTerminal(f *os.File) bool {
	var t syscall.Termios
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&t)))
	return e == 0
}

// hideInput stops the terminal showing what is typed and hands keys over as they come, not a line at a time, so a paste that
// broke over lines can be read whole. restore puts it back and drops whatever is still unread, so nothing left over is shown.
func hideInput(f *os.File) (restore func(), err error) {
	old, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	if err != nil {
		return nil, err
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON
	quiet.Lflag |= unix.ISIG
	quiet.Iflag |= unix.ICRNL
	quiet.Cc[unix.VMIN], quiet.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(int(f.Fd()), unix.TCSETSF, &quiet); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(int(f.Fd()), unix.TCSETSF, old) }, nil
}

// flushInput drops what was typed and not yet read. It does nothing to what is not a terminal.
func flushInput(f *os.File) { _ = unix.IoctlSetInt(int(f.Fd()), unix.TCFLSH, unix.TCIFLUSH) }

// pasteQuiet is how long the terminal must be silent after an Enter before what was pasted is over.
const pasteQuiet = 300 * time.Millisecond

// readHidden reads from a terminal hideInput made quiet, until an Enter is followed by silence, and returns every line.
func readHidden(ctx context.Context, f *os.File) (string, error) {
	fd := int(f.Fd())
	var got []byte
	var last time.Time
	buf := make([]byte, 256)
	for ctx.Err() == nil {
		ready, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 50)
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
			return "", errStopped
		}
		last = time.Now()
		for _, c := range buf[:n] {
			switch c { // the line editing the terminal no longer does
			case 4: // Ctrl-D
				return "", errStopped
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
	return "", errStopped
}

// readKey waits for what one key press sends to a terminal hideInput made quiet (an arrow key is several bytes).
func readKey(ctx context.Context, f *os.File) ([]byte, error) {
	fd := int(f.Fd())
	buf := make([]byte, 16)
	for ctx.Err() == nil {
		ready, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 50)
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
			return nil, errStopped
		}
		return buf[:n], nil
	}
	return nil, ctx.Err()
}
