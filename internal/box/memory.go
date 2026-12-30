package box

import (
	"context"
	"os"
	"strconv"
	"strings"
)

// meminfo is Linux's account of its memory. Only tests change it.
var meminfo = "/proc/meminfo"

// FreeMemoryMB is how much memory boxes can have now, 0 when it cannot be told: what Linux calls available; on a Mac, where
// boxes run in the podman machine, all the memory of that machine.
func FreeMemoryMB(ctx context.Context) int {
	if onMac() {
		out, err := podman(ctx, "info", "--format", "{{.Host.MemTotal}}")
		n, aerr := strconv.ParseInt(out, 10, 64)
		if err != nil || aerr != nil {
			return 0
		}
		return int(n >> 20)
	}
	b, err := os.ReadFile(meminfo)
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "MemAvailable:" {
			kb, err := strconv.Atoi(f[1])
			if err != nil {
				return 0
			}
			return kb >> 10
		}
	}
	return 0
}

// OOMKilled says whether the kernel killed something in this box for lack of memory. The box must have been made with Keep
// and not yet cleaned up.
func OOMKilled(ctx context.Context, name string) bool {
	out, err := podman(ctx, "inspect", "--format", "{{.State.OOMKilled}}", name)
	return err == nil && out == "true"
}
