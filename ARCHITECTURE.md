# How it fits together

`hexaship build "<request>"` creates a job and moves it: planning, building, checking, needs_you, merging, merged.

| Package | Owns | Must not |
|---|---|---|
| `core` | shared types and interfaces | import our packages |
| `store` | SQLite file in Home, claims, stop switch | know about git or agents |
| `work` | the separate, self-contained copy of the repo for each job | touch the person's checkout |
| `box` | one locked rootless container: what it sees, what it can reach; Go modules come through Hexaship's own GOPROXY (the storage host they are redirected to is never open to a box) | mount Home, logins or a container socket |
| `agent` | running claude and codex in a box | open claude's login, renew any login, or put a login file in a box |
| `relay` | the way out of an agent box to its AI provider | forward anything but a model call; log a token |
| `plan` | prompts for plan, checks and profile | run code |
| `check` | builds, starts and uses the app in a browser; runs repo tests | pass when something was not tested |
| `roadmap` | a goal as milestones and tickets: the saved draft, and publishing exactly that after a yes | publish without a yes |
| `repocheck` | what keeps a repo's changes from being proven: measured on the host from the default branch and GitHub, by its own reads and by the pinned OpenSSF Scorecard binary (run on the host, not in a box, with your full `gh` sign-in token: see rule 3), explained by one read-only agent | write to the repo or GitHub; read a pull request or a job's copy; let the agent change a finding or add one without a file and line |
| `gate` | updates from main, review, checks, fixes, push and pull request | push a version that did not pass all of them |
| `github` | `gh` calls, and which GitHub login Hexaship writes with | print or log a token or key |
| `engine` | the job state machine | print |
| `cli` | commands, plain text and `--json` | hold rules |
| `incoming` | other people's pull requests: test, verdict, approve when switched on | merge; run git on anything a box could write |
| `risk` | which changes only the person may decide on | let a rule take a built-in one away |

## Rules that never bend

