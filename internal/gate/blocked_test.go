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

// hostCheck is a check whose build failed and was refused a host: line is what it printed, more is added to its result.
func hostCheck(line, more string) string {
	return "#!/bin/sh\ndir=$(dirname \"$0\")\necho '" + line + "'\n" +
		`echo '{"failed":1,"build":"failed",` + more + `"blocked_hosts":[{"host":"files.acme.dev","step":"build","command":"make"}],"head":"'$HEXASHIP_CHECK_HEAD'"}' > "$dir/result.json"; exit 1` + "\n"
}

// The explanation of a failed build that names the host.
const hostWhy = `"why":{"stage":"build","cause":"blocked host","text":"The build failed (exit 1). It asked for files.acme.dev."},`

func hostFixture(t *testing.T, script string) *fixture {
	f := newFixture(t, "new line")
	f.job.Remote = "acme/app"
	write(t, f.checks+"/check.sh", script)
	os.Chmod(f.checks+"/check.sh", 0o755)
	return f
}

// An explanation that names the host is not a box's stop: the question still comes, and the builder is not sent in.
func TestAnExplainedBlockedHostIsStillAskedAbout(t *testing.T) {
	f := hostFixture(t, hostCheck("FAIL  build: build failed", hostWhy))
	res := f.blocked("test")
	if len(f.fixes()) != 0 || !strings.Contains(res.Reason, "To allow it for acme/app only") ||
		slices.ContainsFunc(res.Findings, func(f core.Finding) bool { return f.Step != core.StepBox }) {
		t.Fatalf("%d fixes: %+v", len(f.fixes()), res)
	}
	if h, err := core.ReadHosts("acme/app"); err != nil || !slices.Equal(h.Asked, []string{"files.acme.dev"}) {
		t.Fatalf("%+v %v", h, err)
	}
}

// A box out of memory or room stops the job before the host question. The host is still named and offered, and is asked about
// on a later run without that stop.
func TestABoxStopStillSaysWhichHostWasRefused(t *testing.T) {
	for name, c := range map[string]struct{ line, more, said string }{
		"out of memory": {"FAIL  build: build failed", `"out_of_memory":"The build ran out of memory.",`, "ran out of memory"},
		"box limit":     {"FAIL  build: build failed: write /tmp/a: no space left on device", hostWhy, "ran out of disk space"},
	} {
		t.Run(name, func(t *testing.T) {
			f := hostFixture(t, hostCheck(c.line, c.more))
			res := f.blocked("test")
			for _, want := range []string{c.said, "not allowed for acme/app", "hexaship allow-host files.acme.dev"} {
				if !strings.Contains(res.Reason, want) {
					t.Errorf("lacks %q: %s", want, res.Reason)
				}
			}
			if len(f.fixes()) != 0 || strings.Contains(res.Reason, "To allow it") || !slices.Equal(res.AskedHosts, []string{"files.acme.dev"}) {
				t.Fatalf("%d fixes, offered %v: %s", len(f.fixes()), res.AskedHosts, res.Reason)
			}
			if h, err := core.ReadHosts("acme/app"); err != nil || len(h.Asked) != 0 {
				t.Fatalf("recorded as asked: %+v %v", h, err)
			}
			write(t, f.checks+"/check.sh", hostCheck("FAIL  build: build failed", ""))
			if res = f.blocked("test"); !strings.Contains(res.Reason, "To allow it for acme/app only") {
				t.Fatal(res.Reason)
			}
		})
	}
}
