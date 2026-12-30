package gate

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

const blockedCheck = "#!/bin/sh\ndir=$(dirname \"$0\")\necho 'FAIL  build: build failed'\n" +
	`echo '{"failed":1,"build":"failed","blocked_hosts":[{"host":"files.acme.dev","step":"build","command":"make"}],"head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"; exit 1` + "\n"

// The first time a build needs a host the job stops and asks the person; the builder is not sent to work around it. The
// same host is not asked about again.
func TestABlockedHostIsAskedAboutOnce(t *testing.T) {
	f := newFixture(t, "new line")
	f.job.Remote = "acme/app"
	f.fix = func(dir string) { write(t, dir+"/page.txt", page+strings.Repeat("more\n", len(f.fixes()))) }
	write(t, f.checks+"/check.sh", blockedCheck)
	os.Chmod(f.checks+"/check.sh", 0o755)
	res := f.blocked("test")
	if len(f.fixes()) != 0 || !strings.Contains(res.Reason, "hexaship allow-host files.acme.dev") || !strings.Contains(res.Reason, "for acme/app only") ||
		slices.ContainsFunc(res.Findings, func(f core.Finding) bool { return f.Step != core.StepBox }) {
		t.Fatalf("%d fixes: %+v", len(f.fixes()), res)
	}
	if !slices.Equal(res.AskedHosts, []string{"files.acme.dev"}) {
		t.Fatalf("asked %v", res.AskedHosts)
	}
	if h, err := core.ReadHosts("acme/app"); err != nil || !slices.Equal(h.Asked, []string{"files.acme.dev"}) || len(h.Allowed) != 0 {
		t.Fatalf("%+v %v", h, err)
	}
	res = f.blocked("test")
	if len(f.fixes()) != tries || strings.Contains(res.Reason, "To allow it") || !strings.Contains(res.Reason, "not allowed for acme/app") {
		t.Fatalf("%d fixes: %s", len(f.fixes()), res.Reason)
	}
	if !slices.Equal(res.AskedHosts, []string{"files.acme.dev"}) { // still offered to the person, though only mentioned
		t.Fatalf("asked %v", res.AskedHosts)
	}
}
