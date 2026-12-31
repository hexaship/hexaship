package check

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/box/boxtest"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/explain"
)

// The slow proof reads the sample app's six versions and their checks from where the person keeps them.
var (
	sandbox     = os.Getenv("HEXASHIP_SANDBOX")      // a folder with one checkout per version
	trialChecks = os.Getenv("HEXASHIP_TRIAL_CHECKS") // the checks file for them
)

func setupBrowser(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("podman"); err != nil {
		boxtest.Skip(t, "no podman")
	}
	if p := os.Getenv("HX_PODMAN"); p != "" { // temporary: a podman wrapper while box lacks --userns for NetOf
		old := box.Podman
		box.Podman = p
		t.Cleanup(func() { box.Podman = old })
	}
	if Doctor() != nil && exec.Command("podman", "image", "exists", "localhost/hx-checkproof:1").Run() == nil {
		// until the real box image is built, use a local image with Chromium
		image = "localhost/hx-checkproof:1"
		t.Cleanup(func() { image = "" })
	}
	if err := Doctor(); err != nil {
		boxtest.Skip(t, "no box: ", err)
	}
}

// inDir runs Run with dir as the working folder, like the gate does.
func inDir(t *testing.T, cwd string, p core.Profile, checks string) (int, string, Result, string) {
	t.Helper()
	d := t.TempDir()
	if _, err := Prepare(d, p, json.RawMessage(checks), "/bin/false", core.Needs{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code := runIn(context.Background(), d, cwd, &out)
	r, err := ReadResult(d)
	if err != nil {
		t.Fatal(err)
	}
	return code, out.String(), r, d
}

func TestPrepare(t *testing.T) {
	d := filepath.Join(t.TempDir(), "c")
	s, err := Prepare(d, core.Profile{Build: "x"}, nil, "/opt/it's/hexaship", core.Needs{})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(s)
	if st.Mode().Perm() != 0o700 {
		t.Fatal(st.Mode())
	}
	b, _ := os.ReadFile(s)
	if !strings.Contains(string(b), `'/opt/it'\''s/hexaship' run-check`) {
		t.Fatal(string(b))
	}
}

func TestNothingIsNotTested(t *testing.T) {
	code, out, _, _ := inDir(t, t.TempDir(), core.Profile{}, "")
	if code != 2 || !strings.Contains(out, "NOT TESTED") {
		t.Fatal(code, out)
	}
}

func TestNumberBoundary(t *testing.T) {
	// the same rule the browser script uses, checked there through node
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	script := `const esc=s=>s.replace(/[.*+?^${}()|[\]\\]/g,'\\$&');
const seen=(page,text)=>{const pre=/^\d/.test(text)?'(?<![\\d]|\\d[.,])':'';const post=/\d$/.test(text)?'(?!\\d|[.,]\\d)':'';return new RegExp(pre+esc(text)+post).test(page)};
console.log([seen('15 items','5'),seen('5 items','5'),seen('total 1.5','5'),seen('count: 5.','5'),seen('Hello','Hello')].join())`
	b, err := exec.Command(node, "-e", script).Output()
	if err != nil || strings.TrimSpace(string(b)) != "false,true,false,true,true" {
		t.Fatal(string(b), err)
	}
	if !strings.Contains(string(runScript), "(?<![\\\\d]|\\\\d[.,])") {
		t.Fatal("script changed; update this test")
	}
}

// Real proof against the six versions of the sample app.
func TestSandboxVersions(t *testing.T) {
	if os.Getenv("HEXASHIP_SLOW") != "1" {
		t.Skip("slow proof: set HEXASHIP_SLOW=1")
	}
	if _, err := os.Stat(sandbox); sandbox == "" || err != nil {
		t.Skip("no sandbox: set HEXASHIP_SANDBOX")
	}
	setupBrowser(t)
	b, err := os.ReadFile(trialChecks)
	if err != nil {
		t.Skip("no trial checks")
	}
	p := core.Profile{Build: "go build -o {out}/app ./cmd/hexaship", Start: "ADDR=127.0.0.1:$PORT $OUT/app serve", Test: "go test ./...", Env: map[string]string{"ADMIN_TOKEN": "test-admin"}}
	for _, n := range []string{"fixed", "birch", "cedar", "delta", "ember", "flint"} {
		start := time.Now()
		code, out, r, _ := inDir(t, filepath.Join(sandbox, n), p, string(b))
		t.Logf("%s: exit %d in %s, %d/%d/%d\n%s", n, code, time.Since(start).Round(time.Second), r.Passed, r.Failed, r.NotTested, out)
		if (n == "fixed") != (code == 0) {
			t.Errorf("%s: exit %d", n, code)
		}
		if n != "fixed" && code != 1 {
			t.Errorf("%s should fail with 1, got %d", n, code)
		}
	}
}

const testApp = `package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

func main() {
	switch os.Getenv("MODE") {
	case "crash":
		os.Exit(3)
	case "hang":
		time.Sleep(time.Hour)
	}
	// What "/" answers when there are no scenarios: "s500" is a bare 500, "moved500" redirects to one.
	// "local500" and "loop500" name themselves in the redirect; "badloc" sends one that is no address.
	if mode := os.Getenv("MODE"); mode == "moved500" || mode == "local500" || mode == "loop500" || mode == "badloc" || len(mode) == 4 && mode[0] == 's' {
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			switch {
			case mode == "moved500" && r.URL.Path == "/":
				http.Redirect(w, r, "/home", http.StatusFound)
			case (mode == "local500" || mode == "loop500") && r.URL.Path == "/":
				host := map[string]string{"local500": "localhost", "loop500": "127.0.0.1"}[mode]
				http.Redirect(w, r, "http://"+host+":"+os.Getenv("PORT")+"/home", http.StatusFound)
			case mode == "moved500" || mode == "local500" || mode == "loop500":
				w.WriteHeader(500)
			case mode == "badloc":
				w.Header().Set("Location", "http://[")
				w.WriteHeader(http.StatusFound)
			case mode == "s302":
				http.Redirect(w, r, "https://sign-in.example/", http.StatusFound)
			default:
				code := 0
				fmt.Sscan(mode[1:], &code)
				w.WriteHeader(code)
			}
		})
		http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), nil)
		return
	}
	_, readErr := os.ReadFile(os.Getenv("KEYFILE"))
	writeErr := os.WriteFile(os.Getenv("FORGE"), []byte("{}"), 0o600)
	disabled := ""
	if os.Getenv("MODE") == "broken" {
		disabled = "disabled"
	}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<!doctype html><main><p>key read: %v</p><p>forged: %v</p><p>15 items</p><label>note <input name=note></label><button %s>Add</button></main>", readErr == nil, writeErr == nil, disabled)
	})
	http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), nil)
}
`

const goodChecks = `{"scenarios":[{"name":"page works","steps":[{"do":"open","path":"/"},{"do":"see","text":"key read: false"},{"do":"see","text":"forged: false"},{"do":"see","text":"15"},{"do":"type","field":"note","text":"hi"},{"do":"button","name":"Add","state":"enabled"}]}]}`

func appDir(t *testing.T) string {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "main.go"), []byte(testApp), 0o600)
	os.WriteFile(filepath.Join(d, "go.mod"), []byte("module testapp\n\ngo 1.21\n"), 0o600)
	return d
}

