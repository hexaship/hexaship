# Quickstart: from nothing to a first merged pull request

This guide is for Ubuntu 26.04 on an x86_64 machine. Other distributions are not covered. Windows is not supported. For a Mac with Apple silicon see [macos.md](macos.md).

Do the steps in order. Run every command as your normal user, never with `sudo`. The install line asks for `sudo` itself. To do everything by hand instead, see the [appendix](#appendix-install-by-hand).

## 0. Before you start

You need:

- A GitHub account.
- A repo on GitHub that you can push to. It needs at least one commit on its main branch.
- A project in that repo that is a web app or has tests. The containers hold Go, Node and Python; a repository that asks for [another Node version](settings.md#the-node-version) gets it.
- A Claude subscription (for Claude Code) or a ChatGPT account (for Codex).
- About 10 GB of free disk. The container image is about a 1.2 GB download and about 2.8 GB on disk, more while it is built here if you build it yourself.

**How long the first run takes.** On a fresh Ubuntu machine on a line of about 1 MB/s (8 Mbit/s), on 25-12-2026: the install about 8 minutes (it builds from source), the image download about 25 minutes, preparing the image for your user about 10 minutes, then about 9 minutes from a first small job to its pull request (merging it is up to you). About 80 minutes in all, with the sign-ins, the questions setup asks and the check settings in between. The longest single step is the image download: a faster line makes it shorter, and later runs reuse the image.

Hexaship runs every agent, build and test in a container. It uses **rootless** podman: the container runs as you, not as root, so a break-out does not get your whole machine. Agents never see your home folder, SSH keys or GitHub login. They get no login at all: Hexaship adds your Claude token, or your Codex login, to each model call outside the container.

## 1. Install

```sh
curl -fsSL https://hexaship.dev/install.sh | bash
```

It asks for your `sudo` password once, and only if it needs it: to install packages, or to give your user the ids that rootless containers need. Then, if you are not signed in to GitHub, it runs `gh auth login`: type the code it shows into your browser.

If hexaship.dev cannot be reached, the same script comes from the repo through your `gh` login. On a new machine, install and sign in first, then run the script:

```sh
sudo apt update && sudo apt install -y gh git podman uidmap passt curl
gh auth login
gh auth setup-git
gh api -H 'Accept: application/vnd.github.raw' repos/hexaship/hexaship/contents/install.sh > ~/hexaship-install.sh && bash ~/hexaship-install.sh
```

The script asks for your `sudo` password once, and only if it needs it (here, only when your user has no container ids yet).

What the install does:

- Downloads the latest release and checks it against `SHA256SUMS` (whole, not signed: no signature yet). The release download itself needs only `curl`, and no Go is needed (with `gh` signed in, it uses `gh`). A release still in draft is never installed. Where no release can be downloaded, it builds from source instead, which needs `gh` and Go. Either way the setup after it uses `gh`, so on a first run it installs `gh` and asks you to sign in.
- Installs what is missing with `apt`, and gives your user the ids that rootless containers need. It asks for your `sudo` password once, and only if it needs it.
- Downloads Go into `~/.local/share/hexaship` if yours is missing or too old.
- Builds `~/.local/bin/hexaship`.
- Offers to install Claude Code if you have no coding tool.
- Starts `hexaship setup` (step 2).

You should see: `Built /home/you/.local/bin/hexaship`, then the first question from setup.

If not:

- `curl: command not found`: run `sudo apt install -y curl`, then the line again.
- `Not Found (HTTP 404)` or `could not be reached`: if `gh` is signed out, run `gh auth login`; a 404 means the repo name or path is wrong. Then run the line again.
- Anything else: it says what to fix. Run the line again. That is also how you update.

An agent with no terminal can run it too. Put `HEXASHIP_NO_PROMPT=1` before `bash`. It then asks nothing and never uses `sudo`. If something needs you, it prints every command at once and exits with code 10. It does not start setup.

## 2. Set up

The install starts this for you. To run it again:

```sh
cd ~/code/my-app
hexaship setup
```

It does four things and skips what is already done:

1. **Claude token.** It opens `claude setup-token`. Sign in, and type the code if it asks for one. Setup reads the token it makes and saves it; the token is not shown. If setup cannot read it, it says so and asks you to copy the token and paste it (the paste does not show).
2. **Repo.** In a checkout, it asks whether to work on that one. Otherwise it asks for a folder, or `owner/name` to clone into `~/code`.
3. **GitHub login.** `own` is your `gh` login: pull requests are by you. `app` is a GitHub App of your own: pull requests are by the App, so your yes counts as the review. A login you chose before is checked on this repo. [Step A8](#a8-choose-how-hexaship-signs-in-to-github) compares them.
4. **Check.** It gets the container image. A ready-made one is downloaded from `ghcr.io/hexaship/hexaship-box` when one is published for your version, with no sign-in: the package is public. If it cannot be downloaded, a line says why and setup asks `Build it here instead (about 15 minutes)? [y/N]`. It never builds without your yes: on no it stops and says what to run next. `hexaship setup --build-image` builds without asking. Then an agent reads your main branch and proposes the check settings (`.hexaship.json`). If main has none, they are saved on this computer.

Once the check settings are saved, setup offers a [test drive](#try-the-settings-once): type `yes` to run it, or press Enter to skip it.

You should see `✓ Ready in` and how long it took, any commands to run first under `First, run:`, then how to use Hexaship from your agent and from the command line. If it says `Not ready. Next:` instead, the first step under it is what still stands in the way of a job, for example installing the GitHub App on this repo.

If not: fix what it says and run `hexaship setup` again. To save the token yourself instead, do it as in [step A7](#a7-save-the-claude-token).

Know the limit: the Claude token is good for a year and uses your subscription. It stays on your computer; code inside an agent's container cannot read it, but can make model calls on your subscription while it runs. To revoke it, remove it at claude.ai, Settings, Claude Code. Deleting the file does not revoke it.

## 3. Check the settings

You do not commit anything to start. If your main branch has no `.hexaship.json`, Hexaship keeps the check settings on this computer, in `~/.hexaship/profiles/<owner>/<repo>.json`, and says: `Saved your check settings on this computer. Jobs use them until .hexaship.json is on main; the first job's pull request adds it.`

Open that file and check it. `build` builds your app, `start` starts the web app on `$PORT` (empty if there is no page), `test` runs your tests, `env` holds test values only, never secrets: the file goes into your repo with the first pull request. At least one of `start` and `test` must be set.

The first job's pull request adds the file as `.hexaship.json`. Review it with the change. Once it is on main, main's file is the one used and the one on your computer is ignored.

If `.hexaship.json` is already on your main branch, that one is used. `hexaship doctor` says which is in use.

The settings are proposed from your main branch, and `init` says where each command came from, for example `build   from .github/workflows/ci.yml`:

- What your CI runs comes first: the install, build and test steps of the GitHub Actions workflows that run on pull requests, else on push (not a push of a tag). Lint, deploy, release and image steps are left out, and so are end-to-end and integration test scripts.
- Where CI does not say, `package.json` scripts, `turbo.json` and the `Makefile` do. The lockfile says whether npm, pnpm, yarn or bun installs.
- In a monorepo (pnpm, npm or yarn workspaces, `go.work`, a Cargo workspace) every package is built and tested. A filter to one app is dropped unless your CI reaches the other packages another way. The packages are listed with the proposal.
- A command CI runs only for what changed (`turbo --affected`, `--filter=...[origin/main]`, `nx affected`) is run for the whole repo, because a box has the files and no git history. The source line says so.
- If your app has a start command and the agent's build leaves out CI's, CI's is put before it, and both are named as the source. For an app that starts from its source (no build command), CI's build goes in front of the tests instead: the build runs as part of the tests line, so a build failure shows as a test failure. With no tests it is left out, so that a build is never reported as tests that passed.

This is read line by line, not run, so check it before you use it. A command that only GitHub can fill in (`${{ ... }}`) is not taken. A `.hexaship.json` you have in the folder and have not committed is used only if you say yes when `init` shows it to you at a terminal.

### Try the settings once

```sh
hexaship try
```

It takes your main branch as GitHub has it, with the settings jobs will use, and builds it, runs the tests and starts the app in locked boxes: the way a change is checked. It takes a few minutes, longer the first time. Nothing is sent to GitHub and your checkout is not touched. `setup` and `init` offer the same once the settings are saved; only your typed `yes` runs it, and nobody is asked when there is no person at a terminal.

You should see one line each for `Build`, `Tests` and `App start` (passed, failed or not checked), then what was not looked at. A missing command is `not checked`, never `passed`, and so is a test command whose output does not show that any test ran. Only the start of the app is tried, not its pages: each job writes checks for its own change.

If something failed: it failed on your main branch, before any change. The line under it says where the end of what it printed is kept (`~/.hexaship/try/<owner>/<repo>`, until the next run). Fix the branch or the settings, then run `hexaship try` again.

## 4. Start your first job

Start small. In your repo:

```sh
hexaship build "add a page at /ping that shows the text pong"
```

For a GitHub issue: `hexaship build "#12"` (keep the quotes). To pick the builder: `--with claude` or `--with codex`.

You should see: `Started job <id> with claude.` The job runs in the background. Note the `<id>`.

If not: run `hexaship doctor`. If a job stops and says to choose how Hexaship signs in to GitHub, run `hexaship setup`. Run the command inside your checkout.

## 5. Follow it, and answer questions

```sh
hexaship status
hexaship inbox
hexaship show <id>
```

`hexaship dashboard` shows the same in your browser, on this computer only, and you can answer, approve and stop there.

A job goes: planning, building, checking, needs_you, merging, merged. It can take a long time: even a one-page change can take 20 minutes. `status` shows each job on one line. `inbox` shows the jobs that wait for you. `show` shows everything about one job.

If `inbox` says `needs_you/answer`, read the question, then:

```sh
hexaship answer <id> "your answer"
```

If it says `needs_you/approval`, go to step 6.

If it says anything else, see step 7.

If nothing changes for a long time: the log is `~/.hexaship/logs/<id>.log`.

## 6. Approve

Open the pull request link from `hexaship inbox`. Read the change. Run `hexaship show <id>` to see what was checked and what was not.

The inbox prints an approve command with a version. It is written for agents and ends with `--said "their words"`. At your own terminal, leave that part out:

```sh
hexaship approve <id> <version>
```

Type `yes` when asked.

A change to payments, sign-in, customer data or the pipeline is approved only here or in the dashboard, not through an agent. A change to the pipeline asks first whether it may be pushed (`needs_you/push`): the same command allows that, and asks again later before merging. This stops an agent from passing on your yes; it does not stop a program on your computer that pretends to be you.

You should see each step as it goes, ending with `Merged. Job <id> is done.` Then update your checkout with `git pull`.

If not:

- The main branch moved: the job is checked again. Wait, then approve the new version.
- `GitHub shows a check that failed`: your yes goes by the checks the repo requires (its rulesets and branch protection), each by its latest run. A run that a newer one replaced does not count, and a check the repo does not require only gets a note. Run the failed check again on GitHub, then approve again. When Hexaship cannot read which checks are required, or the repo requires none, every check's latest run counts, and it says so. Approve for me is stricter: any failure waits for you.
- With your own login, `GitHub requires a review before this can merge`: GitHub never lets you approve your own pull request. Ask someone else to approve it on GitHub, then approve again here, or merge it yourself on GitHub.
- GitHub refused the merge: your repo may require a status check that is not there. Your repo's rules apply to Hexaship too.

## Check a change you wrote yourself, or a teammate's

`hexaship check` gives a receipt for a change Hexaship did not build. Run it in your checkout:

```sh
hexaship check              # the branch you are on
hexaship check 12           # pull request 12
hexaship check --branch fix # another branch on GitHub
```

It checks what GitHub has, so push first: it refuses a branch with commits you have not pushed. It runs the same steps as `hexaship watch` does for other people's pull requests: a clean copy of that version, your main branch's check settings, build, tests and app start in locked boxes, then a review of the diff by claude. It takes several minutes.

The receipt says what passed, what failed, what only a person can judge, and what was **not checked**. Nothing writes checks from your description, so it always says that nobody proved the change does what its title or commits claim.

If the version has an open pull request into the main branch, the receipt is also posted there as one comment, rewritten on the next check, as the login you chose with `hexaship init --github own|app`. `--no-post` only prints it, `--json` prints it as JSON. Nothing is approved or merged, and forks are not checked.

### Check everything merged since a date

```sh
hexaship check --since 2026-12-01
hexaship check --since 2026-12-01T09:00:00+08:00
```

This checks your main branch as it is now against how it was just before that date, as one change: one clean copy in locked boxes, one review of the whole difference. You get one receipt: the pull requests covered, each with the risks in its own files, what passed, what failed, the risk of the combined change, and what was not checked. A date starts at midnight on your computer.

- The check settings and rules are the ones the main branch had before the date, never those of the changes being checked.
- The range starts at the newest commit on main with nothing behind it dated on or after your date, and nothing that belongs to the pull requests listed. A commit's date is written by its author, so a commit pushed straight to main with an earlier date may fall before that point and not be checked. The receipt says so.
- A pull request that a later change says it reverted is left out only when its files are as they were before the date. Otherwise it stays covered, marked "said to be reverted", with its risks.
- A pull request merged into another branch that never reached main is listed under not checked. One that is on main but could not be placed, or has so many commits that GitHub does not list them all (250), makes the check fail.
- It is only printed (`--json` for JSON). Nothing is approved, merged, pushed or posted.
- With nothing merged since the date it says so and exits 0. More than 100 merged pull requests are refused. A difference too big to review in full does not pass: choose a later date.

## 7. When something fails

A build or test that fails says why in a sentence or two, with what to do, on the check's `FAIL` line, in `hexaship show <id>` and on the dashboard. When the cause is memory, disk, a host the box cannot reach, another Node or Go version, the box image or podman, it says so. Where the only sign is something the build printed, it says "the output mentions" it, so you can tell it from what Hexaship saw itself. A cause it does not know is not guessed at: you get the exit code. A failure with under 1 GB of disk free, or a box that could not be made when nothing else failed, is left to you and is not sent back to the builder. The end of the command's output is kept in `~/.hexaship/checks/<id>/build.log` or `tests.log`.

| You see | Do |
|---|---|
| `needs_you/connection` | Fix the sign-in it names (`gh auth login`, open `codex` once, or see step A7 to save the Claude token again). Then `hexaship resume <id>`. |
| `Usage limit reached` | Wait, then `hexaship resume <id>`. |
| `needs_you/help` or `failed` | `hexaship show <id>`, then `hexaship retry <id> --note "what to change"`. |
| `interrupted` (for example after a reboot) | `hexaship resume <id>` |
| You do not want the change | `hexaship reject <id> --why "reason"` |
| You want one job to pause | `hexaship stop <id>`, later `hexaship resume <id>` |
| You want everything to stop | `hexaship stop --all`. Lift it with `hexaship resume`, then resume each job. |
| Anything else | `hexaship doctor` |

With the App, a change that needs to edit `.github/workflows` cannot be pushed: the App has no permission for that.

## Use it from your agent

See [agents.md](agents.md) to drive Hexaship over MCP (`hexaship mcp`).

## Appendix: install by hand

These steps do what the install line and `hexaship setup` do, one at a time. When you finish A8, go to step 3.

### A1. Install git, gh and podman

```sh
sudo apt update && sudo apt install -y git gh podman uidmap passt curl
podman info --format '{{.Host.Security.Rootless}}'
```

You should see: `true`.

If not: run `podman info` and read the error. If it names `subuid` or `subgid`, give your user its own range. Check `cat /etc/subuid /etc/subgid` first: if another user already has `100000-165535`, pick the next free block instead, so no two users share one. Then run `sudo usermod --add-subuids 100000-165535 --add-subgids 100000-165535 "$USER" && podman system migrate`.

### A2. Sign in to GitHub

```sh
gh auth login
gh auth setup-git
git config --global user.name "Your Name"
git config --global user.email "you@example.com"
```

In `gh auth login`, choose GitHub.com, HTTPS, and sign in with the browser.

You should see: `gh auth status` says you are logged in.

If not: run `gh auth login` again. `gh auth setup-git` lets git use this sign-in. Hexaship needs that for private repos.

### A3. Install Go

The version must be at least the one in `go.mod` (1.27.3).

The commands below are for x86_64. If yours differs, or `go.mod` has moved on, `scripts/install.sh` (step A5) prints these commands for your processor and that version: run what it prints.

```sh
curl -fLO https://go.dev/dl/go1.27.3.linux-amd64.tar.gz
sha256sum go1.27.3.linux-amd64.tar.gz
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf go1.27.3.linux-amd64.tar.gz
echo 'export PATH=/usr/local/go/bin:$PATH' >> ~/.profile
export PATH=/usr/local/go/bin:$PATH
go version
```

You should see: `go version go1.27.3 linux/amd64`. `sha256sum` should print the same sum that https://go.dev/dl/ lists for that file; if it differs, delete the file and download again.

If not: run `which go`. An older Go may be first on your PATH.

### A4. Install a coding tool

Claude Code:

```sh
curl -fsSL https://claude.ai/install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
claude --version
```

Codex works too. Install it as described at https://developers.openai.com/codex/cli, then run `codex login` and choose your ChatGPT account. An API key is not used.

- One tool is enough.
- With both installed, one builds and the other reviews. You then need the Claude token (step A7) as well as the Codex sign-in.
- If `claude` is installed at all, you need the Claude token.

You should see: a version number. The Claude installer may warn that `~/.local/bin` is not in your PATH. The `export` line covers this terminal, and Ubuntu adds it the next time you log in.

If not: run the `export` line again.

### A5. Get Hexaship and build it

```sh
gh repo clone hexaship/hexaship ~/hexaship
~/hexaship/scripts/install.sh
```

You should see: a list of `ok` lines, then `Built /home/you/.local/bin/hexaship`.

If not: each `missing` line has the command that fixes it. Run it, then run the script again. If the script warns about your PATH, run the line it prints. To update later: `git -C ~/hexaship pull && ~/hexaship/scripts/install.sh`.

### A6. Check the machine and build the image

```sh
hexaship doctor --install
```

This downloads the ready-made image if it can (step 2 says when). Else it says why and asks before building it here: give a build 15 minutes or more. With no terminal it stops instead; `hexaship doctor --install --build-image` builds without asking. It then prepares the image for your user, once, which takes 10 to 15 minutes on a small machine.

You should see: `✓` for `Git`, `GitHub sign-in`, `Containers` and `Coding agents`. Any `x` line is a fix to make now.

The last line will most likely be `Not ready. Next: hexaship setup`, or `Not ready. Next: hexaship init --github own (or --github app)`. That is expected here: this path has not saved the Claude token or chosen a GitHub login yet, and Hexaship only says `Ready.` when nothing stands in the way of a job. Step A7 clears the first and step A8 the second. `Next: hexaship setup` is the interactive way to do both, and A7 is its manual equivalent. When both are done, the last line is `Ready. Next: hexaship init` (or `Ready. Next: hexaship build "what you want"` when your repo already has check settings, step 3).

Other `Not ready` endings: the fix a failed or timed-out check names; the App's install link (the `! Repository` line); or running `doctor` inside your checkout. A computer with only Codex has no Claude sign-in to miss. `hexaship doctor --verbose` has the details of both sign-ins.

If not: fix each `x` line and run `hexaship doctor` again. A line that says `timed out` was not checked, it did not answer in time: run `hexaship doctor` again. If the image build fails, run `hexaship doctor --install --build-image` again. It needs internet access.

### A7. Save the Claude token

Skip this step if `claude` is not installed.

```sh
claude setup-token
```

Sign in as it asks. It prints a token that starts with `sk-ant-oat`. Copy it. Then:

```sh
hexaship init --claude-token-file -
```

Paste the token, press Enter, then Ctrl-D.

You should see: `✓ Claude sign-in  saved in /home/you/.hexaship/claude.token, readable by you alone`.

If not: paste only the token, on one line. Long tokens can wrap when copied. Remove any line break.

Know the limit: the token is good for a year and uses your subscription. It stays on your computer; code inside an agent's container cannot read it, but can make model calls on your subscription while it runs. To revoke it, remove it at claude.ai, Settings, Claude Code. Deleting the file does not revoke it. More in [ARCHITECTURE.md](../ARCHITECTURE.md), rule 3.

### A8. Choose how Hexaship signs in to GitHub

Hexaship pushes branches and opens pull requests. It can do that as you, or as a GitHub App of your own. Pick one. You can change it later by running the other command.

| | Your own login (`own`) | A Hexaship App (`app`) |
|---|---|---|
| Setup | Nothing more: it uses the `gh` sign-in from step A2 | You create an App once, in a browser on this computer |
| Pull requests are by | you | the App |
| Your yes | merges when the repo needs no review, or someone else approved | counts as the review, then merges |
| Works on | any repo you can push to | only repos you install the App on |

Alone on your own repo with no review rule: choose **own**. If your repo needs an approving review before merging, choose **app**, or have someone else approve each pull request.

Go to your checkout first. Its `origin` must be the GitHub repo.

```sh
cd ~/code/my-app
```

#### A8a. Your own login

```sh
hexaship init --github own
```

#### A8b. Or a Hexaship App

Run this on a computer with a browser, signed in to GitHub:

```sh
hexaship init --github app
```

It prints a link and opens it. On GitHub, check the name and click **Create GitHub App**. The App is private, so it can only be installed on the account that owns it: run this inside your checkout, and for a repo in an organization it is made under the organization, because creating an App for an organization needs an owner of that organization; installing it does too. If you are not one, choose **own**, or ask an owner for an App you can import with `--app-env` (below). Back in the terminal it prints `Install the App on this repo: <link>`. Open that link, choose **Only select repositories**, pick your repo, click **Install**. Then run `hexaship init --github app` again: it now says the App is installed.

The App asks for metadata read, contents write and pull requests write, nothing else. An App made by an earlier Hexaship also had issues write; it was never used, and you can set Issues to No access in the App's settings on GitHub.

Already have a Hexaship App (an `app.env` file with `GITHUB_APP_ID`, `GITHUB_APP_SLUG`, `GITHUB_APP_KEY` and its `.pem`)? Use `hexaship init --app-env <path to app.env>` instead, then delete your copy: Hexaship keeps its own.

#### What you should see (both)

- `✓` lines for the tools.
- A `Repository` line that names the login in use and what it can do in this repo.
- Proposed check settings. An agent reads your main branch to write them, so this takes a while. If main has no `.hexaship.json` they are saved on this computer ([step 3](#3-check-the-settings)). If your repo already has one, it says `already exists, left as it is`.

If not:

- The `Repository` line says the main branch `requires a review` and you chose own: your yes cannot merge alone. See step 6, or run `hexaship init --github app`.
- `not installed on`: open the link it prints and install the App on this repo.
- A profile error: run `hexaship doctor`, then run `hexaship init` again.

## PATH

If the folder `hexaship` is in is not on your PATH, the installer adds one line ending `# added by hexaship` to your shell's startup file (in fish it only tells you the command). To stop that, set `HEXASHIP_NO_MODIFY_PATH` to any non-empty value other than `0`, such as `1`. [Update and uninstall](update-and-uninstall.md) says how to remove the line.

## More

- [Update and uninstall](update-and-uninstall.md)
- [What leaves your machine](what-leaves-your-machine.md)
- [Get help](support.md)
