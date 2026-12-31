package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/agent"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/term"
)

// connected says whether a coding agent already has Hexaship: Claude Code's plugin list, Codex's MCP list. Anything that
// cannot be told (the tool is slow, or has no such command) counts as not connected, so the line to connect is shown.
// Tests replace it.
var connected = realConnected

func realConnected(ctx context.Context, tool string) bool {
	args := map[string][]string{"claude": {"plugin", "list"}, "codex": {"mcp", "list"}}[tool]
	path, err := agent.Find(tool)
	if err != nil || args == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = time.Second // a child that keeps stdout open cannot hold setup past the timeout
	out, err := cmd.Output()
	return err == nil && strings.Contains(strings.ToLower(string(out)), "hexaship")
}

// readyScreen ends setup at a terminal: how long it took, how to use Hexaship from the agents found here, and from the
// command line. before are commands to run first (a PATH line, a commit). Nothing is connected for the person.
func (a *App) readyScreen(ctx context.Context, before []string) {
	r := a.ui
	took := term.Elapsed(time.Since(a.uiStart))
	if took == "" {
		took = "under a second"
	}
	r.Item(term.Pass, "Ready in "+took, "", 0)
	if len(before) > 0 {
		r.Blank()
		r.Line("First, run:")
		for _, s := range before {
			r.Line("  " + s)
		}
	}
	folder := a.Cwd
	found := jobTools(installedTools()) // the agents the person chose, not one they left out
	r.Blank()
	if len(found) > 0 {
		r.Line("Use it from your agent (easiest)")
		for _, tool := range found {
			if connected(ctx, tool) {
				continue
			}
			if tool == "claude" {
				r.Line("  Connect Claude Code once:  claude plugin marketplace add hexaship/hexaship")
				r.Line("                             claude plugin install hexaship")
			} else {
				r.Line("  Connect Codex once:        codex mcp add hexaship -- hexaship mcp")
			}
		}
		for _, tool := range found {
			if tool == "claude" {
				r.Line("  Claude Code, in " + folder + ":   /hexaship <what you want>")
			} else {
				r.Line(`  Codex, in ` + folder + `:         "Use Hexaship to <what you want>"`)
			}
		}
		r.Line("  You get back a pull request with a receipt: passed, failed, not checked.")
		r.Blank()
	}
	r.Line("Or from the command line")
	r.Line(`  Start      hexaship build "what you want"    hexaship plan "..."  (plan first)`)
	r.Line("  Follow     hexaship status    hexaship show <job>    hexaship dashboard")
	r.Line("  Decide     hexaship inbox     hexaship approve <job> <commit>    hexaship reject <job>")
	r.Line("  Fix        hexaship doctor    hexaship resume <job>")
	r.Line("  All commands: hexaship help")
	r.Blank()
	r.Line(fmt.Sprintf("Dashboard  run `hexaship dashboard`, then open the link it prints (port %d)", core.DashboardPort))
	// the log line follows from finishLayout
}

// runDashboard is what the offer starts: the same code as `hexaship dashboard`. Tests replace it.
var runDashboard = func(ctx context.Context, a *App) (int, error) { return a.dashboard(ctx, false, dashboardPort) }

// offerDashboard asks once, at a terminal only, whether to open the dashboard now. The dashboard runs only while its command
// does, so yes starts it here and it holds the terminal until Ctrl-C. The default is no, so setup never holds the terminal
// unasked: Enter, no, or no answer leaves it off and prints the command that starts it.
func (a *App) offerDashboard(ctx context.Context) {
	if !a.atTerminal() {
		return
	}
	fmt.Fprintln(a.Out)
	line, err := a.ask(ctx, "Open the dashboard now? It keeps this terminal until Ctrl-C. [y/N] ")
	if err != nil {
		return
	}
	if l := strings.ToLower(line); l != "y" && l != "yes" {
		fmt.Fprintln(a.Out, "Start the dashboard any time with: hexaship dashboard")
		return
	}
	fmt.Fprintln(a.Out, "Starting the dashboard. It runs until you press Ctrl-C, and it is only there while it runs.")
	if code, err := runDashboard(ctx, a); err != nil {
		fmt.Fprintln(a.Err, err)
	} else if code == 0 {
		fmt.Fprintln(a.Out, "Dashboard stopped. Start it again any time with: hexaship dashboard")
	}
}

// showSettings tells in plain words what the proposed check settings do, then where they are saved. The JSON stays in the
// file: it is not printed.
func (a *App) showSettings(title, raw, path string, saved bool) {
	var p core.Profile
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		a.showProposal("\n"+title+":", raw)
		return
	}
	a.ui.Blank()
	a.ui.Note(title + ":")
	row := func(label, cmd string) {
		if strings.TrimSpace(cmd) == "" {
			cmd = "none"
		}
		a.ui.Line(fmt.Sprintf("     %-6s  %s", label, cmd))
	}
	row("build", p.Build)
	row("start", p.Start)
	row("tests", p.Test)
	if p.Migrate != "" {
		row("migrate", p.Migrate)
		row("rollback", p.Rollback)
	}
	if n := len(p.Env); n > 0 {
		row("env", fmt.Sprintf("%d test value(s)", n))
	}
	a.ui.Blank()
	if saved {
		a.ui.Note("Saved to " + path + " (test values only in env, never secrets).")
		a.ui.Note("If this is wrong, edit that file, or delete it and run `hexaship init` to propose again.")
	} else {
		a.ui.Note("In " + path + ", left as it is.")
	}
}
