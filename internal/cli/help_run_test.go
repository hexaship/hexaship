package cli_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const globalHelp = `Hexaship: know what you're merging.
Usage: hexaship <command> [options]

Get started
  setup       Set up this computer and your repo
  init        Check this computer and save your check settings
  doctor      Check the tools Hexaship needs
  try         Build and test your main branch once, in a box

Build
  plan        Turn a goal into milestones and issues
  build       Start a job from a request or an issue
  status      List every job
  show        Show everything about one job
  retry       Try a job again
  stop        Stop one job or everything
  resume      Carry on after a stop or a sign-in

Review
  inbox       List the jobs that wait for you
  answer      Answer a question about a job
  approve     Merge the version you looked at
  reject      Close a job's pull request
  dismiss     Dismiss what the watch after a merge found
  decisions   List every decision and who made it

Pull requests
  check       Verify your branch or a pull request
  prs         Show incoming pull requests and advice
  watch       Test incoming pull requests as they arrive
  decide      Record your own call on a pull request

Tools
  dashboard   Open a page of your jobs in the browser
  settings    Choose who runs your jobs and what Hexaship may do without asking
  allow-host  Let a repo's builds download from one more host
  memory      See and switch the notes kept for each project
  mcp         Let an agent use Hexaship over MCP

Options
  --help      Show this help
  --version   Show the version
  --json      Print the result as JSON

Examples
  hexaship setup
  hexaship build "Add a dark mode toggle"
  hexaship inbox
  hexaship approve <id> <commit>

Run hexaship <command> --help for details.
`

// listedCommands are the names in the global help.
func listedCommands() []string {
	var names []string
	for _, m := range regexp.MustCompile(`(?m)^  ([a-z]+) {2,}`).FindAllStringSubmatch(globalHelp, -1) {
		names = append(names, m[1])
	}
	return names
}

func TestGlobalHelp(t *testing.T) {
	r := newRig(t)
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		r.code(0, args...)
		if got := r.out.String(); got != globalHelp { // the Mac installer looks for the line that starts "  setup "
			t.Fatalf("%v:\n%s", args, got)
		}
	}
	r.code(2)
	if r.errb.String() != globalHelp || r.out.Len() != 0 {
		t.Fatalf("with nothing:\n%s", r.errb)
	}

	r.app.OutTTY = true
	r.code(0, "--help")
	for _, want := range []string{"\x1b[1mGet started\x1b[0m\n", "  \x1b[36msetup\x1b[0m       Set up this computer and your repo\n",
		"\x1b[1mExamples\x1b[0m\n"} {
		if !strings.Contains(r.out.String(), want) {
			t.Errorf("on a terminal, no %q in %q", want, r.out)
		}
	}
	if plain := regexp.MustCompile("\x1b\\[[0-9]+m").ReplaceAllString(r.out.String(), ""); plain != globalHelp {
		t.Errorf("colour changed the words:\n%s", plain)
	}
	r.envVar = []string{"NO_COLOR=1"}
	r.code(0, "--help")
	if r.out.String() != globalHelp {
		t.Errorf("NO_COLOR: %q", r.out)
	}
}

// Each command says how to use it, and asking never does it.
func TestEveryCommandHasItsOwnHelp(t *testing.T) {
	r := newRig(t)
	r.app.Cwd = t.TempDir()
	for _, name := range append(listedCommands(), "approvals", "version", "help", "run-job") {
		for _, flag := range []string{"--help", "-h"} {
			r.code(0, name, flag)
			if got := r.out.String(); !strings.HasPrefix(got, "Usage: hexaship ") || r.errb.Len() != 0 {
				t.Errorf("%s %s:\n%s%s", name, flag, got, r.errb)
			}
		}
	}
	r.code(0, "help", "approve")
	if !strings.HasPrefix(r.out.String(), "Usage: hexaship approve <id> <commit>") {
		t.Error(r.out)
	}
	r.code(0, "stop", "--all", "--help")
	r.code(0, "build", "add the thing", "--help")
	if halted, _ := r.h.Store.Halted(ctx); halted || len(r.spawn) != 0 {
		t.Fatal("asking for help did something")
	}
	r.code(0, "init", "--help")
	if _, err := os.Stat(filepath.Join(r.app.Cwd, ".hexaship.json")); err == nil {
		t.Fatal("init --help wrote the profile")
	}
	r.code(2, "status", "--bogus")
	if !strings.Contains(r.errb.String(), "hexaship status --help") {
		t.Error(r.errb)
	}
}

var whose = regexp.MustCompile(`own words[^.]*(not|never) (its|an agent's) own`)

// The --said rule is in the help of every command that takes it, which is what agents read.
func TestSaidIsInTheHelpOfEveryCommandThatTakesIt(t *testing.T) {
	r := newRig(t)
	var take []string
	for _, name := range append(listedCommands(), "approvals") {
		if r.run(name, "--said", "x", "--help") != 0 {
			continue // no --said here
		}
		take = append(take, name)
		if !strings.Contains(r.out.String(), "--said") {
			t.Errorf("%s takes --said and its help does not say so:\n%s", name, r.out)
		}
	}
	slices.Sort(take)
	want := []string{"answer", "approvals", "approve", "decide", "dismiss", "init", "plan", "reject", "resume", "retry", "settings", "stop"}
	if !slices.Equal(take, want) {
		t.Errorf("takes --said: %v, want %v", take, want)
	}
	// Where --said stands for the person's yes, the help says the words are theirs.
	for _, name := range []string{"approve", "approvals", "decide", "init", "plan", "resume", "settings"} {
		r.code(0, name, "--help")
		if !whose.MatchString(strings.Join(strings.Fields(r.out.String()), " ")) {
			t.Errorf("%s: whose words:\n%s", name, r.out)
		}
	}
}

// The older names still do what they did.
func TestAliases(t *testing.T) {
	r := newRig(t)
	r.code(0, "version")
	old := r.out.String()
	r.code(0, "--version")
	if old != "hexaship 1.2.3\n" || r.out.String() != old {
		t.Fatalf("%q %q", old, r.out)
	}
	for _, args := range [][]string{nil, {"on"}, {"on", "--said", "yes"}, {"off"}, {"off", "--json"}, {"maybe"}} {
		code := r.run(append([]string{"approvals"}, args...)...)
		said := r.out.String() + r.errb.String()
		if got := r.run(append([]string{"settings", "approvals"}, args...)...); got != code || r.out.String()+r.errb.String() != said {
			t.Errorf("%v: approvals %d %q, settings approvals %d %q", args, code, said, got, r.out.String()+r.errb.String())
		}
	}
	// Under settings it is still for the person alone.
	r.run("settings", "approvals", "on")
	if !strings.Contains(r.errb.String(), "--said is not enough") {
		t.Error(r.errb)
	}
	r.envVar = []string{"HEXASHIP_AGENT=1"}
	r.code(1, "settings", "approvals", "on", "--said", "yes")
	if !strings.Contains(r.errb.String(), "inside a Hexaship agent") {
		t.Error(r.errb)
	}
}