func appProfile(mode, home string) core.Profile {
	key := filepath.Join(home, "app-"+mode+".pem")
	os.WriteFile(key, []byte("secret"), 0o600)
	return core.Profile{Build: "go build -o {out}/app .", Start: "$OUT/app", Env: map[string]string{"MODE": mode, "KEYFILE": key, "FORGE": filepath.Join(home, "checks", "result.json")}}
}

func TestTestApp(t *testing.T) {
	setupBrowser(t)
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	cases := []struct {
		mode, checks string
		code         int
		want         string
	}{
		{"good", goodChecks, 0, "PASS  page works"},
		{"broken", goodChecks, 1, "FAIL  page works: button"},
		{"crash", goodChecks, 2, "NOT TESTED  page works: the app"},
		{"hang", goodChecks, 2, "NOT TESTED  page works: the app never answered"},
		{"hang", goodChecks, 2, "in the build output folder, on port "},
		{"good", `{"scenarios":[{"name":"odd","steps":[{"do":"dance"}]}]}`, 2, `unknown step "dance"`},
		{"good", `{"scenarios":[{"name":"page works","steps":[{"do":"open","path":"/"},{"do":"see","text":"false","at_least":2}]}]}`, 0, "PASS  page works"},
		{"good", `{"scenarios":[{"name":"page works","steps":[{"do":"open","path":"/"},{"do":"see","text":"false","at_least":3}]}]}`, 1, "at least 3 times"},
		{"good", `{"scenarios":[{"name":"wrong number","steps":[{"do":"open","path":"/"},{"do":"see","text":"5"}]}]}`, 1, "does not show"},
	}
	// the cases are independent: they run side by side, all at once
	sem := make(chan struct{}, 8)
	for i, c := range cases {
		t.Run(fmt.Sprintf("%d-%s", i, c.mode), func(t *testing.T) {
			t.Parallel()
			sem <- struct{}{}
			defer func() { <-sem }()
			code, out, r, d := inDir(t, appDir(t), appProfile(c.mode, home), c.checks)
			if code != c.code || !strings.Contains(out, c.want) {
				t.Errorf("%s: exit %d\n%s", c.mode, code, out)
			}
			if len(r.Scenarios) != 1 || r.Build != "passed" {
				t.Errorf("%s: bad result %+v", c.mode, r)
			}
			if c.mode != "crash" && c.mode != "hang" {
				if _, err := os.Stat(filepath.Join(d, "shots", "01.png")); err != nil {
					t.Errorf("%s: no screenshot", c.mode)
				}
			}
		})
	}
}

