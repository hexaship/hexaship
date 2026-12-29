package cli

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

const getTermios, setTermios = unix.TCGETS, unix.TCSETS

// openPty makes a pseudo terminal: the side Hexaship holds, and the terminal a program is given.
func openPty() (master int, terminal *os.File, err error) {
	master, err = unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, nil, err
	}
	err = unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0)
	if err == nil {
		var n int
		if n, err = unix.IoctlGetInt(master, unix.TIOCGPTN); err == nil {
			terminal, err = os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
		}
	}
	if err != nil {
		unix.Close(master)
		return -1, nil, err
	}
	return master, terminal, nil
}

// waitReadable waits a moment for one of fds to have something to read, or to have closed.
func waitReadable(fds []int) ([]bool, error) {
	polled := make([]unix.PollFd, len(fds))
	for i, fd := range fds {
		polled[i] = unix.PollFd{Fd: int32(fd), Events: unix.POLLIN}
	}
	ready := make([]bool, len(fds))
	if _, err := unix.Poll(polled, 50); err != nil {
		if err == unix.EINTR {
			return ready, nil
		}
		return nil, err
	}
	for i, p := range polled {
		ready[i] = p.Revents != 0
	}
	return ready, nil
}
