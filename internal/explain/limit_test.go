package explain

import (
	"strings"
	"testing"
)

func TestBoxLimit(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "build failed: Cannot find module": "", "a word like ENOSPCfoo or enospc": "",
		"Error: ENOSPC: no space left on device, write":                                        "disk space in its temporary folders",
		"write /tmp/metro-cache/x: no space left on device":                                    "its /tmp folder",
		"x\nError: ENOSPC: no space left on device, open '/home/hexaship/.expo/state.json'\ny": "its home folder",
		"open '/cache/npm/_cacache/x': no space left on device":                                "its package cache",
		"ENOSPC: no space left on device, write '/work/node_modules/a'":                        "project folder",
		"ENOSPC: no space left on device, open '/work/src/watchlist.json'":                     "project folder",
		"{ errno: -28, code: 'ENOSPC', syscall: 'write' }":                                     "disk space",
		"failed to write file: No space left on device (os error 28)":                          "disk space",
		"Error: ENOSPC: System limit for number of file watchers reached, watch '/work'":       "file watchers",
		"inotify_add_watch(/work) failed: ENOSPC":                                              "file watchers",
		"OSError: [Errno 28] inotify watch limit reached":                                      "file watchers",
		"Error: OS file watch limit reached. about [\"/work\"]":                                "file watchers",
		"  ✓ warns when the watch limit reached (2 ms)":                                        "",
		"Error: EROFS: read-only file system, rmdir '/out'":                                    "build output folder (/out) itself",
		"rmdir: failed to remove '/work': Read-only file system":                               "project folder (/work) itself",
		"OSError: [Errno 30] Read-only file system: '/cache'":                                  "package cache (/cache) itself",
		// Read-only writes the builder can move elsewhere, and an error a passing test only printed, still go to the builder.
		"rmdir: failed to remove '/out/app': Read-only file system":         "",
		"open /work/.next/cache/x: read-only file system":                   "",
		"OSError: [Errno 30] Read-only file system: '/usr/lib/x'":           "",
		"{ errno: -30, code: 'EROFS', syscall: 'mkdir' }":                   "",
		"console.error\n    Error: EROFS: read-only file system, open '/x'": "",
		// Not the box: a passing test named after it, a file named after it, a watched path that is missing.
		"  ✓ retries the write on ENOSPC (3 ms)\n  ✕ saves the draft":        "",
		"src/errors/ENOSPC.ts(3,1): error TS2304: Cannot find name 'x'.":     "",
		"inotify_add_watch(/work/missing) failed: No such file or directory": "",
		"  ✓ refuses a read-only file system (2 ms)\n  ✕ saves":              "",
	} {
		got := BoxLimit(in)
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
