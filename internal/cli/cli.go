// Package cli holds the commands. It parses, calls the engine and prints; it holds no rules.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/incoming"
	"github.com/hexaship/hexaship/internal/mcp"
	"github.com/hexaship/hexaship/internal/models"
	"github.com/hexaship/hexaship/internal/repocheck"
	"github.com/hexaship/hexaship/internal/scrub"
	"github.com/hexaship/hexaship/internal/term"
)

// Tool is one line of doctor.
type Tool struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	TimedOut bool   `json:"timed_out,omitempty"` // not checked in time, which does not say it is missing
	Detail   string `json:"detail,omitempty"`
	Fix      string `json:"fix,omitempty"`
}

// RepoState is what the GitHub login can do in this folder's repo.
type RepoState struct {
	Message     string // the whole sentence; "github" in --json
	Ready       bool   // nothing stands in the way of a job here
	Unreachable bool   // this folder is not a GitHub repo Hexaship can reach
	Next        string // what to do when it is not Ready: a command, or the App's install step; "" when it was not worked out
}

// App is everything a command needs. wire.go fills it for real; tests fill it with fakes.
type App struct {
	Eng      *engine.Engine
	Out, Err io.Writer
	In       io.Reader
	TTY      bool     // stdin is a terminal
	OutTTY   bool     // stdout is a terminal, so what is written there may have colour
	ErrTTY   bool     // the same for stderr
	Env      []string // KEY=VALUE, like os.Environ
	Cwd      string
	Version  string

	// The podman machine, on macOS only: MachineStopped is false everywhere else.
	MachineStopped func(ctx context.Context) bool
	StartMachine   func(ctx context.Context, out io.Writer) error

	// Models lists what a role picker offers for a tool, read live (package models); nil offers the kept choices only.
	Models func(ctx context.Context, tool string, refresh bool) models.List

	Spawn        func(id string) error // starts `run-job <id>` in the background
	Doctor       func() []Tool
	Install      func(ctx context.Context, out io.Writer, askBuild func(context.Context) bool, build bool) error
	Prepare      func(ctx context.Context) error // re-owns the built image for this user, once
	OldImage     func(ctx context.Context) bool  // the image here is an older one: setup installs again, doctor says so
	RepoTests    repocheck.TestRunner            // runs a repo's own tests for `doctor --repo`
	RepoDrive    repocheck.DriveRunner           // builds, tests and starts a repo for `try`; nil: setup and init offer none
	Scorecard    *repocheck.Scorecard            // runs OpenSSF Scorecard for `doctor --repo`; nil: not run
	ImportApp    func(ctx context.Context, file string) error
	SetupApp     func(ctx context.Context, open func(url string)) error                 // creates the GitHub App unless one is saved
	UseGitHub    func(ctx context.Context, login string) (installURL string, err error) // saves "own" or "app" after checking it
	OpenBrowser  func(url string) error                                                 // nil: the person opens links
	GitHubApp    func() (name string, saved bool)                                       // the Hexaship App kept on this computer
	ClaudeToken  func() (path string, err error)                                        // err: why there is no usable claude token
	SaveToken    func(in io.Reader) (path string, err error)
	GitHubStatus func(ctx context.Context) RepoState
	RunCheck     func(ctx context.Context, dir string, out io.Writer) int
	Results      func(id, head string) (lines []string, shots string) // what the last check run did on this version
	MCPRun       mcp.Runner                                           // runs one tool's command; nil runs this program (tests set it)
	GitHubLogin  func() (string, error)                               // the login already chosen, "" when none
	Screen       io.Writer                                            // the unfiltered terminal, for a program that draws on it; nil: Out
	NewWatcher   func() (*incoming.Watcher, error)                    // what `check` and the pull request commands run on; nil builds it from Eng (tests set it)

	pos                []string // the words after the command that are not flags
	inSetup            bool     // `setup` is running init, and prints the next steps itself
	logShown, logNamed bool     // the layout is done with the log; a problem block already named it
	setupStep          string   // what the last of setup's checks found in the way of a job, "" when nothing
	toldClaude         bool     // `setup` has already shown the line about the claude token and containers
	// page is set on the copy that runs the dashboard's Approve button: the person is at the page, as at a terminal.
	page       bool
	buildImage bool // --build-image: build the box image here when it cannot be downloaded
	// localProfile says the check settings are kept on this computer, so setup asks for no commit.
	localProfile bool
	imageNote    string // what plain doctor adds about the box image

	// The boxed layout, on only while `setup` runs at a terminal (see layout.go).
	ui       *term.Renderer
	uiLog    *term.Log
	uiStart  time.Time
	lastItem time.Time
	stepNo   int
}

