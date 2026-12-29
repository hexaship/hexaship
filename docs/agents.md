# Driving Hexaship from an agent

Hexaship plans, builds and checks a change in a container, opens a pull request and asks the person for a yes. An agent can drive
all of it with the `hexaship` commands and `--json`, or over MCP. Both are the same thing: every MCP tool runs the command of the
same name with `--json` and returns what it printed. Nothing is possible over MCP that is not possible on the command line.

## Install from your agent

**Claude Code.** In a session started in the repo you want changed:

```
/plugin marketplace add hexaship/hexaship
/plugin install hexaship
/hexaship
```

The plugin adds the MCP server and the `/hexaship` skill (full name `/hexaship:hexaship`). The skill installs Hexaship, hands you
every `sudo` line and sign-in, and walks you to a first job. It never touches your Claude token. Setup uses your GitHub sign-in, so sign in
first (`gh auth login`, then `gh auth setup-git`; on a new machine install `gh` first with
`sudo apt update && sudo apt install -y gh git`); with no SSH key for GitHub, start Claude Code with
`CLAUDE_CODE_PLUGIN_PREFER_HTTPS=1`.

**Codex.** Install Hexaship in your own terminal:

```sh
curl -fsSL https://hexaship.dev/install.sh | bash
```

It ends by starting setup. If you see a curl or syntax error instead, nothing was installed: the
[quickstart](quickstart.md#1-install) has another way in through `gh`. Then add the server:

```sh
codex mcp add hexaship -- hexaship mcp
```

If Codex cannot find `hexaship`, use `~/.local/bin/hexaship` in place of the second `hexaship`. Then start Codex in your repo
and paste:

```
Set up Hexaship in this repo with me and run a first job. Follow these rules.
- Never run sudo. Never ask for or read a password.
- Never run claude setup-token. Never read, print or pass the Claude token or ~/.hexaship/claude.token.
- If hexaship is missing, run exactly this. Ask me to let it run outside the sandbox.
    f=$(mktemp)
    { curl -fsSL https://hexaship.dev/install.sh -o "$f" && head -n 1 "$f" | grep -q '^#!' ||
        gh api -H 'Accept: application/vnd.github.raw' repos/hexaship/hexaship/contents/install.sh >"$f"; } &&
      head -n 1 "$f" | grep -q '^#!' && HEXASHIP_NO_PROMPT=1 bash "$f"
    code=$?
    rm -f "$f"
    echo "exit=$code"
  It is installed only on exit=0 with a line that starts "Installed:". Exit 10 means I must act: show me the lines under
  "Run this yourself", wait, then run it again. Any other exit: show me the output and stop.
- If this repo is not set up yet, ask me to run ~/.local/bin/hexaship setup in my own terminal. Wait until I say it is done.
- Check with the doctor tool. Show me the check settings file it names. Do not commit it; the first job's pull request adds it.
- Start one small job I choose with build. Follow it with status, inbox and show. Put its questions to me and pass my reply to answer.
- At approval, show me the pull request link and ask. Call approve only if I say yes, with my own words quoted exactly as said.
```

**Grok.** Install Hexaship in your own terminal with the `curl` line above, then add the server:

```sh
grok mcp add hexaship -- hexaship mcp
```

If Grok cannot find `hexaship`, use `~/.local/bin/hexaship` in place of the second `hexaship`. Then start Grok in your repo and
paste the prompt above, under Codex. Its rules are the same for Grok: never `sudo`, never a password or the Claude token, and a
job is approved only when you say yes, with your own words.

Grok can also load the Claude Code plugin, which adds the server and the `/hexaship` skill in one go. Use it in place of
`grok mcp add`, not with it. Git needs your sign-in first, as for Claude Code:

```sh
grok plugin marketplace add hexaship/hexaship
grok plugin install hexaship
```

Grok asks you to trust the plugin; say yes once you have read what it adds. Where the skill says `/mcp`, type `/mcps`.

## Connect

With the plugin above, the server is already added. Otherwise:

Start the server in the repo you want changed; jobs are built there.

```sh
cd ~/code/my-app
claude mcp add hexaship -- hexaship mcp       # Claude Code
grok mcp add hexaship -- hexaship mcp         # Grok
```

Any MCP client that speaks stdio works. The server is `hexaship mcp`, with the repo as its working folder:

```json
{ "mcpServers": { "hexaship": { "command": "hexaship", "args": ["mcp"], "cwd": "/home/me/code/my-app" } } }
```

Before the first job, the person runs `hexaship init` in the repo, and `hexaship doctor` (or the `doctor` tool) says what is missing.

## Tools

| Tool | Command | Arguments |
|---|---|---|
| `build` | `hexaship build "<request>" --json` | `request`, or `ticket` (a GitHub issue number); `with`: `claude` or `codex` |
| `status` | `hexaship status --json` | |
| `inbox` | `hexaship inbox --json` | |
| `show` | `hexaship show <id> --json` | `id` |
| `answer` | `hexaship answer <id> "<answer>" --json` | `id`, `answer` |
| `approve` | `hexaship approve <id> <commit> --said "<their words>" --json` | `id`, `commit`, `said` (all needed) |
| `reject` | `hexaship reject <id> --why "..." --json` | `id`, `why` |
| `retry` | `hexaship retry <id> --note "..." --json` | `id`, `note` |
| `stop` | `hexaship stop <id> --json`, or `stop --all` | `id`, or `all: true` |
| `resume` | `hexaship resume [<id>] --json` | `id`; without it, `said` (lifting a stop on everything is the person's call) |
| `doctor` | `hexaship doctor --json`, or `doctor --repo` | `repo` ([repo check](repo-check.md)); with it `quick`, `suggest` (a number of issues to plan) and `suggest_extras` |

Each result is the command's JSON. A result with `"error"` is marked as a tool error and says what to do instead. `_meta.exitCode`
is the command's exit code: 0 done, 1 failed or refused, 2 wrong use. A call that was cut off (after 10 minutes, 30 for the repo check, or cancelled)
says that what it did is not known: run `show` before trying again. Calls run side by side, and a client may cancel one.

The server refuses, before anything runs, arguments a tool does not list, an id or commit that is not one plain word, and a
request or answer that starts with `-` (rephrase it). Free text such as `said`, `why` and `note` is passed whole, so it can
never become an option.

## A job, start to end

1. `build` with a request in plain words. It returns the job id at once; the work goes on in the background.
2. `status` or `show` until the job's state is `needs_you`. `inbox` lists every job that waits, what it asks and the command
   that answers it. A job with `"queued": true` waits for a free slot and starts by itself ([settings](settings.md)); `reason`
   says why, and nothing needs doing.
3. If it waits for an `answer`, the planner asked something only the person can decide: ask them, then `answer` with their reply.
4. When it waits for `approval`, `show` gives the pull request link (`pr_url`) and, in `next`, the exact command with the version
   that was checked. Show the person the link and ask. If they say yes, `approve` with the version from `next` as `commit` and
   their own words, quoted exactly, as `said`. If the job has `checks` set (`pending`, `failed`, `unknown` or `moved`), GitHub's
   own checks on the pull request are not green yet: tell them what `reason` says and do not ask for a yes. If the job has
   `person_only` set (payments, sign-in, customer data or the pipeline), you cannot approve it: give the person the dashboard
   link in `next`. A job waiting on `push` is a change to the pipeline that is not on GitHub yet; only they can allow it there.
5. If it waits for `help` or failed, `retry` with a note, or `reject` to close the pull request and stop. If it waits for
   `connection` (a sign-in or a limit), the person fixes that, then `resume` the job. `next` always says what to run.

## What only the person can do

- **Approve.** Refused without `said`, for any version but the one that was checked (a new commit cancels a yes), and always
  inside a Hexaship agent's box. `said` must be the person's words, never yours. Every approval is recorded with them
  (`hexaship decisions`), marked as relayed.
- **Approve payments, sign-in, customer data and pipeline changes, and allow a pipeline change to be pushed.** At a terminal or
  in the [dashboard](#dashboard) only. `approve` from an agent is refused and says to ask you to approve at your terminal or dashboard; it gives no address. This stops an agent from passing on your yes; it does not stop a program on your computer that pretends to be you.
- **Lift a stop on everything** (`resume` without an id), with their words in `said`.
- **Switch on [Approve for me](settings.md#approve-for-me)** (`hexaship settings approve-for-me on`). It is not an MCP tool, and it
  needs a person typing at a terminal: `--said` does not switch it on. Ask them to run it themselves.
- Never approve, or lift a stop, on your own judgement, even when the checks are green.

## Without MCP

The same steps work as commands with `--json`; `hexaship --help` lists them all, and `hexaship <command> --help` has its arguments and its rule for `--said`. With no terminal attached, a command that needs
the person says so and prints the exact command to run once they have answered.

## Dashboard

`hexaship dashboard` serves a page at `http://127.0.0.1:7410/` (`--port` picks another) until you press Ctrl-C, and prints a link
to it with a one-time key. Open that link once, in your browser; to open the page again elsewhere, stop the dashboard and start it
again for a new link. It is for the person:
the jobs with the ones that wait for you first, each job's story, what was and was not checked, and the settings in
[config.json](settings.md).

Where a job waits, the person acts in the page: answer, approve (their own words typed, recorded as said, for the one checked
version shown), reject, retry with a note, stop and resume. Each of these runs the command of the same name, with no terminal, so
the page holds no rules of its own. An agent should use the commands, not the page; each job keeps its command under
"For agents".

The page listens on this computer only. A change also needs a token that this run of the dashboard gives only the page opened
with the printed link: the page trades the link's one-time key for it, and the key is in the part of the address a browser never
sends to a server. So a web page on another site or on another port of this computer cannot make a change, and neither can a
program that only fetches the page: the page itself holds no token. The key works once, so whoever opens the link first has the
page. Reading jobs needs no token. The browser keeps the token on disk, in its storage for this address; it stops working when the dashboard stops. Anyone who
can already run programs as you on this computer can read that storage or run the commands themselves, and one that sees the
printed link (for example the program that started the dashboard) can open it first.
