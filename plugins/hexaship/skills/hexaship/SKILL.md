---
name: hexaship
description: Install Hexaship, set it up and run a first job. Use when the person asks to install, set up or use Hexaship.
---

# Hexaship

Hexaship plans, builds, tests and reviews a change in containers, opens a pull request and asks the person for a yes.

## Rules

- Never run `sudo`. Never ask for, read or type a password.
- Never run `claude setup-token`. Never read, print, copy or pass the Claude token, and never open `~/.hexaship/claude.token`. If the person pastes a token into the chat, do not use it. Tell them to revoke it and make a new one in their own terminal.
- Never approve a job, or lift a stop on everything, on your own judgement.

## 1. Install

If `command -v hexaship` or `~/.local/bin/hexaship version` works, go to step 2.

The install needs `gh`, signed in: the setup after it uses it. If `gh auth status` fails, ask the person to run these in their own terminal, then wait until they say it is done. It is usually the only `sudo` the install needs on a new Ubuntu:

```sh
sudo apt update && sudo apt install -y gh git podman uidmap passt curl
gh auth login
gh auth setup-git
```

Then run this as it is. Your shell has no terminal, so keep `HEXASHIP_NO_PROMPT=1`.

```sh
f=$(mktemp)
{ curl -fsSL https://hexaship.dev/install.sh -o "$f" && head -n 1 "$f" | grep -q '^#!' ||
    gh api -H 'Accept: application/vnd.github.raw' repos/hexaship/hexaship/contents/install.sh >"$f"; } &&
  head -n 1 "$f" | grep -q '^#!' && HEXASHIP_NO_PROMPT=1 bash "$f"
code=$?
rm -f "$f"
echo "exit=$code"
```

- `exit=0` with a line `Installed: <path> (<version>)`: go to step 2.
- `exit=10`: the person must act. Show them the lines under `Run this yourself, then run the install line again:` exactly as printed. They run `sudo` lines and `gh auth login` in their own terminal. A line with no `sudo` and no questions, such as `gh auth setup-git`, they may run here by typing `!` before it. Wait until they say it is done, then run the install again. Repeat until `exit=0`.
- Anything else: show the output and stop.

## 2. Setup, done by the person

Skip this if Hexaship is already set up in this repo: `~/.local/bin/hexaship doctor` has a `Check settings` line and shows no `x` line. If a check says it timed out, run `doctor` again before deciding.

Ask the person to run this in their own terminal, inside the repo they want changed:

```sh
~/.local/bin/hexaship setup
```

It takes the Claude token (from `claude setup-token`), chooses the GitHub login and gets the image. If it cannot be downloaded it asks them before building it, which takes about 15 minutes. Wait for them to say it is done.

If there is no `setup` command, use the parts:

1. The person, in their own terminal: `claude setup-token`, then `~/.local/bin/hexaship init --claude-token-file -` (paste, Enter, Ctrl-D).
2. The person, in their own terminal, in the repo: `~/.local/bin/hexaship init --github own` (their `gh` login) or `--github app` (a GitHub App of their own). The choice is theirs, so do not run this for them.
3. `~/.local/bin/hexaship doctor --install` gets the image. Run it in the background and poll. If it stops with nothing built, tell the person why and ask whether to build it here (about 15 minutes). Only on their yes run `~/.local/bin/hexaship doctor --install --build-image`.

## 3. Check

Call the `doctor` tool. If you have no Hexaship tools, the server did not start before the install: ask the person to type `/mcp`, pick `plugin:hexaship:hexaship` and reconnect. A check with `timed_out` true was not checked, so run `doctor` again rather than fixing anything. Fix what `doctor` reports missing. The rules above still hold.

Jobs are built in the folder Claude Code was started in. If that is not the repo, ask the person to start Claude Code there.

## 4. Check the settings

Hexaship reads `.hexaship.json` from the main branch on GitHub. While it is not there, it uses a file on this computer: `doctor` says `local: <path>` in `profile`. Show the person that file and check it with them: `build`, `start` and `test` are right, and `env` holds no secrets. Do not commit or push it yourself: the first job's pull request adds it. Edit the file only if they ask.

## What keeps the repo from being provable

When the person asks what the repo is missing (tests, CI, review rule), call `doctor` with `repo: true` (`quick: true` skips the test run) and tell them the findings in order. Only if they want issues, call it with `suggest: 3`, show them the whole plan, and only on their yes run `~/.local/bin/hexaship plan approve <id> --said "<their own words>"`. Never write `said` yourself, and never change repo settings for them.

## 5. First job

1. If the person typed text with the command (`/hexaship <text>` or `/hexaship:hexaship <text>`) and it asks for a change to their code, not to install, set up or check Hexaship, that is the change: call `build` with their words as `request`, without asking again. Otherwise ask them for one small change and call `build` with their words as `request`. It returns a job id at once.
2. Follow it with `status`, `inbox` and `show`. A job can take 20 minutes or more, so do not poll in a tight loop.
3. If it waits for an `answer`, put the question to the person, then call `answer` with their reply.
4. If it waits for `approval` with `checks` set, GitHub's own checks are not green: tell the person what `reason` says and do not ask for a yes yet.
   If it waits for `approval` without `checks`, call `show`, give the person the pull request link (`pr_url`) and ask whether to merge. Only if they say yes, call `approve` with `commit` taken from the command in `next`, and `said` set to their own words, quoted exactly. Never write `said` yourself. A new commit cancels a yes, so ask again.
   If the job has `person_only` set, or waits on `push`, `approve` is refused for you: ask the person to approve at their terminal or dashboard, with what `next` says.
5. For `help`, `connection` or a failed job, `next` says what to run.

Without the tools, the same steps are commands with `--json`, such as `~/.local/bin/hexaship status --json`.
