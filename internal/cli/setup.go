package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/agent"
	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/term"
)

// errStopped is a person ending a question with Ctrl-C or Ctrl-D, or the terminal going away.
var errStopped = errors.New("Stopped. Run `hexaship setup` again to go on.")

func init() {
	register("setup", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		build := fs.Bool("build-image", false, "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) {
			a.buildImage = *build
			return a.setup(ctx, jsonOut)
		}
	}})
}

// setup walks a person through what install.sh cannot do for them. A step already done is skipped and it keeps no state of its
// own, so running it again is how to go on after anything stops it.
func (a *App) setup(ctx context.Context, jsonOut bool) (int, error) {
	code, err := a.setupSteps(ctx, jsonOut)
	if err != nil {
		err = a.stopLayout(a.stopped(ctx, err))
	}
	return code, err
}

// stopped is the error setup gives: Ctrl-C says how to carry on, anything else is itself.
func (a *App) stopped(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		// Ctrl-C: what failed failed because of it, so its words ("context canceled", or advice to read what podman said)
		// would mislead. Nothing is undone, and setup skips what is done, so running it again carries on.
		if a.inRefresh { // at gh's question or its device code: gh saves the new sign-in only once it is complete
			return errors.New("Stopped. Nothing was changed: gh's sign-in is as it was, and no image was downloaded. " +
				"To carry on, run: hexaship setup")
		}
		return errors.New("Stopped. To carry on, run: hexaship setup")
	}
	return err
}

func (a *App) setupSteps(ctx context.Context, jsonOut bool) (int, error) {
	switch {
	case a.agentInside():
		return 1, errors.New("Setting up is for a person. This command is running inside a Hexaship agent, so it was refused.")
	case jsonOut || !a.atTerminal():
		return 2, usageError("`hexaship setup` asks you questions, so run it in a terminal: hexaship setup")
	case len(a.pos) > 0:
		return 2, usageError("Run it as: hexaship setup")
	}
	a.startLayout(time.Now())
	pathAdd := ""
	for _, kv := range a.Env {
		if dir, ok := strings.CutPrefix(kv, "HEXASHIP_PATH_ADD="); ok && dir != "" { // install.sh: this shell cannot find hexaship
			pathAdd = dir
		}
	}
	defer func() { // said here only when setup stops early: a finished one has it among the next commands
		if pathAdd != "" {
			fmt.Fprintf(a.Out, "\nIf your shell does not find `hexaship`, run: export PATH=\"%s:$PATH\"\n", pathAdd)
		}
	}()
	if err := a.setupAgent(ctx); err != nil {
		return 1, err
	}
	start := a.Cwd
	if err := a.setupRepo(ctx); err != nil {
		return 1, err
	}
	a.inSetup = true // setup says what to do next, once, at the end
	installURL, err := a.setupLogin(ctx)
	if err != nil {
		return 1, err
	}
	// The check comes before the profile: proposing .hexaship.json runs an agent, which needs the image.
	if err := a.setupCheck(ctx); err != nil {
		return 1, err
	}
	checks, checksErr := a.repoChecks(ctx)
	_, statErr := os.Stat(filepath.Join(a.Cwd, ".hexaship.json")) // only counts once main has one
	switch {
	case checksErr == nil && checks.Local != "":
		a.step("Check settings")
		a.localProfile = true
		saved, err := a.saveLocal(ctx, checks, nil, false) // writes nothing: it says what about a file in the folder
		if err != nil {
			return 1, err
		}
		a.blank()
		a.row(passed, "Check settings", savedLine(checks.base, true))
		a.say("  File: "+checks.Local, "File: "+checks.Local)
		for _, n := range saved.notes {
			a.marked(amber, n)
		}
	case statErr == nil && checksErr == nil && (checks.remote == "" || checks.onBase()):
		a.step("Check settings")
		a.blank()
		a.row(passed, "Check settings", ".hexaship.json is already there")
	default:
		a.step("Check settings")
		a.say("\nProfile: an agent reads your committed files and proposes .hexaship.json. This takes a while.",
			"An agent reads your committed files and proposes .hexaship.json. This takes a while.")
		if code, err := a.init(ctx, false, "", "", "", false); err != nil || code != 0 {
			return code, err
		}
	}
	a.setupNext(ctx, start, installURL, pathAdd)
	pathAdd = ""
	return 0, nil
}

