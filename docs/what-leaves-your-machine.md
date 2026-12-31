# What leaves your machine

Hexaship runs on your computer. There is no Hexaship server holding your code or jobs. Your code does leave: to GitHub, and to the AI providers whose models read it.

## What is sent, and where

| Where | What | How |
|---|---|---|
| GitHub | Job branches, commits, pull requests, reviews and merges. After a merge, reads (`GET`) of the merge commit's check runs, workflow runs, deployments and commit statuses, every 30 seconds for the first 5 minutes of the watch window, then once a minute. Status comments on the issue a job came from, which closes when the pull request merges. Plans as milestones and issues, after your yes. Reviews of other pull requests, if you switch approvals on. The receipt `hexaship check` posts on a pull request: check results, the reviewer's summary and what was not checked (`--no-post` keeps it here; `check --since` is never posted). | `git` and `gh` on your computer. Creating the App and its one-hour tokens calls the GitHub API directly. |
| Anthropic (Claude) | Your request and answers, the [notes Hexaship keeps](memory.md) for the project and about you, and whatever the agent reads or prints: code, diffs, test output. | Claude Code in a box, through a relay on your computer that passes only model calls and adds your Claude token to each one. The token never goes into the box. |
| OpenAI (Codex) | The same, when Codex builds or reviews. With both tools installed, one builds and the other reviews, so both providers see your code. | The relay adds your Codex login on your computer. |
| Your health URL | After a merge Hexaship made, for the watch window (30 minutes unless you change it), one plain `GET` every 30 seconds to the address you set per repo ([Watch after a merge](settings.md#watch-after-a-merge)). The address is yours; the request holds no cookies, credentials or data of yours, and the answer's body is never read. The host sees your computer's IP address and the times. | Your computer, not a box and not an agent. Only `http` and `https`, a redirect is not followed. Without a health URL there is no such request. |
| Go, npm, PyPI, crates.io | Names and versions of the packages your project asks for. | Your computer asks the registry for the box, download requests only. Go module names, private ones too, reach `proxy.golang.org` and `sum.golang.org`. A Go module name can name any host, so code in a box can send data to a host it chooses through these two. Your computer may fetch Go module zips from `storage.googleapis.com`. |

A pull request description holds a summary, the check results, review notes and the risk. It holds your request only when the repo is private. Text that looks like a key or token is cut from it. Up to 4 screenshots of your app are pushed to a branch named `hexaship-pictures` in your repo. Screenshots are not checked for secrets, so do not use real data in your test setup.

The title, summary and commit messages describe the change, so they show what you asked for even in a public repo. In a public repo anyone can read all of this, the screenshots included. Plans and issues are public there too.

Installing, updating and building the image also download from `hexaship.dev`, GitHub, `go.dev`, the Go module proxy, your `apt` mirrors, Docker Hub, Debian, npm, Playwright's download server and, if you accept it, `claude.ai`. The image build has normal network access, not the list below. `claude setup-token` talks to Anthropic itself.

When a repository asks for a Node version the box does not hold ([the Node version](settings.md#the-node-version)), your computer downloads that release once from `nodejs.org`. Nothing of yours is sent.

`hexaship doctor --repo` downloads OpenSSF Scorecard once from its GitHub release and runs it on your computer to read the repo's workflows, branch rules, pull requests and code from GitHub. It gets your full `gh` sign-in token, which is usually able to write to every repo you can, not only read this one, and it runs as you, outside a box, so like `gh` and `git` it could read your files. Skip it with `--no-scorecard` ([what this means](repo-check.md#scorecard-runs-on-your-computer)).

To download the ready-made image, setup asks `ghcr.io`, GitHub's container registry, with no sign-in: the package is public, so nothing of yours is sent.

## What a box can see and reach

Every agent, build and test runs in a rootless podman container. It gets no home folder, SSH keys, `gh` login or `~/.hexaship` database, key or settings.

**Files.** A box sees only what is mounted for that run:

- Planner and reviewer: a copy of the files, or the job folder read-only, plus their own session folder.
- Builder: the job folder, writable, plus its own session folder and package cache.
- Build, test and browser checks: a clean copy of the version being checked.
- Where a repository asks for another Node version, its folder, read-only.

An agent working in the job folder can also read the job's git objects. These are only the history of GitHub's main branch, as your checkout last fetched it or as it is on GitHub now, and the job's own commits. Your unpushed branches, stashes and local commits are not copied into the job, so they are not readable by the agent. Anything already pushed to main is. The one exception is a folder that is not a checkout of a GitHub repo: there the first settings proposal reads the files committed at your current HEAD, and only if that commit is already on a remote of yours; otherwise it is refused.

**Logins.** No agent box holds a login. A Claude box has a random stand-in made for that run where the token would be, and a Codex box has one too, and the relay refuses a call without it: the relay on your computer adds the real Claude token or Codex login to each model call it lets through. Code in a box cannot read them, but it can spend your AI allowance while the box runs.

**Network.**

- Agent boxes, builds and tests can connect to `proxy.golang.org` and `sum.golang.org`, on port 443 only.
- For npm, PyPI, crates.io, Go module files and Prisma's engine files they ask Hexaship on your computer, which fetches from `registry.npmjs.org`, `pypi.org`, `files.pythonhosted.org`, `index.crates.io`, `static.crates.io`, `proxy.golang.org`, `storage.googleapis.com` and `binaries.prisma.sh`. A check with a `migrate` command also downloads Hexaship's own pinned Postgres wheel (`pixeltable-pgserver`) from `files.pythonhosted.org` on each run, even for a repo with no Python in it. pip asks `pypi.org` for the package's index page and `files.pythonhosted.org` for the wheel, whose file name carries the platform (manylinux, x86_64 or aarch64) beside the name and version. Only downloads: a box cannot publish to them. A host you allow for a repo with `hexaship allow-host` is fetched the same way; the address of each file asked for, which the repo's build chooses, reaches it. None of the box's headers, such as a registry token, is passed on. Some projects cannot install this way: see [Package installs in a box](settings.md#package-installs-in-a-box).
- Agent boxes also reach their AI provider, only through the relay.
- Your app during browser checks: no network.

This is not a wall against hostile code that wants to leak something. It could hide data in a package request or in the change itself. The box shares your computer's kernel.

## What GitHub access Hexaship has

**The App** (`--github app`) is private, yours, with no webhook. It asks for: metadata read, contents write, pull requests write. It has no issues permission. Each token Hexaship makes from it is limited to one repo, one hour, contents write and pull requests write. It has no workflows permission. An App made by an earlier version also asked for issues write, and keeps it: to drop it, open the App's settings on GitHub, Permissions & events, and set Issues to No access.

The App is not the only login used. Your own `gh` login still reads the repo and issues, writes plans and issue comments, posts your review and merges.

**Your own login** (`--github own`) does all of it. It is not limited to one repo or an hour: it can do whatever your `gh` sign-in can. It stays on your computer and never goes into a box.

## What stays on your computer

The job database, settings, logs, the App's private key, your `gh` login, your SSH keys and your Codex refresh token. Logs and results are not uploaded as files, but agents read some build and test output, and that goes to the AI provider.

**Telemetry: none.** Hexaship's code sends no usage data or crash reports. `gh`, `git`, podman, Go and Claude Code on your computer have their own settings, which this page does not cover.

More detail: [ARCHITECTURE.md](../ARCHITECTURE.md).
