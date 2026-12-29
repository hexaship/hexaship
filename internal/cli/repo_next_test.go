package cli

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/github"
)

// What the Repository line sends the person to do, by what GitHub's answer said.
func TestRepoNext(t *testing.T) {
	for name, c := range map[string]struct {
		s    github.Status
		want string
	}{
		"ready":            {github.Status{Login: github.LoginOwn, Ready: true}, ""},
		"no login chosen":  {github.Status{}, "hexaship init --github own (or --github app)"},
		"no App yet":       {github.Status{Login: github.LoginApp}, "hexaship init --github own (or --github app)"},
		"not installed":    {github.Status{Login: github.LoginApp, HasApp: true, InstallURL: "https://github.com/apps/x/installations/new"}, "install the Hexaship App on acme/app (https://github.com/apps/x/installations/new), then run `hexaship doctor`"},
		"own cannot push":  {github.Status{Login: github.LoginOwn}, ""},
		"installed, ready": {github.Status{Login: github.LoginApp, HasApp: true, Installed: true, Ready: true}, ""},
	} {
		if got := repoNext(c.s, "acme/app"); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if !strings.Contains(RepoState{Unreachable: true}.repoStep(), "inside your repo's checkout") {
		t.Error("an unreachable folder is not sent to a checkout")
	}
}
