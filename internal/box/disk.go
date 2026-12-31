package box

import (
	"context"
	"path/filepath"
	"syscall"
)

// FreeDiskMB is the least free disk among the folders given and, on Linux, podman's store of boxes and volumes (on a Mac
// that is inside the podman machine). ok is false when none of them can be asked.
func FreeDiskMB(ctx context.Context, dirs ...string) (mb int, ok bool) {
	if !onMac() {
		if out, err := podman(ctx, "info", "--format", "{{.Store.GraphRoot}}"); err == nil && filepath.IsAbs(out) {
			dirs = append(dirs, out)
		}
	}
	for _, d := range dirs {
		var st syscall.Statfs_t
		if syscall.Statfs(d, &st) != nil {
			continue
		}
		if free := int(uint64(st.Bavail) * uint64(st.Bsize) >> 20); !ok || free < mb {
			mb, ok = free, true
		}
	}
	return mb, ok
}
