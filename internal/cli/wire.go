package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/agent"
	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/gate"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/models"
	"github.com/hexaship/hexaship/internal/plan"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/repocheck"
	"github.com/hexaship/hexaship/internal/risk"
	"github.com/hexaship/hexaship/internal/scrub"
	"github.com/hexaship/hexaship/internal/store"
	"github.com/hexaship/hexaship/internal/work"
)

// "Approve for me" merges nothing unless the GitHub client can read reviews and review rules (package engine).
var _ interface {
	AllReviews(ctx context.Context, remote string, n int) ([]core.Review, error)
	ReviewRequired(ctx context.Context, remote, branch string) (required, known bool)
	CanWrite(ctx context.Context, remote, login string) (bool, error)
} = (*github.Client)(nil)

// Wire builds the real App. It is the only place that knows the concrete packages.
func Wire() (*App, error) {
	cwd, _ := os.Getwd()
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	agents, gh := agent.New(), github.New()
	models.Wire(agent.ClaudeToken, models.CodexInBox)
	a := &App{Out: plainWriter{os.Stdout}, Err: plainWriter{os.Stderr}, In: os.Stdin, Env: os.Environ(), Cwd: cwd, Version: buildVersion(),
		TTY: isTerminal(os.Stdin), OutTTY: isTerminal(os.Stdout), ErrTTY: isTerminal(os.Stderr), Spawn: DefaultSpawn,
		RunCheck: check.Run, Install: box.InstallImage, OldImage: box.OldImage, Prepare: box.Prepare, Results: results, RepoTests: repocheck.InBox(self),
		RepoDrive:      repocheck.DriveInBox(self),
		Scorecard:      &repocheck.Scorecard{},
		MachineStopped: box.MachineStopped, StartMachine: box.StartMachine,
		Doctor:      func() []Tool { return doctor(checks(agents)) },
		ImportApp:   func(_ context.Context, file string) error { return gh.ImportApp(file) },
		OpenBrowser: openBrowser(),
		Screen:      os.Stdout,
		GitHubLogin: github.LoginChoice,
		GitHubApp:   func() (string, bool) { return gh.AppName(), gh.HasApp() },
		ClaudeToken: func() (string, error) {
			_, err := agent.ClaudeToken()
			return agent.ClaudeTokenPath(), err
		},
		SaveToken: func(in io.Reader) (string, error) { return agent.ClaudeTokenPath(), agent.SaveClaudeToken(in) },
		Models:    models.For,
	}
	// a.Cwd, not cwd: setup moves to the checkout the person names.
	a.SetupApp = func(ctx context.Context, open func(string)) error {
		if gh.HasApp() {
			return nil
		}
		remote, _ := github.Origin(ctx, a.Cwd) // empty outside a GitHub checkout: the App is made on the person's account
		owner, _, _ := strings.Cut(remote, "/")
		_, err := gh.Setup(ctx, owner, func(line string) { fmt.Fprintln(a.Err, line) }, open)
		return err
	}
	a.UseGitHub = func(ctx context.Context, login string) (string, error) { return useGitHub(ctx, gh, a.Cwd, login) }
	a.GitHubStatus = bounded(func(ctx context.Context) RepoState {
		remote, _, err := gh.Remote(ctx, a.Cwd)
		if err != nil {
			login, lerr := github.LoginChoice()
			if lerr != nil {
				return RepoState{Message: lerr.Error()}
			}
			used := map[string]string{github.LoginApp: "the chosen login is the Hexaship App", github.LoginOwn: "the chosen login is your own",
				"": "no login is chosen yet (`hexaship init --github own` or `--github app`)"}[login]
			return RepoState{Message: used + "; this folder is not a GitHub repo Hexaship can reach.", Unreachable: true,
				Next: "run `hexaship doctor` inside your repo's checkout"}
		}
		s, err := gh.Status(ctx, remote)
		if err != nil {
			return RepoState{Message: github.PlainError(err.Error())}
		}
		return RepoState{Message: s.Message, Ready: s.Ready, Next: repoNext(s, remote)}
	})
	if len(os.Args) > 1 {
		switch os.Args[1] { // these run without the database, some of them inside a check
		case "run-check", "version", "--version", "help", "--help", "-h":
			return a, nil
		}
	}
	if err := os.MkdirAll(core.Home(), 0o700); err != nil {
		return nil, err
	}
	_, _ = agent.SavedClaudeToken() // so that logs and show can cut it out by its exact value
	db, err := store.Open(filepath.Join(core.Home(), "hexaship.db"))
	if err != nil {
		return nil, fmt.Errorf("Could not open Hexaship's database in %s: %w", core.Home(), err)
	}
	if len(os.Args) > 1 && os.Args[1] == "run-job" {
		if err := agent.Startup(context.Background()); err != nil {
			fmt.Fprintln(a.Err, "Cleaning up after earlier runs did not fully work:", scrub.String(err.Error()))
		}
	}
	gh.Halted = db.Halted // the stop switch, asked right before GitHub approves or merges
	a.Eng = &engine.Engine{Untested: risk.UntestedBy, Reserved: risk.Reserved, Marked: risk.Marked, Store: db, Agents: agents, Planner: plan.New(agents), Work: workspace{}, Check: checker{},
		Gate: gate.New(agents, gh), GitHub: gh, Self: self, ChecksFresh: 20 * time.Second}
	return a, nil
}

