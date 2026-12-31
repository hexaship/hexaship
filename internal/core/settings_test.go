package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSettings(t *testing.T) {
	for _, c := range []struct {
		name, file                  string
		jobs, cpus, memory, minutes int
		model                       string
		bad                         bool
	}{
		{name: "no file", jobs: 2, cpus: 2, memory: 4096, minutes: 15},
		{name: "all set", file: `{"jobs":{"max_running":5},"box":{"cpus":8,"memory_mb":8192,"timeout_minutes":60},"models":{"claude":"m"}}`,
			jobs: 5, cpus: 8, memory: 8192, minutes: 60, model: "m"},
		{name: "lowest", file: `{"jobs":{"max_running":1},"box":{"cpus":1,"memory_mb":512,"timeout_minutes":1}}`,
			jobs: 1, cpus: 1, memory: 512, minutes: 1},
		{name: "highest", file: `{"jobs":{"max_running":32},"box":{"cpus":64,"memory_mb":262144,"timeout_minutes":240}}`,
			jobs: 32, cpus: 64, memory: 262144, minutes: 240},
		{name: "too high", file: `{"jobs":{"max_running":33},"box":{"cpus":65,"memory_mb":262145,"timeout_minutes":241}}`,
			jobs: 2, cpus: 2, memory: 4096, minutes: 15, bad: true},
		{name: "too low", file: `{"jobs":{"max_running":-1},"box":{"memory_mb":511}}`,
			jobs: 2, cpus: 2, memory: 4096, minutes: 15, bad: true},
		{name: "wrong type", file: `{"jobs":{"max_running":"9"},"box":{"cpus":3},"models":{"claude":"m"}}`,
			jobs: 2, cpus: 3, memory: 4096, minutes: 15, model: "m", bad: true},
		{name: "not JSON", file: `{"jobs":{"max_running":9},`, jobs: 2, cpus: 2, memory: 4096, minutes: 15, bad: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HEXASHIP_HOME", dir)
			if c.file != "" {
				if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(c.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s := ReadSettings()
			if s.Jobs.MaxRunning != c.jobs || s.Box.CPUs != c.cpus || s.Box.MemoryMB != c.memory || s.Box.TimeoutMinutes != c.minutes || s.Models.Claude != c.model {
				t.Fatalf("%+v", s)
			}
			if err := CheckSettings(); (err != nil) != c.bad {
				t.Fatalf("check: %v", err)
			}
		})
	}
}

// The check boxes' memory is 0, worked out from the repository, until the person says a number; 0 takes it back.
func TestCheckMemory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HEXASHIP_HOME", dir)
	for _, mb := range []int{8192, 0} {
		if err := SaveSettings(map[string]int{"check.memory_mb": mb}, nil); err != nil {
			t.Fatal(err)
		}
		if got := ReadSettings().Check.MemoryMB; got != mb || CheckSettings() != nil {
			t.Fatal(got, CheckSettings())
		}
	}
	for _, bad := range []int{-1, 511, 262145} {
		if err := SaveSettings(map[string]int{"check.memory_mb": bad}, nil); err == nil {
			t.Error("saved", bad)
		}
	}
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"check":{"memory_mb":100}}`), 0o600)
	if ReadSettings().Check.MemoryMB != 0 || CheckSettings() == nil {
		t.Fatal("a number out of range was taken")
	}
}

func TestApproveForMeCountsOnlyOnRecord(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	on := ApproveForMe{On: true, Said: "yes", Date: at.Format(time.RFC3339)}
	yes := Record{Action: RecordForMeOn, Why: "yes", At: at.Local()}
	off := Record{Action: RecordForMeOff, At: at.Add(time.Hour)}
	for name, c := range map[string]struct {
		s       ApproveForMe
		records []Record
		counts  bool
	}{
		"recorded":      {on, []Record{off, yes, {Action: "approve"}}, true},
		"no record":     {on, nil, false},
		"off since":     {on, []Record{yes, off}, false},
		"other words":   {ApproveForMe{On: true, Said: "sure", Date: on.Date}, []Record{yes}, false},
		"other time":    {ApproveForMe{On: true, Said: "yes", Date: at.Add(time.Second).Format(time.RFC3339)}, []Record{yes}, false},
		"not on":        {ApproveForMe{Said: "yes", Date: on.Date}, []Record{yes}, false},
		"a future date": {ApproveForMe{On: true, Said: "yes", Date: time.Now().Add(2 * time.Minute).Format(time.RFC3339)}, []Record{yes}, false},
	} {
		if got := c.s.Recorded(c.records); got != c.counts {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Every writer of config.json takes the one lock, so none loses another's change.
func TestSavingWaitsForTheSettingsLock(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	release, err := LockSettings()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { done <- SaveApproveForMe(nil) }()
	select {
	case <-done:
		t.Fatal("wrote without the lock")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAgentChoice(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HEXASHIP_HOME", dir)
	if err := SaveSettings(map[string]int{"box.cpus": 3}, nil); err != nil {
		t.Fatal(err)
	}
	if err := SaveAgents(AgentChoice{Builder: "codex", Reviewer: "none"}); err != nil {
		t.Fatal(err)
	}
	s := ReadSettings()
	if s.Agents != (AgentChoice{Builder: "codex", Reviewer: "none"}) || s.Box.CPUs != 3 || CheckSettings() != nil {
		t.Fatalf("%+v %v", s, CheckSettings())
	}
	if err := SaveAgents(AgentChoice{Builder: "claude", Reviewer: "codex"}); err != nil || ReadSettings().Agents.Builder != "claude" {
		t.Fatalf("%v %+v", err, ReadSettings().Agents)
	}
	// A bad pair is refused and the file is as it was.
	before, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	for _, bad := range []AgentChoice{{}, {Builder: "gemini"}, {Builder: "claude", Reviewer: "gemini"}, {Builder: "codex", Reviewer: "codex"}} {
		if err := SaveAgents(bad); err == nil {
			t.Fatalf("%+v was saved", bad)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "config.json")); string(after) != string(before) {
		t.Fatalf("config.json changed:\n%s", after)
	}
	// Written by hand, a bad choice is reported and counts as no choice.
	for _, file := range []string{`{"agents":{"builder":"gemini"}}`, `{"agents":{"builder":"claude","reviewer":"claude"}}`, `{"agents":{"reviewer":"bogus"}}`} {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := ReadSettings().Agents; got != (AgentChoice{}) || CheckSettings() == nil {
			t.Fatalf("%s: %+v, %v", file, got, CheckSettings())
		}
	}
}

// Roles: an older choice of agents and models runs as it did, saved roles win, a bad one is dropped, and saving keeps the older
// key in step for a Hexaship from before roles.
func TestRoles(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	if r, saved := ReadSettings().RolesFrom(); saved || !r.Equal(DefaultRoles()) || r.Builder.Model != "claude-sonnet-5-5" || r.Reviewer.Model != "claude-opus-5-5" {
		t.Fatalf("%+v %v", r, saved)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(Home(), "config.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"agents":{"builder":"codex","reviewer":"claude"},"models":{"claude":"m1","codex":"m2"}}`)
	r, saved := ReadSettings().RolesFrom()
	if want := (Roles{Role{Tool: "codex", Model: "m2"}, Role{Tool: "codex", Model: "m2"}, Role{Tool: "claude", Model: "m1"}}); !saved || !r.Equal(want) {
		t.Fatalf("%+v", r)
	}
	write(`{"agents":{"builder":"claude"}}`) // no reviewer named: the engine gives it to the other tool
	if r, _ := ReadSettings().RolesFrom(); r.Reviewer.Tool != "" || r.Builder.Tool != "claude" {
		t.Fatalf("%+v", r)
	}
	for _, bad := range []string{
		`{"roles":{"planner":{"tool":"gemini"},"builder":{"tool":"claude"},"reviewer":{"tool":"claude"}}}`,
		`{"roles":{"planner":{"tool":"claude"},"builder":{"tool":"codex","model":"opus"},"reviewer":{"tool":"claude"}}}`,
		`{"roles":{"planner":{"tool":"claude"},"builder":{"tool":"claude"},"reviewer":{"tool":""}}}`,
		`{"roles":{"planner":{"tool":"none"},"builder":{"tool":"claude"},"reviewer":{"tool":"claude"}}}`,
		`{"roles":{"planner":{"tool":"claude"},"builder":{"tool":"claude"},"reviewer":{"tool":"none","model":"x"}}}`,
		`{"roles":{"planner":{"tool":"claude","model":"a b"},"builder":{"tool":"claude"},"reviewer":{"tool":"claude"}}}`,
	} {
		write(bad)
		if r, saved := ReadSettings().RolesFrom(); saved || !r.Equal(DefaultRoles()) || CheckSettings() == nil {
			t.Fatalf("%s: %+v %v", bad, r, saved)
		}
	}
	write(`{"box":{"cpus":3},"agents":{"builder":"codex","reviewer":"none"}}`)
	own := Roles{Role{Tool: "claude", Model: "opus"}, Role{Tool: "claude", Model: "sonnet"}, Role{Tool: "claude", Model: "claude-opus-5-6"}}
	if err := SaveRoles(own); err != nil {
		t.Fatal(err)
	}
	s := ReadSettings()
	if r, saved := s.RolesFrom(); !saved || !r.Equal(own) || s.Agents != (AgentChoice{"claude", ""}) || s.Box.CPUs != 3 || CheckSettings() != nil {
		t.Fatalf("%+v %+v", r, s)
	}
	if RoleModel("reviewer", "claude") != "claude-opus-5-6" || RoleModel("planner", "claude") != "opus" || RoleModel("reviewer", "codex") != "" {
		t.Fatal("RoleModel")
	}
	if err := SaveRoles(Roles{Role{Tool: "claude", Model: ""}, Role{Tool: "codex", Model: "opus"}, Role{Tool: "none", Model: ""}}); err == nil {
		t.Fatal("saved Codex on a Claude model")
	}
	if !(Role{Tool: "claude", Model: ""}).Same(Role{Tool: "claude", Model: DefaultSonnet}) || (Role{Tool: "claude", Model: "sonnet"}).Same(Role{Tool: "claude", Model: "opus"}) {
		t.Fatal("Same")
	}
}

