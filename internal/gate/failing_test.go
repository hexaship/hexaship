package gate

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// A check that still fails after every try reaches the person as failed, and nothing is pushed (blocked asserts that).
func TestACheckThatKeepsFailingIsListedAndNeverPushed(t *testing.T) {
	f := newFixture(t, "BROKEN")
	n := 0
	f.fix = func(dir string) { // the builder changes something every time, never enough
		n++
		write(t, dir+"/page.txt", strings.Replace(page, "old line", "BROKEN "+strings.Repeat("again ", n), 1))
	}
	res := f.blocked("test")
	if len(f.fixes()) != tries || len(res.Findings) != 1 || !strings.HasPrefix(res.Findings[0].Text, "FAIL the page shows") ||
		!strings.Contains(res.Reason, "1 failed") {
		t.Fatalf("%d fixes: %+v", len(f.fixes()), res)
	}
}

// The check's exit and its written result must both be clean; either one alone is not a pass.
func TestExitAndResultMustBothBeClean(t *testing.T) {
	for name, end := range map[string]string{
		"exit 1, clean result": `echo '{"passed":1,"head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"; exit 1`,
		"exit 0, a failure":    `echo '{"passed":1,"failed":1,"head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"`,
		"exit 0, one not run":  `echo '{"passed":1,"not_tested":1,"head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"`,
		"exit 0, nothing ran":  `echo '{"head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"`,
		"exit 0, no result":    ``,
		"killed":               `kill -9 $$`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "new line")
			f.fix = func(string) {}
			write(t, f.checks+"/check.sh", "#!/bin/sh\ndir=$(dirname \"$0\")\n"+end+"\n")
			os.Chmod(f.checks+"/check.sh", 0o755)
			res, err := f.run()
			if res.Passed || f.remote() != "" || f.opened != 0 || (err == nil && res.Step != "test") {
				t.Fatalf("%+v %v", res, err)
			}
		})
	}
}

// When the box itself ran out of space or file watchers, changing the code cannot help: the person is told what ran out, and the
// builder is not asked to fix anything. An ordinary failed build still goes back to the builder.
func TestABoxThatRanOutIsNotAFixForTheBuilder(t *testing.T) {
	for name, c := range map[string]struct {
		log, want string
	}{
		"disk":     {"Error: ENOSPC: no space left on device, write", "ran out of disk space"},
		"home":     {"npm ERR! ENOSPC: no space left on device, open '/home/hexaship/.cache/pnpm/x'", "its home folder (512 MB"},
		"watchers": {"Error: ENOSPC: System limit for number of file watchers reached, watch '/work/app'", "ran out of file watchers"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "new line")
			f.fix = func(dir string) { write(t, dir+"/page.txt", page+"\nmore\n") }
			write(t, f.checks+"/check.sh", "#!/bin/sh\ndir=$(dirname \"$0\")\ncat > \"$dir/build.log\" <<'EOF'\n"+c.log+"\nEOF\n"+
				`echo '{"failed":1,"build":"failed","head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"; exit 1`+"\n")
			os.Chmod(f.checks+"/check.sh", 0o755)
			res := f.blocked("test")
			if len(f.fixes()) != 0 || !strings.Contains(res.Reason, c.want) || !strings.Contains(res.Reason, "not a mistake in the change") ||
				len(res.Findings) < 2 || res.Findings[0].Text != res.Reason || slices.ContainsFunc(res.Findings, func(f core.Finding) bool { return f.Step != core.StepBox }) {
				t.Fatalf("%d fixes: %+v", len(f.fixes()), res)
			}
		})
	}
	t.Run("an ordinary failure still goes back", func(t *testing.T) {
		f := newFixture(t, "BROKEN")
		f.fix = func(dir string) { write(t, dir+"/page.txt", strings.Replace(page, "old line", "BROKEN again", 1)) }
		write(t, f.checks+"/check.sh", "#!/bin/sh\ndir=$(dirname \"$0\")\necho 'Error: Cannot find module x' > \"$dir/build.log\"\n"+
			`echo '{"failed":1,"build":"failed","head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"; exit 1`+"\n")
		os.Chmod(f.checks+"/check.sh", 0o755)
		f.blocked("test")
		if len(f.fixes()) == 0 {
			t.Fatal("a build that failed on the code was not sent to the builder")
		}
	})
}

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
		got := boxLimit(in)
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
