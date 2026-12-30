package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/agent"
)

// How doctor, init, setup and help look. Colour is only for a terminal without NO_COLOR; the marks and words stay the same.

type mark struct{ sign, colour string }

var (
	passed = mark{"✓", "32"} // green
	amber  = mark{"!", "33"}
	failed = mark{"x", "31"} // red
)

const (
	bold = "1"
	cyan = "36"
)

// paint writes s to w, in colour when that is a terminal. It writes past what strips escape codes, so s must
// be one of Hexaship's own fixed words, never something read from a repo, an agent or GitHub.
func (a *App) paint(w io.Writer, colour, s string) {
	if a.coloured(w) {
	peel:
		for {
			switch p := w.(type) {
			case plainWriter:
				w = p.w
			case *scrubbed:
				w = p.w
			default:
				break peel
			}
		}
		s = "\x1b[" + colour + "m" + s + "\x1b[0m"
	}
	_, _ = io.WriteString(w, s)
}

func (a *App) coloured(w io.Writer) bool {
	for _, kv := range a.Env {
		if v, ok := strings.CutPrefix(kv, "NO_COLOR="); ok && v != "" {
			return false
		}
	}
	return w == a.Out && a.OutTTY || w == a.Err && a.ErrTTY
}

// labelWidth is the longest label, so that what follows lines up in one column.
const labelWidth = len("GitHub sign-in")

// row writes one line: the mark, what it is about and what there is to say.
func (a *App) row(m mark, label, detail string) {
	if a.ui != nil {
		a.item(m, label, detail)
		return
	}
	a.marked(m, strings.TrimRight(fmt.Sprintf("%-*s  %s", labelWidth, label, detail), " "))
}

// marked writes a mark and a line of text.
func (a *App) marked(m mark, text string) {
	if a.ui != nil {
		a.item(m, text, "")
		return
	}
	a.paint(a.Out, m.colour, m.sign)
	fmt.Fprintln(a.Out, " "+text)
}

// sayNext ends doctor, init and setup with the one command to run next.
func (a *App) sayNext(ready bool, command string) {
	a.nextLine(fmt.Sprintf("%s Next: %s", leadWord(ready), command))
}

func leadWord(ready bool) string {
	if ready {
		return "Ready."
	}
	return "Not ready."
}

// ending is the last line of doctor, init and setup. It says Ready only when nothing stands in the way of a job (see
// blocker); otherwise it says Not ready and what to do about the first thing that does. whenReady is the command for a
// computer where nothing does.
func (a *App) ending(tools []Tool, hub RepoState, whenReady string) {
	if step, blocked := a.blocker(tools, hub); blocked {
		a.sayNext(false, step)
		return
	}
	a.sayNext(true, whenReady)
}

// blocker says what stops a job from running here and what to do about it, the first thing in this order:
//   - a check that failed, or that timed out and so was not checked: the fix it names, else `hexaship doctor` again;
//   - the claude sign-in, when a job would use claude: the builder is claude whenever claude is ready, and with
//     `--with codex` claude is the reviewer and still needs the token; so a ready claude with no usable token stops
//     every job, and a computer with only codex has no claude sign-in to miss. Inside setup the step is the token
//     command itself, since setup is already running;
//   - the Repository line, when it is amber: no login chosen, App not installed, a login that cannot push, a folder
//     Hexaship cannot reach.
//
// Every amber line that names something missing blocks; the Codex allowance note and the settings lines do not, since a
// job runs with them as they are.
func (a *App) blocker(tools []Tool, hub RepoState) (step string, blocked bool) {
	if slices.ContainsFunc(tools, func(t Tool) bool { return !t.OK }) {
		return nextStep(tools), true
	}
	if a.claudeMissing(tools) {
		if a.inSetup {
			return "hexaship init --claude-token-file -", true
		}
		return "hexaship setup", true
	}
	if repoBlocks(hub) {
		return hub.repoStep(), true
	}
	return "", false
}

// claudeMissing says a job would use claude and there is no usable token for it. It is the case printSignIns warns about.
func (a *App) claudeMissing(tools []Tool) bool {
	if a.ClaudeToken == nil || leftOut("claude") {
		return false
	}
	if _, err := a.ClaudeToken(); err == nil {
		return false
	}
	for _, t := range tools {
		if t.Name == codingTools && t.OK {
			return slices.Contains(strings.Split(t.Detail, ", "), "claude")
		}
	}
	return true
}