// NoLoginChosen is what `build` says, before it plans, when nobody has chosen how Hexaship signs in to GitHub.
const NoLoginChosen = "No GitHub login is chosen yet, so nothing was started. Choose one with `hexaship init --github own` (your own login) or `hexaship init --github app` (the Hexaship App), then run build again."

type usageError string

func (u usageError) Error() string { return string(u) }

// Run runs one command and returns the exit code: 0 fine, 1 error, 2 wrong usage, 3 needs a person (only with --wait).
func (a *App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		a.printUsage(a.Err)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version", "--version":
		if len(rest) == 1 && (rest[0] == "--help" || rest[0] == "-h") {
			fmt.Fprint(a.Out, helps["version"].full)
			return 0
		}
		fmt.Fprintln(a.Out, "hexaship "+a.Version)
		return 0
	case "help", "-h", "--help":
		if len(rest) > 0 {
			name := rest[0]
			if name == "--help" || name == "-h" {
				name = "help"
			}
			if h, ok := helps[name]; ok {
				fmt.Fprint(a.Out, h.full)
				return 0
			}
		}
		a.printUsage(a.Out)
		return 0
	case "run-check": // hidden
		if a.RunCheck == nil || len(rest) != 1 {
			fmt.Fprintln(a.Err, "run-check is for Hexaship's own use.")
			return 2
		}
		return a.RunCheck(ctx, rest[0], a.Out)
	}
	// A command with no help is not run, so none can be added without saying how to use it.
	if _, ok := helps[cmd]; !ok {
		return a.unknown(cmd)
	}
	// run-job scrubs whole lines itself, below; mcp's output is its protocol, and each of its tools is a command of its own.
	if cmd != "run-job" && cmd != "mcp" {
		defer a.scrubEach()()
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	jsonOut := fs.Bool("json", false, "")
	run := a.define(ctx, cmd, fs, jsonOut)
	if run == nil {
		return a.unknown(cmd)
	}
	if cmd == "run-job" { // its output is the job log, which people share
		defer a.scrubOutput()()
	}
	pos, err := parse(fs, rest)
	if errors.Is(err, flag.ErrHelp) { // before anything is done, so asking how never does it
		fmt.Fprint(a.Out, helps[cmd].full)
		return 0
	}
	if err != nil {
		return a.report(*jsonOut, usageError(strings.TrimPrefix(err.Error(), "flag provided but not defined: ")+" is not an option here. Run `hexaship "+cmd+" --help`."))
	}
	a.pos = pos
	if a.Eng == nil {
		return a.report(*jsonOut, errors.New("This build is not complete: the engine is not wired in yet."))
	}
	code, err := run()
	if err != nil {
		return a.report(*jsonOut, err)
	}
	return code
}

func (a *App) unknown(cmd string) int {
	fmt.Fprintf(a.Err, "Unknown command %q. Run `hexaship help` to see the commands.\n", cmd)
	return 2
}

// noEffect marks a flag a command takes and does nothing with: the control commands share one set.
const noEffect = "no effect here"

