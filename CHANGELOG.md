# Changelog

## 0.1.3 (unreleased)

### Fixed

- Every package and agent box now waits until its in-box proxy connector listens before it runs its command. A first fetch could ask a moment too early and see a connection closed, on Linux too.
- **Mac:** a box's way out is now a unix socket made by a small relay container in a Podman volume for that run, which forwards it to Hexaship's proxy on the Mac's loopback. The box mounts the volume where Linux mounts its socket and has no network at all, as on Linux. This replaces the bridge over `podman exec`, which could drop large parallel downloads. Tested on Linux with `HEXASHIP_TEST_GOOS=darwin`; it waits for a real Apple silicon Mac (docs/macos.md).
- **Model calls need a login stand-in made for each run, on Linux too.** A box gets a random stand-in instead of a fixed placeholder, and the model relay refuses any call that does not carry it, so another program that reaches the proxy's port cannot spend your AI allowance.

## 0.1.2

For Linux (amd64, arm64) and Mac (Apple silicon). Released through the release gate (docs/releasing.md); its report for this commit is attached to the release.

### New

- **Test drive.** Once your check settings are saved, `hexaship setup` and `hexaship init` offer to build, test and start your main branch once in a box, the way a change will be checked. It runs only if you type yes, sends nothing to GitHub, and says what passed, what failed and what was not checked. Run it any time with `hexaship try`.
- **Commands from your CI.** `hexaship init` takes the install, build and test commands from your repository's GitHub Actions workflows, and says which file each came from. Without CI it reads `package.json`, `turbo.json` and the `Makefile`, and the lockfile says which package manager installs.
- **Memory that fits the repository.** The box that builds and tests gets a limit worked out from what the repository is built with and how big it is, within what your computer has free. `hexaship doctor` shows the number and why; `hexaship settings check.memory_mb` or the dashboard sets your own. No repository gets less than the old fixed 4 GB, unless you set less.
- **A failed box says why.** When a build or test fails, or a box cannot be made, you get what went wrong and what to do in a sentence or two: memory, disk, a host the box cannot reach, another Node or Go version, a missing image, podman not ready. It says where the output is. What your build printed is only ever called what "the output mentions", never Hexaship's advice. A cause it does not know is not guessed at.
- **A blocked host is asked about.** When a build or test needs a host Hexaship does not fetch from, the job says which host, what tried to reach it and what allowing it means. Only you can allow it, with `hexaship allow-host <host>` at a terminal or on the job's page in the dashboard, for that repository only; `--remove` takes it back. Hexaship then downloads its files for the boxes that build and test, never an agent's, with no connection from the box to the host. A yes may not be enough: the build has to ask for them at Hexaship's local address, and a tool with no setting for that still fails (docs/settings.md, "Downloads from another host").
- **Database migrations on a fresh database.** With a `migrate` command (and a `rollback`) in the check settings, a change is checked against a throwaway Postgres inside the check box: main's migrations, the change's on top, the change's again (it must change nothing), a rollback and migrate again (the same schema must come back), then main's tests on the migrated database. Each step is a line of the receipt; with no migrate command the receipt says migrations were not checked. For plain SQL (`*.up.sql` and `*.down.sql`), `hexaship init` proposes the commands. Prisma is next (docs/settings.md, "Database migrations").
- **Check everything merged since a date.** `hexaship check --since 2026-12-01` checks all of it as one change and prints one receipt: the pull requests covered, what passed, what failed, what was not checked and the risk. It merges, pushes and posts nothing.
- **Watch main after a merge.** For 30 minutes after a merge Hexaship made, it reads main's CI runs, deploy workflows, deployments and commit statuses for the merge commit, and asks a health URL you set per repo. All green: the job says "Watched 30 minutes, all green." Something red, still running or unreadable: the job stays in `hexaship inbox` with what it found and a link, until `hexaship dismiss <id>`. Read-only, and it survives a restart. `hexaship settings merge-watch` and `health-url`, or the dashboard. A cancelled run is told at the end, not as an alarm. A pull request someone else merges is not watched yet.

### Fixed

