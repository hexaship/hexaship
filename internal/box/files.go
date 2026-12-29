package box

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// ReadFile reads a file a box could have written: it refuses a symlink in the last component, anything that is not a regular
// file (a pipe would hang us), and anything larger than max bytes.
func ReadFile(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("box: %s is not a regular file", path)
	}
	if fi.Size() > max {
		return nil, fmt.Errorf("box: %s is larger than %d bytes", path, max)
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err == nil && int64(len(b)) > max {
		err = errors.New("box: file grew while reading")
	}
	return b, err
}

// WriteFile writes a file on the host without following a symlink at the end of the path.
func WriteFile(path string, b []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// RemoveVolume removes a named volume; a missing one is fine.
func RemoveVolume(ctx context.Context, name string) {
	podman(ctx, "volume", "rm", "-f", name)
}
