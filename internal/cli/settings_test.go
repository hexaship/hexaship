package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

func active() bool { return core.ReadSettings().ApproveForMe.Active() }

func TestCheckMemorySetting(t *testing.T) {
	r := newRig(t)
	r.code(0, "settings", "check.memory_mb")
	if !strings.Contains(r.out.String(), "worked out from each repo") {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "check.memory_mb", "8192")
	if core.ReadSettings().Check.MemoryMB != 8192 {
		t.Fatal(r.out.String())
	}
	r.code(1, "settings", "check.memory_mb", "12")
	r.code(2, "settings", "check.memory_mb", "lots")
	r.code(2, "settings", "check.memory_mb", "8192", "more")
	r.code(0, "settings", "check.memory_mb", "auto")
	if core.ReadSettings().Check.MemoryMB != 0 {
		t.Fatal("not taken back")
	}
}

func TestApproveForMeSetting(t *testing.T) {
	r := newRig(t)
	on := []string{"settings", "approve-for-me", "on"}
	r.code(0, "settings", "approve-for-me")
	if !strings.Contains(r.out.String(), "is off") {
		t.Fatal(r.out.String())
	}

	// An agent cannot switch it on, whatever it passes or wherever it runs.
	r.envVar = []string{"HEXASHIP_AGENT=1"}
	for _, tty := range []bool{false, true} {
		r.tty = tty
		r.code(1, append(on, "--said", "yes, switch it on")...)
		r.code(1, on...)
		if !strings.Contains(r.errb.String(), "inside a Hexaship agent") || active() {
			t.Fatal(r.errb.String())
		}
	}
	// No terminal, no way: words passed on are not enough, and nothing typed into a pipe counts.
	r.envVar, r.tty = nil, false
	for _, args := range [][]string{on, append(on, "--said", "yes, switch it on"), append(on, "--said", "yes", "--json")} {
		r.app.In = strings.NewReader("yes\n")
		r.code(1, args...)
		if !strings.Contains(r.out.String()+r.errb.String(), "only be switched on at a terminal") || active() {
			t.Fatal(r.out.String(), r.errb.String())
		}
	}
	r.tty = true
	r.app.In = strings.NewReader("yes, but not yet\n")
	r.code(1, on...)
	if active() {
		t.Fatal("switched on without a yes")
	}
	r.app.In = strings.NewReader("yes\n")
	r.code(0, on...)
	s := core.ReadSettings().ApproveForMe
	if !active() || s.Said != `typed "yes" at the terminal` || s.Date == "" {
		t.Fatalf("%+v", s)
	}

	// Anyone switches it off, at once.
	r.envVar, r.tty = []string{"HEXASHIP_AGENT=1"}, false
	r.code(0, "settings", "approve-for-me", "off")
	if active() {
		t.Fatal("still on")
	}

	// At a terminal, words given with --said are kept, it is still asked, and other settings stay.
	r.envVar, r.tty = nil, true
	config := filepath.Join(core.Home(), "config.json")
	if err := os.WriteFile(config, []byte(`{"jobs":{"max_running":5},"github":{"login":"own"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.app.In = strings.NewReader("no\n")
	r.code(1, append(on, "--said", "approve the clean ones yourself")...)
	if active() {
		t.Fatal("--said answered the question")
	}
	r.app.In = strings.NewReader("yes\n")
	r.code(0, append(on, "--said", "approve the clean ones yourself")...)
	b, _ := os.ReadFile(config)
	if s = core.ReadSettings().ApproveForMe; !active() || s.Said != `said "approve the clean ones yourself" and typed "yes" at the terminal` ||
		core.ReadSettings().Jobs.MaxRunning != 5 || !strings.Contains(string(b), `"own"`) {
		t.Fatalf("%s", b)
	}
	r.run("doctor")
	if !strings.Contains(r.out.String(), "Approve for me is on") {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "--json")
	if !strings.Contains(r.out.String(), `"on": true`) {
		t.Fatal(r.out.String())
	}
	r.code(2, "settings", "approve-for-me", "maybe")
	r.code(2, "settings", "other")
}

// Writing config.json is not switching it on: there is no record of anyone doing that.
func TestApproveForMeWrittenByHand(t *testing.T) {
	r := newRig(t)
	if err := os.WriteFile(filepath.Join(core.Home(), "config.json"),
		[]byte(`{"approve_for_me":{"on":true,"said":"yes","date":"2026-12-24T03:00:00+08:00"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.code(0, "settings", "approve-for-me")
	if !strings.Contains(r.out.String(), "no record of you switching it on") {
		t.Fatal(r.out.String())
	}
	r.run("doctor")
	if !strings.Contains(r.out.String(), "no record of you switching it on") {
		t.Fatal(r.out.String())
	}
	// Switched on properly, then off: an old copy of the file brings nothing back.
	r.tty = true
	r.app.In = strings.NewReader("yes\n")
	r.code(0, "settings", "approve-for-me", "on")
	old, err := os.ReadFile(filepath.Join(core.Home(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	r.code(0, "settings", "approve-for-me")
	if !strings.Contains(r.out.String(), "is on") {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "approve-for-me", "off")
	if err := os.WriteFile(filepath.Join(core.Home(), "config.json"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	r.code(0, "settings", "--json")
	if !strings.Contains(r.out.String(), `"on": false`) {
		t.Fatal(r.out.String())
	}
}

// `settings roles`: it says how they stand anywhere, and asks only at a terminal; what is chosen is saved, and a reviewer that
// is the builder is called out, because Approve for me then never merges.
func TestRolesSetting(t *testing.T) {
	r := newRig(t)
	r.code(0, "settings", "roles")
	if !strings.Contains(r.out.String(), "Claude plans and builds on Sonnet 5.5; Codex reviews on its own default model.") {
		t.Fatal(r.out.String())
	}
	r.h.Agents.Tools = []string{"claude"}
	r.code(0, "settings", "roles")
	if !strings.Contains(r.out.String(), "Claude plans and builds on Sonnet 5.5, reviews on Opus 5.5.") || !strings.Contains(r.out.String(), "at a terminal") {
		t.Fatal(r.out.String())
	}
	r.code(0, "settings", "roles", "--json")
	if !strings.Contains(r.out.String(), `"reviewer": {`) || !strings.Contains(r.out.String(), `"model": "claude-opus-5-5"`) || !strings.Contains(r.out.String(), `"saved": false`) {
		t.Fatal(r.out.String())
	}
	r.code(2, "settings", "roles", "codex")

	r.tty = true
	r.app.In = strings.NewReader("codex\n\n\n\n\n\n2\n\n\n") // planner Codex on its default; builder Claude on Sonnet; reviewer Codex
	r.code(0, "settings", "roles")
	got, saved := core.ReadSettings().RolesFrom()
	want := core.Roles{Planner: core.Role{Tool: "codex"}, Builder: core.Role{Tool: "claude", Model: core.DefaultSonnet}, Reviewer: core.Role{Tool: "codex"}}
	if !saved || !got.Equal(want) || !strings.Contains(r.out.String(), "Saved: Codex plans on its own default model; Claude builds on Sonnet 5.5; Codex reviews") ||
		strings.Contains(r.out.String(), "never merges") {
		t.Fatalf("%+v\n%s\n%s", got, r.out, r.errb)
	}
	r.app.In = strings.NewReader("claude\n\n\n\n\n\nnone\n")
	r.code(0, "settings", "roles")
	if got, _ := core.ReadSettings().RolesFrom(); got.Reviewer.Tool != "none" || !strings.Contains(r.out.String(), "Approve for me never merges a job the builder reviewed itself") {
		t.Fatalf("%+v\n%s", got, r.out)
	}
	r.app.In = strings.NewReader("x\ny\nz\n")
	r.code(1, "settings", "roles")
	if got, _ := core.ReadSettings().RolesFrom(); got.Reviewer.Tool != "none" || !strings.Contains(r.out.String()+r.errb.String(), "Nothing was changed.") {
		t.Fatalf("%+v\n%s", got, r.errb)
	}
}