- In a monorepo, `hexaship init` no longer proposes a build or tests for one app only: a pull request that changes another package is built and tested too. The packages are listed with the proposal.
- A command your CI runs only for what changed (`turbo --affected`, `--filter=...[origin/main]`, `nx affected`) is run for the whole repository: a box has no git history to tell what changed. The source line says so.
- When there is a start command and the proposed build leaves out what CI builds, CI's build goes before it; for an app that starts from its source, it goes before the tests; with no tests, it is left out, so a build is never reported as tests that passed.
- A box that could not be made (no room on disk, the image gone) counts as not tested, and is not sent back to the builder as a failure of the change. Nor is a build or test that fails with under 1 GB of disk free.
- A repository that asks for another Node version (`.nvmrc`, `.node-version` or `engines.node` on the main branch) gets it: your computer downloads the official release once, checks it against a fixed sha256 and lets the boxes read it. A version Hexaship has no download for stops the checks with a message that says what to change. An exact version that is not to be had runs on a newer one of the same major, and the check says which.
- A build or test killed for lack of memory says so, with the setting to change, and is not sent back to the builder.
- Tests can no longer touch the repository they are run from: git's repository variables (`GIT_DIR` and the rest, as set under `git rebase -x` or a hook) and your global git config are cleared before any test runs. Hexaship's git commands on your own repository, and its fetches, now use a `GIT_CONFIG_GLOBAL` you set; before, they ignored it.

## 0.1.1

For Linux (amd64, arm64) and Mac (Apple silicon). Released through the new release gate (docs/releasing.md); its report for this commit is attached to the release.

### New

- **Roles.** Choose the agent and model that plans, builds and reviews, from the live model list, and add your own instructions for each role. The receipt and the pull request name the instructions used. Change them in `hexaship setup`, `hexaship settings` or the dashboard's Settings pages. With nothing chosen, 0.1.0's behaviour holds: when Claude Code and Codex are both ready, the other one reviews.
- **Your repository's rules.** Hexaship reads the repository's CI and pull request rules and follows them, in the work and in the pull request description. Lines only an owner may write are never written; Hexaship asks for them.
- **Project memory.** Plain notes per repository, which you can read and edit: conventions learned, and why a job was rejected or sent back. Later jobs get them. Stored on your computer, never with logins, and can be turned off (`docs/memory.md`). What a change's own code prints is never kept, and the independent reviewer reads only your own notes.
- **Progress.** `hexaship approve` says at once that it is checking, then each step; the dashboard's job page shows the step running now while a job is checking or merging.

### Fixed

- A job checked again keeps the lines you added to its pull request description. A line you wrote for an older version is kept but never counts for the new one: Hexaship asks again, and Approve for me leaves that merge to you.
- Approve for me does not merge when the repository's rules cannot be read.
- No message says the box image is private any more; it is public, and the download is checked against its pinned digest. A rate limit has its own message.
- docs/support.md: issues for bugs and questions, security reports through SECURITY.md.
- Two of Hexaship's own git safety tests failed on a Mac: they moved the folder Podman finds its machine through. They now plant the hostile git config in every place git reads a person's own config from and run in full on a Mac. Tests only; Hexaship itself is unchanged.

### Good to know

- Pull requests to Hexaship itself are now checked on GitHub-hosted runners, Linux (x64, arm64) and macOS.
- On the first check after upgrading, a pull request description written by 0.1.0 can keep some of 0.1.0's text.
- **Mac:** the box's way out is still the 0.1.0 bridge. Large parallel downloads through it may fail on a Mac; a change to Podman's own network is tested on Linux and waits for a real Mac.

## 0.1.0

The first release, for Linux (amd64, arm64) and Mac (Apple silicon). Linux is where it is tested most. On one M3 MacBook Pro (28 and 29-12-2026) the one-line install, setup and the download of the ready-made Apple silicon image worked, a job opened a pull request, and the container tests of the box and the check passed, apart from one test-only failure.

**Known issue on a Mac:** in a test where Codex builds and Claude reviews, Claude sometimes finds no git repository in its box; the cause is not known yet. Hexaship's own review reads plain files, not git, and a reviewer that could not read the change never passes it.

### What it does