// setupAgent is the first step: which agent runs the jobs, then its sign-in. With both claude and codex installed the person
// chooses; with one, it is used; with none there is nothing to sign in to here. The choice is saved only once its sign-ins
// are done, so config.json never holds one that does not work.
func (a *App) setupAgent(ctx context.Context) error {
	a.step("Coding agent sign-in")
	_, cerr := agent.Find("claude")
	_, xerr := agent.Find("codex")
	hasClaude, hasCodex := cerr == nil, xerr == nil
	if !hasClaude && !hasCodex {
		a.row(passed, "Claude sign-in", "not needed, `claude` is not installed")
		return nil
	}
	roles, ask := core.DefaultRoles(), hasClaude && hasCodex
	switch {
	case ask:
		var err error
		if roles, err = a.askRoles(ctx); err != nil {
			return err
		}
	case hasCodex:
		roles = codexAlone
	}
	if roles.Uses("claude") {
		if err := a.setupToken(ctx); err != nil {
			return err
		}
	}
	if roles.Uses("codex") {
		if err := a.setupCodex(ctx, hasClaude); err != nil {
			return err
		}
	}
	if !ask { // nothing was chosen: what is installed runs the jobs, on the roles saved before or the defaults
		if r, _ := core.ReadSettings().RolesFrom(); hasClaude && r.Uses("claude") {
			a.row(passed, "Agents", rolesLine(r))
		}
		return nil
	}
	if err := core.SaveRoles(roles); err != nil {
		return fmt.Errorf("Your choice of agent was not saved: %v.", err)
	}
	a.row(passed, "Agents", rolesLine(roles))
	return nil
}

// The choices setup offers when Claude and Codex are both installed.
var (
	codexAlone  = core.Roles{Planner: core.Role{Tool: "codex"}, Builder: core.Role{Tool: "codex"}, Reviewer: core.Role{Tool: "none"}}
	codexReview = core.Roles{Planner: core.Role{Tool: "claude", Model: core.DefaultSonnet}, Builder: core.Role{Tool: "claude", Model: core.DefaultSonnet},
		Reviewer: core.Role{Tool: "codex"}}
)

// askRoles asks who runs the jobs when Claude and Codex are both installed. Enter keeps what runs today: the choice saved
// before, else what a job gets when nobody chose, the models set in settings included, with Codex as the reviewer only when
// it is signed in (without that it runs nothing). The older words claude, codex and both still work.
func (a *App) askRoles(ctx context.Context) (core.Roles, error) {
	presets := []core.Roles{core.DefaultRoles(), codexReview, codexAlone}
	opts := []option{
		{"claude", "Claude: builds on Sonnet 5.5 and reviews on Opus 5.5, signed in with a token made for Hexaship (recommended)"},
		{"both", "Claude builds on Sonnet 5.5 and Codex reviews: a second tool checks the work"},
		{"codex", "Codex builds and checks its own work, signed in with your ChatGPT account"},
		{"choose", "Choose the tool and model for each role yourself"},
	}
	cur, saved := core.ReadSettings().RolesFrom()
	if !saved {
		have := []string{"claude"}
		if agent.CodexSignedIn() == nil {
			have = append(have, "codex")
		}
		cur, _ = core.ReadSettings().RolesFor(have)
	}
	def := -1
	for i, p := range presets {
		if p.Equal(cur) || p.Equal(stripSouls(cur)) {
			def = i
		}
	}
	if def < 0 { // a choice of their own, or their own models: Enter keeps it
		presets = append([]core.Roles{cur}, presets...)
		opts = append([]option{{"keep", "Keep: " + rolesLine(cur)}}, opts...)
		def = 0
	}
	a.say("Coding agent: Claude and Codex are both installed. Who runs your jobs?", "Claude and Codex are both installed. Who runs your jobs?")
	i, err := a.pick(ctx, "Who runs your jobs?", opts, def)
	if err != nil {
		return core.Roles{}, errors.New("No agent chosen. Run `hexaship setup` again.")
	}
	if i < len(presets) {
		p := presets[i]
		if saved, ok := core.ReadSettings().RolesFrom(); ok { // a preset sets tools and models; the instructions chosen stay
			p.Planner.Soul, p.Builder.Soul = saved.Planner.Soul, saved.Builder.Soul
			if p.Reviewer.Tool != "none" {
				p.Reviewer.Soul = saved.Reviewer.Soul
			}
		}
		return p, nil
	}
	return a.chooseRoles(ctx, cur)
}

