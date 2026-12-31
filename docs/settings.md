# Settings

`~/.hexaship/config.json` (in `HEXASHIP_HOME` when that is set). It is one per machine and sits outside every repo, so a change being built cannot loosen it. The file and every key in it are optional.

```json
{
  "jobs": { "max_running": 2 },
  "box": { "cpus": 2, "memory_mb": 4096, "timeout_minutes": 15 },
  "check": { "memory_mb": 0 },
  "watch": { "minutes": 30, "health": { "owner/repo": "https://app.example.com/health" } },
  "roles": {
    "planner":  { "tool": "claude", "model": "claude-sonnet-5-5" },
    "builder":  { "tool": "claude", "model": "claude-sonnet-5-5" },
    "reviewer": { "tool": "claude", "model": "claude-opus-5-5" }
  },
  "github": { "login": "own" }
}
```

| Key | Default | Allowed | What it does |
|---|---|---|---|
| `jobs.max_running` | 2 | 1 to 32 | How many jobs plan, build or check at once on this machine |
| `box.cpus` | 2 | 1 to 64 | CPUs of each agent box |
| `box.memory_mb` | 4096 | 512 to 262144 | Memory of each agent box, in MB |
| `box.timeout_minutes` | 15 | 1 to 240 | The longest one run in an agent box may take |
| `check.memory_mb` | 0: worked out from each repo | 0, or 512 to 262144 | [Memory of the box that builds and tests](#memory-for-build-and-tests), in MB; also `hexaship settings check.memory_mb <MB>\|auto` |
| `roles.planner`, `roles.builder`, `roles.reviewer` | Claude plans and builds on `claude-sonnet-5-5`; Codex reviews if it is there, else Claude on `claude-opus-5-5` | `tool`: `claude` or `codex` (the reviewer also `none`); `model`: a model name, `sonnet` or `opus` for Claude, or empty for the tool's own | [Who runs your jobs](#who-runs-your-jobs); set by `hexaship setup`, `hexaship settings roles` or the dashboard, not by hand |
| `models.claude`, `models.codex` | the tool's own | a model name | The model each tool is asked for when no role names one (from before roles) |
| `github.login` | none: Hexaship asks you to choose | `own` or `app` | Which GitHub login Hexaship writes with; set by `hexaship init --github own` or `--github app` ([two logins](../ARCHITECTURE.md#two-github-logins)) |
| `memory` | on, `home` | `{"off": true, "where": "home"\|"repo", "repos": {"owner/repo": {"on": false, "where": "repo"}}}` | The [notes Hexaship keeps](memory.md) for each project; set by `hexaship memory` |
| `watch.minutes` | 30 | 0 to 240; 0 switches it off | How long [main is watched after a merge](#watch-after-a-merge); also `hexaship settings merge-watch <minutes>\|off` |
| `watch.health` | none | `{"owner/repo": "https://..."}`, http or https, no user name or password in the address | A repo's health URL, asked during that watch; `hexaship settings health-url <owner/repo> <url>\|off` |
| `approve_for_me` | off | `{"on": true, "said": "<your words>", "date": "<RFC 3339>"}` | [Approve for me](#approve-for-me); set by `hexaship settings approve-for-me on`, not by hand |

The Settings page of `hexaship dashboard` edits these, with the same ranges, and keeps every other key in the file. It can also
choose the GitHub login; creating the Hexaship App stays with `hexaship init --github app`.

A missing value, or one outside its range, means the default. A file that is not valid JSON means every default. `hexaship doctor` says so when the file is wrong.

## Who runs your jobs

Three roles: the planner reads the repo and writes the plan, the builder writes the change, the reviewer checks it before you see it. Each is a tool and a model. Until you choose, Claude plans and builds on Sonnet 5.5; when Codex is ready too it reviews, so a second tool checks the work, and with Claude alone Claude reviews on Opus 5.5, a stronger model. A `models.claude` or `models.codex` you set is used in place of those. `hexaship setup` offers Claude for all three or Codex as the reviewer. `none` as the reviewer means the builder reviews its own work, on its own tool and model: every job still gets an agent review, but Approve for me never merges it.

Choose with the arrow keys in `hexaship setup` (when both Claude and Codex are installed) or `hexaship settings roles`, or on the dashboard's Settings page.

The defaults are pinned: they change only when a Hexaship release changes them. You can choose "Latest Sonnet" or "Latest Opus" instead (`sonnet`, `opus`): the newest of that kind Claude Code knows, so a newer model is used as soon as Claude Code updates. Every receipt names the model each run really used, for example `claude (claude-sonnet-5-5)`, and says when the reviewer was the same tool on another model, or the same tool and model.

The model lists show what your Claude Code and Codex offer, read live: Claude's from the provider's model list, asked by Hexaship on this computer with your saved token (no box sees the token), and Codex's from the catalog of the Codex in the box, read with no network. A list is kept for a day in `~/.hexaship/models.json`; when one cannot be read, the usual choices show and the picker says why.

Each role also has instructions: a short text sent with every one of its prompts, under a name the receipt shows, for example `Builder: claude (claude-sonnet-5-5), profile "Small diffs"`. Pick one of the ready-made ones (the builder keeps diffs small, the reviewer is strict about tests, and so on) or write your own (a name up to 40 characters, a text up to 600). They are kept in `config.json` under `roles.<role>.soul`, in Hexaship's home: no repo can change them and no box mounts them. They change how a role works, never Hexaship's own rules. Picking a setup preset changes tools and models and keeps the instructions.

[Approve for me](#approve-for-me) merges only a job whose reviewer differs from its builder in tool or model.

A setup from before roles (`agents` and `models`) keeps working as it was until you choose again.

The `box` sizes are for the agents' boxes (planner, builder, reviewer). The box that builds and tests during checks has [its own memory limit](#memory-for-build-and-tests); the boxes that open your app keep their own fixed sizes.

## Check settings of a repo

`.hexaship.json` says how a repo is built, started and tested. Hexaship reads it from your main branch, never from the change being checked. While main has none, it reads `~/.hexaship/profiles/<owner>/<repo>.json` (names in lower case), which `hexaship init` or `hexaship setup` writes. You may edit that file; no agent's container can reach it. The first job's pull request adds a copy of it to the repo. Once main has `.hexaship.json`, main's is used and the file on this computer is ignored.

What `init` proposes comes from your CI workflows first ([how](quickstart.md#3-check-the-settings)). Where a command came from is shown when it is proposed (`sources` and `packages` with `--json`); it is not saved in the file.

`hexaship doctor` shows which is in use: `main`, or `local: <path>`. `hexaship status` says when a file is saved on this computer for the repo you are in.

## Database migrations

A pull request that changes the database schema is checked on a fresh database when `.hexaship.json` has a `migrate` command:

```json
{ "build": "npm ci", "test": "npm test", "migrate": "npx prisma migrate deploy", "rollback": "./scripts/rollback-last" }
```

`migrate` applies the repo's migrations to an empty Postgres; run again it must do nothing. `rollback` undoes the latest one. Both run from the repo root, after the build, and see only the throwaway database: `DATABASE_URL` and `PGHOST`, `PGPORT`, `PGUSER`, `PGDATABASE` (a value of your own `env` with one of those names is replaced). `psql` and `pg_dump` are on the `PATH`.

The check runs these steps in one box, and each is a line of the receipt with its command, and the end of the output when it failed:

1. main's build (when there is one), then main's `migrate` on the empty database, in a copy of the main branch;
2. the change's `migrate` on top of main's;
3. the change's `migrate` again: it must succeed and leave the schema exactly as it was (`pg_dump --schema-only` before and after);
4. `rollback` once, then `migrate` again: both must succeed and give the same schema as step 2 left;
5. main's `test` command (the one in these settings, run in main's copy) against the migrated database, so a change that breaks code already on main fails.

If the change is behind main and main's newest migration has no file in the change's folder, the rollback is NOT TESTED ("main has a newer migration than this branch: bring the branch up to date"); that is not a failure of the change, and main's tests still run. The first step that does not pass ends the run and the steps behind it are one NOT TESTED line. With no `rollback`, step 4 is a NOT TESTED line, "the settings name no rollback command": not tested counts as failed. With no `migrate`, none of this runs and the receipt lists "database migrations: the check settings name no migrate command" under Not checked, with the line to add; the repo is not held up. With one, a check that ended early (the build failed, no box) says the migrations were not tested, never that there was no command. If the main branch could not be copied for the check, the migrations are NOT TESTED too.

**Where the database runs.** Not in a second box for the database and not in a new image: Postgres 16 runs inside the migrations step's own box, listening on that box's loopback only (nothing outside the box can reach it). Hexaship gets the Postgres programs through the box's package route, in a box of their own that sees nothing of the repository, as the PyPI wheel `pixeltable-pgserver` 0.7.2 (PostgreSQL 16.15), installed with `pip --require-hashes` against sha256 values that are part of Hexaship. The hashes pin which release is installed; they do not make what then runs safe from a hostile change (see below). The programs go into a volume made for that run, which the migrations box mounts read-only. Every run downloads that wheel through Hexaship's package route (`pypi.org` for the index page, `files.pythonhosted.org` for the file, whose name carries the platform), even for a repo with no Python in it. It takes about 20 seconds more than a check without migrations. The database is gone when the box goes: every check starts empty, and none of your real databases or credentials are involved.

**The repo's commands are not the database's superuser.** Hexaship's own script is: it sets up, and reads the schema with `pg_dump`, over a unix socket in a folder made new for the run. `migrate`, `rollback`, main's tests and `hexaship-sql` connect over the loopback as the role `app`, which owns the database, may create others (a test runner's own, Django's `test_<name>` or Rails' `db:create`, or Prisma's shadow database) and is no superuser, so `COPY ... TO PROGRAM` and the server's files are not theirs. That guards against a mistake, not a determined change: the commands run as the same user as the script and can find the socket.

**What this check does not prove.** It finds mistakes, not a change written to fool it. The migrate command, main's tests and any `\!` in an SQL file run in the same box, as the same user, as the script that records the results, so a change that means to can write the lines of the receipt after its own commands run, replace the files of main's copy, or kill the script. Two things are done about it: a run whose last line is not the script's own `end` line is NOT TESTED whatever it recorded (that catches a script that was stopped or killed; a change can write this line too), and the programs and the scripts are read-only where the change's commands run. The review of the change is the guard against a hostile one: [Known gaps](threat-model.md#known-gaps). A stronger design would have Hexaship, on the host, run each step as its own command in a box and keep the database in a box of its own that the change's commands reach only over the network; it is not built yet.

**Plain SQL.** For files named `<version>_<name>.up.sql` and `<version>_<name>.down.sql` in one folder (the golang-migrate naming), `hexaship init` proposes `hexaship-sql migrate <folder>` and `hexaship-sql rollback <folder>`. `hexaship-sql` is a small shell script Hexaship puts in the migrations box: it applies the `.up.sql` files not yet recorded in the table `schema_migrations`, in version order (the number before the first `_`, as a number: `2_` before `10_`, as golang-migrate does), each in one transaction with its record, and `rollback` undoes the latest recorded one with its `.down.sql`. Leave `BEGIN;` and `COMMIT;` out of the files: one that has its own splits that transaction, so what ran before its `COMMIT;` stays even if a later statement fails. It exists only in that box, so run your own tool by hand, not this one. If a `.up.sql` has no `.down.sql`, only `migrate` is proposed.

**Other tools** work when you write the commands (Prisma's `prisma migrate deploy` for `migrate`, for example); `init` does not propose them yet. A tool that needs a package from a host Hexaship does not fetch from is stopped like any build: see [Package installs in a box](#package-installs-in-a-box).

The repo's ordinary `test` step still runs in a box with no database. Tests that need one fail there; make them skip when `DATABASE_URL` is unset, as the `test` of the example above would.

## The Node version

The box image holds Node 22.23.3. A repository can ask for another one. Hexaship reads it from your **main branch**, never from the change: `.nvmrc`, else `.node-version`, else `engines.node` in `package.json`.

- When the box's own Node fits (`22`, `>=18`, `^20.19.0 || >=22.12.0`), nothing changes.
- An exact version such as `22.12.0` or `20.11.1` that none of these is, is met by a newer one of the same major: the box's own Node when it will do (22.23.3 for `22.12.0`), else the download below (20.20.2 for `20.11.1`). The check's output says which ran: `Node: asked 22.12.0, used 22.23.3: same major (.nvmrc)`.
- Otherwise the build, test and app boxes, and the builder's box, use the newest of these that fits: 24.24.0, 22.24.0, 20.20.2. Your computer downloads it once from `nodejs.org` into `~/.hexaship/runtimes`, checks it against a sha256 that is part of Hexaship, and the boxes can only read it.
- When none fits (`26`, `18`, or an exact version newer than all of its major, such as `24.99.0`), the checks do not run and say so; this is not sent back to the builder. Change the file to `24`, `22` or `20`, or update Hexaship.

`lts/*` means 24; `lts/jod` and `lts/iron` mean 22 and 20. `node` and `stable` name no version, so the box's own is used. Delete `~/.hexaship/runtimes` to free the space; it is downloaded again when needed.

## Memory for build and tests

The box that builds and tests a change gets a memory limit worked out from your main branch:

| What the repo holds | Limit |
|---|---|
| Node with turbo, nx, Next.js, webpack or vite; Rust; Java | 6 GB |
| Go, other Node projects and monorepos, anything else | 4 GB |

The largest that applies counts. A repo with more than 5,000 files gets 1 GB more, and one with more than 20,000 gets 2 GB more. A limit above 4 GB is brought down to leave 1 GB of what the computer has free (on a Mac: of the podman machine's memory). No repo is given less than 4 GB, however little is free.

`hexaship doctor` and `hexaship init` show the number and where it came from, for example `6 GB: pnpm monorepo with turbo, 2,400 files; 14 GB free`. To set your own for every repo, run `hexaship settings check.memory_mb 8192`, or use the dashboard's Settings page; `auto` (or 0) goes back to working it out. Your number is used as it is, whatever is free.

A build or test that podman reports as killed for lack of memory says so, with the command that raises the limit, and is not sent back to the builder. One that ends with exit 137 without that report is an ordinary failure, with a hint about memory.

## Package installs in a box

A box cannot connect to npm, PyPI or crates.io. Hexaship fetches their packages for it, downloads only, so nothing can be published from a box. Hexaship points each tool at itself with that tool's own settings. A project that names a registry somewhere those settings do not reach fails to install. The error is usually `403` or a tunnel error.

**What works:** npm and pnpm, including a `package-lock.json` that names `registry.npmjs.org`. `prisma generate`, whose engine files Hexaship fetches from `binaries.prisma.sh` (`PRISMA_ENGINES_MIRROR`). Yarn 2 and newer. pip and pipenv. cargo, with a `Cargo.lock` that names crates.io. A project's own default registry in `.npmrc` or `.yarnrc.yml` is overridden, and one in `pnpm-workspace.yaml` should be. So is pypi.org in a `Pipfile`.

**What does not work**

| Project | What fails | What to do |
|---|---|---|
| Yarn 1 (classic) with a committed `yarn.lock` | The lock file holds full download addresses. Installs fail. A new project with no lock file works. | Rewrite the addresses in the build command (below), or move to npm, pnpm or a newer Yarn. |
| uv, in an agent's box | uv does not read pip's setting, so `uv sync` and `uv pip` fail. Hexaship leaves uv's setting out on purpose: with it, uv writes the box's local address into `uv.lock`. | The agent can use `pip` in a virtual environment. |
| uv, in build and test boxes | `uv sync --frozen` and `uv sync --locked` fail with a `uv.lock` that names pypi.org. | Use plain `uv sync`. It keeps the locked versions. It changes `uv.lock` in the throwaway copy only. |
| uv with its own index in `pyproject.toml` | That index wins over the box's setting. | Remove it if it only names pypi.org. |
| Poetry | Poetry reads no index setting from the environment. Installs fail, with or without `poetry.lock`. | Export the pinned versions and install them with pip (below). |
| pip with `--index-url` in a requirements file, or a package given as a full URL | The line wins over the box's setting. | Remove the line, or name the package and version. |
| npm with a lock file that names another host, such as `registry.yarnpkg.com` | npm fetches from that host. | See `replace_registry_host` below. |
| A scope with its own registry, such as `@types:registry=` in `.npmrc` | The scope's line wins. | Remove it if it names a public registry. |
| cargo with its own `replace-with` mirror or another registry in `.cargo/config.toml` | The box cannot reach it. | Remove the mirror from the repo's config. |
| Private packages, or a private registry | No token is passed on and only the public registries are fetched from. | Not supported. |

Bun and PDM have not been tried.

**When a build or test box fails to install**, change the repo's [check settings](#check-settings-of-a-repo): the `build` command, or `env`. These apply to the boxes that build and test, not to the agents' boxes.

- Yarn 1, before the install in `build`:
  `sed -i -E 's#https://registry[.](yarnpkg[.]com|npmjs[.]org)/#http://127.0.0.1:3128/npm/#g' yarn.lock && yarn install --frozen-lockfile`
- Poetry, in `build`, then run the tests with `.venv/bin/python`:
  `python3 -m venv /tmp/p && /tmp/p/bin/pip install poetry poetry-plugin-export && /tmp/p/bin/poetry export -f requirements.txt -o /tmp/req.txt && python3 -m venv .venv && .venv/bin/pip install -r /tmp/req.txt`
- npm lock file that names another host, in `env`: `"npm_config_replace_registry_host": "always"`. npm then asks the public registry for every package in the lock file. A private package's name is sent there too.

Yarn 1 also writes the box's local address (`127.0.0.1:3128`) into a `yarn.lock` it creates. The gate looks for that address in the lock files a change adds or changes (yarn, bun, npm, pnpm, uv, Pipfile, poetry, Cargo, and pip's requirements and constraints files; not links, and not settings files such as `.npmrc` or `pip.conf`), sends it back to the builder, and pushes nothing while it is there.

### Downloads from another host

Only the boxes that build and test can be given another host; the agents' boxes never get one.

A build or test that needs a host which is not on the lists above, such as one a postinstall script downloads a binary from, fails. The first time a host comes up for a repo, the job stops and asks you, naming the host and what tried to reach it. It is not sent back to the builder. Later jobs only mention it.

Allowing it, for that repo only: run `hexaship allow-host files.example.org` in the repo's folder and type `yes`, or press the button on the job's page in the dashboard. Words passed on with `--said` are not accepted, and an agent is refused. `hexaship allow-host` lists what is allowed, and `hexaship allow-host --remove files.example.org` takes it back. The answer is kept in `~/.hexaship/hosts/`, outside every repo and box.

What a yes means: Hexaship downloads files from that host for that repo's build and test boxes, with `GET` and `HEAD` only. The only thing from the box it sends there is each file's address: no headers, no query, no body. Anyone who can change the repo's build can then make it download from that host, and can put words of their own in those addresses, so allow only hosts you trust.

**A yes may not be enough.** There is still no connection from the box to the host, so the build has to ask Hexaship for the file, at `http://127.0.0.1:3128/_host/<host>/<path>` in place of `https://<host>/<path>`. Set that in the `env` or `build` of the [check settings](#check-settings-of-a-repo), on the default branch or in this computer's file; an edit in the change being checked is ignored. Many tools take a download address from the environment, for example:

```json
"env": { "ELECTRON_MIRROR": "http://127.0.0.1:3128/_host/files.example.org/electron/" }
```

A tool with no setting for its download address still fails. A redirect is followed only over `https` to a host that is allowed too; you are asked about the other one. A host must be one exact name on port 443: no IP address, no `*`, and no name that leads to your computer or private network. Hosts known to take uploads or to collect what is sent to them (request catchers, web hooks, `script.google.com`), shared storage such as `storage.googleapis.com`, AI providers and the registries Hexaship already fetches from are refused.

## Jobs over the limit

A job over the limit is started and waits: `status` says it waits for a free slot and why, and `status --json` has `"queued": true`. It starts by itself when a running job finishes or needs you. Waiting jobs start in the order they queued, and a new job never jumps ahead of one that waits. A job that comes back for a slot (after it needed you, or a merge that goes back to checking) joins at the back. A waiting job whose process was stopped or got stuck is passed over after a few seconds. Merging after your yes does not wait. `stop` and `stop --all` work on a waiting job too.

Each running job uses a builder box or a reviewer box, and all of them share your tools' usage limits, so raise `max_running` with the machine's memory and your plan in mind.

## Approve for me

A job normally waits for your yes. With "Approve for me" on, a job with nothing left to look at merges by itself.

```sh
hexaship settings approve-for-me                                  # on or off
hexaship settings approve-for-me on                               # only at a terminal: it asks, you type yes
hexaship settings approve-for-me off                              # anyone, at once
```

The [dashboard](agents.md#dashboard)'s Settings page shows whether it is on (and since when, with your words) and the line to type to switch it on. It can switch it off, never on.

Only a person switches it on, at a terminal, by typing yes. Without a terminal it cannot be switched on, with `--said` or any other way, and it is refused inside a Hexaship agent. (A program that can drive a terminal of its own, outside Hexaship's containers, could type the yes; Hexaship cannot tell.) What you typed (and `--said` words, if you gave any) and the date are stored beside the setting and in `hexaship decisions`. The setting is for this machine and every repo on it.

It counts only when `config.json` and the decisions agree: the newest switch on record must be this very "on", with the same words and date. So a `config.json` written by hand or by a script switches nothing on, and neither does an old copy put back after `off`; `hexaship doctor` says so. The limit: a program running as you that can also write `hexaship.db`, or drive a terminal of its own, can still switch it on. Hexaship's containers can do neither.

**It merges alone only when all of this is true:**

- every check the repo has ran on exactly this version and passed: build, the repo's tests, and the browser checks when there is a web page
- as far as [the receipt](receipt.md) can tell from names, lines and assertion counts: no test was deleted, skipped, moved or wrapped where it does not run by default, no test holds fewer assertions, and no existing test or test helper was edited (only whole tests added); no test file was removed without its tests being found where they still run; no test file Hexaship cannot read was removed, lost a line or gained a skip; and the test command is as it was
- the review and the checks left nothing to read: no problem, warning or note, nothing not tested
- a review ran on this version, by a reviewer that differs from the builder in tool or model
- every part of the request was turned into a check
- the change touches none of payments, sign-in, customer data, secrets (key and env files), the pipeline (`.github`, CI, build and deploy files), the database, any `.hexaship*` file or folder, or a path the repo's `.hexaship.rules.json` names
- the plan rates it low or medium risk
- the checks on GitHub passed (a pull request with no checks waits for your yes) and no review is still needed
- no review on the pull request asks for changes: every review is read, anyone's and yours, and a request for changes counts until that reviewer approves or it is dismissed

**Everything else waits for your yes, as before,** and `hexaship status` or `show` says why. Whatever cannot be told (no check result, an unreadable rules file or job history, a list of changed files that is not complete) waits too.

It merges what the check cleared and nothing later: if the job is checked again, or gets something to read, while the setting waits for GitHub, the newer word stands.

Know the limit: what a change touches is told from file names, the plan and the repo's rules file. A payment or sign-in change in a file with an unremarkable name, which the plan did not mention, is not noticed. Name such paths in `.hexaship.rules.json` (`"person": [...]`).

**At the merge itself** it is the same path as your yes, for exactly the checked version:

- A new commit on the pull request cancels it. If the main branch moved, the job is checked again, at most three tries.
- `hexaship stop --all`, `stop <id>` and switching the setting off count up to the moment of the merge call to GitHub. A job checked before a `stop --all` is not merged by the setting, even after `resume`.
- It waits one minute for GitHub's checks to start and about 15 minutes more for them to finish. If the repo has GitHub Actions workflows and none of them reports on the version, the job waits for your yes. A check GitHub starts later is not waited for; if it is running or failed at the moment of the merge, the job waits for your yes.
- It applies to jobs checked while it is on. Jobs already waiting stay waiting; `hexaship retry <id>` checks one again.

**Once you reject a job, Approve for me never merges it,** even if the reject did not finish (the pull request could not be closed) and you retried the job. It then says "you rejected an earlier version of it" and waits for your yes. Your own yes still works. If Hexaship cannot read the job's decisions, the setting does not merge either.

**Approve for me never gives a review on GitHub.** It only merges. If the repo's rules ask for an approving review and nobody has given one, the job waits for your yes and says so: "this repo needs a review; Approve for me does not give one". It also waits when Hexaship cannot see whether a review is asked for (GitHub shows branch protection only to admins). An approval counts only from someone who can write to the repo, and only for this commit. Protection is never turned off.

What your own yes does then is unchanged: with the Hexaship App it posts your review and merges; with your own login someone else has to approve on GitHub first.

**Your yes is always posted by your own gh login, with the App too.** Your review, the merge, taking an approval back, and the ticket and plan calls run from your gh folder (`GH_CONFIG_DIR`, else `$XDG_CONFIG_HOME/gh`, else `~/.config/gh`) on github.com. `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN` and `GH_HOST` in the environment are not used for them, and `hexaship doctor` checks the same way. If you only had a token exported and no `gh auth login`, run `gh auth login`. If an earlier version posted an approval under a bot's token, GitHub shows it as the bot's, so it no longer counts as yours: approve again, or let Hexaship do it, from your own login. With the App, a merge now also waits for GitHub to show the pull request approved, or for the repo's rules to be known to ask for no review. GitHub shows branch protection to admins only: when the rules cannot be read and your login is surely not an admin of the repo, GitHub itself decides.

## Watch after a merge

Merging is not the end of it: main's CI can go red, a deploy can fail, an app can stop answering. For `watch.minutes` (30 by default) after a merge Hexaship made, it follows what happens to the merge commit and tells you if something goes wrong. It covers the merges Hexaship makes: your yes in `hexaship approve` or the dashboard, and [Approve for me](#approve-for-me). A pull request someone else merged, or one you merged on GitHub yourself, is not watched; that is a follow-up.

It reads, for the merge commit only and only with `GET` through `gh api`: every 30 seconds for the first 5 minutes, then once a minute (to go easy on GitHub's API), and once more at the very end of the window. The health URL is asked every 30 seconds throughout. What it reads:

- check runs and GitHub Actions workflow runs (a deploy workflow shows up as one, by its name),
- deployments and the latest status of each (environment, state, log link),
- commit statuses, which many deploy services report,
- and, when the repo has a health URL, that address.

It never re-runs, reverts, pushes or posts anything. Something still running is fine during the window; at the end it is reported as "was still running when the watch ended", not as green. A run that was cancelled is no alarm of its own (a repo may cancel an older merge's runs when a newer one lands), but it is told at the end as "was cancelled", not green. One missed health answer is nothing; only two in a row count. A source GitHub will not show (a login that cannot read deployments, say) is reported as "could not be read", also not green.

**The health URL** is asked from your computer, by Hexaship itself (not by an agent, a build or a test), with one plain `GET`: only `http` or `https`, no cookies, no credentials, a redirect is an answer and is not followed, 10 seconds at most to answer, and the body of the answer is never read or kept, only the status and a few words. 2xx and 3xx count as answering. It stops answering when two probes in a row fail, so about a minute after it goes down. The repo's health URL is read again at every look: changing or removing it during the window counts from the next one, and the result says if it was taken away. Without a health URL only CI and deploys are watched, and the result says so. The address is yours and in `config.json`: no change and no repo can set it. Where it is written in a job's history, on its page and in the inbox, its query and fragment (where an address often keeps a secret) are left out; the settings keep and show the whole address.

**What you see.** All green for the whole window: the job's page and `hexaship show` say "Watched 30 minutes, all green." Something red: at the read or the health look that sees it (within about 30 seconds in the first 5 minutes, within a minute after that for CI and deploys, about a minute for the health URL) the job is in `hexaship inbox` and at the top of the dashboard's Waiting list, with what failed, its link and the last health answer. It stays there, though merged, until you run `hexaship dismiss <id>` or press Dismiss. A new red thing brings it back, and so does something new at the end that is still running, cancelled or unreadable; the same failure told again at the end does not. Only the person dismisses, at a terminal or in the dashboard, not an agent and not words passed on.

**Restarts.** The window, the merge commit and what was last seen are saved with the job. The job's own background process does the watching; if it is stopped or the computer restarts, `hexaship watch`, the dashboard, `hexaship inbox`, `hexaship status`, `hexaship show` and `hexaship resume` start it again while the window is open, and only one process can hold a job, so there are never two watchers. A watch found after its window ended writes "The watch ended while Hexaship was not running; last seen: ...". If the window is over and no result was written, the job's page says so and `hexaship resume <id>` writes it. The stop switch (`hexaship stop --all`) pauses the watch too. `hexaship stop <id>` on a merged job says it is merged: a watch only reads and ends by itself.
