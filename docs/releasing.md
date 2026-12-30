# Releasing

A release is tagged only after the release gate is green on that exact commit.

## Set up once

On the Linux computer that runs the gate: git, Go, podman, `claude`, `codex` (signed in), `gh` (signed in), `ssh`, `jq`, `python3`, `node` and `timeout` (coreutils).

- **The gate's own Hexaship Home.** In a clone of the live repo, run `HEXASHIP_HOME=~/.hexaship-gate hexaship setup`: it takes the claude token and the GitHub login, and both Claude Code and Codex must be ready. Leave "Approve for me" off. It must be a Home of its own: the gate refuses your `~/.hexaship`. The gate copies no login anywhere (Codex keeps its own in `~/.codex`).
- **A live repo** that exists for this, with a `README.md` and a `.hexaship.json` on main that has a `build` command. Each run opens two pull requests there and closes them.
- **A Mac** with Apple silicon that ssh reaches without asking anything (a key, and its host key already known), with git 2.41 or newer, Go, podman, `jq`, `python3` and `node`, and `podman machine init` done.

The gate builds the box image on both computers, replacing the local `localhost/hexaship-box` image of that tag. So it does not exercise the download of the ready-made image from ghcr.io that a new user gets (the one pinned in `build/box/pin.go`).

## Run the gate

From a clean checkout of the commit to release, with its `## X.Y.Z` section in `CHANGELOG.md`. The gate tests a fresh copy of that commit, so you can go on working in the checkout:

```sh
scripts/release-gate.sh --version X.Y.Z --mac <ssh host> --live owner/repo --home ~/.hexaship-gate
```

It takes hours at worst: each live job may take 45 minutes, and each package's tests up to 60. The report is `dist/gate/gate-<commit>.md`, with every step's full log in the folder next to it. From the logs the report takes only the test summary lines, the names of skipped tests, and the lines that start with `NOTE` or `REASON` (its Note column), with the common shapes of tokens and keys cut out. The logs themselves are not cleaned of secrets.

**GREEN** (exit 0) means all of these ran on this commit and passed:

- Linux: the box image built fresh, `gofmt`, `go vet`, every test with the containers required, shellcheck, the install and release script tests, and a release build.
- The Mac: the image built there, `gofmt`, `go vet`, every test with the containers required, and the install script with the Mac's own bash.
- Live, once with Claude building and once with Codex: a pull request was opened, its build passed, another agent reviewed it and passed it, and the job waited for a person. The gate then rejects it. It approves and merges nothing, and does not look at the live repo's own GitHub checks.

A test that skips fails its step, apart from the few `scripts/release-gate.sh` names with the reason (the live tests among them); the report lists every skipped test.

A step that was not asked for (no `--mac`, no `--live`, or left out by `--only linux,mac,live`) is NOT RUN, and the report is NOT GREEN.

## Tag and publish

Add `--tag` to the same command (all of `--mac` and `--live`, and no `--only`), on a commit that is `origin/main`. It runs the whole gate, and only after GREEN makes the annotated tag `vX.Y.Z` with the result table in it. It pushes nothing; it prints the line to run:

```sh
git push origin vX.Y.Z
```

The pushed tag starts [the release workflow](../.github/workflows/release.yml), which builds the programs and makes a **draft** GitHub release with `SHA256SUMS` and that version's notes. It runs on the release slot ([ci/runner/README.md](../ci/runner/README.md)), and waits in the queue while there is none. A person reads the draft and publishes it.