// stripSouls is the roles with no instructions of their own: a preset with any instructions kept is still that preset.
func stripSouls(r core.Roles) core.Roles {
	r.Planner.Soul, r.Builder.Soul, r.Reviewer.Soul = nil, nil, nil
	return r
}

// setupCodex checks that codex is signed in with a ChatGPT account. Hexaship never signs it in: that is codex's own command,
// run by the person. Nothing here reads a token out.
func (a *App) setupCodex(ctx context.Context, alsoClaude bool) error {
	err := agent.CodexSignedIn()
	if err == nil {
		a.row(passed, "Codex sign-in", "signed in with your ChatGPT account")
		return nil
	}
	what := "Codex is not signed in, so it cannot run jobs."
	if errors.Is(err, agent.ErrCodexAPIKey) {
		what = "Codex is signed in with an API key, which Hexaship does not use."
	}
	alt := "Or install Claude Code, then run:  hexaship setup"
	if alsoClaude {
		alt = "Or run `hexaship setup` again and choose claude."
	}
	a.logLine("codex sign-in: %v", err)
	return a.fail(ctx, fmt.Errorf("%s Run `codex login` in your terminal and sign in with your ChatGPT account, then run `hexaship setup` again.", what), problem{
		What: what,
		Fix:  []string{"Fix, about 1 min:  run this in your terminal and sign in with your ChatGPT account:  codex login", "Then run:  hexaship setup"},
		Alt:  []string{alt},
	})
}

// installedTools is the agents found on this computer, claude first.
func installedTools() []string {
	var found []string
	for _, tool := range []string{"claude", "codex"} {
		if _, err := agent.Find(tool); err == nil {
			found = append(found, tool)
		}
	}
	return found
}

// leftOut says setup saved a choice that does not include tool, so it has no sign-in to miss.
func leftOut(tool string) bool {
	r, saved := core.ReadSettings().RolesFrom()
	return saved && r.Reviewer.Tool != "" && !r.Uses(tool)
}

