package cli

import (
	"runtime/debug"
	"time"
)

// Version is set at build time with -ldflags "-X github.com/hexaship/hexaship/internal/cli.Version=...".
var Version = "dev"

// buildVersion is Version and the commit this program was built from, which Go writes into a program built in a git clone,
// as install.sh and the Mac installer do.
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return Version
	}
	return describeBuild(Version, info)
}

// describeBuild gives "0.1.0, commit abc1234 of 2026-12-24", with "modified" when the clone had changes of its own. A
// program from `go install` has no clone behind it, and its module version names the commit instead. No brackets: the
// installers put this in brackets.
func describeBuild(version string, info *debug.BuildInfo) string {
	var commit, day string
	modified := false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			commit = s.Value[:min(7, len(s.Value))]
		case "vcs.time":
			if t, err := time.Parse(time.RFC3339, s.Value); err == nil {
				day = t.UTC().Format(time.DateOnly)
			}
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if commit == "" {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
		return version
	}
	out := version + ", commit " + commit
	if day != "" {
		out += " of " + day
	}
	if modified {
		out += ", modified"
	}
	return out
}
