package work

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/receipt"
)

const maxCompared = 4 << 20

// Changes is every wanted file that differs between two commits of the job's own git folder, which no box can reach, with
// its content on both sides. A renamed file is one removed and one new.
func Changes(ctx context.Context, dir, base, head string, want func(path string) bool) ([]receipt.Change, error) {
	if err := guard(dir); err != nil {
		return nil, err
	}
	return ChangesIn(ctx, GitDir(dir), base, head, want)
}

// ChangesIn is Changes for a git folder the host holds on its own, such as a fetched pull request.
func ChangesIn(ctx context.Context, gitDir, base, head string, want func(path string) bool) ([]receipt.Change, error) {
	if base == "" || head == "" || strings.HasPrefix(base, "-") || strings.HasPrefix(head, "-") {
		return nil, errors.New("changes: two commits are required")
	}
	out, err := exportOut(ctx, gitDir, "diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all", "-z", base, head, "--")
	if err != nil {
		return nil, err
	}
	var changes []receipt.Change
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" || !want(p) {
			continue
		}
		c := receipt.Change{Path: p}
		for _, side := range []struct {
			commit string
			into   *[]byte
		}{{base, &c.Old}, {head, &c.New}} {
			b, err := ReadAt(ctx, gitDir, side.commit, p)
			if errors.Is(err, core.ErrNotFound) {
				continue
			}
			if errors.Is(err, ErrNotPlain) {
				return nil, &receipt.Unreadable{Path: p, Why: "is a link or not a plain file, so it was not read"}
			}
			if err != nil {
				return nil, err
			}
			if len(b) > maxCompared {
				return nil, &receipt.Unreadable{Path: p, Why: fmt.Sprintf("is larger than %d MiB, too large to compare", maxCompared>>20)}
			}
			*side.into = append([]byte{}, b...) // empty is still there
		}
		changes = append(changes, c)
	}
	return changes, nil
}