// define adds cmd's flags to fs and returns what runs once they are read, or nil when there is no such command.
func (a *App) define(ctx context.Context, cmd string, fs *flag.FlagSet, jsonOut *bool) func() (int, error) {
	switch cmd {
	case "build":
		with, ticket, wait := fs.String("with", "", ""), fs.Int("ticket", 0, ""), fs.Bool("wait", false, "")
		return func() (int, error) { return a.build(ctx, *jsonOut, *with, ticket, *wait) }
	case "status":
		return func() (int, error) { return a.status(ctx, *jsonOut) }
	case "inbox":
		return func() (int, error) { return a.inbox(ctx, *jsonOut) }
	case "show":
		return func() (int, error) { return a.show(ctx, *jsonOut) }
	case "answer", "retry", "resume", "stop", "approve", "reject":
		// all six take all five, as they always have; used says which of them do something.
		used := func(by ...string) string {
			if slices.Contains(by, cmd) {
				return ""
			}
			return noEffect
		}
		why := fs.String("why", "", used("approve", "reject"))
		note := fs.String("note", "", used("retry"))
		said := fs.String("said", "", used("resume", "stop", "approve", "retry"))
		all, yes := fs.Bool("all", false, used("stop")), fs.Bool("yes", false, used("approve"))
		return func() (int, error) { return a.control(ctx, cmd, *jsonOut, *why, *note, *said, *all, *yes) }
	case "init":
		appEnv := fs.String("app-env", "", "")
		tokenFile := fs.String("claude-token-file", "", "")
		login, said := fs.String("github", "", ""), fs.String("said", "", "")
		loginOnly := fs.Bool("login-only", false, "")
		return func() (int, error) {
			if *tokenFile != "" {
				return a.saveClaudeToken(*jsonOut, *tokenFile)
			}
			return a.init(ctx, *jsonOut, *appEnv, *login, *said, *loginOnly)
		}
	case "doctor":
		install, verbose, repo := fs.Bool("install", false, ""), fs.Bool("verbose", false, ""), repoFlags(fs)
		build := fs.Bool("build-image", false, "")
		return func() (int, error) {
			a.buildImage = *build
			*install = *install || *build
			if repo.asked() {
				return a.doctorRepo(ctx, *jsonOut, *install, *verbose, repo)
			}
			return a.doctor(ctx, *jsonOut, *install, *verbose)
		}
	case "run-job":
		return func() (int, error) { return a.runJob(ctx) }
	}
	c, ok := commands[cmd]
	if !ok {
		return nil
	}
	do := c.setup(fs)
	return func() (int, error) { return do(ctx, a, *jsonOut) }
}

// parse lets flags come before or after the words, like `build "x" --wait`.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// report prints an error the way the caller asked and picks the exit code.
func (a *App) report(jsonOut bool, err error) int {
	code := 1
	var ue usageError
	if errors.As(err, &ue) {
		code = 2
	}
	var shown *shownError
	if errors.As(err, &shown) { // setup wrote it in full, in the layout
	} else if jsonOut {
		a.printJSON(map[string]any{"error": err.Error()})
	} else {
		fmt.Fprintln(a.Err, err.Error())
	}
	return code
}

func (a *App) printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	w := a.Out
	if s, ok := w.(*scrubbed); ok {
		w = s.w // scrubbed here, string by string
	}
	fmt.Fprintln(w, string(scrubJSON(b)))
}

func (a *App) agentInside() bool {
	for _, kv := range a.Env {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "HEXASHIP_AGENT") && v != "" && v != "0" {
			return true
		}
	}
	return false
}

// agentShellMarks are what coding agents put in the environment of the commands they run. Such a command may still have a
// terminal on stdin (Gemini CLI and Codex run theirs in a pseudo-terminal), so a terminal alone is not a person. CLAUDECODE is
// Claude Code's, GEMINI_CLI is Gemini CLI's, CODEX_CI, CODEX_SANDBOX* and CODEX_THREAD_ID are what Codex sets for its commands.
var agentShellMarks = []string{"CLAUDECODE", "GEMINI_CLI", "CODEX_CI", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_THREAD_ID"}

// agentShell says the command was started by a coding agent's shell, not typed by a person.
func (a *App) agentShell() bool {
	for _, kv := range a.Env {
		k, v, _ := strings.Cut(kv, "=")
		if v != "" && v != "0" && slices.Contains(agentShellMarks, k) {
			return true
		}
	}
	return false
}

// sandboxed says a coding agent's sandbox runs the command (Codex sets these): it may not start a background process, and a
// watch it started could die with it. The watch is left for a command run outside it.
func (a *App) sandboxed() bool {
	if a.agentInside() {
		return true
	}
	for _, kv := range a.Env {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "CODEX_SANDBOX") && v != "" && v != "0" {
			return true
		}
	}
	return false
}