// repoBlocks is the Repository line being amber: printRepo writes one for everything but a login that can push.
func repoBlocks(r RepoState) bool { return !r.Ready && (r.Message != "" || r.Unreachable) }

// repoStep is what to do about an amber Repository line: Next when it was worked out, else a sentence that sends the person
// back to the line.
func (r RepoState) repoStep() string {
	switch {
	case r.Next != "":
		return r.Next
	case r.Unreachable:
		return "run `hexaship doctor` inside your repo's checkout"
	}
	return "fix the Repository line above, then run `hexaship doctor`"
}

var quoted = regexp.MustCompile("`([^`]+)`")

// nextStep is the command that gets on with what doctor found: the one the first problem names, else doctor again, and init
// when there is none.
func nextStep(tools []Tool) string {
	again := false
	for _, t := range tools {
		switch {
		case t.OK:
		case t.TimedOut:
			again = true
		default:
			if m := quoted.FindStringSubmatch(t.Fix); m != nil {
				return m[1]
			}
			return "hexaship doctor"
		}
	}
	if again {
		return "hexaship doctor"
	}
	return "hexaship init"
}

// The names people read. --json keeps the names the checks have.
var (
	checkLabels = map[string]string{"git": "Git", containersCheck: "Containers", codingTools: "Coding agents", "settings": "Settings"}
	agentLabels = strings.NewReplacer("claude", "Claude", "codex", "Codex")
)

func checkLabel(name string) string {
	if l, ok := checkLabels[name]; ok {
		return l
	}
	return capital(name)
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// printTools writes one line for each check.
func (a *App) printTools(tools []Tool) {
	for _, t := range tools {
		switch {
		case t.OK:
			detail := t.Detail
			if t.Name == codingTools {
				detail = agentLabels.Replace(detail)
			}
			a.row(passed, checkLabel(t.Name), detail)
		case t.TimedOut:
			a.row(amber, checkLabel(t.Name), "timed out. "+t.Fix)
		default:
			a.row(failed, checkLabel(t.Name), t.Fix)
		}
	}
}

// printRepo writes what the GitHub login can do in this folder's repo.
func (a *App) printRepo(r RepoState, verbose bool) {
	switch {
	case r.Unreachable && !verbose:
		a.row(amber, "Repository", "not reachable from this folder")
	case r.Ready:
		a.row(passed, "Repository", r.Message)
	case r.Message != "":
		a.row(amber, "Repository", r.Message)
	}
}

// printSettings writes which check settings this folder's repo uses.
func (a *App) printSettings(u inUse) {
	if u.which != "" {
		m, detail := passed, u.which
		if u.broken {
			m = amber
		}
		if u.remote != "" {
			detail += ", for " + u.remote
		}
		a.row(m, "Check settings", detail)
	}
	if u.note != "" {
		a.marked(amber, u.note)
	}
	a.sayMemory(u.memory)
}

// sayMemory writes the row for the memory of the build and test box, when it could be worked out.
func (a *App) sayMemory(line string) {
	if line != "" {
		a.row(passed, "Check memory", line)
	}
}

// The one line about the claude token that doctor and setup show. --verbose has the whole of it.
const (
	claudeReadable = "Claude sign-in is saved on this computer. Agents use it only while they run  Details: hexaship doctor --verbose"
	claudeUnsaved  = "Claude sign-in is not saved for containers  Details: hexaship doctor --verbose"
	claudeUnusable = "Claude sign-in is saved but cannot be used  Details: hexaship doctor --verbose"
)

// printSignIns says what code in an agent's container can reach with the person's two logins.
func (a *App) printSignIns(tools []Tool, verbose bool) {
	if verbose {
		a.row(amber, "Claude sign-in", capital(strings.TrimPrefix(a.claudeTokenNote(), "claude token: ")))
		if _, err := agent.Find("codex"); err == nil {
			a.row(amber, "Codex sign-in", capital(strings.TrimPrefix(codexNote, "codex: ")))
		}
		return
	}
	if a.ClaudeToken == nil || a.toldClaude || leftOut("claude") {
		return
	}
	path, err := a.ClaudeToken()
	if err == nil {
		a.marked(amber, claudeReadable)
		return
	}
	for _, t := range tools {
		if t.Name == codingTools && t.OK && !strings.Contains(t.Detail, "claude") {
			return // only codex here: there is no claude sign-in to miss
		}
	}
	line := claudeUnsaved
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		line = claudeUnusable // the file is there: saying it was never saved would send the person the wrong way
	}
	a.marked(amber, line)
}