// Someone who never chose keeps a second tool as the reviewer when both are there, and the models they set.
func TestNobodyChoseKeepsTheOtherToolAndTheModelsSet(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(Home(), "config.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	both := []string{"claude", "codex"}
	r, saved := ReadSettings().RolesFor(both)
	if saved || r.Builder.Tool != "claude" || r.Reviewer.Tool != "codex" || r.Reviewer.Model != "" {
		t.Fatalf("both: %+v %v", r, saved)
	}
	if r, _ := ReadSettings().RolesFor([]string{"claude"}); !r.Equal(DefaultRoles()) || RoleModel("reviewer", "claude") != DefaultOpus {
		t.Fatalf("claude alone: %+v", r)
	}
	write(`{"models":{"claude":"claude-mine","codex":"gpt-mine"}}`)
	for _, role := range []string{"planner", "builder", "reviewer"} {
		if m := RoleModel(role, "claude"); m != "claude-mine" {
			t.Errorf("%s on claude runs %q", role, m)
		}
	}
	if r, _ := ReadSettings().RolesFor(both); r.Reviewer.Model != "gpt-mine" || r.Builder.Model != "claude-mine" || RoleModel("reviewer", "codex") != "gpt-mine" {
		t.Fatalf("models set: %+v", r)
	}
	// A choice that was saved stays as it is, whatever is installed.
	write(`{"agents":{"builder":"claude","reviewer":"none"}}`)
	if r, saved := ReadSettings().RolesFor(both); !saved || r.Reviewer.Tool != "none" {
		t.Fatalf("saved: %+v %v", r, saved)
	}
}