- Turns a goal into milestones and tickets on GitHub, and keeps the ticket up to date.
- Runs Claude Code or Codex on a job inside rootless containers, then builds, reviews and checks the change before it opens a pull request. A failing or unrun check never shows as passed or merges.
- Nothing merges without your yes, for the exact version you saw. "Approve for me" can merge fully clean jobs; it is off by default.
- Tests incoming pull requests and recommends what to do; it approves only when you switch that on, at a terminal by typing yes.
- Says what only you may decide by what a change does, not only where it is: an `author` page is not sign-in, lesson text is not customer data. Two more kinds: a change that may add a secret (a key file, or a line that looks like a key or password), and a database change that alters or removes data already stored, told apart from one that only adds.
- Works with your own GitHub login or with a Hexaship App of your own.
- Queues jobs, caps how many run at once, and lets you set the box sizes.
- A dashboard: a jobs list and a job page laid out like GitHub pull requests, in light and dark, plus the inbox and settings. With no jobs yet, it shows how to connect your agent.
- `hexaship setup` asks which agent runs your jobs when Claude Code and Codex are both installed: Claude, Codex or both (one builds, the other reviews). One agent alone builds and checks its own work, and the receipt says so.
- When a check is stopped by the box itself (out of disk space or file watchers, or a mounted folder it may not replace), it is not sent back to the builder; `hexaship retry` checks the same version again.
- When the app never answers in its check, the receipt says how it was started and what it printed.
- When a change moves the base image or the runtime version (a Dockerfile's `FROM` or the `ARG` it reads, a Compose `image:`, `.nvmrc`, `go.mod`'s `go` line, `package.json`'s `engines` node or `packageManager`), the receipt says no check built it, since the box builds on its own image, and names any workflow that builds images. Only you decide on it.
- A review passes only when the reviewer says it read the change. One that says it could not read it, or does not say, is not a pass.
- Can be driven from Claude Code, Codex or any agent over MCP.
- `prisma generate` works in a box: Hexaship fetches Prisma's engine files for it, downloads only, as it does for packages.
- `hexaship doctor`, `init` and `setup` say what is missing, and `doctor --repo` says what keeps changes from being proven.

### Good to know

- A check copies the change under Hexaship's folder (`~/.hexaship/work` by default), not the temp folder, which is a small RAM disk on many Linux systems. A big monorepo's install can need several gigabytes there.
- Package stores live on the box's cache volume, not its 512 MB home folder, including pnpm 9's when a repo pins it with `packageManager`, so a big pnpm monorepo installs.
- Turborepo runs in a box with `TURBO_ENV_MODE=loose`, so a task such as `prisma generate` before the tests keeps the box's registry and cache settings. A turbo task that reads a variable its `turbo.json` does not name can then pass the check and fail a strict CI: set `TURBO_ENV_MODE` to `strict` in the check settings' `env` to match CI.
- In a repo with a build step, the app's start command runs from the build output folder, which is what setup proposes. If you wrote a start command by hand that reads files from the project folder, name them by their full path under `/work`.

### Safety

- Agents never get your AI or GitHub login: model calls go through a relay, and `claude` runs on a setup token you make.
- Known token and key shapes are removed from job logs and from what commands print. The interactive steps of setup and doctor (`gh repo clone`, `gh auth refresh`) are a deliberate exception: they get your terminal itself. Setup runs `claude setup-token` on a terminal of its own, saves the token and keeps it off the screen; if it cannot read the token, `claude` gets your terminal and you paste it.
- A box never sees unpushed history.
- The dashboard gives the token its page acts with only through a one-time link printed in the terminal, never in the page itself.

### Install

- On a Mac (Apple silicon) the same line hands over to the Mac installer, which never uses `sudo`: [docs/macos.md](docs/macos.md). An Intel Mac is refused.
- One line installs it on Ubuntu, downloading a release and checking it against SHA256SUMS, or building from source when no release can be downloaded. The release download itself needs only `curl`, so a clean Ubuntu with neither `gh` nor Go installs from the release (with `gh` signed in it uses `gh`). The release install path was tested with a stand-in release before v0.1.0. On a first run, when `gh` is not installed or signed in yet, the installer first looks without it, then asks again with `gh` once you have signed in, so the release is still used rather than a source build. A named release (`HEXASHIP_VERSION`) that is still a draft is refused. The steps after the install still use `gh`.
- SHA256SUMS shows the download is whole, not who made it. Signing and attestation are not done yet.
- The box image is downloaded by a pinned digest when one is published, and built on your computer otherwise.

License: Apache-2.0.