// atTerminal says a person is typing: stdin is a terminal and no agent's shell started the command.
func (a *App) atTerminal() bool { return a.TTY && !a.agentShell() }

func (a *App) idArg(what string) (string, error) {
	if len(a.pos) < 1 || strings.TrimSpace(a.pos[0]) == "" {
		return "", usageError("Say which job: hexaship " + what + " <id>. Run `hexaship status` to see the ids.")
	}
	return a.pos[0], nil
}

func (a *App) start(ctx context.Context, id string) error {
	if a.Eng.Running(ctx, id) {
		return nil
	}
	if a.Spawn == nil {
		return errors.New("Cannot start the background worker. Run `hexaship run-job " + id + "` yourself.")
	}
	return a.Spawn(id)
}

func (a *App) build(ctx context.Context, jsonOut bool, with string, ticket *int, wait bool) (int, error) {
	request := strings.TrimSpace(strings.Join(a.pos, " "))
	if strings.HasPrefix(request, "#") {
		n, err := strconv.Atoi(strings.TrimPrefix(request, "#"))
		if err != nil || n < 1 {
			return 2, usageError("Write an issue as #12, for example: hexaship build \"#12\".")
		}
		*ticket, request = n, ""
	}
	if request == "" && *ticket == 0 {
		return 2, usageError("Say what to build: hexaship build \"add a login page\", or for an issue hexaship build \"#12\" (with the quotes).")
	}
	if with != "" && with != "claude" && with != "codex" {
		return 2, usageError("--with takes claude or codex.")
	}
	// Checked here and not in Engine.Start: the engine has no login settings, and every way to start a job (this command, MCP,
	// the dashboard) runs this command. GitHubLogin is nil only in tests that do not care.
	if a.GitHubLogin != nil { // before planning: a job with no login would plan and build, then stop at the check step
		login, err := a.GitHubLogin()
		if err != nil {
			return 1, err
		}
		if login == "" {
			return 1, errors.New(NoLoginChosen)
		}
	}
	j, err := a.Eng.Start(ctx, a.Cwd, request, *ticket, with)
	if err != nil {
		return 1, err
	}
	if !wait {
		if err := a.start(ctx, j.ID); err != nil {
			return 1, err
		}
		next := "hexaship inbox"
		if jsonOut {
			a.printJSON(map[string]any{"id": j.ID, "state": string(j.State), "builder": j.Builder, "next": next,
				"message": "Started in the background. Run `hexaship inbox` to see when it needs you."})
			return 0, nil
		}
		if a.OutTTY { // the plain text is pinned by a golden file and read by scripts; a terminal gets it set apart
			fmt.Fprintf(a.Out, "Started job %s with %s. It plans, builds and checks in the background and stops when it needs you.\n\nNext:\n  hexaship inbox    to see when it needs you\n  hexaship status   to follow it\n", j.ID, j.Builder)
			return 0, nil
		}
		fmt.Fprintf(a.Out, "Started job %s with %s. It plans, builds and checks in the background and stops when it needs you.\nNext: run `hexaship inbox` to see when it does, or `hexaship status` to follow it.\n", j.ID, j.Builder)
		return 0, nil
	}
	return a.wait(ctx, j.ID, jsonOut)
}

// wait runs the job here, shows progress, and returns when it needs a person or ends.
func (a *App) wait(ctx context.Context, id string, jsonOut bool) (int, error) {
	w := a.Out
	if jsonOut {
		w = a.Err
	}
	a.Eng.Progress = func(_ string, text string) { fmt.Fprintln(w, "  "+text) }
	j, err := a.Eng.Advance(ctx, id)
	if err != nil && j == nil {
		return 1, err
	}
	if err == nil {
		if serr := a.startWatch(j); serr != nil { // not here: this terminal is not held for the minutes the watch takes
			fmt.Fprintf(a.Err, "Merged, but the watch of main could not be started: %v. Run `hexaship resume %s` to start it.\n", serr, j.ID)
		}
	}
	v := a.view(ctx, j)
	if jsonOut {
		a.printJSON(v)
	} else {
		fmt.Fprint(a.Out, v.text())
		if err != nil {
			fmt.Fprintln(a.Out, err.Error())
		}
	}
	switch {
	case err != nil:
		return 1, nil
	case j.State == core.NeedsYou:
		return 3, nil
	case j.State == core.Failed || j.State == core.Stopped:
		return 1, nil
	}
	return 0, nil
}

