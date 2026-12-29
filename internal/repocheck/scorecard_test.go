package repocheck

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

const fakeToken = "gho_0123456789abcdefghijklmnopqrstuvwxyz"

const fakeAnswer = `{"checks":[
{"name":"Binary-Artifacts","score":10,"reason":"no binaries found in the repo","details":null},
{"name":"Branch-Protection","score":6,"reason":"branch protection is not maximal","details":["Info: a","Info: b","Warn: one reviewer","Warn: no status checks","Info: c"]},
{"name":"CI-Tests","score":0,"reason":"0 out of 11 merged PRs checked","details":null},
{"name":"Code-Review","score":-1,"reason":"internal error: could not read the commits","details":null},
{"name":"Dangerous-Workflow","score":0,"reason":"dangerous workflow patterns detected","details":["Warn: script injection with untrusted input"]},
{"name":"Pinned-Dependencies","score":-1,"reason":"no dependencies found","details":null},
{"name":"Token-Permissions","score":-1,"reason":"repo unreachable: GET https://api.github.com/repos/a/b: 502","details":null},
{"name":"Invented","score":0,"reason":"x","details":null}
]}`

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func tarball(t *testing.T, script string) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	w := tar.NewWriter(gz)
	for _, f := range [][2]string{{"README.md", "read me"}, {"scorecard", script}} {
		if err := w.WriteHeader(&tar.Header{Name: f[0], Mode: 0o755, Size: int64(len(f[1])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(f[1]))
	}
	w.Close()
	gz.Close()
	return out.Bytes()
}

// fakeScorecard serves a release whose binary is the given shell script, and counts what was asked for.
func fakeScorecard(t *testing.T, script string) (*Scorecard, *[]string) {
	b := tarball(t, script)
	asked := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL.Path)
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	pin := ScorecardPin{sum(b), sum([]byte(script))}
	return &Scorecard{BaseURL: srv.URL, Dir: filepath.Join(t.TempDir(), "tools"), GOOS: "linux", GOARCH: "amd64",
		Pins: map[string]ScorecardPin{"linux_amd64": pin}}, asked
}

func says(answer string) string { return "#!/bin/sh\ncat <<'END'\n" + answer + "\nEND\n" }