1. Not tested counts as failed.
2. Approval belongs to one exact commit. A new commit cancels it.
3. Every agent, build and test runs in a container. None of them can see Home (`~/.hexaship`), `~/.config/gh`, `~/.ssh` or git credentials, and no login file goes into one. So a builder cannot read the app key or your `gh` login, approve itself or merge. This holds for both GitHub logins (below): your own is used by host `git` and `gh` only, with one exception, which is not in a box either: `doctor --repo` runs the pinned OpenSSF Scorecard binary on the host and gives it your full `gh` sign-in token (usually able to write to every repo you can, not limited to one repo or an hour). It runs as you, so like `gh` and `git` it could read your files, `~/.hexaship`, `~/.config/gh` and `~/.ssh` included. Hexaship trusts that release the way it trusts `gh` and `git`; the sha256 pin proves which release runs, not what it does. It reads repo content that anyone who can merge to the default branch can shape. No other command runs it, and `doctor --repo --no-scorecard` does not either. Internet access is package downloads only, plus TLS tunnels to `proxy.golang.org` and `sum.golang.org`; the app under test has none. A Go module name can name any host, so code in a box can send data to a host it chooses through these two. A box has no tunnel to npm, PyPI or crates.io, because those hosts also take uploads. Hexaship's own proxy on the host fetches their packages for it, `GET` and `HEAD` only, as it does for Go module files and Prisma's engine files (`binaries.prisma.sh`, one path shape), and passes on no header, query or body from the box. The only tunnels are to `proxy.golang.org` and `sum.golang.org` on port 443. Clients are pointed at the proxy by their settings, so some projects cannot install: see [Package installs in a box](docs/settings.md#package-installs-in-a-box). Ending TLS in the proxy with a certificate authority made for boxes was considered and not taken: it would cover those projects, but it adds a signing key to guard, trust setup for every tool and code that reads all box traffic. **What code in an agent's box can read:**
   - **claude:** no login, but code in the box can spend your AI allowance on model calls while it runs. The token you made for this with `claude setup-token` stays on the host: the box has a placeholder in `CLAUDE_CODE_OAUTH_TOKEN`, and the relay puts the real token on each model call it lets through, as for codex: `POST /v1/messages` (and its `count_tokens`) on `api.anthropic.com`, nothing else. The token is good for a year. Anthropic says such a token cannot use claude.ai connectors or Remote Control; it does use your subscription. Hexaship keeps it in `~/.hexaship/claude.token` (only you may read it, or it is refused), never signs you in, never renews it and never opens claude's own login. Two second lines stay in case the token ever reaches a box some other way: the token is cut out of what a run prints and out of answers coming back through the relay, and before the review and again before the push the gate looks in every commit of the change (files, names, messages) and in the title for the saved token and for anything shaped like a setup token (so one saved before is caught too), and stops the job if it finds one; nothing is pushed to GitHub, and a hidden or encoded copy is not found. To revoke it, remove it at claude.ai, Settings, Claude Code; Anthropic does not document how fast that takes effect, so check the old token is refused. Deleting the file does not revoke it.
   - **codex:** no login, but code in the box can spend your AI allowance on model calls while it runs. codex stays on the host relay: the box has a placeholder, and Hexaship reads the access token and account id from `auth.json` and adds them to each model call. codex's own automation token (`CODEX_ACCESS_TOKEN`) is for ChatGPT Business and Enterprise workspaces only; an API key (`CODEX_API_KEY`, for `codex exec`) is billed as API use, not to the ChatGPT plan, and is the owner's choice for later. Hexaship never renews or changes the login; when it runs out, open codex once on this computer.

   An agent's box reaches its AI provider only through a relay on the host (package `relay`), which lets through nothing but a model call (`POST /v1/messages` and `POST /v1/messages/count_tokens` for claude, `POST /responses` of the Codex backend for codex) whose body asks only for an answer. For both tools the relay drops whatever login header the box sent and puts the host's login on; with none saved the call stops at the relay. claude also tries a few calls straight to Anthropic at start; the box's network refuses them, and they would carry only the placeholder. No connectors, apps, web search, code run by the provider, stored responses or account files. An unknown path, top-level field, tool type, input item type or content block type is refused; other fields inside them are not listed one by one. Answers come back with account identifiers the relay can recognise removed. Because no box holds a login, hostile code in a box has none to send out through a package registry or hide in the change; what it can do is make model calls on your allowance while the box runs, and send out the source it can read (see the known limits in package `box`). `ANTHROPIC_API_KEY` and other keys that would silently take over are removed from every box.
4. The checks and `.hexaship.json` come from outside the change being checked. `.hexaship.json` is the one on the default branch; while that has none, it is `~/.hexaship/profiles/<owner>/<repo>.json` on this computer (`core.ResolveProfile`, the one rule for jobs, incoming pull requests, `init`, `doctor` and `status`). It is never read from the change or a job's working copy, and no box can mount it. `init` proposes it from the default branch's files; a file left uncommitted in the folder is used only on a person's yes at a terminal. If the default branch gains the file while a change is being checked with this computer's, the check starts again with the branch's. A job that used it adds it to its pull request, written by the host over whatever the builder put there; if the pull request's copy differs, the person is told and it stays theirs to decide.
5. Payments, sign-in, customer data, secrets and pipeline changes always go to a person. (A change is recognised by file names, the plan and the repo's rules, and for incoming pull requests also by the lines they add; see [Approve for me](docs/settings.md#approve-for-me).) Their approval is accepted only at a terminal or in the dashboard (`engine/person.go`); words an agent or script passes on are refused. A change to the pipeline is also not pushed until a person has allowed that exact commit. Every other change can be approved with words passed on, and the decision says it was relayed. Hexaship cannot tell a person from a program that drives its own terminal, or its own requests to the dashboard, outside the containers.
6. A plan goes to GitHub only when the person allowed it.
7. Text a person reads is plain, short and says what to do next.

## Where git data lives

Host git never runs on git data an agent could write. The real git folder is `work/<job>.git`, never mounted. A box gets a throwaway `.git`; only files come back, and any other `.git` in them stops the job. The gate merges and pushes from a clean copy the host makes, which is never mounted either. Host git reads no `.gitattributes`, so a change cannot hide its diff or decide a merge (git 2.41 or newer).

## The gate

1. Merge the newest main into the change. On a clash the builder gets the files with both sides marked, as plain files; only the clashing ones are read back, markers left means failure, and the host makes the merge commit.
2. An agent reviews that version, read-only. Only errors and questions for the person block.
3. Our checks run on a clean export of exactly that commit.
4. Problems go back to the builder, at most two more tries. Every new commit is reviewed and checked again, and imported into the job's copy, so a retry builds on it.
5. The passed commit, and only that, is pushed by its SHA with the GitHub login in use and never forced. When the change edits the pipeline, the job first waits in the inbox (`needs_you/push`) for a person to allow the push of that commit; after the yes it is reviewed and checked once more, then pushed. A new commit asks again.

After every run of the gate the host writes a [receipt](docs/receipt.md) for the version (package `receipt`, `internal/engine/receipt.go`): the check results with their durations and the test delta, read with host git from the job's own git folder, never from a box. It is kept in the job's records.

## Home (`~/.hexaship`, 0700)

`hexaship.db`, `config.json` ([settings](docs/settings.md), such as `"github": {"login": "own"}`), `profiles/` (rule 4), `locks/` (one claim per job, one file per slot for a running job), `app.env` and `app.pem` (0600), `gh-app/`, `work/<job>/`, `checks/<job>/` (checks.json, check script, results, screenshots).

Approving takes the version: `approve <id> <commit>`; without a terminal it also needs `--said "<the person's words>"`, which is stored with the decision and marked as relayed (rule 5 says which changes do not accept that). If the main branch moved, the job goes back to checking and the person is asked again. Planning reads a clean export of the base commit, never the person's checkout.

The approve rules live in `internal/engine`: `ctl.go` holds the one way to a merge (`approveAs`, then `finish`), and `autoapprove.go` holds [Approve for me](docs/settings.md#approve-for-me), the person's standing yes: which jobs it may take (`leftToYou`, with the categories of package `risk`), reviews (`reviewsAllow`: it never posts one) and what is asked again right before the merge (`stillForMe`). The setting is in `config.json`, outside every repo and box.

## Two GitHub logins

`config.json` says which one Hexaship pushes and opens pull requests with; no repo can change it. Without the setting it is the App when one is saved; otherwise nothing is chosen and a job stops until you choose. Choosing is a person's: it is refused inside a Hexaship agent, and without a terminal needs `--said "<your words>"`.

- **`hexaship init --github app`:** the Hexaship App. It is created if none is saved (`--app-env <file>` imports one), and each job gets a one-hour login for that one repo. Pull requests are the App's, so your yes is posted as a review.
- **`hexaship init --github own`:** your `gh` login on this computer, from your gh folder (`GH_CONFIG_DIR`, else `$XDG_CONFIG_HOME/gh`, else `~/.config/gh`), for any repo you can push to. A `GH_TOKEN` in the environment is not used for these writes. It is not limited to one repo or to an hour, and it stays on the host. Pull requests are yours, and GitHub takes no review from their author, so Hexaship posts none. Your yes merges only when someone else has approved, or it is sure the repo asks for no review (rulesets and branch protection are read); otherwise another person approves it, or you merge it yourself on GitHub. Every `gh` call, reading too, uses that one login. Hexaship never turns protection off.

The `Repository` line of `hexaship doctor` says what the login in use can do in this repo; in a folder with no repo it can reach, `hexaship doctor --verbose` says which login is chosen.

## Incoming pull requests

`watch [--once]` tests open pull requests whose author GitHub says may write to the repo and whose branch is in the repo; others are listed as not tested. The host fetches the exact head into its own bare repository (`incoming/`, never mounted), exports plain files, and runs package `check` with `.hexaship.json` from the default branch (or this computer's file, rule 4). A claude reviewer in a read-only box, with only its read and search tools, answers to a schema. The verdict is bound to head and base.

`check [<n>|--branch <name>]` runs the same steps once on request, for a branch as GitHub has it or a pull request of this repo. It saves no verdict and approves nothing; it posts one receipt comment on the pull request as the chosen login.

`.hexaship.rules.json` on the default branch can add paths only the person decides on: `{"payments":[],"sign-in":[],"customer-data":[],"pipeline":[],"person":[],"not_tested":{"<name of a test>":["<paths>"]}}`. `not_tested` names tests the check box cannot run; a change to their paths is reported as not tested, to the person and on the pull request. Unreadable rules, any change to a `.hexaship*` file, and anything that touches payments, sign-in, customer data, secrets, the pipeline or the database stay with the person. For an incoming pull request a database change says whether it alters or removes data already stored, or, for new SQL files whose every statement adds, that it adds only.

`watch` approves only a pull request whose GitHub checks ran and passed, so it never approves in a repo with no CI. Hexaship only recommends until the person switches `settings approvals on` for the repo, which needs GitHub to dismiss stale approvals (or want the last push approved) on the default branch, and their own call (`decide <n> <commit> yes|no`) to have agreed with the verdict on each of the last 5 pull requests that were really tested and reviewed. Before each approval that setting is asked again, and it does not approve over their own "changes requested", their "no" on the pull request, or with auto-merge on. It approves, never merges, only an exact head that passed. A new commit, a moved base or their "no" takes the approval back while `watch` runs; `settings approvals off` and `stop --all` take back earlier ones or say which still stand. `stop --all` is asked right before every approve and merge call. `decisions` lists every decision.

## Commands

`setup`, `init`, `doctor`, `plan`, `build`, `status`, `show`, `retry`, `stop`, `resume`, `inbox`, `answer`, `approve`, `reject`, `decisions`, `check`, `prs`, `watch`, `decide`, `dashboard`, `settings` (`approve-for-me`, `approvals`), `mcp`. All take `--json`; `setup` refuses it. `hexaship <command> --help` has each one's arguments. Hidden: `approvals` (the older name of `settings approvals`), `run-job` (background worker for one job), `run-check`.

## GitHub without `gh`

GitHub work goes through `gh`: the person's own login for plans, tickets and merging, and the login in use (the App's folder, or the person's) for the pushes and pull requests Hexaship writes. Three calls in `internal/github` cannot, and say so beside the code:

- finding the App's installation, and making its one-hour token: both are signed with the App's key as a `Bearer` header, which `gh` takes only on the command line, where other programs can read it;
- turning the setup code into the new App: GitHub takes it with no sign-in, and `gh` will not run without one.

OpenSSF Scorecard is not `gh` either: `doctor --repo` runs it with the token of your own `gh` sign-in (`gh auth token`), and it calls GitHub itself (rule 3 says what that means; `--no-scorecard` leaves it out).

Code itself travels by `git` (fetch, clone, push): `gh` has no command for that.
