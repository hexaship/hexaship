package cli

import (
	"fmt"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/github"
)

// #65: the link to install the App is for a repo it is not installed on.
func TestInstallLinkOnlyWhenNotInstalled(t *testing.T) {
	const url = "https://github.com/apps/x/installations/new"
	if got := installLink(github.Status{HasApp: true, Installed: true, Ready: true, InstallURL: url}); got != "" {
		t.Errorf("installed: %q", got)
	}
	if got := installLink(github.Status{HasApp: true, InstallURL: url}); got != url {
		t.Errorf("not installed: %q", got)
	}
}

// An image that is not built is said so; podman is not asked for again.
func TestDoctorNamesTheImageNotPodman(t *testing.T) {
	if box.OnMac() {
		t.Skip("macOS says its own")
	}
	p := checks(finder{})[2]
	if p.name != containersCheck {
		t.Fatal(p.name)
	}
	got := p.fix(fmt.Errorf("the box image x is missing: %w", box.ErrNoImage))
	if got != "The box image is not here yet. Run `hexaship doctor --install` once to get it." {
		t.Errorf("image: %q", got)
	}
	if got := p.fix(fmt.Errorf("podman is not installed")); got != "Install podman, then run `hexaship doctor --install` once to get the image." {
		t.Errorf("podman: %q", got)
	}
}
