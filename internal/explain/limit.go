package explain

import (
	"regexp"
	"strings"
)

var (
	// Error-shaped only: a passing test named after ENOSPC, a file called ENOSPC.ts or a missing watched path is not the box.
	watchersOut = regexp.MustCompile(`(?i)file watchers reached|(?:OS file|inotify) watch limit reached|inotify_add_watch[^\n]*(?:ENOSPC|no space left)|(?:ENOSPC|no space left)[^\n]*inotify_add_watch`)
	diskOut     = regexp.MustCompile(`(?i:no space left on device)|code: ?['"]ENOSPC['"]|errno:? ?-28\b|os error 28\b`)
	// A write refused on a folder the box mounts, the folder itself (rmdir or rename of /out, say): no change to the code mends
	// that. A read-only write anywhere else (the root, a file under /work while the app runs) the builder can move to /tmp,
	// the home folder or $OUT, so it still goes back to the builder. Node, coreutils, Go, Python and Rust spell the error
	// differently; the mount point must be the whole path, quoted or ending the line, on the same line as the error.
	readOnlyOut = regexp.MustCompile(`(?i)(?:EROFS: read-only file system|code: ?['"]EROFS['"]|[:\]] read-only file system|read-only file system \(os error 30\))`)
	mountRoot   = regexp.MustCompile(`(?:^|[\s'"(:=])(/work|/cache|/out)(?:['"),:]|\s|$)`)
	// the folders of a box, the only paths named back to the person: never text the build printed
	boxFolder = regexp.MustCompile(`(?:^|[\s'"(:=])(/home/hexaship|/tmp|/cache|/work|/out)(?:/|\b)`)
)

// BoxLimit says in plain words what the check's box ran out of, or returns "" when the output shows no such thing. It is only
// asked about a check that already failed. What is named comes from this list, not from the build's own words.
func BoxLimit(out string) string {
	cause, clause := limit(out)
	if cause == "" {
		return ""
	}
	note := " This is a limit of the box the checks run in, not a mistake in the change, so it was not sent back to the builder."
	if cause == Mounted {
		note = " The box mounts that folder, so it can be written into but not removed or replaced." + note
	}
	return "The checks' output mentions " + clause + note
}

// limit finds what the output says the box ran out of, or refused: "" and "" when it says no such thing.
func limit(out string) (Cause, string) {
	if watchersOut.MatchString(out) {
		return Watchers, "that the box ran out of file watchers: a tool in the build tried to watch more files than this " +
			"computer allows (fs.inotify.max_user_watches; a retry hits the same limit until it is raised)."
	}
	for _, loc := range readOnlyOut.FindAllStringIndex(out, -1) {
		if m := mountRoot.FindStringSubmatch(lineAt(out, loc[0])); m != nil {
			what := map[string]string{"/work": "project folder", "/cache": "package cache", "/out": "build output folder"}[m[1]]
			return Mounted, "that the build tried to remove or replace the " + what + " (" + m[1] + ") itself."
		}
	}
	loc := diskOut.FindStringIndex(out)
	if loc == nil {
		return "", ""
	}
	where := "its temporary folders (the home folder and /tmp hold 512 MB each, and are emptied after every run)"
	if m := boxFolder.FindStringSubmatch(lineAt(out, loc[0])); m != nil {
		switch m[1] {
		case "/home/hexaship":
			where = "its home folder (512 MB, emptied after every run)"
		case "/tmp":
			where = "its /tmp folder (512 MB, emptied after every run)"
		case "/cache":
			where = "its package cache"
		default:
			where = "the project folder of the check on this machine"
		}
	}
	return Disk, "that the box ran out of disk space in " + where + "."
}

// lineAt is the whole line of out that holds byte i.
func lineAt(out string, i int) string {
	line := out[strings.LastIndex(out[:i], "\n")+1:]
	if j := strings.Index(line, "\n"); j >= 0 {
		line = line[:j]
	}
	return line
}
