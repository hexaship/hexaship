package work

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// History places where the branch at tip stood before a time: base is the newest commit on the branch's own line (first
// parents) with nothing behind it, itself included, that is dated at or after since or is one of merged (the commits of
// what was merged since). commits is every commit since base with its message. base is "" when there is no such commit.
//
// A commit's date is written by whoever made it, so dates alone would put a backdated commit, merged fast-forward, before
// the range. merged closes that for pull requests. A backdated commit pushed straight to the branch can still sit at or
// before base, and nothing here may say it was checked.
func History(ctx context.Context, gitDir, tip string, since time.Time, merged map[string]bool) (base string, commits map[string]string, err error) {
	// Parents come before their children, so one pass knows what is behind each commit.
	out, err := exportOut(ctx, gitDir, "log", "--no-show-signature", "--topo-order", "--reverse", "--format=%H %ct %P", tip, "--")
	if err != nil {
		return "", nil, err
	}
	later, first := map[string]bool{}, map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			return "", nil, errors.New("unreadable history")
		}
		at, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			return "", nil, errors.New("unreadable history")
		}
		sha, parents := f[0], f[2:]
		later[sha] = merged[sha] || !time.Unix(at, 0).Before(since)
		for _, p := range parents {
			later[sha] = later[sha] || later[p]
		}
		if len(parents) > 0 {
			first[sha] = parents[0]
		}
	}
	for base = tip; base != "" && later[base]; {
		base = first[base]
	}
	if base == "" {
		return "", nil, nil
	}
	if out, err = exportOut(ctx, gitDir, "log", "--no-show-signature", "-z", "--format=%H%x00%B", base+".."+tip, "--"); err != nil {
		return "", nil, err
	}
	commits = map[string]string{}
	f := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		sha := strings.TrimSpace(f[i])
		if len(sha) < 40 {
			return "", nil, errors.New("unreadable history")
		}
		commits[sha] = f[i+1]
	}
	return base, commits, nil
}