// jobTools is which of found run jobs: all of them unless a choice was saved that names one that is there.
func jobTools(found []string) []string {
	r, saved := core.ReadSettings().RolesFrom()
	if !saved || r.Reviewer.Tool == "" { // no choice, or an older one that left the reviewer to whatever is there
		return found
	}
	var want []string
	for _, t := range []string{"claude", "codex"} {
		if r.Uses(t) {
			want = append(want, t)
		}
	}
	var out []string
	for _, t := range found {
		if slices.Contains(want, t) {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return found
	}
	return out
}

// setupToken saves the claude token, read from claude itself or, failing that, typed with the terminal's echo off. Nothing here prints it or any part of it.
func (a *App) setupToken(ctx context.Context) error {
	claude, err := agent.Find("claude")
	if err != nil {
		return err
	}
	if a.ClaudeToken == nil || a.SaveToken == nil {
		return errors.New("Saving a claude token is not available in this build.")
	}
	if _, err := a.ClaudeToken(); err == nil {
		a.row(passed, "Claude sign-in", "already saved")
		return nil
	}
	a.say("Claude sign-in: agents run Claude with a token made for this. `claude setup-token` opens now; sign in, and Hexaship saves the token it makes.",
		"Agents run Claude with a token made for this. `claude setup-token` opens now; sign in, and Hexaship saves the token it makes.")
	a.marked(amber, claudeReadable)
	a.say("  It lasts a year. To revoke it: claude.ai, Settings, Claude Code; deleting the file does not revoke it.",
		"It lasts a year. To revoke it: claude.ai, Settings, Claude Code; deleting the file does not revoke it.")
	a.toldClaude = true
	token, err := "", errCannotCapture
	if f, ok := a.In.(*os.File); ok && isTerminal(f) {
		flushInput(f)
		token, err = captureToken(ctx, claude, f, a.screenOut())
		fmt.Fprintln(a.Out)
	}
	switch {
	case err == nil:
		return a.keepToken(token)
	case errors.Is(err, errNoToken):
		a.marked(amber, "Hexaship could not read a token from claude: if it showed you one, paste it.")
	case errors.Is(err, errCannotCapture), errors.Is(err, errHidden):
		why := "Hexaship cannot read the token for you in this terminal"
		if errors.Is(err, errHidden) {
			why = "Hexaship hid the token but could not read all of it, so `claude setup-token` opens once more"
		}
		a.marked(amber, why+": copy the token it prints.")
		c := exec.Command(claude, "setup-token") // no ctx: Ctrl-C reaches it by itself, and killing it could leave the terminal raw
		a.attach(c)
		if err := c.Run(); err != nil {
			return a.fail(ctx, errClaudeFailed, problem{
				What: "Claude's sign-in did not finish, so no token was saved.",
				Fix:  []string{"Fix:  run it again:  hexaship setup"},
				Alt:  []string{"Or make the token yourself:  claude setup-token, then  hexaship init --claude-token-file <file>"},
			})
		}
	default:
		return err
	}
	for range 3 {
		pasted, err := a.askSecret(ctx, "Paste the token here and press Enter (it will not show): ")
		if err != nil {
			return err
		}
		// A long token can break over lines when copied, and some terminals wrap a paste in markers.
		token := strings.Join(strings.Fields(pasteMarkers.Replace(pasted)), "")
		if !agent.WholeSetupToken(token) {
			a.marked(amber, "That is not a whole token. It starts with sk-ant-oat: copy all of it. "+
				"Or press Ctrl-C and save it with `hexaship init --claude-token-file -`.")
			continue
		}
		return a.keepToken(token)
	}
	return a.fail(ctx, errors.New("No token was saved. Run `hexaship setup` again, or use `hexaship init --claude-token-file -`."), problem{
		What: "No Claude token was saved: what was pasted was not a whole token.",
		Fix:  []string{"Fix:  run `claude setup-token`, copy all of the token, then run:  hexaship setup"},
		Alt:  []string{"Or save it from a file:  hexaship init --claude-token-file <file>"},
	})
}

func (a *App) keepToken(token string) error {
	path, err := a.SaveToken(strings.NewReader(token))
	if err != nil {
		return fmt.Errorf("The token was not saved: %v.", err)
	}
	a.row(passed, "Claude sign-in", "saved in "+path+", readable by you alone")
	return nil
}

// pasteMarkers removes what a terminal in bracketed paste mode puts around pasted text.
var pasteMarkers = strings.NewReplacer("\x1b[200~", "", "\x1b[201~", "")

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)

// setupRepo moves a.Cwd to the top of a checkout whose origin is on github.com: this one, or one the person names.
func (a *App) setupRepo(ctx context.Context) error {
	a.step("Repository")
	if top, repo, ok := originOf(ctx, a.Cwd); ok {
		// No default: an Enter pressed late, after pasting the token, must not choose the repo.
		for answer := ""; answer != "n" && answer != "no"; {
			line, err := a.ask(ctx, fmt.Sprintf("Work on %s in %s? [y/n] ", repo, top))
			if err != nil {
				return err
			}
			if answer = strings.ToLower(line); answer == "y" || answer == "yes" {
				a.Cwd = top
				core.SaveLastRepo(top)
				a.row(passed, "Repository", repo+", in "+top)
				return nil
			}
		}
	}
	a.say("Repository: which one should Hexaship work on?", "Which one should Hexaship work on?")
	found := a.detectRepos(ctx)
	question := "Folder of your checkout, or owner/name to clone into ~/code: "
	if len(found) > 0 {
		for i, d := range found {
			a.say(fmt.Sprintf("  %d  %s  %s", i+1, d.repo, d.top), fmt.Sprintf("%d  %s  %s", i+1, d.repo, d.top))
		}
		question = "Number from the list, a folder, owner/name, or a repo name: "
	}
	for range 3 {
		answer, err := a.ask(ctx, question)
		if err != nil {
			return err
		}
		answer = strings.TrimSpace(answer)
		var top, repo string
		if n, convErr := strconv.Atoi(answer); convErr == nil && len(found) > 0 {
			if n < 1 || n > len(found) {
				a.marked(amber, fmt.Sprintf("Type a number from 1 to %d, or a folder, owner/name or repo name.", len(found)))
				continue
			}
			top, repo = found[n-1].top, found[n-1].repo
		} else if top, repo, err = a.checkout(ctx, answer); err != nil {
			if errors.Is(err, errStopped) || errors.Is(err, io.EOF) {
				return err
			}
			var shown *shownError
			if !errors.As(err, &shown) { // else it is on the screen already, with its fix
				a.marked(amber, err.Error())
			}
			continue
		}
		a.Cwd = top
		core.SaveLastRepo(top)
		a.row(passed, "Repository", repo+", in "+top)
		return nil
	}
	return errors.New("No repo chosen. Run `hexaship setup` again inside your checkout.")
}

