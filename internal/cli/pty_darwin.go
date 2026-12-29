package cli

import (
	"bytes"
	"errors"
	"os"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Run on one M3 so far.

const getTermios, setTermios = unix.TIOCGETA, unix.TIOCSETA

// openPty makes a pseudo terminal: the side Hexaship holds, and the terminal a program is given.
func openPty() (master int, terminal *os.File, err error) {
	master, err = unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, nil, err
	}
	fail := func(err error) (int, *os.File, error) {
		unix.Close(master)
		return -1, nil, err
	}
	for _, request := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(master, request, 0); err != nil {
			return fail(err)
		}
	}
	var name [128]byte // the size TIOCPTYGNAME takes
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(master), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
		return fail(errno)
	}
	end := bytes.IndexByte(name[:], 0)
	if end < 0 {
		return fail(errors.New("the terminal has no name"))
	}
	terminal, err = os.OpenFile(string(name[:end]), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return fail(err)
	}
	return master, terminal, nil
}

// waitReadable waits a moment for one of fds to have something to read, or to have closed. With select: macOS's poll does not
// work on terminals.
func waitReadable(fds []int) ([]bool, error) {
	var set unix.FdSet
	top := 0
	for _, fd := range fds {
		if fd >= unix.FD_SETSIZE {
			return nil, errors.New("too many open files")
		}
		set.Set(fd)
		top = max(top, fd)
	}
	wait := unix.NsecToTimeval((50 * time.Millisecond).Nanoseconds())
	ready := make([]bool, len(fds))
	if _, err := unix.Select(top+1, &set, nil, nil, &wait); err != nil {
		if err == unix.EINTR {
			return ready, nil
		}
		return nil, err
	}
	for i, fd := range fds {
		ready[i] = set.IsSet(fd)
	}
	return ready, nil
}