// useGitHub saves the chosen login. The person's own is checked against this repo first; for the App it returns where to
// install it.
func useGitHub(ctx context.Context, gh *github.Client, cwd, login string) (string, error) {
	remote, _, rerr := gh.Remote(ctx, cwd)
	if login == github.LoginOwn {
		if rerr != nil {
			return "", rerr
		}
		if err := gh.CheckOwn(ctx, remote); err != nil {
			return "", err
		}
		return "", github.SaveLoginChoice(login)
	}
	if rerr == nil { // an App of another account gets no install link: it could never work
		if why := gh.Foreign(ctx, remote); why != "" {
			return "", errors.New(strings.TrimSuffix(why, "."))
		}
	}
	if err := github.SaveLoginChoice(login); err != nil {
		return "", err
	}
	s, err := gh.Status(ctx, remote)
	if rerr != nil || err != nil {
		return gh.InstallURL(), nil // the choice is saved; only the check of this repo could not be made
	}
	return installLink(s), nil
}

// installLink is where to install the App on the repo, and nothing once it is installed there.
func installLink(s github.Status) string {
	if s.Installed {
		return ""
	}
	return s.InstallURL
}

// openBrowser is how to open a link on this computer, or nil when there is no way.
func openBrowser() func(string) error {
	for _, name := range []string{"xdg-open", "open"} {
		if p, err := exec.LookPath(name); err == nil {
			return func(url string) error {
				c := exec.Command(p, url)
				if err := c.Start(); err != nil {
					return err
				}
				go c.Wait()
				return nil
			}
		}
	}
	return nil
}

// results reads what the last check run really did to version head, one line each.
func results(id, head string) (lines []string, shots string) {
	dir := filepath.Join(core.Home(), "checks", id)
	r, err := check.ReadResult(dir)
	if err != nil {
		return nil, ""
	}
	if head == "" || r.Head != head {
		return []string{"NOT TESTED  this version: the last check results are for another one"}, ""
	}
	word := map[string]string{"passed": "PASS", "failed": "FAIL", "not_tested": "NOT TESTED"}
	for _, p := range [][2]string{{"build", r.Build}, {"the repo's own tests", r.Tests}} {
		if w := word[p[1]]; w != "" {
			lines = append(lines, w+"  "+p[0])
		}
	}
	for _, m := range r.Migrations {
		l := word[m.Status] + "  " + m.Name
		if m.Reason != "" {
			l += ": " + m.Reason
		}
		lines = append(lines, l)
	}
	for _, s := range r.Scenarios {
		l := word[s.Status] + "  " + s.Name
		if s.Reason != "" {
			l += ": " + s.Reason
		}
		lines = append(lines, l)
	}
	if shots = filepath.Join(dir, "shots"); !exists(shots) {
		shots = ""
	}
	return lines, shots
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// workspace and checker adapt the plain functions of work and check to the engine's small interfaces.
type workspace struct{}

func (workspace) Changes(ctx context.Context, dir, base, head string, want func(string) bool) ([]receipt.Change, error) {
	return work.Changes(ctx, dir, base, head, want)
}
func (workspace) Create(ctx context.Context, repoDir, remote, base, branch, dir string) (string, error) {
	return work.Create(ctx, repoDir, remote, base, branch, dir)
}
func (workspace) ChangedIn(ctx context.Context, dir, baseSHA, head string) ([]string, error) {
	return work.ChangedIn(ctx, dir, baseSHA, head)
}

func (workspace) Changed(ctx context.Context, dir, baseSHA string) ([]string, error) {
	return work.Changed(ctx, dir, baseSHA)
}
func (workspace) CommitAll(ctx context.Context, dir, msg string) (string, error) {
	return work.CommitAll(ctx, dir, msg)
}
func (workspace) Head(ctx context.Context, dir string) (string, error) { return work.Head(ctx, dir) }
func (workspace) ReadBase(ctx context.Context, repoDir, base, path string) ([]byte, error) {
	return work.ReadBase(ctx, repoDir, base, path)
}
func (workspace) Remove(ctx context.Context, repoDir, dir string) error {
	agent.Forget(ctx, dir) // the job's sessions and cache volume go with its folder
	return work.Remove(ctx, repoDir, dir)
}

func (workspace) Checkout(ctx context.Context, dir string) (string, error) {
	return work.Checkout(ctx, dir)
}
func (workspace) Import(ctx context.Context, dir, bareRepo, sha string) error {
	return work.Import(ctx, dir, bareRepo, sha)
}

func (workspace) Export(ctx context.Context, repoDir, base, dir string) (string, error) {
	return work.Export(ctx, repoDir, base, dir)
}

func (workspace) PutFile(ctx context.Context, dir, name string, data []byte, msg string) (string, error) {
	return work.PutFile(ctx, dir, name, data, msg)
}

func (workspace) ReadCommit(ctx context.Context, dir, commit, name string) ([]byte, error) {
	return work.ReadCommit(ctx, dir, commit, name)
}

type checker struct{}

func (checker) Prepare(dir string, p core.Profile, checks json.RawMessage, hexaship string, needs core.Needs) (string, error) {
	return check.Prepare(dir, p, checks, hexaship, needs)
}

// repoNext is what to do when GitHub's answer for this repo is not Ready: the command that makes the missing choice, or the
// App's install step. "" says nothing was worked out, and doctor sends the person back to the Repository line.
func repoNext(s github.Status, remote string) string {
	switch {
	case s.Ready:
		return ""
	case s.Login == "", s.Login == github.LoginApp && !s.HasApp: // the choice is still open: both ways are named
		return "hexaship init --github own (or --github app)"
	case s.Login == github.LoginApp && !s.Installed && s.InstallURL != "":
		return "install the Hexaship App on " + remote + " (" + s.InstallURL + "), then run `hexaship doctor`"
	}
	return ""
}
