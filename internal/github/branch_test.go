package github

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// branchGH answers the calls Reject makes about a branch. FAKE_PR is what `gh pr view` prints.
func branchGH(t *testing.T) (log string) {
	t.Helper()
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	d := t.TempDir()
	log = filepath.Join(d, "log")
	script := `#!/bin/sh
echo "CFG=$GH_CONFIG_DIR TOKEN=${GH_TOKEN:-unset} $*" >> ` + log + `
case "$*" in
  "pr view 5 "*) echo "$FAKE_PR" ;;
  "api -X GET repos/acme/app/git/ref/heads/hexaship/add-it-k7mq") echo '{"object":{"sha":"abc1234abc1234abc1234abc1234abc1234abc12"}}' ;;
  "api -X GET repos/acme/app/git/ref/heads/hexaship/gone-k7mq") echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;;
  "api -X DELETE repos/acme/app/git/refs/heads/hexaship/add-it-k7mq") ;;
  *) echo "unexpected $*" >&2; exit 1 ;;
esac
`
	os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o755)
	old := ghBin
	ghBin = filepath.Join(d, "gh")
	t.Cleanup(func() { ghBin = old })
	t.Setenv("GH_TOKEN", "person-token-must-not-be-used")
	return log
}

func TestHeadBranch(t *testing.T) {
	ctx, c := context.Background(), New()
	branchGH(t)
	for _, tc := range []struct{ name, pr, branch, repo string }{
		{"same repo", `{"headRefName":"hexaship/add-it-k7mq","headRepository":{"name":"app"},"headRepositoryOwner":{"login":"acme"},"isCrossRepository":false}`,
			"hexaship/add-it-k7mq", "acme/app"},
		{"fork", `{"headRefName":"hexaship/add-it-k7mq","headRepository":{"name":"app"},"headRepositoryOwner":{"login":"stranger"},"isCrossRepository":true}`,
			"hexaship/add-it-k7mq", ""},
		{"fork that was deleted", `{"headRefName":"x","headRepository":null,"headRepositoryOwner":{"login":""},"isCrossRepository":true}`, "x", ""},
	} {
		t.Setenv("FAKE_PR", tc.pr)
		branch, repo, err := c.HeadBranch(ctx, "acme/app", 5)
		if err != nil || branch != tc.branch || repo != tc.repo {
			t.Fatalf("%s: %q %q %v", tc.name, branch, repo, err)
		}
	}
	t.Setenv("FAKE_PR", "not json")
	if _, _, err := c.HeadBranch(ctx, "acme/app", 5); err == nil {
		t.Fatal("read nonsense")
	}
	if _, _, err := c.HeadBranch(ctx, "acme/app; rm", 5); err == nil {
		t.Fatal("bad repo")
	}
}

func TestBranchTipAndDelete(t *testing.T) {
	ctx, c := context.Background(), New()
	log := branchGH(t)
	sha, ok, err := c.BranchTip(ctx, "acme/app", "hexaship/add-it-k7mq", "/login")
	if err != nil || !ok || sha != "abc1234abc1234abc1234abc1234abc1234abc12" {
		t.Fatalf("%q %v %v", sha, ok, err)
	}
	if _, ok, err := c.BranchTip(ctx, "acme/app", "hexaship/gone-k7mq", "/login"); ok || err != nil {
		t.Fatalf("missing branch: %v %v", ok, err)
	}
	if err := c.DeleteBranch(ctx, "acme/app", "hexaship/add-it-k7mq", "/login"); err != nil {
		t.Fatal(err)
	}
	got := read(log)
	for _, w := range []string{"CFG=/login TOKEN=unset api -X DELETE repos/acme/app/git/refs/heads/hexaship/add-it-k7mq"} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, "person-token") {
		t.Fatal("the person's token was used")
	}
	// Nothing odd reaches gh: a name that climbs out of the path, an empty login, a bad repo.
	before := read(log)
	for _, bad := range [][3]string{{"acme/app", "../main", "/login"}, {"acme/app", "hexaship/x y", "/login"}, {"acme", "hexaship/x", "/login"},
		{"acme/app", "hexaship/x", ""}, {"acme/app", "/main", "/login"}} {
		if c.DeleteBranch(ctx, bad[0], bad[1], bad[2]) == nil {
			t.Fatalf("deleted %v", bad)
		}
		if _, _, err := c.BranchTip(ctx, bad[0], bad[1], bad[2]); err == nil {
			t.Fatalf("read %v", bad)
		}
	}
	if read(log) != before {
		t.Fatal("a bad call reached gh")
	}
}
