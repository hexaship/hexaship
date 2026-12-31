package check

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box/boxtest"
	"github.com/hexaship/hexaship/internal/core"
)

// The change under test runs in the build box, the test box and the app box. None of the three can read Hexaship's key, database,
// results or any GitHub login, or reach GitHub. A probe in the change runs in each; any leak fails that stage.
func TestCheckBoxesCannotReachHexashipsIdentity(t *testing.T) {
	boxtest.Need(t)
	hx := t.TempDir()
	t.Setenv("HEXASHIP_HOME", hx)
	change := t.TempDir()
	if err := os.WriteFile(filepath.Join(change, "probe.py"), []byte(boxtest.Plant(t, hx)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(change, "serve.py"), []byte(serve), 0o644); err != nil {
		t.Fatal(err)
	}
	const probe = `python3 probe.py > /tmp/r; cat /tmp/r; grep -qx CLEAN /tmp/r`
	profile := core.Profile{
		Build: probe,
		Test:  probe,
		Start: `exec python3 /work/serve.py`,
	}
	checks := json.RawMessage(`{"scenarios":[{"name":"the app box is clean","steps":[{"do":"open","path":"/"},{"do":"see","text":"CLEAN"},{"do":"not_see","text":"LEAK"}]}]}`)
	run := func(p core.Profile, checks json.RawMessage) (int, string, Result) {
		dir := t.TempDir()
		if _, err := Prepare(dir, p, checks, "hexaship", core.Needs{}); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		code := runIn(context.Background(), dir, change, &out)
		res, err := ReadResult(dir)
		if err != nil {
			t.Fatal(err)
		}
		logs := out.String()
		for _, n := range []string{"build.log", "tests.log"} {
			b, _ := os.ReadFile(filepath.Join(dir, n))
			logs += "\n" + n + ":\n" + string(b)
		}
		return code, logs, res
	}
	code, logs, res := run(profile, checks)
	if len(res.Scenarios) == 1 {
		t.Logf("build box %.1fs, test box %.1fs, app box scenario %.1fs", res.BuildSeconds, res.TestSeconds, res.Scenarios[0].Seconds)
	}
	if code != 0 || res.Build != "passed" || res.Tests != "passed" || res.Passed != 3 {
		t.Fatalf("code %d, %+v\n%s", code, res, logs)
	}
	// Control, one stage at a time (a failed build stops a run): a token that does reach the box is caught in each, so the pass
	// above means something.
	leaked := map[string]string{"GH_TOKEN": boxtest.Canary}
	none := json.RawMessage(`{"scenarios":[]}`)
	if _, logs, res = run(core.Profile{Build: probe, Env: leaked}, none); res.Build != "failed" || !strings.Contains(logs, "LEAK environment GH_TOKEN") {
		t.Errorf("build box: the probe missed a planted token: %+v\n%s", res, logs)
	}
	if _, logs, res = run(core.Profile{Test: probe, Env: leaked}, none); res.Tests != "failed" || !strings.Contains(logs, "LEAK environment GH_TOKEN") {
		t.Errorf("test box: the probe missed a planted token: %+v\n%s", res, logs)
	}
	// The app box must show the probe's own LEAK line, not merely fail: a probe that crashed or printed nothing would fail too.
	caught := json.RawMessage(`{"scenarios":[{"name":"the probe caught the planted token","steps":[{"do":"open","path":"/"},{"do":"see","text":"LEAK environment GH_TOKEN"}]}]}`)
	if _, logs, res = run(core.Profile{Start: profile.Start, Env: leaked}, caught); res.Passed != 1 || len(res.Scenarios) != 1 || res.Scenarios[0].Status != "passed" {
		t.Errorf("app box: the probe missed a planted token: %+v\n%s", res, logs)
	}
}

// serve is the app in the app box. It takes connections at once and starts the probe in the same box, with the app's own
// environment; the page is what the probe printed, and nothing is sent until the probe is done. So the checker's first request
// (waitForApp's fetch in run.cjs) is the one that waits: a timeout added to that fetch would break this test. The probe walks every file the box can see, which on a slow
// machine (the boxes slot's nested, low-priority boxes) takes longer than the 15 s an app gets to answer: started before the
// server, as it was, the probe made the app look dead and the scenario came back not tested, which says nothing about leaks.
const serve = `import http.server, os, subprocess, sys, threading
probe = subprocess.Popen([sys.executable, '/work/probe.py'], stdout=subprocess.PIPE)
lock, page = threading.Lock(), []
class App(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        with lock:
            if not page: page.append(probe.communicate()[0])
        self.send_response(200)
        self.send_header('Content-Type', 'text/html; charset=utf-8')
        self.send_header('Content-Length', str(len(page[0])))
        self.end_headers()
        self.wfile.write(page[0])
    def log_message(self, *args): pass
http.server.ThreadingHTTPServer(('127.0.0.1', int(os.environ['PORT'])), App).serve_forever()
`
