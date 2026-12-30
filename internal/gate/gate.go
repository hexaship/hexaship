// Package gate is what stands between a built change and the person: it brings the change up to date with the main branch, has
// an agent review it, runs our checks on it, sends problems back to the builder, and pushes only a version that passed all of
// that.
//
// Where things live. Git runs only on the clean copy the host made (work.Checkout), which is never mounted into a box. Agents
// get plain files: the builder fixes in the job's working copy (where its session lives), solves a clash and reviews in
// exports that hold no git data. Whatever the gate adds is taken into the working copy at once (work.Import), so a retry always
// builds on the version the gate ended on.
package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hexaship/hexaship/internal/agent"
	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/prtext"
	"github.com/hexaship/hexaship/internal/receipt"
	"github.com/hexaship/hexaship/internal/work"
)

// tries is how often the builder gets the problems back before the person does.
const tries = 2

// Hub is what the gate needs from GitHub (package github).
type Hub interface {
	Login(ctx context.Context, remote string) (dir string, err error)
	// OpenPR returns the open pull request of branch, opening it first when there is none.
	OpenPR(ctx context.Context, remote, branch, base, title, body, asDir string) (number int, url string, err error)
	PR(ctx context.Context, remote string, n int) (core.PR, error)
}

// Gate implements core.Gate.
type Gate struct {
	agents core.Agents
	hub    Hub
	settle time.Duration // between looks for GitHub to show a push

	mu     sync.Mutex
	active map[string]*active // by job id
}

var _ core.Gate = (*Gate)(nil)

type active struct {
	cancel  context.CancelFunc
	stopped bool
	done    chan struct{}
}

func New(agents core.Agents, hub Hub) *Gate {
	return &Gate{agents: agents, hub: hub, settle: time.Second, active: map[string]*active{}}
}

// jobDir is a folder of the gate's own for one job, next to the job's working copy: "merge", "review" or "final".
func jobDir(id, kind string) string { return filepath.Join(core.Home(), "work", id+"."+kind) }

// Run implements core.Gate.
func (g *Gate) Run(ctx context.Context, r core.GateRequest, progress func(string)) (core.GateResult, error) {
	if r.Job == nil || r.Job.ID == "" || r.Job.WorkDir == "" || r.WorkDir == "" {
		return core.GateResult{}, errors.New("gate: the job, its working copy and its clean copy are required")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a := &active{cancel: cancel, done: make(chan struct{})}
	g.mu.Lock()
	if _, busy := g.active[r.Job.ID]; busy {
		g.mu.Unlock()
		return core.GateResult{}, errors.New("gate: this job is already being checked")
	}
	g.active[r.Job.ID] = a
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.active, r.Job.ID)
		g.mu.Unlock()
		close(a.done)
	}()

	s := &session{g: g, r: r, clean: r.Job.WorkDir, progress: progress}
	s.res.SessionID = r.Job.SessionID
	res, err := s.run(ctx)
	g.mu.Lock()
	stopped := a.stopped
	g.mu.Unlock()
	if stopped {
		return s.res, errors.New("the checks were stopped")
	}
	return res, err
}

