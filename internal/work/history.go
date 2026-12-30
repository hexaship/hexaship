package work

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// History says how the branch at tip got there since a time: base is its newest commit from before, on the branch's own line
// (first parents), and commits is every commit since base with its message. base is "" when the branch has none that old.
// A commit's time is its committer date, which GitHub sets when it merges.
func History(ctx context.Context, gitDir, tip string, since time.Time) (base string, commits map[string]string, err error) {
	out, err := exportOut(ctx, gitDir, "rev-list", "--first-parent", "-n", "1", fmt.Sprintf("--until=@%d", since.Unix()-1), tip, "--")
	if err != nil {
		return "", nil, err
	}
	if base = strings.TrimSpace(string(out)); base == "" {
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