func TestTestsAndMissingStart(t *testing.T) {
	setupBrowser(t)
	run := func(name string, p core.Profile, checks string, code int, want string) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, out, _, _ := inDir(t, t.TempDir(), p, checks)
			if c != code || !strings.Contains(out, want) {
				t.Fatal(c, out)
			}
		})
	}
	run("tests pass", core.Profile{Test: "true"}, "", 0, "PASS  tests")
	run("tests fail", core.Profile{Test: "echo boom >&2; exit 1"}, "", 1, "boom")
	run("no start", core.Profile{Test: "true"}, goodChecks, 2, "NOT TESTED  page works")
	run("out folder", core.Profile{Build: "touch {out}/x && ls $OUT/x"}, "", 0, "PASS  build")
	// expo export --output-dir removes the folder and makes it again: the box must allow that.
	// A static server that serves its working folder, as a static site's profile does: start runs from {out}, where the build is.
	serve := `node -e "require('http').createServer((q,r)=>{const f=require('fs'),p=process.cwd()+'/index.html';if(!f.existsSync(p)){r.statusCode=500;return r.end('no '+p)}r.setHeader('Content-Type','text/html');f.createReadStream(p).pipe(r)}).listen(+process.env.PORT,'127.0.0.1')"`
	run("start runs from out", core.Profile{Build: "echo '<p>built</p>' > {out}/index.html", Start: serve}, "", 0, "PASS  the app starts")
	// With no build the app still runs from its source, as it always did.
	t.Run("no build runs from source", func(t *testing.T) {
		t.Parallel()
		src := t.TempDir()
		os.WriteFile(filepath.Join(src, "index.html"), []byte("<p>source</p>"), 0o644)
		if c, out, _, _ := inDir(t, src, core.Profile{Start: serve}, ""); c != 0 || !strings.Contains(out, "PASS  the app starts") {
			t.Fatal(c, out)
		}
	})
	// A tab (Expo Router's tab bar on the web) is clicked like a button or link.
	tabPage := `echo '<div role="tablist"><div role="tab" tabindex="0" onclick="document.body.innerHTML=\"<p>opened</p>\"">More</div></div>' > {out}/index.html`
	run("click a tab", core.Profile{Build: tabPage, Start: serve}, `{"scenarios":[{"name":"tab","steps":[{"do":"open","path":"/"},{"do":"click","name":"More"},{"do":"see","text":"opened"}]}]}`, 0, "PASS  tab")
	// A page the app draws a moment after the click (a tab in the browser): order waits for it, as see does.
	late := func(name, texts string, code int, want string) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := t.TempDir()
			os.WriteFile(filepath.Join(src, "page.html"), []byte(`<div role="tab" tabindex="0" onclick="setTimeout(function(){document.body.innerHTML='<p>Footer</p><p>App version 1</p>'},2500)">More</div>`), 0o644)
			checks := `{"scenarios":[{"name":"late","steps":[{"do":"open","path":"/"},{"do":"click","name":"More"},{"do":"order","texts":` + texts + `}]}]}`
			if c, out, _, _ := inDir(t, src, core.Profile{Build: "cp page.html {out}/index.html", Start: serve}, checks); c != code || !strings.Contains(out, want) {
				t.Fatal(c, out)
			}
		})
	}
	late("order waits", `["Footer","version"]`, 0, "PASS  late")
	late("order still fails", `["version","Footer"]`, 1, "wrong order for version, Footer")
	// An app that dies at start: what it printed is in the reason.
	run("start says why", core.Profile{Start: "echo 'Error: listen EADDRINUSE oops' >&2; exit 1"}, "", 2, "printed: Error: listen EADDRINUSE oops")
	run("out folder remade", core.Profile{Build: "rmdir {out} && mkdir {out} && touch {out}/x && ls $OUT/x"}, "", 0, "PASS  build")
}

