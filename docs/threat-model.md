# Threat model

What Hexaship protects, from whom, how, and where it does not. It describes the code on main. The rules it rests on are in [ARCHITECTURE.md](../ARCHITECTURE.md#rules-that-never-bend). What is sent off your computer is in [what-leaves-your-machine.md](what-leaves-your-machine.md). macOS has run on one M3 so far: see [macos.md](macos.md).

## What is protected

| Asset | Where it is |
|---|---|
| Your code, and what goes onto your main branch | Your checkout, each job's own copy under `~/.hexaship`, GitHub |
| GitHub logins: your `gh` login, or the App's key | Your `gh` folder, `~/.hexaship/app.pem` |
| Model logins: the Claude token, the Codex login | `~/.hexaship/claude.token`, Codex's `auth.json` |
| Your computer: home folder, SSH keys, local network | The host |

## Trust boundaries

| Part | Trusted | Notes |
|---|---|---|
| Host: the `hexaship` program, `git`, `gh`, podman, your user | Yes | Holds the logins. Anything running as your user can do what you can. |
| Boxes: every agent, build and test | No | Assume the code inside is hostile. |
| Box image: the code every box starts from | Yes | The gate trusts the check box to report honestly. A tampered image could fake a pass. Setup downloads the image pinned by digest in [pin.go](../build/box/pin.go), when one is pinned for your processor and this version (x86_64 and arm64; the arm64 one is built under emulation), first with no sign-in; if `ghcr.io` refuses that, it sends your `gh` token to download it ([what-leaves-your-machine.md](what-leaves-your-machine.md#what-is-sent-and-where)). |
| Relay: the way from an agent box to its AI provider | Yes (host) | Passes model calls only. |
| Proxy: the way from a box to package registries | Yes (host) | Fetches npm, PyPI and crates.io packages, Prisma's engine files and, for build and test boxes, files of hosts you allowed for the repo itself; tunnels only to the two Go hosts. |
| OpenSSF Scorecard, run by `doctor --repo` | Yes (host) | A third-party program, trusted as `gh` and `git` are. It runs as you, not in a box, so it could read your files, `~/.hexaship`, your `gh` folder and `~/.ssh` included. It gets your full `gh` sign-in token, usually able to write to every repo you can, not limited to one repo or an hour. It reads repo content that anyone who can merge to the default branch can shape. Only the release pinned by sha256 is run, which proves which release it is, not what it does ([scorecard.go](../internal/repocheck/scorecard.go)). Only `doctor --repo` runs it, and not with `--no-scorecard`. |
| GitHub | Trusted to hold the repo and enforce its rules | What people write there is not trusted. |
| Model APIs (Anthropic, OpenAI) | Receive your code | What the models answer is not trusted. |

## Who might attack

- **Text or code in the repo or an issue** that tells an agent what to do (prompt injection).
- **A compromised dependency** that runs while the project installs, builds or tests.
- **A pull request from a fork** or from someone without write access.
- **A curious or careless agent**, inside a box or on your computer.

## Controls

| Control | What it does | Code |
|---|---|---|
| Box isolation | Rootless podman: no capabilities, no new privileges, seccomp, read-only root, memory, CPU and process limits, no host environment. Only the job's own folders are mounted. Home, login and key folders, sockets and system folders are refused. | [box.go](../internal/box/box.go), [seccomp.json](../internal/box/seccomp.json) |
| No GitHub login in a box (rule 3) | A box cannot push, approve or merge. The host does those. | [box.go](../internal/box/box.go) `checkMount`, [spec.go](../internal/agent/spec.go) |
| Network allow-list | No network card (macOS: the same, with a relay container making the socket in a volume made for the run, and forwarding it to the proxy's loopback port). A proxy on the host opens tunnels only to `proxy.golang.org` and `sum.golang.org`, port 443, checks the TLS server name, and refuses private and local addresses. The app in browser checks has no network. | [proxy.go](../internal/box/proxy.go) |
| Watch after a merge | Read-only: `GET` through `gh api` for the merge commit's checks, runs, deployments and statuses; one plain `GET` to the health URL you set (`http` or `https`, no cookies or credentials, a redirect not followed, the body never read). The address is in `config.json`, outside every repo and box, and only a person at a terminal or in the dashboard can change it, not an agent or words passed on. It never re-runs, reverts, pushes or posts. | [mergewatch.go](../internal/engine/mergewatch.go), [health.go](../internal/health/health.go), [landed.go](../internal/github/landed.go) |
| Packages | Hexaship fetches npm, PyPI and crates.io packages itself, and Go module files and Prisma's engine files (`binaries.prisma.sh`, one path shape) too. GET and HEAD only, only paths that read a package. Nothing of the box's request is passed on (no header, query or body). Size limits apply. A redirect is followed only to the same host and the same kind of path (Go: one known redirect). The storage hosts are never opened to a box. A host a person allowed for the repo is fetched the same way, any path, and a redirect only to another allowed host; only build and test boxes get it, never an agent's. | [registry.go](../internal/box/registry.go), [goproxy.go](../internal/box/goproxy.go), [hosts.go](../internal/box/hosts.go) |
| Relay | Model calls only. Claude: `POST /v1/messages` and `POST /v1/messages/count_tokens`. Codex: `POST /responses`. A call without this run's stand-in login is refused; the stand-in is dropped and the host's login is put on. Unknown fields and tool types are refused, so are connectors, web search and provider-run code. With no saved login the call stops at the relay. | [relay.go](../internal/relay/relay.go) |
| Stand-in login (Claude and Codex) | The box holds a random stand-in made for that run (`CLAUDE_CODE_OAUTH_TOKEN` for claude); the relay refuses a call without it, on Linux and macOS alike. The relay adds the real login on the host. AI API keys are removed from every box. | [spec.go](../internal/agent/spec.go), [relay.go](../internal/relay/relay.go), [box.go](../internal/box/box.go) `neverInABox` |
| Git data | Host git never runs on git data an agent could write. The gate merges and pushes from a clean copy that is never mounted. The push is by commit id, never forced. | [work](../internal/work), [gate.go](../internal/gate/gate.go) |
| Checks from outside the change (rule 4) | `.hexaship.json` and `.hexaship.rules.json` come from the default branch, or your computer, never from the change. | [profile.go](../internal/engine/profile.go), [risk.go](../internal/risk/risk.go) |
| Gate (rule 1) | Newest main merged in, a review by an agent that cannot write, checks on a clean export of that exact commit. Not tested counts as failed. | [gate.go](../internal/gate/gate.go), [check.go](../internal/check/check.go) |
| Token scan (second line of defence) | The box does not hold the Claude token, so these only matter if it reaches a box some other way. Before the review and before the push, every commit of the change and the title are searched for the saved token and anything shaped like a setup token. A match stops the job. The token is also cut from answers coming back through the relay, and from a kept session folder before it goes back into a box. | [gate.go](../internal/gate/gate.go) `holdsToken`, [holds.go](../internal/work/holds.go), [relay.go](../internal/relay/relay.go) `hidden`, [spec.go](../internal/agent/spec.go) `cutToken` |
| Scrubbing | Known token shapes are cut from job logs, what commands print and pull request text. Deliberate exception: the interactive steps of setup and doctor (`gh repo clone`) get your terminal itself, unscrubbed. Setup runs `claude setup-token` on a pseudo terminal and stops showing it where a token starts; if it cannot read the token, `claude` gets your terminal, unscrubbed. | [scrub.go](../internal/scrub/scrub.go) |
| Safe pull request text | Text from agents and requests is escaped, so it cannot mention, link or show images. | [prtext.go](../internal/prtext/prtext.go) |
| Approval bound to one commit (rule 2) | A yes names the checked version. A new commit, or a moved main, cancels it. The merge asks GitHub for that exact head. Approving inside an agent's box is refused by a check of the `HEXASHIP_AGENT` variable ([cli.go](../internal/cli/cli.go)); that is a guard against mistakes. The real barrier is that a box has no GitHub login and no access to Hexaship's database. Without a terminal it needs your words, which are recorded. | [ctl.go](../internal/engine/ctl.go), [cli.go](../internal/cli/cli.go), [github.go](../internal/github/github.go) `Merge` |
| Sensitive changes (rule 5) | Payments, sign-in, customer data, pipeline and database changes stay with you, also when Approve for me is on. | [risk.go](../internal/risk/risk.go), [autoapprove.go](../internal/engine/autoapprove.go) |
| Other people's pull requests | Forks and authors without write access are listed as not tested. Approval is off until you switch it on, at a terminal by typing yes (`--said` is not enough; a switch made with it before no longer counts, and what it approved is taken back), and it approves only a pull request whose GitHub checks ran and passed, so never in a repo with no CI. An approval it gave is taken back when a new commit arrives, main moves, a check fails, it goes back to draft, its author loses write access (or GitHub cannot say), you say no, its test results cannot be read (it is then tested again before any new approval), or the same version tested again (by newer rules or other settings) fails, cannot finish or is now yours to decide. It never merges. | [incoming.go](../internal/incoming/incoming.go), [approve.go](../internal/incoming/approve.go) |
| Caches | Each check run gets a new cache. A builder's cache belongs to one job. | [check.go](../internal/check/check.go), [spec.go](../internal/agent/spec.go) |

## By attacker

| Attacker | What stops them | What they can still do |
|---|---|---|
| Prompt injection | No GitHub login or home folder in the box, the network allow-list, the gate, your yes | Write bad code into the change. Talk the reviewing agent into passing it. Make model calls on your allowance while the box runs. |
| Compromised dependency | The same box. Build and check boxes get no AI login. | In an agent's box, spend your AI allowance while it runs. Send data out (below). |
| Fork pull request | `hexaship watch` does not run it | This covers Hexaship's `watch`, not your repo's own CI (below). |
| Curious agent in a box | No mounts to reach your files or Hexaship's database | Read everything mounted for the job, including main's history. |
| Agent on your computer, as your user | Nothing strong (below) | What you can do. |

## Known gaps

- **Code in an agent's box can spend your AI allowance while it runs.** The Claude token stays on the host, but it is good for a year, so if it leaks from the host it stays usable for that long.
- **The token scan is narrow.** It finds the token written out. An encoded or hidden copy is not found. It looks for no other secrets. Screenshots pushed to GitHub are not scanned.
- **Go tunnels are a channel out.** The two Go hosts are reached through an encrypted tunnel, so Hexaship cannot see what is sent. A Go module name can name any host, so code in a box can send data to a host it chooses through them. Package names and paths for npm, PyPI and crates.io also reach those registries, and the platform and file names a box asks Prisma's engines for reach Prisma's download host. A host you allow is told any path a box asks for, so code in a box can send data to it in those paths; the list of hosts that are refused (uploads, shared storage) is a list, not a proof that another host takes none. It does not cover platforms where anyone can put up a server of their own under a shared name, such as `*.workers.dev`, `*.pages.dev`, `*.vercel.app` or a tunnel service: allowing such a name, like any host someone else controls, lets them read what is in the paths.
- **One job's cache can poison a later step of the same job.** So can files in the agent's session folder.
- **The migrations check finds mistakes, not a change written to fool it.** Its commands (`migrate`, `rollback`, main's tests, `\!` and the like in an SQL file) run in the same box, as the same user, as the script that records the result lines. A change can write those lines after its own commands have run, edit main's copy of the files, or kill the script, so a check that passes proves nothing about a hostile change. Done about it: the Postgres programs and Hexaship's scripts are read-only where the commands run, the commands connect as a database owner that is no superuser, and a run whose last line is not the script's own `end` is NOT TESTED (that catches a script that was stopped or killed; a change can write that line too). The review is the guard that is left. Making it hold needs the host to run each step itself and the database in a box of its own, which is not built.
- **The reviewer is a model.** It reads hostile content and can be fooled. The repo's own tests come from the change, so a builder can weaken them. Read the diff.
- **Sensitive changes are found by file names, the plan and your rules.** A well disguised one can be missed.
- **Your yes without a terminal is taken on trust.** An agent running on your computer can pass `--said` with words you never said. They are recorded, not verified.
- **A shell agent can pass as you at a terminal.** An agent with a shell on your computer can make its own terminal and pipe the answer in, for example `echo yes | script -qc "hexaship approve <id> <commit>" /dev/null`. Hexaship takes that as your typed yes, for sensitive changes too and for anything else only a person at a terminal may do. It does not detect this. Keeping such an agent off your computer, or running it in a box, is the only protection.
- **Your user is not isolated from itself.** Programs running as you can read `~/.hexaship`, your `gh` login and the dashboard's job pages. The dashboard gives its token only to the page opened with the one-time link it prints, and the browser keeps it on disk in its storage, where programs running as you can read it (it stops working when the dashboard stops). A program that sees the link first can also use it. What this stops is anything that can reach 127.0.0.1 but cannot read your files.
- **Your own `gh` login is broad.** With `--github own` it is not limited to one repo or an hour.
- **The kernel is shared.** A kernel or podman bug could break out of a box, as your user.
- **Scrubbing knows token shapes only.** Read logs before you share them ([support.md](support.md#check-before-you-post)).
- **No build proof for the downloadable box image yet.** The download is pinned by digest ([pin.go](../build/box/pin.go)), so it is exactly the image that was pinned, but nothing proves how that image was built. It has no signed provenance yet: attestations are possible now that the repository is public, and not done yet ([box-image.yml](../.github/workflows/box-image.yml)).
- **macOS is weaker.** The podman VM sees all of `/Users`, your own podman settings are not pinned out, and it has run on one M3 only ([macos.md](macos.md#what-does-not-hold-on-macos-yet--not-tested)).
- **This repository's own CI.** Pull requests, forks included, run on GitHub-hosted runners with a read-only token and no secrets ([ci.yml](../.github/workflows/ci.yml)); a fork's workflows wait for a maintainer's approval first. Our own runners take only the box image build, the box tests on main and the release, each behind its own guard ([ci/runner/README.md](../ci/runner/README.md)). A fork can edit the workflow and make a check named `test` pass unless the organisation ruleset "Require workflows to pass" is on, so read a fork's workflow changes before you approve its run.

To report a problem, see [SECURITY.md](../SECURITY.md).