// scrubOutput cuts credentials from everything printed from here on, the log package included, a whole line at a time.
// Control characters are dropped first, so none can sit inside a token and hide it. The returned func writes out what is
// still held and puts things back.
func (a *App) scrubOutput() func() {
	out, errOut, logOut := a.Out, a.Err, log.Writer()
	o, e := scrub.NewWriter(out), scrub.NewWriter(errOut)
	a.Out, a.Err = plainWriter{o}, plainWriter{e}
	log.SetOutput(a.Err)
	return func() {
		_, _ = o.Close(), e.Close()
		a.Out, a.Err = out, errOut
		log.SetOutput(logOut)
	}
}

func (a *App) runJob(ctx context.Context) (int, error) {
	id, err := a.idArg("run-job")
	if err != nil {
		return 2, err
	}
	a.Eng.Progress = func(_ string, text string) { fmt.Fprintln(a.Out, text) }
	j, err := a.Eng.Advance(ctx, id)
	if err != nil {
		return 1, err
	}
	if j.State == core.Merged { // this process is the job's own: it goes on to watch main for the window
		if j, err = a.Eng.Follow(ctx, id); err != nil {
			return 1, err
		}
	}
	fmt.Fprintf(a.Out, "stopped at %s\n", describe(j))
	return 0, nil
}

// startWatch has the job's own background process watch a merge that was just made: the window takes minutes, and the
// command that merged it does not wait for them. A failure to start is returned; the watch is picked up again by
// `hexaship watch`, the dashboard, `hexaship inbox` and `hexaship resume <id>`.
func (a *App) startWatch(j *core.Job) error {
	if j == nil || j.State != core.Merged || !j.Watch.Pending() {
		return nil
	}
	return a.start(context.Background(), j.ID)
}

// watchSaid is the line a merge ends with about its watch: what is watched, that it could not be started, or why there is none.
func (a *App) watchSaid(j *core.Job) string {
	switch {
	case j.Watch.Pending():
		if err := a.startWatch(j); err != nil {
			return fmt.Sprintf("Merged, but the watch of main could not be started: %v. Run `hexaship resume %s` to start it.", err, j.ID)
		}
		what := "CI and deploys"
		if j.Watch.Health != "" {
			what = "CI, deploys and health"
		}
		return fmt.Sprintf("Hexaship goes on watching main's %s for %d minutes. If something goes red it is in `hexaship inbox`.", what, j.Watch.Minutes)
	case j.Watch == nil && core.ReadSettings().WatchMinutes() > 0:
		return "Main is not being watched: GitHub did not say which commit the merge made. Look at its CI and deploys yourself."
	}
	return ""
}

// resumeWatches starts the watch again for merged jobs whose window is open and that no process holds: a restart within the
// window loses nothing. The job's own process claims it, so a job is never watched twice.
func (a *App) resumeWatches(ctx context.Context) {
	if a.Spawn == nil || a.sandboxed() {
		return
	}
	a.Eng.ResumeWatches(ctx, a.Spawn)
}

func describe(j *core.Job) string {
	if j.State == core.NeedsYou {
		return string(j.State) + "/" + string(j.Need)
	}
	return string(j.State)
}

