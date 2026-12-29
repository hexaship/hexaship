package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/cli"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/scrub"
)

const spawned = "HEXASHIP_TEST_SPAWNED"

// Made up, and put together at run time so no scanner takes this file for a leak.
var (
	testToken = "ghs_" + strings.Repeat("a1B2c3", 6)
	testKnown = "not-shaped-like-anything-" + "1234"
)

// DefaultSpawn starts this test binary as `run-job <id>`; that child runs TestSpawnedRunJob instead.
func TestMain(m *testing.M) {
	if os.Getenv(spawned) != "" && len(os.Args) > 1 && os.Args[1] == "run-job" {
		os.Args = []string{os.Args[0], "-test.run=^TestSpawnedRunJob$"}
	}
	os.Exit(m.Run())
}

func TestSpawnedRunJob(t *testing.T) {
	if os.Getenv(spawned) == "" {
		t.Skip("only as the background worker of TestSpawnedLogHasNoToken")
	}
	r := newRig(t)
	r.code(0, "build", "add the thing")
	id := r.spawn[0]
	r.app.Out, r.app.Err = os.Stdout, os.Stderr
	scrub.Add(testKnown)
	r.h.Agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) {
		fmt.Fprint(r.app.Err, "printed in pieces "+testToken[:9])
		fmt.Fprint(r.app.Err, testToken[9:]+" end\n")
		fmt.Fprint(r.app.Out, "coloured "+testToken[:9]+"\x1b"+testToken[9:]+" end\n")
		log.Printf("logged %s and %s end", testToken, testKnown)
		fmt.Fprint(r.app.Out, "unfinished "+testToken)
		return core.AgentResult{}, errors.New("git push: fatal: " + testToken)
	}
	r.app.Run(ctx, []string{"run-job", id})
}

func TestSpawnedLogHasNoToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	t.Setenv(spawned, "1")
	if err := cli.DefaultSpawn("j1"); err != nil {
		t.Fatal(err)
	}
	var got string
	for end := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(home, "logs", "j1.log"))
		if got = string(b); strings.HasSuffix(got, "PASS\n") || strings.Contains(got, "FAIL") || time.Now().After(end) {
			break
		}
	}
	for _, want := range []string{"printed in pieces [removed] end", "coloured [removed] end", "logged [removed] and [removed] end",
		"unfinished [removed]", "PASS"} {
		if !strings.Contains(got, want) {
			t.Errorf("the log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, testToken[:9]) || strings.Contains(got, testKnown) {
		t.Errorf("a token is in the log:\n%s", got)
	}
}

func TestShowHasNoToken(t *testing.T) {
	r := newRig(t)
	r.code(0, "build", "use "+testToken+" to sign in")
	id := r.spawn[0]
	r.h.Agents.On = func(context.Context, core.AgentRequest) (core.AgentResult, error) {
		return core.AgentResult{}, errors.New("git push: fatal: https://x-access-token:" + testToken + "@github.com/o/r refused")
	}
	_, _ = r.h.Eng.Advance(ctx, id)
	j, err := r.h.Store.Job(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	evs, _ := r.h.Store.Events(ctx, id)
	if stored := j.Reason + fmt.Sprint(evs); strings.Contains(stored, testToken) {
		t.Errorf("a token is stored in the reason or history: %s", stored)
	}
	for _, args := range [][]string{{"show", id}, {"show", id, "--json"}} {
		r.code(0, args...)
		if got := r.out.String(); strings.Contains(got, testToken) || !strings.Contains(got, "use [removed] to sign in") {
			t.Errorf("%v:\n%s", args, got)
		}
	}
}

// Whatever command prints it, and whether or not it was scrubbed when it was stored, a token does not come out.
func TestEveryCommandScrubsItsOutput(t *testing.T) {
	r := newRig(t)
	key := "-----BEGIN RSA " + "PRIVATE KEY-----"                                      // one that never ends: it must not take the rest of the JSON with it
	nul, esc := testToken[:4]+"\x00"+testToken[4:], testToken[:9]+"\x1b"+testToken[9:] // neither may hide the shape
	r.app.Doctor = func() []cli.Tool {
		log.Printf("logged %s and %s", testToken, nul)
		return []cli.Tool{{Name: "git", OK: true, Detail: "said \"" + testToken + "\"\nthen <" + testToken + ">"}, {Name: "gh", OK: true, Detail: key},
			{Name: "nul", OK: true, Detail: "said " + nul}, {Name: "esc", OK: true, Detail: "said " + esc}}
	}
	r.app.GitHubStatus = func(context.Context) cli.RepoState {
		return cli.RepoState{Message: "refused https://x-access-token:" + testToken + "@github.com/o/r"}
	}
	for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}, {"status", "--" + testToken}, {"status", "--json", "--" + testToken}} {
		r.run(args...)
		got := r.out.String() + r.errb.String()
		// Neither whole, nor with a control character still in it, raw or written out as JSON writes it.
		if strings.Contains(got, testToken[4:]) || strings.Contains(got, testToken[9:]) || !strings.Contains(got, "[removed]") {
			t.Errorf("%v:\n%s", args, got)
		}
		if slices.Contains(args, "--json") && !json.Valid(r.out.Bytes()) {
			t.Errorf("%v is not JSON:\n%s", args, got)
		}
	}
	r.run("doctor", "--json")
	var v struct{ Tools []cli.Tool }
	if err := json.Unmarshal(r.out.Bytes(), &v); err != nil || len(v.Tools) != 4 {
		t.Fatalf("%v:\n%s", err, r.out)
	}
	if want := "said \"[removed]\"\nthen <[removed]>"; v.Tools[0].Detail != want || v.Tools[1].Detail != "[removed]" {
		t.Errorf("got %q and %q", v.Tools[0].Detail, v.Tools[1].Detail)
	}
	for _, tool := range v.Tools[2:] {
		if tool.Detail != "said [removed]" {
			t.Errorf("%s: got %q", tool.Name, tool.Detail)
		}
	}
	logged := &bytes.Buffer{}
	was := log.Writer()
	defer log.SetOutput(was)
	log.SetOutput(logged)
	r.run("doctor")
	if got := r.errb.String(); !strings.Contains(got, "logged [removed] and [removed]") || logged.Len() != 0 || log.Writer() != logged {
		t.Errorf("the log was not scrubbed and put back:\n%s\n%s", got, logged)
	}
}
