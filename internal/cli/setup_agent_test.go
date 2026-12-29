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

// Both installed: the question, its default, and what each answer does.
func TestSetupAsksWhichAgentRunsJobs(t *testing.T) {
	for _, c := range []struct {
		name, input    string
		codex          *string // codex's login: with one, Enter keeps an independent reviewer (both)
		def            string
		token          bool
		agents         core.AgentChoice
		line           string
		claude, codexL bool // on the Ready screen
	}{
		{"Enter is both when codex is signed in", "\n" + fakeToken + rest, login(chatGPTLogin), "both", true, core.AgentChoice{Builder: "claude", Reviewer: "codex"}, "Claude builds, Codex reviews", true, true},
		{"Enter is claude when codex is not signed in", "\n" + fakeToken + rest, login(""), "claude", true, core.AgentChoice{Builder: "claude", Reviewer: "none"}, "Claude builds and reviews its own work", true, false},
		{"claude", "claude\n" + fakeToken + rest, login(chatGPTLogin), "both", true, core.AgentChoice{Builder: "claude", Reviewer: "none"}, "Claude builds and reviews its own work", true, false},
		{"codex, in capitals", "CODEX\n" + rest[1:], login(chatGPTLogin), "both", false, core.AgentChoice{Builder: "codex", Reviewer: "none"}, "Codex builds and reviews its own work", false, true},
		{"both", " both \n" + fakeToken + rest, login(chatGPTLogin), "both", true, core.AgentChoice{Builder: "claude", Reviewer: "codex"}, "Claude builds, Codex reviews", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := agentRig(t, c.codex, false)
			s.app.In = strings.NewReader(c.input)
			s.code(0, "setup")
			s.noSecrets()
			out := s.out.String()
			if !strings.Contains(s.errb.String(), "Which agent runs your jobs? claude / codex / both ["+c.def+"] ") || !strings.Contains(out, "checks its own work") {
				t.Fatalf("not asked:\n%s", s.errb)
			}
			if got := core.ReadSettings().Agents; got != c.agents {
				t.Fatalf("saved %+v, want %+v", got, c.agents)
			}
			if (s.saved != "") != c.token {
				t.Fatalf("token saved: %v, want %v", s.saved != "", c.token)
			}
			if strings.Contains(out, "✓ Codex sign-in") != (c.agents.Builder == "codex" || c.agents.Reviewer == "codex") {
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

// What was chosen last time is the default when setup is run again.
func TestSetupAgentDefaultIsTheSavedChoice(t *testing.T) {
	s := agentRig(t, login(chatGPTLogin), false)
	if err := core.SaveAgents(core.AgentChoice{Builder: "codex", Reviewer: "none"}); err != nil {
		t.Fatal(err)
	}
	s.app.In = strings.NewReader("\n" + rest[1:])
	s.code(0, "setup")
	if !strings.Contains(s.errb.String(), "claude / codex / both [codex] ") || core.ReadSettings().Agents.Builder != "codex" || s.saved != "" {
		t.Fatalf("%+v saved %q\n%s", core.ReadSettings().Agents, s.saved, s.errb)
	}
}

// A wrong answer is asked again, without repeating it back (it may be a pasted token); three wrong ones stop setup.
func TestSetupAgentWrongAnswers(t *testing.T) {
	s := agentRig(t, login(chatGPTLogin), false)
	s.app.In = strings.NewReader("gemini\n" + fakeToken + "\ncodex\n" + rest[1:])
	s.code(0, "setup")
	s.noSecrets()
	if !strings.Contains(s.out.String(), "Type claude, codex or both, or press Enter for both.") || core.ReadSettings().Agents.Builder != "codex" {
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
	if !strings.Contains(s.out.String(), "Agents") || !strings.Contains(s.out.String(), "Codex builds, Claude reviews") {
		t.Fatalf("not shown:\n%s", s.out)
	}
	s.run("doctor", "--json")
	if !strings.Contains(s.out.String(), `"agents"`) || !strings.Contains(s.out.String(), `"builder": "codex"`) {
		t.Fatalf("not in the JSON:\n%s", s.out)
	}
}
