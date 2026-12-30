# Releasing

A release is tagged only after the release gate is green on that exact commit.

## Set up once

On the Linux computer that runs the gate: git, Go, podman, `claude`, `codex` (signed in), `gh` (signed in), `ssh`, `jq`, `python3`, `node` and `timeout` (coreutils).

- **The gate's own Hexaship Home.** In a clone of the live repo, run `HEXASHIP_HOME=~/.hexaship-gate hexaship setup`: it takes the claude token and the GitHub login, and both Claude Code and Codex must be ready. Leave "Approve for me" off. It must be a Home of its own: the gate refuses your `~/.hexaship`. The gate puts no login anywhere lasting: the live tests keep a copy of the claude token in the run's temporary folder, removed when the gate ends (Codex keeps its own login in `~/.codex`).
- **A live repo** that exists for this, with a `README.md` and a `.hexaship.json` on main that has a `build` command. Each run opens two pull requests there and closes them.
- **A Mac** with Apple silicon (arm64 shell and arm64 Go, not Rosetta) that ssh reaches without asking anything (a key, and its host key already known), with git 2.41 or newer, Go, podman, `jq`, `python3` and `node`, and `podman machine init` done.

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
- Live: the tests that use real AI accounts and guard the walls (the relay refuses everything but a model call, neither tool has a web tool, hooks committed in the repository do not run), with the claude token of the gate's Home and the `codex` login in `~/.codex` (or `CODEX_HOME`). The tests keep a copy of the token in a temporary folder that goes when the gate ends.
- Live, once with Claude building and once with Codex: a pull request was opened, its build passed, another agent reviewed it and passed it, and the job waited for a person. The pull request on GitHub was still the version that was built and reviewed: one that moved, or that GitHub would not show, fails. The gate then rejects it. It approves and merges nothing. Whether the live repo's own GitHub checks passed does not count.

A test that skips fails its step, apart from the few `scripts/release-gate.sh` names with the reason; the report lists every skipped test. So does a package with tests of which none ran.

Tests and builds run from an empty environment with only `PATH`, `HOME` and the few names a login needs, with Go's own settings (`go env -w`, `go.work`) not read. A setting you rely on for them, such as a proxy, is not passed on.

A step that was not asked for (no `--mac` or `--mac-result`, no `--live`, or left out by `--only linux,mac,live`) is NOT RUN, and the report is NOT GREEN. The one exception is `--skip-mac` (below).

## The Mac by hand

When ssh cannot reach a Mac, a person runs its part on one. The commit must be on GitHub. The Mac needs Apple silicon, git 2.41 or newer, Go, podman, `jq`, `python3`, `node`, and `podman machine init` done. In a native (not Rosetta) terminal there, set a short name for the address, then two commands (`<commit>` is the full 40 characters):

```sh
b=https://raw.githubusercontent.com/hexaship/hexaship/main
curl -fsSLO $b/scripts/release-gate-mac.sh
bash release-gate-mac.sh <commit>
```

[`release-gate-mac.sh`](../scripts/release-gate-mac.sh) downloads the source of that commit into a new folder under the home folder, removed at the end, and does there what the gate does over ssh, with the same environment and the same list of tests that may skip. It starts the podman machine if it is stopped and leaves it running, along with the box image it built. It writes `~/hexaship-mac-<first 12 of the commit>.txt` and says PASS or FAIL. That file goes back to whoever runs the gate, attached or pasted. On FAIL the full log is also kept next to it: it is not cleaned of secrets.

The file holds the commit, the date, the macOS, Go and podman versions, each step's exit code and time, and each test's name with pass, fail or skip. No test output is in it.

Then, on the Linux computer, give `--mac-result` in place of `--mac`:

```sh
scripts/release-gate.sh --version X.Y.Z --mac-result hexaship-mac-<commit>.txt --live owner/repo --home ~/.hexaship-gate
```

The gate refuses a file for another commit, one that is cut off, or one with a line it does not know. It judges the steps and the tests itself, by the rules it uses over ssh, and lists the Mac's packages itself. It cannot tell whether the file was edited: it is as good as the person who sends it.

## Releasing without the Mac

This is a person's decision, for a release that cannot wait for a Mac. Say why, in one line:

```sh
scripts/release-gate.sh --version X.Y.Z --skip-mac "<reason>" --live owner/repo --home ~/.hexaship-gate
```

The Mac rows are then NOT RUN with `decision: <reason>`. When everything else passes, the verdict is `GREEN WITHOUT MAC (decision: <reason>)` and `--tag` is allowed; the report and the tag message both say so. Nothing then shows that this commit works on a Mac, so say so in the release notes. `--skip-mac` is not accepted with `--mac` or `--mac-result`, and it excuses nothing but the Mac.

## Tag and publish

Add `--tag` to the same command (with `--live`, one of `--mac`, `--mac-result` or `--skip-mac`, and no `--only`), on a commit that is `origin/main`. It runs the whole gate, and only after GREEN (or GREEN WITHOUT MAC) makes the annotated tag `vX.Y.Z` with the result table in it. It pushes nothing; it prints the line to run:

```sh
git push origin vX.Y.Z
```

The pushed tag starts [the release workflow](../.github/workflows/release.yml), which builds the programs and makes a **draft** GitHub release with `SHA256SUMS` and that version's notes. It runs on the release slot ([ci/runner/README.md](../ci/runner/README.md)), and waits in the queue while there is none. A person reads the draft and publishes it.