// Stop implements core.Gate: the running review, fix or check is cancelled and Stop waits for it to be gone.
func (g *Gate) Stop(ctx context.Context, j *core.Job) error {
	g.mu.Lock()
	a := g.active[j.ID]
	if a != nil {
		a.stopped = true
	}
	g.mu.Unlock()
	if a == nil { // not running in this process (it may have died): remove what it left running
		var errs []error
		for _, d := range []string{jobDir(j.ID, "merge"), jobDir(j.ID, "review"), j.WorkDir} { // j.WorkDir: a fix
			if d != "" {
				errs = append(errs, box.Clear(ctx, d))
			}
		}
		return errors.Join(errs...)
	}
	a.cancel()
	select {
	case <-a.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// session is one run of the gate.
type session struct {
	g        *Gate
	r        core.GateRequest
	clean    string // the host's clean copy; fixes replace it
	progress func(string)
	res      core.GateResult // grows as the run goes; returned even with an error
}

func (s *session) say(format string, a ...any) {
	if s.progress != nil {
		s.progress(fmt.Sprintf(format, a...))
	}
}

// begin names the work the gate starts now (core.GateRequest.Step).
func (s *session) begin(text string) {
	if s.r.Step != nil {
		s.r.Step(text)
	}
}

func (s *session) stopped(step, reason string, findings []core.Finding) core.GateResult {
	s.res.Passed, s.res.Step, s.res.Reason, s.res.Findings = false, step, reason, findings
	return s.res
}

// keep takes the clean copy's version into the job's working copy.
func (s *session) keep(ctx context.Context, head string) error {
	s.res.Head, s.res.Repo = head, filepath.Join(s.clean, ".git")
	return work.Import(ctx, s.r.WorkDir, s.res.Repo, head)
}

func (s *session) run(ctx context.Context) (core.GateResult, error) {
	j := s.r.Job
	head, err := work.CloneHead(ctx, s.clean)
	if err != nil {
		return s.res, err
	}
	s.res.Head, s.res.Repo = head, filepath.Join(s.clean, ".git")
	for try := 0; ; try++ {
		s.res.Review = ""                       // a new version: no review has read it yet
		s.res.AskedHosts = nil                  // nor has any check
		gh, err := s.g.hub.Login(ctx, j.Remote) // a fresh one each time: a long run outlives a login
		if err != nil {
			return s.res, err
		}
		base, err := work.FetchBase(ctx, s.clean, j.Base, gh)
		if err != nil {
			return s.res, fmt.Errorf("could not get the newest main branch: %w", err)
		}
		// The main branch's own settings win over the ones this run was prepared with, so the run ends here and the change is
		// checked again with them. Before the update: nothing of ours has to clash with theirs.
		if s.r.Settings != nil {
			_, err := work.ReadAt(ctx, filepath.Join(s.clean, ".git"), base, core.ProfileFile)
			if err == nil {
				return s.res, core.ErrSettingsMoved
			}
			if !errors.Is(err, core.ErrNotFound) {
				return s.res, err
			}
		}
		head, err = s.update(ctx, base)
		if errors.Is(err, work.ErrUnsolved) {
			return s.stopped("update", "The change clashes with newer work on the main branch and the clash was not solved: "+
				strings.TrimPrefix(err.Error(), work.ErrUnsolved.Error()+": ")+".", nil), nil
		}
		if err != nil {
			return s.res, err
		}
		s.res.Base = base

		if found, err := s.holdsToken(ctx, base, head); err != nil {
			return s.res, err
		} else if found {
			return s.stopped(stepSecret, leaked(j.ID), nil), nil // before any reviewer sees the change
		}

		if local, err := s.proxyLocks(ctx, base, head); err != nil {
			return s.res, err
		} else if len(local) > 0 { // nothing to review or test: no install outside a box would work
			if try == tries {
				return s.stopped(stepLockfile, local[0].Text, local), nil
			}
			s.say("Sending %s back to the builder", things(len(local)))
			changed, err := s.fix(ctx, local)
			if err != nil {
				return s.res, err
			}
			if !changed {
				return s.stopped(stepLockfile, local[0].Text+" The builder changed nothing when asked to fix it.", local), nil
			}
			if err := s.sentBack(ctx, head, "a lock file pointed at Hexaship's package proxy"); err != nil {
				return s.res, err
			}
			continue
		}

		rv, err := s.review(ctx, base, head)
		if err != nil {
			return s.res, err
		}
		if len(rv.questions) > 0 {
			s.res.Review = "failed" // it left questions for the person
			return s.stopped("review", core.ReviewAsks+strings.Join(rv.questions, " "), rv.all()), nil
		}
		problems, reason, step := rv.blocking, "", "review"
		failed := "review asked for changes"
		var lessons []string // what the checks failed on, in fixed words
		s.res.Review = "passed"
		if len(problems) > 0 {
			s.res.Review = "failed"
			reason = "The review still found a problem that was not fixed: " + sentence(problems[0].Text)
			s.say("Review found %s", things(len(problems)))
		} else {
			s.say("Review passed")
			c, err := s.check(ctx, head)
			if err != nil {
				return s.res, err
			}
			if c.passed {
				return s.publish(ctx, head, rv.all())
			}
			s.say("The checks did not pass")
			if !c.fixable {
				return s.stopped("test", c.reason, append(c.findings, rv.all()...)), nil
			}
			problems, reason, step, failed, lessons = c.findings, c.reason, "test", c.failed, c.lessons
			problems = append(problems, c.logs...)
		}
		all := append(withoutLogs(problems), rv.notes...)
		if try == tries {
			return s.stopped(step, reason, all), nil
		}
		problems = forBuilder(problems)
		s.say("Sending %s back to the builder", things(len(withoutLogs(problems))))
		changed, err := s.fix(ctx, problems)
		if err != nil {
			return s.res, err
		}
		if !changed {
			return s.stopped(step, reason+" The builder changed nothing when asked to fix it.", all), nil
		}
		// Only now was it sent back and changed. A crash before this counts one too few, never one too many.
		if err := s.sentBack(ctx, head, failed); err != nil {
			return s.res, err
		}
		if s.r.Lesson != nil {
			s.r.Lesson(ctx, withoutLogs(problems), lessons)
		}
	}
}

// forBuilder leaves out what only the person can act on: a box that could not be made.
func forBuilder(in []core.Finding) []core.Finding {
	return slices.DeleteFunc(slices.Clone(in), func(f core.Finding) bool { return f.Step == core.StepNotTested })
}

func (s *session) sentBack(ctx context.Context, head, why string) error {
	if s.r.SentBack == nil {
		return nil
	}
	return s.r.SentBack(ctx, head, why)
}

// update makes the clean copy contain base, with the builder solving a clash, and returns the version it is at now.
func (s *session) update(ctx context.Context, base string) (string, error) {
	before, err := work.CloneHead(ctx, s.clean)
	if err != nil {
		return "", err
	}
	clash, err := work.Merge(ctx, s.clean, base)
	if err != nil {
		return "", err
	}
	if clash != nil {
		s.say("The change clashes with the main branch in %s; the builder is solving it", strings.Join(clash.Files, ", "))
		s.begin("The builder is solving a clash with the main branch")
		if err := s.solve(ctx, clash); err != nil {
			return "", err
		}
	}
	head, err := work.CloneHead(ctx, s.clean)
	if err != nil {
		return "", err
	}
	if head != before {
		s.say("Updated to the latest main branch")
		if err := s.keep(ctx, head); err != nil {
			return "", err
		}
	}
	return head, nil
}

// fix hands the problems to the builder in the job's working copy and makes a fresh clean copy of the result.
func (s *session) fix(ctx context.Context, problems []core.Finding) (changed bool, err error) {
	s.begin("The builder is fixing what was found")
	before, err := work.Head(ctx, s.r.WorkDir)
	if err != nil {
		return false, err
	}
	res, err := s.agent(ctx, core.AgentRequest{Tool: s.builder(), Model: core.RoleModel("builder", s.builder()), Dir: s.r.WorkDir, Resume: s.res.SessionID, Prompt: fixPrompt(s.r.Intent, problems)})
	if err != nil {
		return false, err
	}
	if res.SessionID != "" {
		s.res.SessionID = res.SessionID
	}
	if s.r.Tidy != nil {
		if err := s.r.Tidy(ctx); err != nil {
			return false, err
		}
	}
	head, err := work.CommitAll(ctx, s.r.WorkDir, "Fix what the review and checks found")
	if err != nil || head == before {
		return false, err
	}
	clean, err := work.Checkout(ctx, s.r.WorkDir)
	if err != nil {
		return false, err
	}
	s.clean = clean
	s.res.Head, s.res.Repo = head, filepath.Join(clean, ".git")
	return true, nil
}

// publish pushes exactly head and opens (or finds) its pull request.
func (s *session) publish(ctx context.Context, head string, findings []core.Finding) (core.GateResult, error) {
	j := s.r.Job
	// A long run can outlive the login it was handed.
	gh, err := s.g.hub.Login(ctx, j.Remote)
	if err != nil {
		return s.res, err
	}
	if found, err := s.holdsToken(ctx, s.res.Base, head); err != nil {
		return s.res, err
	} else if found {
		return s.stopped(stepSecret, leaked(j.ID), nil), nil
	}
	if s.r.AskPush != nil {
		why, err := s.r.AskPush(ctx, s.res.Base, head)
		if err != nil {
			return s.res, err
		}
		if why != "" {
			return s.stopped(core.StepPush, why, findings), nil
		}
	}
	s.begin("Saving the changes")
	s.say("Saving the changes")
	if err := work.Push(ctx, s.clean, head, j.Branch, gh); err != nil {
		if errors.Is(err, work.ErrPushRejected) {
			return s.stopped("push", "GitHub did not take the push to "+j.Branch+" ("+err.Error()+"). Someone else may have pushed to it, or a rule on the repo refused it.", findings), nil
		}
		return s.res, fmt.Errorf("could not push the change: %w", err)
	}
	s.begin("Opening the pull request")
	s.say("Opening the pull request")
	body := prtext.Signature + "\n"
	if s.holdsSettings(ctx, head) {
		body = prtext.WithSettings(body, prtext.SettingsAdded)
	}
	n, url, err := s.g.hub.OpenPR(ctx, j.Remote, j.Branch, j.Base, prtext.Title(j.Plan.Title), prtext.Section(body), gh)
	if err != nil {
		return s.res, fmt.Errorf("could not open the pull request: %w", err)
	}
	// GitHub can take a moment to show the push on the pull request.
	for i := 0; i < 30; i++ {
		pr, err := s.g.hub.PR(ctx, j.Remote, n)
		if err != nil {
			return s.res, err
		}
		if pr.Head == head {
			break
		}
		select {
		case <-ctx.Done():
			return s.res, ctx.Err()
		case <-time.After(s.g.settle):
		}
	}
	s.res.Passed, s.res.PR, s.res.PRURL, s.res.Findings = true, n, url, findings
	return s.res, nil
}

// holdsSettings says whether the .hexaship.json of head is, byte for byte, what Hexaship wrote.
func (s *session) holdsSettings(ctx context.Context, head string) bool {
	if s.r.Settings == nil {
		return false
	}
	b, err := work.ReadAt(ctx, filepath.Join(s.clean, ".git"), head, core.ProfileFile)
	return err == nil && bytes.Equal(b, s.r.Settings)
}

// stepSecret is where a change that holds the claude token stops.
const stepSecret = core.StepSecret

// holdsToken looks for a claude token in everything a push of head would put on GitHub. The builder's box never holds the token
// (the relay adds it on the host, ARCHITECTURE.md rule 3), so this is a second line: a token that got into a box some other way, or
// one the repo already carried, is still stopped here. It looks for the saved token as written and for anything shaped
// like a setup token, so one saved before, or any other, is caught too.
func (s *session) holdsToken(ctx context.Context, base, head string) (bool, error) {
	token, err := agent.SavedClaudeToken()
	if err != nil {
		return false, err
	}
	find := work.Finder{Shape: agent.SetupTokenShape, Span: agent.SetupTokenSpan}
	if token != "" {
		find.Exact = []string{token}
	}
	j := s.r.Job
	for _, text := range []string{j.Plan.Title, j.Plan.Summary, j.Branch} { // what names the branch and the pull request
		if find.In([]byte(text)) {
			return true, nil
		}
	}
	return work.Holds(ctx, s.clean, base, head, find)
}

// leaked is what the person reads; it never shows the token, and says only what is known: nothing went to GitHub.
func leaked(id string) string {
	return "A claude token is written in the change, so nothing was pushed to GitHub. Run `hexaship reject " + id + "` and build again. " +
		"If it is yours, revoke it (`hexaship doctor --verbose` says how)."
}

// stepLockfile is where a change stops whose lock file still points at Hexaship's own package proxy.
const stepLockfile = "lockfile"

// lockfiles are the files that hold download addresses, with pip's requirements*.txt, constraints*.txt and requirements/*.txt. Only these are looked in (config files such as .npmrc are not): Hexaship checks its
// own repo too, whose code, tests and docs name the proxy's address.
var lockfiles = map[string]bool{"yarn.lock": true, "bun.lock": true, "bun.lockb": true, "package-lock.json": true,
	"npm-shrinkwrap.json": true, "pnpm-lock.yaml": true, "uv.lock": true, "Pipfile.lock": true, "poetry.lock": true, "Cargo.lock": true}

// proxyLocks lists the lock files added or changed by head that hold the address a box reaches the registries at (Yarn 1 writes
// it into a lock file it creates). Nothing outside a box answers there.
func (s *session) proxyLocks(ctx context.Context, base, head string) ([]core.Finding, error) {
	gitDir := filepath.Join(s.clean, ".git")
	files, _, err := work.DiffFiles(ctx, gitDir, base, head)
	if err != nil {
		return nil, err
	}
	var found []core.Finding
	for _, f := range files {
		name := path.Base(f)
		req, _ := path.Match("requirements*.txt", name)
		con, _ := path.Match("constraints*.txt", name)
		inReqDir := path.Base(path.Dir(f)) == "requirements" && path.Ext(name) == ".txt"
		if !req && !con && !inReqDir && !lockfiles[name] {
			continue
		}
		b, err := work.ReadAt(ctx, gitDir, head, f)
		if errors.Is(err, core.ErrNotFound) || errors.Is(err, work.ErrNotPlain) { // removed, or a link
			continue
		}
		if err != nil {
			return nil, err
		}
		if bytes.Contains(b, []byte(box.RelayAddr)) {
			found = append(found, core.Finding{ID: fmt.Sprintf("l%d", len(found)+1), Step: stepLockfile, Severity: "error", File: f,
				Text: f + " points at Hexaship's local package proxy (" + box.RelayAddr + "), which nothing outside a box can reach. " +
					"Edit the file and put the public registry's addresses back: " + publicAddresses(name)})
		}
	}
	return found, nil
}

// publicAddresses says what to write in place of the proxy's addresses in the lock file called name.
func publicAddresses(name string) string {
	const at = "http://" + box.RelayAddr
	switch name {
	case "yarn.lock":
		return "https://registry.yarnpkg.com/ for " + at + "/npm/."
	case "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "bun.lock", "bun.lockb":
		return "https://registry.npmjs.org/ for " + at + "/npm/."
	case "Cargo.lock":
		return "registry+https://github.com/rust-lang/crates.io-index as each package's source."
	}
	return "https://pypi.org/simple/ for " + at + "/pypi/simple/, and https://files.pythonhosted.org/ for " + at + "/pypi/files/."
}

func (s *session) builder() string {
	if s.r.Job.Builder != "" {
		return s.r.Job.Builder
	}
	return "claude"
}

// agent runs one request and names the tool in the error, so the person is told which sign-in or limit it is.
func (s *session) agent(ctx context.Context, req core.AgentRequest) (core.AgentResult, error) {
	res, err := s.g.agents.Run(ctx, req)
	if err != nil {
		return res, &core.AgentError{Tool: req.Tool, Err: err}
	}
	for _, host := range res.Blocked {
		s.say("blocked: %s (the builder's box tried to reach it; an agent's box gets package files only)", host)
	}
	// For the receipt: the review is the one read-only run that answers to a schema; the others are the builder's.
	if named := receipt.Named(req.Tool, res.Model); req.ReadOnly && len(req.Schema) > 0 {
		s.res.Reviewer, s.res.ReviewerProfile = named, s.reviewerSoul().Name
	} else {
		s.res.Builder, s.res.BuilderProfile = named, core.RoleSoul("builder").Name
	}
	return res, nil
}

// scratch makes the folder of one kind fresh and returns a function that removes it with anything the agent kept for it.
func (s *session) scratch(kind string) (string, func()) {
	dir := jobDir(s.r.Job.ID, kind)
	_ = os.RemoveAll(dir)
	return dir, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		agent.Forget(ctx, dir)
		_ = os.RemoveAll(dir)
	}
}
