//go:build linux

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/cli"
	"github.com/hexaship/hexaship/internal/core"
)

const (
	chatGPTLogin = `{"auth_mode":"chatgpt","tokens":{"id_token":"i","access_token":"CODEX-ACCESS-SECRET","refresh_token":"CODEX-REFRESH-SECRET","account_id":"a"}}`
	apiKeyLogin  = `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-CODEX-APIKEY-SECRET"}`
)

// agentRig is a setup rig at a terminal with the layout on. claude is on PATH unless noClaude; codex is, with the login file
// given ("" for none), unless it is nil.
func agentRig(t *testing.T, codex *string, noClaude bool) *setupRig {
	s := newSetupRig(t)
	if noClaude {
		if err := os.Remove(filepath.Join(s.bin, "claude")); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	if codex != nil {
		s.fake("codex", "exit 0")
		if *codex != "" {
			if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(*codex), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// What doctor's coding tools check finds, as the real one does.
	var ready []string
	if !noClaude {
		ready = append(ready, "claude")
	}
	if codex != nil {
		ready = append(ready, "codex")
	}
	s.app.Doctor = func() []cli.Tool {
		return []cli.Tool{{Name: "containers", OK: s.imageReady}, {Name: "coding tools", OK: true, Detail: strings.Join(ready, ", ")}}
	}
	s.h.Work.Profile = ""
	s.app.OutTTY = true
	s.envVar = []string{"NO_COLOR=1"}
	return s
}

func login(v string) *string { return &v }

// noSecrets fails when anything of a codex login or the claude token is in what Hexaship printed.
func (s *setupRig) noSecrets() {
	s.t.Helper()
	s.noToken()
	for _, secret := range []string{"CODEX-ACCESS-SECRET", "CODEX-REFRESH-SECRET", "CODEX-APIKEY-SECRET"} {
		if all := s.out.String() + s.errb.String() + s.screen.String(); strings.Contains(all, secret) {
			s.t.Fatalf("%s was printed:\n%s", secret, all)
		}
	}
}

const rest = "\n\ny\nmaybe\nOwn\n" // a stray Enter, yes this repo, not a login, own

// Both installed: the question, its default, and what each answer does. The older words claude, codex and both still work.
func TestSetupAsksWhichAgentRunsJobs(t *testing.T) {
	sonnet, opus := core.Role{Tool: "claude", Model: core.DefaultSonnet}, core.Role{Tool: "claude", Model: core.DefaultOpus}
	codexRole := core.Role{Tool: "codex"}
	for _, c := range []struct {
		name, input    string
		codex          *string // codex's login
		token          bool
		roles          core.Roles
		agents         core.AgentChoice // what a Hexaship from before roles reads
		line           string
		claude, codexL bool // on the Ready screen
	}{
		{"Enter keeps the Codex review that runs when nobody chose", "\n" + fakeToken + rest, login(chatGPTLogin), true,
			core.Roles{Planner: sonnet, Builder: sonnet, Reviewer: codexRole}, core.AgentChoice{Builder: "claude", Reviewer: "codex"},
			"Claude plans and builds on Sonnet 5.5; Codex reviews on its own default model", true, true},
		{"Enter is Claude when codex is not signed in", "\n" + fakeToken + rest, login(""), true, core.DefaultRoles(), core.AgentChoice{Builder: "claude"},
			"Claude plans and builds on Sonnet 5.5, reviews on Opus 5.5", true, false},
		{"claude", "claude\n" + fakeToken + rest, login(chatGPTLogin), true, core.DefaultRoles(), core.AgentChoice{Builder: "claude"},
			"Claude plans and builds on Sonnet 5.5, reviews on Opus 5.5", true, false},
		{"codex, in capitals", "CODEX\n" + rest[1:], login(chatGPTLogin), false, core.Roles{Planner: codexRole, Builder: codexRole, Reviewer: core.Role{Tool: "none"}},
			core.AgentChoice{Builder: "codex", Reviewer: "none"}, "Codex plans and builds on its own default model; the builder reviews its own work, no second agent", false, true},
		{"both", " both \n" + fakeToken + rest, login(chatGPTLogin), true, core.Roles{Planner: sonnet, Builder: sonnet, Reviewer: codexRole},
			core.AgentChoice{Builder: "claude", Reviewer: "codex"}, "Claude plans and builds on Sonnet 5.5; Codex reviews on its own default model", true, true},
		{"by number", "2\n" + fakeToken + rest, login(chatGPTLogin), true, core.Roles{Planner: sonnet, Builder: sonnet, Reviewer: codexRole},
			core.AgentChoice{Builder: "claude", Reviewer: "codex"}, "Codex reviews", true, true},
		// each role: planner codex on its default, builder Claude kept on Sonnet, reviewer Claude on Opus
		{"each role", "choose\ncodex\n\n\n\n\n\nclaude\n2\n\n" + fakeToken + rest, login(chatGPTLogin), true, core.Roles{Planner: codexRole, Builder: sonnet, Reviewer: opus},
			core.AgentChoice{Builder: "claude"}, "Codex plans on its own default model; Claude builds on Sonnet 5.5, reviews on Opus 5.5", true, true},
		{"a model typed in", "4\n\n\n\n\n\n\nclaude\n5\nclaude-opus-5-6\n\n" + fakeToken + rest, login(chatGPTLogin), true,
			core.Roles{Planner: sonnet, Builder: sonnet, Reviewer: core.Role{Tool: "claude", Model: "claude-opus-5-6"}},
			core.AgentChoice{Builder: "claude"}, "reviews on claude-opus-5-6", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := agentRig(t, c.codex, false)
			s.app.In = strings.NewReader(c.input)
			s.code(0, "setup")
			s.noSecrets()
			out := s.out.String()
			def := "1" // Claude for all three; with Codex signed in, Codex reviews, as a job would have it
			if *c.codex == chatGPTLogin {
				def = "2"
			}
			if !strings.Contains(s.errb.String(), "Who runs your jobs?") || !strings.Contains(s.errb.String(), "(recommended)") ||
				!strings.Contains(s.errb.String(), "Type a number or press Enter for "+def+": ") {
				t.Fatalf("not asked:\n%s", s.errb)
			}
			if got, _ := core.ReadSettings().RolesFrom(); !got.Equal(c.roles) {
				t.Fatalf("saved %+v, want %+v", got, c.roles)
			}
			if got := core.ReadSettings().Agents; got != c.agents {
				t.Fatalf("saved %+v, want %+v", got, c.agents)
			}
			if (s.saved != "") != c.token {
				t.Fatalf("token saved: %v, want %v", s.saved != "", c.token)
			}
			if strings.Contains(out, "✓ Codex sign-in") != c.roles.Uses("codex") {
				t.Fatalf("codex sign-in line wrong:\n%s", out)
			}
			if !strings.Contains(out, "✓ Agents") || !strings.Contains(out, c.line) {
				t.Fatalf("no %q:\n%s", c.line, out)
			}
			if !strings.Contains(out, "Ready in ") {
				t.Fatalf("no Ready screen:\n%s\n%s", out, s.errb)
			}
			ready := out[strings.Index(out, "Ready in "):]
			if strings.Contains(ready, "Claude Code, in") != c.claude || strings.Contains(ready, "Codex, in") != c.codexL {
				t.Fatalf("the Ready screen does not follow the choice:\n%s", ready)
			}
			if strings.Contains(ready, "claude plugin install") != c.claude || strings.Contains(ready, "codex mcp add") != c.codexL {
				t.Fatalf("the connect lines do not follow the choice:\n%s", ready)
			}
		})
	}
}

// What was chosen last time is the default when setup is run again, the older choice of agents included; a choice of one's
// own is offered first, to keep.
func TestSetupAgentDefaultIsTheSavedChoice(t *testing.T) {
	s := agentRig(t, login(chatGPTLogin), false)
	if err := core.SaveAgents(core.AgentChoice{Builder: "codex", Reviewer: "none"}); err != nil {
		t.Fatal(err)
	}
	s.app.In = strings.NewReader("\n" + rest[1:])
	s.code(0, "setup")
	if !strings.Contains(s.errb.String(), "press Enter for 3: ") || core.ReadSettings().Agents.Builder != "codex" || s.saved != "" {
		t.Fatalf("%+v saved %q\n%s", core.ReadSettings().Agents, s.saved, s.errb)
	}

	own := core.Roles{Planner: core.Role{Tool: "claude", Model: "opus"}, Builder: core.Role{Tool: "claude", Model: "sonnet"}, Reviewer: core.Role{Tool: "codex"}}
	if err := core.SaveRoles(own); err != nil {
		t.Fatal(err)
	}
	s = agentRig(t, login(chatGPTLogin), false)
	if err := core.SaveRoles(own); err != nil {
		t.Fatal(err)
	}
	s.app.In = strings.NewReader("\n" + fakeToken + rest)
	s.code(0, "setup")
	if got, _ := core.ReadSettings().RolesFrom(); !got.Equal(own) || !strings.Contains(s.errb.String(), "1. Keep: Claude plans on latest Opus") {
		t.Fatalf("%+v\n%s", got, s.errb)
	}
	// Instructions chosen before stay when a preset is picked: a preset sets tools and models only.
	souled := core.DefaultRoles()
	souled.Builder.Soul = &core.Soul{Name: "Tests first", Text: "Test first."}
	if err := core.SaveRoles(souled); err != nil {
		t.Fatal(err)
	}
	s = agentRig(t, login(chatGPTLogin), false)
	if err := core.SaveRoles(souled); err != nil {
		t.Fatal(err)
	}
	s.app.In = strings.NewReader("\n" + fakeToken + rest)
	s.code(0, "setup")
	if got, _ := core.ReadSettings().RolesFrom(); !got.Equal(souled) || strings.Contains(s.errb.String(), "Keep:") {
		t.Fatalf("%+v\n%s", got, s.errb)
	}
}

// Nobody chose, with models set in settings: Enter keeps them, with the other tool reviewing.
func TestSetupEnterKeepsTheModelsSetWhenNobodyChose(t *testing.T) {
	for name, c := range map[string]struct {
		codex, reviewer, model string
	}{"codex signed in": {chatGPTLogin, "codex", "gpt-mine"}, "codex not signed in": {"", "claude", "claude-mine"}} {
		t.Run(name, func(t *testing.T) {
			s := agentRig(t, login(c.codex), false)
			if err := os.WriteFile(filepath.Join(core.Home(), "config.json"), []byte(`{"models":{"claude":"claude-mine","codex":"gpt-mine"}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			s.app.In = strings.NewReader("\n" + fakeToken + rest)
			s.code(0, "setup")
			got, saved := core.ReadSettings().RolesFrom()
			if !saved || got.Planner.Model != "claude-mine" || got.Builder.Model != "claude-mine" || got.Reviewer.Tool != c.reviewer ||
				got.Reviewer.Model != c.model || !strings.Contains(s.errb.String(), "1. Keep: ") {
				t.Fatalf("saved %+v %v\n%s", got, saved, s.errb)
			}
		})
	}
}

// A wrong answer is asked again, without repeating it back (it may be a pasted token); three wrong ones stop setup.
func TestSetupAgentWrongAnswers(t *testing.T) {
	s := agentRig(t, login(chatGPTLogin), false)
	s.app.In = strings.NewReader("gemini\n" + fakeToken + "\ncodex\n" + rest[1:])
	s.code(0, "setup")
	s.noSecrets()
	if !strings.Contains(s.out.String(), "Type a number from 1 to 4, or press Enter for 2.") || core.ReadSettings().Agents.Builder != "codex" {
		t.Fatalf("%+v\n%s", core.ReadSettings().Agents, s.out)
	}
	if strings.Contains(s.out.String()+s.errb.String(), "gemini") {
		t.Fatal("the wrong answer was printed back")
	}
	s = agentRig(t, login(chatGPTLogin), false)
	s.app.In = strings.NewReader("a\nb\nc\n")
	s.code(1, "setup")
	if !strings.Contains(s.out.String()+s.errb.String(), "No agent chosen. Run `hexaship setup` again.") || core.ReadSettings().Agents.Builder != "" {
		t.Fatalf("%+v\n%s", core.ReadSettings().Agents, s.errb)
	}
}

// One agent installed: no question, no choice saved.
func TestSetupWithOneAgent(t *testing.T) {
	s := agentRig(t, nil, false)
	s.app.In = strings.NewReader(fakeToken + rest)
	s.code(0, "setup")
	if strings.Contains(s.errb.String(), "Which agent") || s.saved != fakeToken || core.ReadSettings().Agents.Builder != "" || strings.Contains(s.out.String(), "Codex") {
		t.Fatalf("claude only:\n%s\n%s", s.out, s.errb)
	}

	s = agentRig(t, login(chatGPTLogin), true)
	s.app.In = strings.NewReader(rest[1:])
	s.code(0, "setup")
	s.noSecrets()
	out := s.out.String()
	if strings.Contains(s.errb.String(), "Which agent") || s.saved != "" || core.ReadSettings().Agents.Builder != "" ||
		!strings.Contains(out, "✓ Codex sign-in") || strings.Contains(out, "Claude") || strings.Contains(out, "claude") {
		t.Fatalf("codex only, claude is told about or asked for:\n%s\n%s", out, s.errb)
	}
	for _, want := range []string{`Codex, in `, "codex mcp add hexaship -- hexaship mcp"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q:\n%s", want, out)
		}
	}
}

// Codex not signed in, or signed in with an API key: a problem block, nothing saved, `codex login` never run for the person.
func TestSetupCodexNotSignedIn(t *testing.T) {
	for _, c := range []struct {
		name  string
		login string
		what  string
	}{
		{"no login", "", "Codex is not signed in, so it cannot run jobs."},
		{"API key", apiKeyLogin, "Codex is signed in with an API key, which Hexaship does not use."},
		{"unreadable", "not json", "Codex is not signed in, so it cannot run jobs."},
	} {
		for _, only := range []bool{true, false} {
			name := c.name + ", both installed"
			input := "codex\n"
			alt := "Or run `hexaship setup` again and choose claude."
			if only {
				name, input, alt = c.name+", codex only", "", "Or install Claude Code, then run:  hexaship setup"
			}
			t.Run(name, func(t *testing.T) {
				s := agentRig(t, login(c.login), only)
				marker := filepath.Join(t.TempDir(), "ran")
				s.fake("codex", `echo "$@" >> `+marker) // running codex at all would leave this
				s.app.In = strings.NewReader(input)
				s.code(1, "setup")
				s.noSecrets()
				out := s.out.String()
				for _, want := range []string{"✕ " + c.what, "codex login", "Then run:  hexaship setup", alt} {
					if !strings.Contains(out, want) {
						t.Fatalf("no %q:\n%s", want, out)
					}
				}
				if strings.Contains(out, "Step 2 of 5") {
					t.Fatalf("setup went on:\n%s", out)
				}
				if got := core.ReadSettings().Agents; got != (core.AgentChoice{}) {
					t.Fatalf("a choice that does not work was saved: %+v", got)
				}
				if _, err := os.Stat(marker); err == nil {
					t.Fatal("codex was run")
				}
			})
		}
	}
}

// Piped, setup is refused as before and nothing is asked.
func TestSetupPipedStaysRefused(t *testing.T) {
	s := agentRig(t, login(chatGPTLogin), false)
	s.tty = false
	s.code(2, "setup")
	if strings.Contains(s.errb.String()+s.out.String(), "Which agent") {
		t.Fatal("asked without a terminal")
	}
}

// Doctor says who builds and who reviews once setup saved a choice, and says nothing before.
func TestDoctorShowsTheChosenAgents(t *testing.T) {
	s := agentRig(t, login(chatGPTLogin), false)
	s.run("doctor")
	if strings.Contains(s.out.String(), "Agents") {
		t.Fatalf("a choice nobody made:\n%s", s.out)
	}
	s.run("doctor", "--json")
	if strings.Contains(s.out.String(), `"agents"`) {
		t.Fatalf("a choice nobody made:\n%s", s.out)
	}
	if err := core.SaveAgents(core.AgentChoice{Builder: "codex", Reviewer: "claude"}); err != nil {
		t.Fatal(err)
	}
	s.run("doctor")
	if !strings.Contains(s.out.String(), "Agents") || !strings.Contains(s.out.String(), "Codex plans and builds on its own default model; Claude reviews on Sonnet 5.5") {
		t.Fatalf("not shown:\n%s", s.out)
	}
	s.run("doctor", "--json")
	if !strings.Contains(s.out.String(), `"agents"`) || !strings.Contains(s.out.String(), `"builder": "codex"`) {
		t.Fatalf("not in the JSON:\n%s", s.out)
	}
}