// checkout turns an answer, a folder or owner/name, into a checkout, cloning it when needed.
func (a *App) checkout(ctx context.Context, answer string) (top, repo string, err error) {
	if answer == "" {
		return "", "", errors.New("Type a folder or owner/name.")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	path := answer
	if path == "~" || strings.HasPrefix(path, "~/") {
		path = home + path[1:]
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(a.Cwd, path)
	}
	// A bare name is looked up as a repo first: originOf on a folder inside the current checkout would climb back up to it.
	if shortName.MatchString(answer) && answer != "." && answer != ".." {
		return a.shortCheckout(ctx, home, answer)
	}
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		if top, repo, ok := originOf(ctx, path); ok {
			return top, repo, nil
		}
		return "", "", fmt.Errorf("%s is not a git checkout whose origin is on github.com.", path)
	}
	_, name, _ := strings.Cut(answer, "/")
	if !repoName.MatchString(answer) || name == "." || name == ".." {
		return "", "", fmt.Errorf("There is no folder %s, and it is not owner/name.", answer)
	}
	dir := filepath.Join(home, "code", name)
	if _, err := os.Stat(dir); err == nil {
		if top, repo, ok := originOf(ctx, dir); ok && strings.EqualFold(repo, answer) {
			return top, repo, nil
		}
		return "", "", fmt.Errorf("%s already exists and is not a checkout of %s. Give the folder of your checkout.", dir, answer)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", "", err
	}
	c := exec.CommandContext(ctx, "gh", "repo", "clone", answer, dir)
	var w *term.Work
	var last *lastLine
	if a.ui != nil { // gh's and git's lines go to the log; the screen has one moving line
		w = a.ui.Begin("Cloning " + answer)
		if f, ok := a.In.(*os.File); ok {
			c.Stdin = f
		}
		w.Pause() // an ssh or git prompt for a passphrase or a host key needs the screen
		var log io.Writer = io.Discard
		if a.uiLog != nil {
			log = &scrubbed{a.uiLog.Only()}
		}
		last = &lastLine{}
		log = io.MultiWriter(log, last)
		c.Stdout, c.Stderr = log, log
	} else {
		a.attach(c)
	}
	err = c.Run()
	if w != nil {
		w.Resume()
	}
	if err != nil {
		plain := fmt.Errorf("Could not clone %s. Check the name and your access.", answer)
		if w != nil {
			w.Cancel()
			a.problemLines(problem{
				What: "Can't clone " + answer + ": " + last.or(err) + ".",
				Fix:  []string{"Fix:  check the name, and which account gh is signed in as:  gh auth status"},
				Alt:  []string{"Or give the folder of a checkout you already have."},
			})
			return "", "", &shownError{plain}
		}
		return "", "", plain
	} else if w != nil {
		w.Done(term.Pass, "Cloned "+answer, "")
	}
	if top, repo, ok := originOf(ctx, dir); ok {
		return top, repo, nil
	}
	return "", "", fmt.Errorf("%s was cloned but its origin is not on github.com.", dir)
}

// originOf is the top of the checkout dir is in and the GitHub repo of its origin.
func originOf(ctx context.Context, dir string) (top, repo string, ok bool) {
	top, err := gitOutput(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", false
	}
	url, err := gitOutput(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return "", "", false
	}
	repo, ok = github.ParseRemote(url)
	return top, repo, ok
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	b, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(b)), err
}

