package work

import (
	"context"
	"strings"
)

// Current says what the person's own checkout is on: the branch ("" when detached), its commit, and whether it holds
// changes that are in no commit.
func Current(ctx context.Context, repoDir string) (branch, head string, dirty bool, err error) {
	if head, err = personTrim(ctx, repoDir, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return "", "", false, err
	}
	if branch, err = personTrim(ctx, repoDir, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		return "", "", false, err
	}
	if branch == "HEAD" {
		branch = ""
	}
	out, err := personTrim(ctx, repoDir, "status", "--porcelain")
	return branch, head, out != "", err
}

// Within says whether commit is part of tip's history, as far as the person's checkout knows. A tip it has never fetched
// counts as no.
func Within(ctx context.Context, repoDir, commit, tip string) bool {
	_, err := person(ctx, repoDir, "merge-base", "--is-ancestor", commit, tip)
	return err == nil
}

// Subjects is the first line of up to ten commits that head has and base does not, newest first.
func Subjects(ctx context.Context, gitDir, base, head string) ([]string, error) {
	out, err := exportOut(ctx, gitDir, "log", "--no-show-signature", "--format=%s", "-n", "10", base+".."+head)
	if err != nil {
		return nil, err
	}
	var all []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			all = append(all, l)
		}
	}
	return all, nil
}