func (a *App) control(ctx context.Context, cmd string, jsonOut bool, why, note, said string, all, yes bool) (int, error) {
	if cmd == "stop" && all {
		if err := a.Eng.StopAll(ctx, a.who(said)); err != nil {
			return 1, err
		}
		return a.done(jsonOut, "", "Everything is stopped. Only you can lift it, with `hexaship resume`."+a.withdrawAll(ctx), "")
	}
	if cmd == "resume" && len(a.pos) == 0 {
		by, err := a.personOnly(said, "hexaship resume") // lifting the stop lets approving run again
		if err != nil {
			return 1, err
		}
		if err := a.Eng.ResumeAll(ctx, by); err != nil {
			return 1, err
		}
		a.resumeWatches(ctx) // the stop switch paused every watch; those whose window is still open go on
		return a.done(jsonOut, "", "Work is allowed again. Run `hexaship resume <id>` for a job you stopped, or `hexaship status`.", "hexaship status")
	}
	id, err := a.idArg(cmd)
	if err != nil {
		return 2, err
	}
	rest := strings.TrimSpace(strings.Join(a.pos[1:], " "))
	var j *core.Job
	kept := ""
	switch cmd {
	case "answer":
		j, err = a.Eng.Answer(ctx, id, rest)
	case "retry":
		if note == "" {
			note = rest
		}
		// Only the person's note may rewrite the checks: at a terminal, or passed on with their own words. Inside a Hexaship
		// agent, or from anything else, the note goes to the builder alone.
		person := !a.agentInside() && (strings.TrimSpace(said) != "" || a.atTerminal())
		j, err = a.Eng.RetryAs(ctx, id, note, person)
		if err == nil && !person && strings.TrimSpace(note) != "" {
			kept = " The note went to the builder only; the browser checks stay as they are. Only the person's own note, from a terminal or with --said \"their words\", can change them."
		}
	case "resume":
		j, err = a.Eng.Resume(ctx, id)
	case "stop":
		j, err = a.Eng.Stop(ctx, id)
		if err == nil && j.State == core.Merged {
			// Nothing of a merged job can be stopped, and its watch only reads: it ends by itself.
			msg := "Job " + id + " is already merged, so there is nothing to stop."
			if j.Watch.Pending() {
				msg += " Its watch of main only reads and ends at " + j.Watch.Ends.Local().Format("15:04") + "; `hexaship stop --all` pauses it, and `hexaship settings merge-watch off` keeps later merges from being watched."
			}
			return a.done(jsonOut, id, msg, "")
		}
		if err == nil {
			return a.done(jsonOut, id, "Job "+id+" is stopped. Run `hexaship resume "+id+"` to continue it.", "hexaship resume "+id)
		}
	case "reject":
		if why == "" {
			why = rest
		}
		j, err = a.Eng.Reject(ctx, id, why)
		if err == nil {
			msg := "Rejected. The pull request is closed and the job is stopped."
			if j.PR == 0 {
				msg = "Rejected. No pull request had been opened yet, so nothing was closed on GitHub. The job is stopped."
			} else if said := a.Eng.BranchNote(ctx, id); said != "" {
				msg += " " + said
			}
			return a.done(jsonOut, id, msg, "hexaship build")
		}
	case "approve":
		return a.approve(ctx, id, jsonOut, why, said, yes)
	}
	if err != nil {
		return 1, err
	}
	if err := a.start(ctx, id); err != nil {
		return 1, err
	}
	if cmd == "resume" && a.Eng.Store.Queued(id) {
		return a.done(jsonOut, j.ID, "Job "+id+" waits for a free slot and starts when one is free. Run `hexaship status` to follow it."+kept, "hexaship status")
	}
	return a.done(jsonOut, j.ID, "Job "+id+" goes on in the background. Run `hexaship inbox` to see when it needs you."+kept, "hexaship inbox")
}

