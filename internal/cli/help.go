package cli

import (
	"fmt"
	"io"
	"strings"
)

// commandHelp is one command's line in `hexaship --help` and what `hexaship <command> --help` says. The second is where
// the arguments, the security notes and the --said rule are, and what agents read.
type commandHelp struct{ short, full string }

// group is one heading of `hexaship --help`.
type group struct {
	title string
	names []string
}

// groups follows how a developer works. A new command goes in one of them, or in hidden.
var groups = []group{
	{"Get started", []string{"setup", "init", "doctor", "try"}},
	{"Build", []string{"plan", "build", "status", "show", "retry", "stop", "resume"}},
	{"Review", []string{"inbox", "answer", "approve", "reject", "dismiss", "decisions"}},
	{"Pull requests", []string{"check", "prs", "watch", "decide"}},
	{"Tools", []string{"dashboard", "settings", "allow-host", "memory", "mcp"}},
}

// hidden are older names that still work, and what Hexaship runs for itself. The global help does not list them.
var hidden = []string{"approvals", "version", "help", "run-job", "run-check"}

var globalOptions = [][2]string{
	{"--help", "Show this help"},
	{"--version", "Show the version"},
	{"--json", "Print the result as JSON"},
}

var globalExamples = []string{
	"hexaship setup",
	`hexaship build "Add a dark mode toggle"`,
	"hexaship inbox",
	"hexaship approve <id> <commit>",
}

// printUsage writes `hexaship --help` to w.
func (a *App) printUsage(w io.Writer) {
	heading := func(title string) {
		fmt.Fprintln(w)
		a.paint(w, bold, title)
		fmt.Fprintln(w)
	}
	line := func(name, short string) {
		fmt.Fprint(w, "  ")
		a.paint(w, cyan, name)
		fmt.Fprintln(w, strings.Repeat(" ", 12-len(name))+short)
	}
	fmt.Fprint(w, "Hexaship: know what you're merging.\nUsage: hexaship <command> [options]\n")
	for _, g := range groups {
		heading(g.title)
		for _, n := range g.names {
			line(n, helps[n].short)
		}
	}
	heading("Options")
	for _, o := range globalOptions {
		line(o[0], o[1])
	}
	heading("Examples")
	for _, e := range globalExamples {
		fmt.Fprintln(w, "  "+e)
	}
	fmt.Fprint(w, "\nRun hexaship <command> --help for details.\n")
}

const approvalsText = `approvals        let Hexaship approve pull requests from your account in this repo. It never merges these, but once
                 it has approved one, anyone who may merge can. GitHub must dismiss stale approvals there, and your own
                 calls must have agreed with Hexaship's on the last 5 tested pull requests: those you typed with
                 hexaship decide, not those passed on with --said. Only you can switch it on, at a terminal, by typing
                 yes: --said is not enough, and one switched on that way before no longer counts. Refused inside a
                 Hexaship agent. Anyone may switch it off, which takes back Hexaship's earlier approvals.
`