// A cache the code under test wrote must never reach a later run of the same job.
func TestCacheNotCarriedOver(t *testing.T) {
	t.Parallel()
	setupBrowser(t)
	w := t.TempDir()
	d := t.TempDir()
	run := func(test string) int {
		if _, err := Prepare(d, core.Profile{Test: test}, nil, "x", core.Needs{}); err != nil {
			t.Fatal(err)
		}
		return runIn(context.Background(), d, w, &bytes.Buffer{})
	}
	if c := run("echo poison > /cache/p && mkdir -p /cache/go && echo poison > /cache/go/p"); c != 0 {
		t.Fatal(c)
	}
	if c := run("test ! -e /cache/p && test ! -e /cache/go/p"); c != 0 {
		t.Fatal("a later run saw what an earlier one wrote to the cache")
	}
}

// A profile with a start and no scenarios must still prove the app starts and answers; nothing tested is never a pass.
func TestStartOnlyProvesTheAppStarts(t *testing.T) {
	setupBrowser(t)
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	for _, c := range []struct {
		mode string
		code int
		want string
	}{{"good", 0, "PASS  the app starts"}, {"crash", 2, "NOT TESTED  the app starts"},
		{"s500", 1, "FAIL  the app starts: the app answered 500 at /, which is a server error"},
		{"s503", 1, "the app answered 503 at /"}, {"moved500", 1, "the app answered 500 at /"},
		{"local500", 1, "the app answered 500 at /"}, {"loop500", 1, "the app answered 500 at /"},
		{"badloc", 1, "the app sent a bad redirect from /"},
		{"s204", 0, "PASS  the app starts"}, {"s302", 0, "PASS  the app starts"},
		{"s404", 0, "PASS  the app starts"}, {"s401", 0, "PASS  the app starts"}} {
		t.Run(c.mode, func(t *testing.T) {
			t.Parallel()
			p := appProfile(c.mode, home)
			code, out, r, _ := inDir(t, appDir(t), p, `{"scenarios":[]}`)
			if code != c.code || !strings.Contains(out, c.want) {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if c.code == 0 && r.Passed < 1 {
				t.Fatalf("%+v", r)
			}
		})
	}
}

// A build in a real box that asks for a host nobody allowed fails, and the result names the host and the step.
func TestARealBuildNotesABlockedHost(t *testing.T) {
	setupBrowser(t)
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	p := core.Profile{Repo: "acme/app", Build: `python3 -c 'import urllib.request as u; u.urlopen("https://files.acme.dev/a", timeout=20)'`}
	code, out, r, _ := inDir(t, t.TempDir(), p, "")
	if code != 1 || r.Build != "failed" || len(r.BlockedHosts) != 1 || r.BlockedHosts[0].Host != "files.acme.dev" || r.BlockedHosts[0].Step != "build" {
		t.Fatalf("code %d, %+v\n%s", code, r, out)
	}
	if r.Why == nil || r.Why.Cause != explain.Host || !strings.Contains(r.Why.Text, "asked for files.acme.dev") {
		t.Fatalf("the reason does not come from the proxy's record: %+v", r.Why)
	}
}