func (a *App) approve(ctx context.Context, id string, jsonOut bool, why, said string, yes bool) (int, error) {
	if a.agentInside() {
		return 1, errors.New("Approving is for a person. This command is running inside a Hexaship agent, so it was refused.")
	}
	j, err := a.Eng.Store.Job(ctx, id)
	if err != nil {
		return 1, err
	}
	push := j.State == core.NeedsYou && j.Need == core.NeedPush
	version := j.Passed
	if version == "" {
		version = j.Head
	}
	via := core.ViaRelayed
	switch {
	case a.page:
		via = core.ViaDashboard
	case a.atTerminal():
		via = core.ViaTerminal
	}
	var only []string
	if push || j.State == core.NeedsYou && j.Need == core.NeedApproval {
		only = a.Eng.PersonOnly(ctx, j)
	}
	said = strings.TrimSpace(said)
	// Someone passing on a yes for what only the person may approve is told so first, whatever else is wrong.
	if len(only) > 0 && via == core.ViaRelayed {
		return 1, engine.RefuseRelayed(j, a.Eng.PersonOnlyNamed(ctx, j))
	}
	cmd := "hexaship approve " + id + " " + short(version)
	if via == core.ViaRelayed {
		cmd += ` --said "their words"`
	}
	commit := ""
	if len(a.pos) > 1 {
		commit = strings.ToLower(strings.TrimSpace(a.pos[1]))
	}
	switch {
	case commit == "":
		return 1, fmt.Errorf("Approving needs the version that was looked at. Job %s is at version %s. Run: %s", id, short(version), cmd)
	case len(commit) < 7 || version == "" || !strings.HasPrefix(version, commit):
		return 1, fmt.Errorf("That is not the version that was checked. Job %s is at version %s. Run: %s", id, short(version), cmd)
	}
	switch {
	case via == core.ViaTerminal:
		if !yes || len(only) > 0 { // --yes does not stand in for the person on what only they may approve
			v := a.view(ctx, j)
			ask, not := fmt.Sprintf("Merge job %s (%s) at commit %s? Risk: %s. Type yes to merge: ", id, v.Title, short(j.Head), v.Risk), "Not merged."
			if push {
				ask, not = fmt.Sprintf("%s\nPush job %s (%s) at commit %s to GitHub? Type yes to push: ", j.Reason, id, v.Title, short(j.Head)), "Not pushed."
			}
			fmt.Fprint(a.Err, ask)
			if _, ok := a.readYes(); !ok {
				return 1, errors.New(not + " Run `hexaship approve " + id + " " + short(version) + "` again when you are ready.")
			}
		}
	case via == core.ViaRelayed && said == "":
		link := j.PRURL
		if link == "" {
			link = "the pull request"
		}
		return 1, fmt.Errorf("Only the person can approve. Show them %s and ask. If they say yes, run: %s (their own words, not yours).", link, cmd)
	}
	if said != "" {
		why = said
	}
	nj, err := a.Eng.ApproveVia(engine.WithSteps(ctx, a.mergeSteps(jsonOut)), id, commit, via, why)
	if err != nil {
		if errors.Is(err, engine.ErrRecheck) {
			if serr := a.start(ctx, id); serr != nil {
				return 1, serr
			}
		}
		return 1, err
	}
	if push && nj.State == core.Checking {
		if err := a.start(ctx, id); err != nil {
			return 1, err
		}
		return a.done(jsonOut, id, "Allowed. Job "+id+" is checked once more, then pushed; you will be asked again before it merges.", "hexaship inbox")
	}
	code, err := a.done(jsonOut, id, "Merged. Job "+id+" is done.", "")
	if said := a.watchSaid(nj); said != "" { // with --json on stderr, like the steps: stdout stays the answer alone
		w := a.Out
		if jsonOut {
			w = a.Err
		}
		fmt.Fprintln(w, said)
	}
	return code, err
}

// mergeSteps prints each step of a merge as it starts, with the time since the first: plain lines, the same with or without a
// terminal. With --json they go to stderr, so stdout stays the answer alone.
func (a *App) mergeSteps(jsonOut bool) func(string) {
	w := a.Out
	if jsonOut {
		w = a.Err
	}
	var start time.Time
	return func(step string) {
		if start.IsZero() {
			start = time.Now()
			fmt.Fprintln(w, "Checking before merging, this can take a minute...")
		}
		if d := time.Since(start).Round(time.Second); d >= time.Second {
			step += " (" + d.String() + ")"
		}
		fmt.Fprintln(w, "  "+step)
	}
}

// readYes reads the whole line typed at a prompt. Only "yes" or "y" and nothing else is a yes: "yes, but..." is not.
func (a *App) readYes() (string, bool) {
	line, _ := bufio.NewReader(a.In).ReadString('\n')
	line = strings.TrimSpace(line)
	return line, strings.EqualFold(line, "yes") || strings.EqualFold(line, "y")
}

// done prints one result in text or JSON.
func (a *App) done(jsonOut bool, id, msg, next string) (int, error) {
	if jsonOut {
		m := map[string]any{"message": msg, "next": next}
		if id != "" {
			m["id"] = id
		}
		a.printJSON(m)
	} else {
		fmt.Fprintln(a.Out, msg)
	}
	return 0, nil
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