// setupLogin asks who Hexaship writes to GitHub as, unless that is already chosen; either way the login is tried on this repo.
func (a *App) setupLogin(ctx context.Context) (installURL string, err error) {
	a.step("GitHub login")
	if a.GitHubLogin == nil {
		return "", errors.New("Choosing a GitHub login is not available in this build.")
	}
	login, err := a.GitHubLogin()
	if err != nil {
		return "", err
	}
	if login != "" {
		a.row(passed, "GitHub login", "already chosen ("+login+")")
		if a.UseGitHub == nil {
			return "", nil
		}
		if installURL, err = a.UseGitHub(ctx, login); err != nil {
			plain := fmt.Errorf("Your GitHub login (%s) does not work for this repo: %v. Fix that, or choose again with "+
				"`hexaship init --github own` or `--github app`, then run `hexaship setup`.", login, err)
			a.logLine("GitHub login failed: %v", err)
			return "", a.fail(ctx, plain, problem{
				What: "Your GitHub login (" + login + ") does not work for this repo: " + firstSentence(err.Error()) + ".",
				Fix:  []string{"Fix:  check the network and that " + login + " can push to the repo (gh auth status), then run:  hexaship setup"},
				Alt:  []string{"Or use another login:  hexaship init --github app"},
			})
		}
		if installURL != "" {
			a.marked(amber, "Install the App on this repo: "+installURL)
		}
		return installURL, nil
	}
	a.say("GitHub login: Hexaship pushes branches and opens pull requests. Who as?", "Hexaship pushes branches and opens pull requests. Who as?")
	own := "own  your gh login. Pull requests are by you; your yes merges only if the repo needs no review or someone else approved."
	app := "app  a GitHub App of your own, made once in a browser here. Pull requests are by the App, so your yes counts as the review."
	a.say("  "+own, own)
	a.say("  "+app, app)
	for range 3 {
		answer, err := a.ask(ctx, "Type own or app: ")
		if err != nil {
			return "", err
		}
		if answer = strings.ToLower(answer); answer != "own" && answer != "app" {
			continue
		}
		installURL, err = a.chooseGitHub(ctx, answer, false)
		if err == nil && installURL != "" {
			a.marked(amber, "Install the App on this repo: "+installURL)
		}
		return installURL, err
	}
	return "", errors.New("No GitHub login chosen. Run `hexaship setup` again.")
}

// setupCheck is `doctor --install`, without the install when the image is there and not an older one. The
// checks are run again only after an install.
func (a *App) setupCheck(ctx context.Context) error {
	a.step("The box")
	tools, hub := a.look(ctx)
	built := slices.ContainsFunc(tools, func(t Tool) bool { return t.Name == containersCheck && t.OK })
	built = built && (a.OldImage == nil || !a.OldImage(ctx))
	if built {
		a.say("\nCheck: the container image is already built.", "The box is already built.")
	} else {
		then := "If it cannot be downloaded, you are asked before it is built here (about 15 minutes)."
		if a.buildImage {
			then = "If it cannot be downloaded it is built here, which takes about 15 minutes."
		}
		a.say("\nCheck: getting the container image. "+then, "Getting the box. "+then)
		if a.Install != nil {
			if err := a.install(ctx, false); err != nil {
				var no *box.NotBuilt
				var failed *box.BuildFailed
				switch {
				case errors.As(err, &failed):
					plain := fmt.Errorf("The image was not built: %v\nIt needs the internet. Once that works, run `hexaship setup` again.", failed)
					return a.failImage(ctx, plain, err)
				case !errors.As(err, &no):
					plain := fmt.Errorf("The image was not built: %v. Read what podman said above (it needs the internet), then run `hexaship setup` again.", err)
					return a.failImage(ctx, plain, err)
				case !no.Kept:
					return a.failImage(ctx, notBuilt(no, "hexaship setup", "hexaship setup --build-image"), err)
				}
				a.marked(amber, keptImage(no, "hexaship setup", "hexaship setup --build-image"))
			}
		}
	}
	// An image just built and one that was there both need preparing for this user.
	if err := a.prepare(ctx); err != nil {
		var shown *shownError
		if errors.As(err, &shown) {
			return err
		}
		return fmt.Errorf("%w. Run `hexaship setup` again.", err)
	}
	if !built {
		tools, hub = a.look(ctx)
	}
	if a.sayDoctor(ctx, false, false, tools, hub, inUse{}) != 0 { // the settings are setup's next step
		return errors.New("Fix what is above, then run `hexaship setup` again.")
	}
	return nil
}

// failImage is the error for an image that could not be got: the plain words as before, or in the layout what happened,
// one fix and one alternative. The log gets what podman said.
func (a *App) failImage(ctx context.Context, plain, cause error) error {
	if a.uiLog != nil {
		fmt.Fprintf(&scrubbed{a.uiLog.Only()}, "image failed: %v\n", cause)
	}
	p, _ := a.imageProblem(cause)
	return a.fail(ctx, plain, p)
}