func scored(t *testing.T, s *Scorecard) *Report {
	c := checker(t, &jobs{}, nil)
	c.Scorecard = s
	r, err := c.Check(context.Background(), "/repo", Options{Quick: true})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestScorecardFindings(t *testing.T) {
	s, asked := fakeScorecard(t, says(fakeAnswer)+"exit 1\n") // it exits so when one check failed
	r := scored(t, s)
	var got []string
	for _, f := range r.Findings {
		if f.Source == SourceScorecard {
			got = append(got, f.ID+"="+string(f.Status))
			if f.Standard != "OpenSSF Scorecard "+strings.TrimSuffix(strings.Fields(f.Fact)[1], ":") {
				t.Error(f.Standard, f.Fact)
			}
		} else if f.Source != SourceHexaship || f.Standard == "" {
			t.Errorf("%+v", f)
		}
	}
	want := "scorecard_dangerous_workflow=fail scorecard_token_permissions=unknown scorecard_branch_protection=warn scorecard_code_review=unknown scorecard_ci_tests=warn scorecard_binary_artifacts=ok"
	if strings.Join(got, " ") != want {
		t.Fatal(got)
	}
	f := byID(r, IDScorecardProtection)
	wantEvidence := []string{"Warn: one reviewer", "Warn: no status checks", "Info: a",
		"https://github.com/ossf/scorecard/blob/v5.7.0/docs/checks.md#branch-protection"}
	if !f.Admin || f.Fix == "" || f.Fact != "Scorecard Branch-Protection: branch protection is not maximal (6 of 10)" || !slices.Equal(f.Evidence, wantEvidence) {
		t.Fatalf("%+v", f)
	}
	if !byID(r, IDScorecardReview).Admin || byID(r, IDScorecardCITests).Admin {
		t.Fatal("admin")
	}
	notes := strings.Join(r.Notes, "\n")
	if !strings.Contains(notes, "nothing to score for Pinned-Dependencies: no dependencies found") || strings.Contains(notes, "Token-Permissions") {
		t.Fatal(notes)
	}
	// Scorecard's detail lines are quoted apart in an issue; the check's page is the evidence.
	body := hostBody(f)
	if !strings.Contains(body, "Evidence: https://github.com/ossf/scorecard/") ||
		!strings.Contains(body, quotedHeading+"\n> Warn: one reviewer\n> Warn: no status checks\n> Info: a") {
		t.Fatal(body)
	}
	// Downloaded once, from the platform's own file, into a folder only the person can open.
	scored(t, s)
	if !slices.Equal(*asked, []string{"/scorecard_5.7.0_linux_amd64.tar.gz"}) {
		t.Fatal(*asked)
	}
	if fi, err := os.Stat(s.Dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal(fi, err)
	}
	// Ranked after ours, and made into issues with a title each.
	for _, m := range Suggest(r, 20, false) {
		for _, tk := range m.Tickets {
			if tk.Title == "" || tk.DoneWhen == "" {
				t.Fatalf("%+v", tk)
			}
		}
	}
	for _, c := range scorecardChecks {
		if titles[c.id].title == "" || !slices.Contains(order, c.id) {
			t.Error(c.id)
		}
	}
}

func couldNot(t *testing.T, s *Scorecard, why string) Finding {
	t.Helper()
	r := scored(t, s)
	f := byID(r, IDScorecard)
	if f.Status != Unknown || f.Source != SourceScorecard || f.Fix == "" || !strings.Contains(f.Fact, why) {
		t.Fatalf("want %q: %+v", why, f)
	}
	for _, x := range r.Findings {
		if x.ID != IDScorecard && x.Source == SourceScorecard {
			t.Fatalf("%+v", x)
		}
	}
	return f
}

func TestScorecardRefusesAWrongHash(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	script := "#!/bin/sh\ntouch '" + ran + "'\n"
	never := func() {
		if _, err := os.Stat(ran); err == nil {
			t.Fatal("ran it")
		}
	}
	// The download.
	s, _ := fakeScorecard(t, script)
	p := s.Pins["linux_amd64"]
	s.Pins["linux_amd64"] = ScorecardPin{sum([]byte("other")), p.Binary}
	couldNot(t, s, "not the pinned release")
	never()
	if _, err := os.Stat(filepath.Join(s.Dir, "scorecard")); err == nil {
		t.Fatal("kept it")
	}
	// The saved binary, changed since.
	s, _ = fakeScorecard(t, says(fakeAnswer))
	scored(t, s)
	if err := os.WriteFile(filepath.Join(s.Dir, "scorecard"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	couldNot(t, s, "was changed")
	never()
}

func TestScorecardGetsTheTokenOnlyInItsEnvironment(t *testing.T) {
	seenIn := filepath.Join(t.TempDir(), "seen")
	t.Setenv("HEXASHIP_TEST_SECRET", "nothing-else")
	for _, k := range passedOn {
		t.Setenv(k, "kept-"+k)
	}
	s, _ := fakeScorecard(t, "#!/bin/sh\n{ echo \"ARGS $*\"; env; echo \"CWD $(pwd)\"; ls -A; } > '"+seenIn+"'\necho \"token $GITHUB_AUTH_TOKEN\" >&2\n")
	f := couldNot(t, s, "no usable answer") // and what it says of itself never shows the token
	if strings.Contains(f.Fact, fakeToken) {
		t.Fatal(f.Fact)
	}
	b, err := os.ReadFile(seenIn)
	if err != nil {
		t.Fatal(err)
	}
	seen := string(b)
	args, env, _ := strings.Cut(seen, "\n")
	if args != "ARGS --repo github.com/a/b --format json --show-details --checks Dangerous-Workflow,Token-Permissions,Branch-Protection,Code-Review,CI-Tests,Pinned-Dependencies,Binary-Artifacts" {
		t.Fatal(args)
	}
	if !strings.Contains(env, "GITHUB_AUTH_TOKEN="+fakeToken+"\n") || strings.Contains(env, "nothing-else") {
		t.Fatal(env)
	}
	for _, k := range passedOn {
		if !strings.Contains(env, k+"=kept-"+k+"\n") {
			t.Fatal(k, env)
		}
	}
	home, _ := os.UserHomeDir()
	if strings.Contains(env, "HOME="+home+"\n") || !strings.HasSuffix(env, "/home\n") { // an empty folder, so ls adds nothing
		t.Fatal(env)
	}
}

func TestScorecardTimeoutAndStop(t *testing.T) {
	s, _ := fakeScorecard(t, "#!/bin/sh\nexec sleep 30\n")
	s.Timeout = 200 * time.Millisecond
	couldNot(t, s, "did not finish within its own 200ms")

	// The whole check's time running out is not Scorecard's own limit.
	s.Timeout = time.Minute
	short, done := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer done()
	if _, err := s.run(short, "a/b", fakeToken); err == nil || !strings.Contains(err.Error(), "repo check ran out of time") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	if _, err := s.run(ctx, "a/b", fakeToken); err == nil || !strings.Contains(err.Error(), "stopped") || time.Since(start) > 10*time.Second {
		t.Fatal(err, time.Since(start))
	}
	// stop --all ends the whole check, Scorecard with it.
	j := &jobs{}
	c := checker(t, j, nil)
	c.Scorecard = s
	time.AfterFunc(200*time.Millisecond, j.stop)
	start = time.Now()
	if _, err := c.Check(context.Background(), "/repo", Options{}); !errors.Is(err, core.ErrHalted) || time.Since(start) > 10*time.Second {
		t.Fatal(err, time.Since(start))
	}
}

func TestScorecardNothingToScore(t *testing.T) {
	for reason, nothing := range map[string]bool{
		"no workflows found": true, "No tokens found": true, "no dependencies found": true, "no pull request found": true,
		"no changesets detected": true, "Found no human activity in the last 30 changesets": true,
		"repo unreachable: gone": false, "unsupported host": false, "invalid repo flag": false,
		"check is not supported for this request": false, "Token permissions are not available": false,
		"internal error: no workflows found": false, "": false,
	} {
		score := -1
		a := scorecardAnswer{Checks: []scorecardCheck{{Name: "Dangerous-Workflow", Score: &score, Reason: reason}}}
		found, notes := scorecardFindings(a, nil)
		isNote := len(notes) == 1
		isUnknown := found[0].ID == IDScorecardWorkflow && found[0].Status == Unknown
		if isNote != nothing || isUnknown == nothing {
			t.Errorf("%q: %v %+v", reason, notes, found[0])
		}
	}
}

func TestScorecardPlatforms(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		for _, arch := range []string{"amd64", "arm64"} {
			s := Scorecard{GOOS: goos, GOARCH: arch}
			p, err := s.platform()
			want := fmt.Sprintf("https://github.com/ossf/scorecard/releases/download/v5.7.0/scorecard_5.7.0_%s_%s.tar.gz", goos, arch)
			if err != nil || s.url(p) != want {
				t.Fatal(p, err, s.url(p))
			}
			if pin := scorecardPins[p]; len(pin.Tarball) != 64 || len(pin.Binary) != 64 {
				t.Fatal(p, pin)
			}
		}
	}
	s, asked := fakeScorecard(t, "#!/bin/sh\n")
	s.GOOS = "windows"
	couldNot(t, s, "not set up for windows/amd64")
	if len(*asked) != 0 {
		t.Fatal(*asked)
	}
}