var helps = map[string]commandHelp{
	"check": {"Verify your branch or a pull request", `Usage: hexaship check [--no-post]
       hexaship check <pr-number> [--no-post]
       hexaship check --branch <name> [--no-post]
       hexaship check --since <date>

Tests and reviews one version and prints a receipt: what passed, what failed, and what nobody checked. With no
argument it checks the branch you are on, as GitHub has it, so push first. The build and tests run in locked boxes with
your main branch's check settings, and claude reviews the diff. Nothing is approved or merged.

When the version has an open pull request into the main branch, the receipt is also posted there as one comment, which
the next check rewrites. It is written as the GitHub login you chose (` + "`hexaship init --github own|app`" + `).
Inside a Hexaship agent, or when the check could not finish, nothing is posted. Only branches of this repo are
checked, not forks.

With --since it checks everything merged into the main branch from that date on: the main branch as it is now, against
how it was before that date, as one change, with the check settings it had then. One receipt names the pull requests
covered, what passed, what failed, what was not checked and the risk. It is only printed: nothing is merged, pushed or
posted to GitHub. A pull request that should be in it and could not be checked makes it fail. More than 100 merged pull
requests are refused: choose a later date. A large range may be too big to review, and then it does not pass.
Where the range starts is placed by commit dates and by the commits of those pull requests, so a commit pushed straight
to the main branch with a date before yours may not be checked.

Options:
  --branch <name>  check this branch on GitHub instead of the one you are on
  --since <date>   check everything merged since a date (2026-12-01) or a time (2026-12-01T09:00:00+08:00)
  --no-post        only print the receipt

It exits 0 when what was checked passed, 1 when it did not or could not be checked.

Examples:
  hexaship check 12 --no-post
  hexaship check --since 2026-12-01
`},
	"setup": {"Set up this computer and your repo", `Usage: hexaship setup [--build-image]

After installing: saves the claude token, picks your repo and the GitHub login, gets the container image and
proposes your check settings. A step already done is skipped, so run it again to go on after anything stops it.

For a person, at a terminal: it asks you questions. It is refused inside a Hexaship agent and with --json.
The image is downloaded. If it cannot be, you are asked before it is built here (about 15 minutes).

Options:
  --build-image     build it here without asking when it cannot be downloaded

Example:
  hexaship setup
`},
	"init": {"Check this computer and save your check settings", `Usage: hexaship init
       hexaship init --github own|app [--login-only] [--said "their words"]
       hexaship init --app-env <file> [--said "their words"]
       hexaship init --claude-token-file <file>|-

Checks this computer, and proposes check settings for the repo you are in unless it has them already. While your main
branch has no .hexaship.json they are saved on this computer, in ~/.hexaship/profiles/<owner>/<repo>.json, and the
first job's pull request adds them. A .hexaship.json in the folder that is in no commit is used only on your yes at a
terminal.

Options:
  --github own|app            pick the GitHub login: yours, or the Hexaship App (for a person)
  --login-only                save that and do nothing else
  --app-env <file>            import a Hexaship App you already have, and pick it (for a person)
  --claude-token-file <file>  save the token from ` + "`claude setup-token`" + `; - reads it from standard input. The token is
                              never taken from the command line itself.
  --said "their words"        with --github or --app-env. Which GitHub login Hexaship writes as is the person's
                              decision: without a terminal an agent must pass their own words, not its own. Refused
                              inside a Hexaship agent.

Examples:
  hexaship init
  hexaship init --github own
`},
	"doctor": {"Check the tools Hexaship needs", `Usage: hexaship doctor [--install [--build-image]] [--verbose]
       hexaship doctor --repo [--quick] [--twice] [--no-scorecard] [--suggest [N]] [--suggest-extras]

Checks Git, your GitHub sign-in, containers and the coding agents, says how to fix what is missing, and which check
settings your repo uses. With --repo it says instead what keeps changes to this repo from being proven.

Options:
  --install         get the container image first: the ready-made one, else you are asked before it is built here
  --build-image     with --install: build it here without asking when it cannot be downloaded, or rebuild the one
                    built here. A good download is kept: nothing is built over it.
  --verbose         say in full what code in a container can reach with your Claude and Codex sign-ins
  --repo            check the repo: tests, checks on pull requests, review rule, browser check, lockfile. Read from the
                    main branch and GitHub. It runs the tests, one repo check at a time, and exits 0 whatever it finds.
  --quick           with --repo: do not run the tests
  --twice           with --repo: run passing tests a second time, to spot flaky ones
  --no-scorecard    with --repo: do not run OpenSSF Scorecard, which gets your full gh sign-in and runs outside a box
  --suggest [N]     with --repo: show the top N findings (3) as a plan of issues. Nothing goes to GitHub before your
                    yes, by the rule of ` + "`hexaship plan approve`" + `.
  --suggest-extras  with --suggest: also plan what only the agent found

Examples:
  hexaship doctor
  hexaship doctor --repo --suggest
`},
	"try": {"Build and test your main branch once, in a box", `Usage: hexaship try

Runs the check settings on your main branch, as GitHub has it: build, tests and a start of the app, each in a locked
box, the way a change will be checked. It says what passed, what failed and what was not checked. Nothing is sent to
GitHub, and your checkout is not touched. It takes a few minutes, longer the first time.

` + "`hexaship setup` and `hexaship init`" + ` offer this once your check settings are saved; only your typed yes runs it.
The end of what a failed step printed is kept in ~/.hexaship/try/<owner>/<repo> until the next run.

Running it is your yes: it asks nothing, because it writes nothing to GitHub. Only the offer waits for a typed yes.
It exits 0 when the tests passed and everything else that is set up did too, 1 otherwise. A test command whose output
does not show that any test ran is not checked, not passed.

Example:
  hexaship try
`},
	"plan": {"Turn a goal into milestones and issues", `Usage: hexaship plan "<goal>" [--with claude|codex]
       hexaship plan show <id>
       hexaship plan approve <id> [--said "their words"]

Cuts a goal into milestones and issues. Nothing goes to GitHub before your yes.

Options:
  --with claude|codex   which coding agent plans it
  --said "their words"  for plan approve. Saying yes to a plan is for a person: without a terminal an agent must pass
                        their own words, not its own. At a terminal the plan is shown and asked about whatever --said
                        says. Refused inside a Hexaship agent.

Examples:
  hexaship plan "let people invite their team"
  hexaship plan show 3fa9c2d1
`},
	"build": {"Start a job from a request or an issue", `Usage: hexaship build "<request>" [--with claude|codex] [--wait]
       hexaship build "#<issue>" [--with claude|codex] [--wait]

Starts a job: Hexaship plans, builds and checks the change in the background, and stops when it needs you. For a GitHub
issue give its number, in quotes.

Options:
  --with claude|codex  which coding agent builds it
  --ticket <number>    same as "#<number>"
  --wait               run it here and show progress; returns when the job needs you (exit 3) or ends

Examples:
  hexaship build "Add a dark mode toggle"
  hexaship build "#12" --wait
`},
	"status": {"List every job", `Usage: hexaship status

One line for each job: its id, state and title, and the pull requests Hexaship has approved.
It also says when check settings for this repo are saved on this computer.

Example:
  hexaship status
`},
	"show": {"Show everything about one job", `Usage: hexaship show <id>

The request, the plan, what was checked and what was not, the pull request and the history.

Example:
  hexaship show k7mq
`},
	"retry": {"Try a job again", `Usage: hexaship retry <id> [--note "what to change"] [--said "their words"]

Tries a job again after it failed or asked for help. Words after the id are taken as the note.
A note from the person, at a terminal or passed on with --said, also has the browser checks written again from it:
the ones it does not touch stay. Any other note goes to the builder only.
Inside a Hexaship agent the checks never change.

Options:
  --note "..."          what to do differently
  --said "their words"  the person's own words, never an agent's: lets the note change the browser checks

Examples:
  hexaship retry k7mq
  hexaship retry k7mq --note "keep the old header"
`},
	"stop": {"Stop one job or everything", `Usage: hexaship stop <id>
       hexaship stop --all

Stops one job, or everything. Anyone may stop; only the person can lift a stop on everything (hexaship resume).

Options:
  --all                 stop every job, and approve and merge nothing; Hexaship's earlier approvals are taken back, or
                        it says which still stand
  --said "their words"  with --all: written down as who asked

Examples:
  hexaship stop k7mq
  hexaship stop --all
`},
	"resume": {"Carry on after a stop or a sign-in", `Usage: hexaship resume <id>
       hexaship resume [--said "their words"]

Goes on with a job after a stop, a limit or a sign-in. Without an id it lifts a stop on everything, which lets approving
and merging run again: only the person can. Without a terminal an agent must pass their own words with --said, not its
own. Inside a Hexaship agent that is refused.

Options:
  --said "their words"  the person's words, for lifting the stop on everything

Examples:
  hexaship resume k7mq
  hexaship resume
`},
	"inbox": {"List the jobs that wait for you", `Usage: hexaship inbox

The jobs that wait for you, each with the command to run.

Example:
  hexaship inbox
`},
	"answer": {"Answer a question about a job", `Usage: hexaship answer <id> "your answer"

Answers a question the plan asked. When it is the person's to answer, pass on their answer.

Options:
  --said "their words"  accepted, and changes nothing here

Example:
  hexaship answer k7mq "only on the settings page"
`},
	"approve": {"Merge the version you looked at", `Usage: hexaship approve <id> <commit> [--why "..."] [--yes] [--said "their words"]

Merges the version of a job that was checked. <commit> is that version, at least 7 characters, as inbox or show
gives it; any other is refused.

Only the person decides. At a terminal it asks you to type yes. Without a terminal an agent must show them the pull
request, ask, and pass their own words with --said, never its own; it is recorded as relayed. Inside a Hexaship agent it
is refused.

A change to payments, sign-in, customer data or the pipeline is approved only at a terminal or in the dashboard: --said
without a terminal is refused. A change to the pipeline also waits before it is pushed; approve then allows the push of
that version and merges nothing. This stops an agent from passing on your yes; it does not stop a program
on your computer that pretends to be you.

GitHub's checks: your yes goes by the checks the repo requires, each by its latest run; a check it does not
require, or a run a newer one replaced, does not block, and is noted. A required check that is missing,
running, cancelled or failed does. When the required list cannot be read, or none are required, every check's
latest run counts.

Options:
  --said "their words"  the person's own words saying yes, written down with the decision
  --why "..."           why, written down (--said is written instead when both are given)
  --yes                 at a terminal, do not ask again

Examples:
  hexaship approve k7mq 3f9c2ab1
  hexaship approve k7mq 3f9c2ab1 --said "yes, merge it"
`},
	"dismiss": {"Dismiss what the watch after a merge found", `Usage: hexaship dismiss <id>

After a merge Hexaship made, it watches main's CI runs, deploys and the repo's health URL for a while (see hexaship
settings merge-watch and hexaship settings health-url). When something goes red, or is not green when the watch ends,
the job stays in hexaship inbox with what was found. Dismiss says you have seen it. A new red thing brings it back.

Only the person, at a terminal or in the dashboard: an agent could otherwise quiet a red main, so words passed on
are not enough. It changes nothing on GitHub, and the job's history says who dismissed it.

Example:
  hexaship dismiss k7mq
`},
	"reject": {"Close a job's pull request", `Usage: hexaship reject <id> [--why "..."]

Closes the job's pull request, deletes the branch Hexaship made for it on GitHub, and stops
the job. A branch with commits Hexaship did not make is kept, and the command says so.
Words after the id are taken as the reason.

Options:
  --why "..."           why
  --said "their words"  accepted, and changes nothing here

Example:
  hexaship reject k7mq --why "wrong page"
`},
	"decisions": {"List every decision and who made it", `Usage: hexaship decisions

Every decision: what, why, which version, and on whose authority.

Example:
  hexaship decisions
`},
	"prs": {"Show incoming pull requests and advice", `Usage: hexaship prs [<number>]

Incoming pull requests and what Hexaship recommends. With a number: why, what was checked and what only you can decide.

Examples:
  hexaship prs
  hexaship prs 42
`},
	"watch": {"Test incoming pull requests as they arrive", `Usage: hexaship watch [--once] [--every 1m]

Tests incoming pull requests as they arrive, until you press Ctrl-C. Where approving is on (hexaship settings approvals)
it approves one that passes, and only where its GitHub checks ran and passed: never in a repo with no CI.
It never merges them.

Options:
  --once             one round, then stop
  --every <duration>  how often to look: 1m unless said, at least 10s

Examples:
  hexaship watch
  hexaship watch --once
`},
	"decide": {"Record your own call on a pull request", `Usage: hexaship decide <number> <commit> yes|no [--why "..."] [--said "their words"]

Records your own call on a pull request, at the version Hexaship tested. Nothing changes on GitHub; a no also stops
Hexaship approving it.

Only the person decides. Without a terminal an agent must pass their own words with --said, not its own. Inside a
Hexaship agent it is refused. A call passed on with --said does not count toward switching approving on.

Options:
  --why "..."           why
  --said "their words"  the person's own words

Example:
  hexaship decide 42 3f9c2ab1 yes --why "tried it"
`},
	"dashboard": {"Open a page of your jobs in the browser", `Usage: hexaship dashboard [--port 7410]

A page of the jobs where you can answer, approve and stop. It listens on this computer only. Ctrl-C stops it.

Options:
  --port <number>  the port to listen on

Examples:
  hexaship dashboard
  hexaship dashboard --port 7411
`},
	"settings": {"Choose who runs your jobs and what Hexaship may do without asking", `Usage: hexaship settings roles
       hexaship settings check.memory_mb [<MB>|auto]
       hexaship settings approve-for-me [on|off] [--said "their words"]
       hexaship settings approvals [on|off] [--said "their words"]

Without on or off it says how the setting stands.

roles            who plans, who builds and who reviews, each a tool (Claude or Codex) and a model. At a terminal
                 it asks, with the arrow keys; elsewhere it says how they stand. The default is Claude throughout:
                 building on Sonnet 5.5, reviewing on Opus 5.5. These are pinned: they change only with a
                 Hexaship release. "Latest Sonnet" and "Latest Opus" can be chosen instead; they follow
                 Claude Code's newest. Each receipt names the model that ran.

check.memory_mb  the memory of the box that builds and tests a change, in MB. auto (the start) works it out from
                 each repository; hexaship doctor shows the number.

approve-for-me   merge a job without asking you when nothing is left to look at. Only you can switch it on, at a
                 terminal, by typing yes: --said is not enough. Anyone may switch it off.
` + approvalsText + `
Options:
  --said "their words"  the person's own words, written down with the change; never an agent's own

Examples:
  hexaship settings approve-for-me off
  hexaship settings approvals
`},
	"allow-host": {"Let a repo's builds download from one more host", `Usage: hexaship allow-host [<host>]
       hexaship allow-host --remove <host>

A box has no internet. Hexaship fetches package files for it, and nothing else unless you allow a host. A build or
test that needs another host fails, and the job asks you. Only the boxes that build and test get an allowed host,
never an agent's. Without a host it lists what is allowed for the repo of the folder you are in.

Allowing a host: Hexaship downloads files from it for that repository's builds, and the only thing from the box it
sends there is each file's address: no headers, no query, no body, and only GET and HEAD. Anyone who can change the
repository's build can then make it download from that host, and put words of their own in those addresses. It is one
exact name, port 443.

A yes may not be enough: the build has to fetch a file at http://127.0.0.1:3128/_host/<host>/<path>, set in
.hexaship.json on the default branch or this computer's settings. A tool with no setting for its download address
still fails.

Only you can allow one, at a terminal by typing yes, or in the dashboard: --said is not enough, and an agent is
refused. Anyone may take one back.

Options:
  --remove     take a host back
  --job <id>   for the repo of that job, instead of this folder's

Examples:
  hexaship allow-host files.example.org
  hexaship allow-host --remove files.example.org
`},
	"memory": {"See and switch the notes kept for each project", `Usage: hexaship memory
       hexaship memory on|off [--all]
       hexaship memory where home|repo [--all]
       hexaship memory path [--person]

Hexaship keeps plain notes for each project and about you: what you rejected and why, your retry notes, what the review
and the checks sent back. The planner and builder read them before each job, and the reviewer only
what you wrote under "Your notes". They are background, never rules: notes cannot change what a job
or Approve for me may do. Edit the files as you like. A line that looks like a password, token or
key is never written, and a file with one is given to no agent.

Without words it says how the notes stand for the repo in this folder, and shows them.

on|off         keep notes for this repo, or with --all for every repo without a setting of its own
where          home: in ~/.hexaship/memory (the default). repo: in the repo's .hexaship/memory, out of
               git until you remove the .gitignore there, to share them with your team
path           print the project's notes file, or with --person yours

Options:
  --all     change the setting for every repo, not only this one
  --person  your own notes, not the project's

Examples:
  hexaship memory
  hexaship memory where repo
`},
	"mcp": {"Let an agent use Hexaship over MCP", `Usage: hexaship mcp

Serves Hexaship's commands to an agent over MCP (stdio); see docs/agents.md. Each tool runs as a command with no
terminal, so every rule that holds an agent holds here: approving needs the person's own words.

Example:
  claude mcp add hexaship -- hexaship mcp
`},
	"approvals": {"", `Usage: hexaship settings approvals [on|off] [--said "their words"]
       hexaship approvals [on|off]  is the same

` + approvalsText + `
Options:
  --said "their words"  the person's own words, never an agent's own: written down when switching off. Switching on
                        needs a yes typed at a terminal, and --said changes nothing there

Example:
  hexaship settings approvals on
`},
	"version": {"", `Usage: hexaship --version
       hexaship version  is the same

The version, and the commit it was built from.

Example:
  hexaship --version
`},
	"run-job": {"", `Usage: hexaship run-job <id>

Internal: Hexaship runs this itself, in the background, to take one job on. You do not need it; build and resume
start it.

Example:
  hexaship run-job k7mq
`},
	"help": {"", `Usage: hexaship --help
       hexaship <command> --help

Example:
  hexaship approve --help
`},
}