// setupNext ends setup with the commands to run next, in order, and nothing after them.
func (a *App) setupNext(ctx context.Context, start, installURL, pathAdd string) {
	defer a.finishLayout()
	if a.ui != nil {
		a.ui.Rule()
	} else {
		fmt.Fprintln(a.Out)
	}
	if installURL != "" {
		a.marked(amber, "Install the App on this repo: "+installURL)
	}
	var steps []string
	if pathAdd != "" {
		steps = append(steps, fmt.Sprintf("export PATH=\"%s:$PATH\"", pathAdd))
	}
	if a.Cwd != start {
		steps = append(steps, fmt.Sprintf("cd \"%s\"", a.Cwd))
	}
	if changed, err := gitOutput(ctx, a.Cwd, "status", "--porcelain", "--", ".hexaship.json"); err == nil && changed != "" && !a.localProfile {
		if name, _ := gitOutput(ctx, a.Cwd, "config", "user.name"); name == "" {
			steps = append(steps, `git config --global user.name "Your Name"`, `git config --global user.email "you@example.com"`)
		}
		steps = append(steps, commitProfile+"    (on your main branch)")
	}
	steps = append(steps, firstBuild)
	// The App must be on this repo before a job can push: that comes first, and the person is not told Ready until it is.
	blocked := installURL != "" || a.setupStep != ""
	switch {
	case installURL != "":
		steps = append([]string{"install the Hexaship App on this repo (the link is above)"}, steps...)
	case a.setupStep != "":
		steps = append([]string{a.setupStep}, steps...)
	}
	if a.ui != nil && !blocked {
		a.readyScreen(ctx, steps[:len(steps)-1])
		a.finishLayout() // the log is named before anything that waits
		a.offerDashboard(ctx)
		return
	}
	if len(steps) == 1 {
		a.sayNext(true, steps[0])
		return
	}
	a.nextLine(leadWord(!blocked) + " Next:")
	for _, s := range steps {
		a.nextLine("  " + s)
	}
}

// screenOut is the terminal as it is, for what a program draws.
func (a *App) screenOut() io.Writer {
	if a.Screen != nil {
		return a.Screen
	}
	return a.Out
}

// attach hands the terminal itself to a program that draws on it or asks its own questions.
func (a *App) attach(c *exec.Cmd) {
	out := a.screenOut()
	if f, ok := a.In.(*os.File); ok {
		c.Stdin = f
	}
	c.Stdout, c.Stderr = out, out
}

// ask prints a question and reads one line, a byte at a time so nothing meant for the next question is taken. What was typed
// on a terminal before the question was up is dropped. Ctrl-C ends the wait: the program's context catches it, so the read
// alone would not.
func (a *App) ask(ctx context.Context, question string) (string, error) {
	if f, ok := a.In.(*os.File); ok {
		flushInput(f)
	}
	fmt.Fprint(a.Err, question)
	type answer struct {
		line string
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		var line []byte
		one := make([]byte, 1)
		for {
			n, err := a.In.Read(one)
			if n > 0 && one[0] == '\n' {
				done <- answer{line: string(line)}
				return
			}
			if n > 0 && len(line) < 4096 {
				line = append(line, one[0])
			}
			if err != nil {
				if errors.Is(err, io.EOF) && len(line) > 0 {
					err = nil
				}
				done <- answer{string(line), err}
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return "", errStopped
	case got := <-done:
		if got.err != nil {
			return "", errStopped
		}
		// A terminal left in bracketed paste mode (claude setup-token can leave it on) wraps a pasted answer in markers.
		return strings.TrimSpace(pasteMarkers.Replace(got.line)), nil
	}
}

// askSecret is ask for something that must not be shown. From a terminal it takes every line of a paste; a terminal that
// cannot be made quiet is not read at all.
func (a *App) askSecret(ctx context.Context, question string) (string, error) {
	f, ok := a.In.(*os.File)
	if !ok {
		return a.ask(ctx, question)
	}
	restore, err := hideInput(f)
	if err != nil {
		return "", errors.New("Could not hide typing on this terminal. Save the token with `hexaship init --claude-token-file <file>` instead.")
	}
	defer func() {
		restore()
		fmt.Fprintln(a.Err) // the Enter that was not shown
	}()
	fmt.Fprint(a.Err, question)
	return readHidden(ctx, f)
}
