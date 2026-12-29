package cli

import (
	"runtime/debug"
	"testing"
)

// #83: a build says which commit it is, with no brackets of its own.
func TestVersionNamesItsCommit(t *testing.T) {
	stamp := func(revision, at, modified string) []debug.BuildSetting {
		return []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: revision},
			{Key: "vcs.time", Value: at}, {Key: "vcs.modified", Value: modified}}
	}
	const commit = "abc1234def5678abc1234def5678abc1234def56"
	const pseudo = "v0.0.0-20261224111807-abc1234def56"
	for name, c := range map[string]struct {
		module   string
		settings []debug.BuildSetting
		want     string
	}{
		"a clone":              {pseudo, stamp(commit, "2026-12-24T11:18:07Z", "false"), "dev, commit abc1234 of 2026-12-24"},
		"with its own changes": {"", stamp(commit, "2026-12-24T11:18:07Z", "true"), "dev, commit abc1234 of 2026-12-24, modified"},
		"no time":              {"", stamp(commit, "", "false"), "dev, commit abc1234"},
		"go install":           {pseudo, nil, pseudo},
		"built without git":    {"(devel)", nil, "dev"},
	} {
		info := &debug.BuildInfo{Main: debug.Module{Version: c.module}, Settings: c.settings}
		if got := describeBuild("dev", info); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
