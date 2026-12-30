# CI: where each job runs

- **Pull requests and pushes to main** (`ci.yml`: `test`, `test-arm64`, `install`, `macos`) run on GitHub-hosted runners, forks included: Ubuntu on x86_64 and arm64, and macOS on Apple silicon. The ruleset on `main` requires `test` and `install`.
- **Our own runners** take only the box image build (`box-image.yml`, run by hand from main), the container tests (`boxes.yml`, after a merge) and releases (`release.yml`, on a tag).

The box image is not there in `ci.yml`, so the engine's container security tests (box, agent, work, check) skip on pull requests. They run on the boxes slot (below), after each merge to main. Reviewers of a change to those packages still run them on the CI host before the merge. A hosted Mac cannot run podman's virtual machine, so nothing on macOS starts a container.

## The quick slots: one fresh container per job

Every job on our own runners runs in its own rootless container that exists for that job only. The quick slots now serve only `box-image.yml` (the x86_64 build and the pin job).

- **Mint** (`host/hexaship-ci-mint`, runs as the repo owner): keeps single-use runner configs in `/var/lib/hexaship-ci/spool/quick` (two; the boxes and release slots below have their own). The GitHub login stays with the owner; neither the runner user nor any container sees it.
- **Slots** (`host/hexaship-ci-job`, units `hexaship-ci@quick-1` and `@quick-2`, user `ghrunner`): take one config, start a fresh `hexaship-ci:1` container, pass the config on stdin, run exactly one job, remove the container. Default seccomp and capabilities, nothing from the host mounted; podman inside uses plain `vfs` storage.
- **What a job container never sees:** a host folder it can write, a container socket, a login or key, a cache shared with another job. Everything is downloaded fresh or comes from the image.
- **Limits:** 6 GB and 4,096 processes per container, inside the ghrunner slice caps (9 GB, 10 CPUs) and its firewall (no tailnet, LAN or private ranges).

Labels: `self-hosted`, `hexaship-ci`, `workshop` (a label name only, kept so registered runners need no change; old branches that still ask for `workshop` run in containers too).

## Install, update, revert
1. Stage: copy this folder, the runner tarball (`actions-runner-linux-x64-2.339.1.tar.gz`, sha256 `54f81005…ba11f`).
2. `sudo bash host/install.sh` (it first runs `host/harden-loopback.sh`: the runner user may reach only DNS on loopback; it stops if a check fails), then as the owner: install `host/hexaship-ci-mint` to `~/.local/bin`, the unit to `~/.config/systemd/user/`, `systemctl --user enable --now hexaship-ci-mint`.
3. Runner or Go version changed: rerun install (it rebuilds the image).
4. Revert: `sudo bash host/revert.sh` and `sudo bash host/harden-loopback.sh --revert`, stop the mint, delete leftover `ci-*` runners.

## Pull requests from forks

A fork's code must not run on the CI host.

- **The workflow.** `ci.yml` asks only for GitHub-hosted runners, so a fork's pull request is checked there like any other, with a read-only token and no secrets. `fork-guard_test.sh` fails if a job in it asks for anything else.
- **Approval.** Keep "require approval for all external contributors" on (Settings, Actions, General). Read a fork's changes to `.github/workflows` before approving its run: the workflow that runs is the pull request's own copy.
- **The runner.** A fork can edit a workflow to ask for one of our labels. So the quick slots run `fork-guard.sh` before every job. It is inside the job image. It kills the runner if the pull request comes from a fork. A slot starts no container from an image without the guard's label and entry point. The boxes and release slots have their own, stricter guards.
- **The limit.** A fork that edits `ci.yml` can make a job named `test` or `install` pass without testing anything. No file in this repository can stop that: do not merge a change to the workflows on its green checks. hexaship is an organisation, so an organisation ruleset with "Require workflows to pass before merging" would close this by running the workflow from main. Check that the plan offers it before relying on it.

## Steps for the maintainer (settings, not code)

Set up the release slot once, from a clean checkout of main. Do it before the next tag: a tag pushed earlier queues.

    sudo ci/runner/host/install-release.sh

And keep these:

1. The ruleset on `main` requires `test` and `install` from GitHub Actions, with the branch up to date, and nobody can bypass it.
2. Do not make `boxes` a required check. It runs only after a merge, so every pull request would wait for it forever.
3. Settings, Actions, General: require approval for all external contributors before fork pull request workflows run.

## The boxes slot: container security tests on main only

`.github/workflows/boxes.yml` runs `go test` for `internal/box`, `agent`, `work` and `check` on every push to main, with `HEXASHIP_REQUIRE_BOX=1`: a missing box image is a failure, not a skip. It tests what has already merged: it cannot block a pull request. About 25 minutes per push, 15 of them building the box image.

**Install or update** (your own account, from a clean checkout whose HEAD is main on GitHub; the script refuses anything else and prints the commit it installs). That check guards against mistakes (a stale or edited checkout), not against a compromised account: whoever controls your account controls what you run with sudo.

    sudo ci/runner/host/install-boxes.sh

**Remove everything** (user, units, files, limits and firewall rules):

    sudo ci/runner/host/install-boxes.sh --undo

**What it sets up**
- A user of its own, `hxboxes` (no login shell, home closed to others), with its own podman store. It shares nothing with `ghrunner`.
- A system unit `hexaship-ci-boxes.service` (`User=hxboxes`, `Delegate=yes`, `Nice=10`) in `hxboxes.slice`: CPU weight 20 (others have 100), at most 8 CPUs, 5 GB of memory and 1 GB of swap. No disk IO weight: it does nothing on these disks. The unit, the slice and the launcher (`/usr/local/lib/hexaship-ci-boxes/job`) belong to root.
- The image store holding the job image, with the guard inside it, is still writable by `hxboxes`: whoever breaks out of a job container to that user can replace the image for later jobs.
- A `boxes` kind in the minter (`host/hexaship-ci-mint`, on your account): one single-use runner config waiting in `/var/lib/hexaship-ci-boxes/spool/boxes`, labels `self-hosted,hexaship-ci-boxes` and no others. The script installs and restarts the minter. Each runner takes one job and is gone; nothing long-lived is stored on the slot. The GitHub login stays with you.
- One fresh job container per job, nothing kept between jobs. Unlike the quick slots it gets CAP_SYS_ADMIN and CAP_DAC_READ_SEARCH inside its own user namespace (not on the host), an unmasked /proc, its own cgroup subtree and /dev/fuse, so that the tests can start boxes inside it. Job steps run as an ordinary user in it. 4.5 GB, no swap; the install checks that the kernel has that limit on the container and stops if not.
- Firewall rules as for the quick slots' user: no loopback (except DNS), no private or tailnet addresses.

**Who can get code onto it.** Whoever can merge into main. Its ruleset asks for a pull request with one approval (of the last push, by someone else) and the checks `test` and `install`, and allows no force-push, deletion or bypass. The checks come from the workflow file of the commit being checked, and an admin's token can change the ruleset itself.

**What keeps everything else off it**
1. The workflow runs on `push` to `main` only, and the job has an `if:` saying the same.
2. The runner's own pre-job hook (`boxes/guard.sh`, inside the job image, not writable by jobs) refuses anything but job `boxes` of `.github/workflows/boxes.yml` read from `refs/heads/main`, on a push to main of this repository. A branch that writes its own workflow asking for this label is refused. A failed hook alone would not stop `if: always()` steps, so on refusal the hook kills the runner and the container ends before any step.

**What it does not protect against**
- Anything that reaches main (above), including test code and Go dependencies: it runs here, can read its own job's single-use runner config, and can send data out to the internet.
- The kernel is shared with the host. CAP_SYS_ADMIN in a user namespace and an unmasked /proc give a kernel bug more to work with than a pull request job has.
- The hook checks the names GitHub gives it (ref, event, workflow file and the ref it was read from); it has no token and does not compare file contents itself.
- A branch can still queue jobs for the label. They are refused, but each one uses up the waiting runner, and a real run waits for the next.

**Upkeep:** GitHub stops giving jobs to an old runner some weeks after a new release: raise `RUNNER_VERSION` and `RUNNER_SHA256` in `install-boxes.sh`, merge, and run it again (it cancels a job in progress). `host/revert.sh` tells you to stop the minter; that also stops this slot getting runners. Logs: `sudo journalctl -u hexaship-ci-boxes`, and `journalctl --user -u hexaship-ci-mint`.

## The release slot: the release job on a runner of its own

`.github/workflows/release.yml` makes a draft GitHub release when a tag `v*` is pushed. It has `contents: write`, so it asks for the label `hexaship-ci-release`, which only this slot carries, and no pull request code runs beside it. A person still publishes the draft. **Until the slot is installed, a release job stays queued** (GitHub's documented limit for a queued self-hosted job is 24 hours, after which it fails; re-run it then).

**Install or update** (your own account, from a clean checkout whose HEAD is main on GitHub; the script refuses anything else and prints the commit it installs). That check guards against mistakes (a stale or edited checkout), not against a compromised account: whoever controls your account controls what you run with sudo.

    sudo ci/runner/host/install-release.sh

**Remove everything** (user, units, files, limits and firewall rules; release jobs then queue):

    sudo ci/runner/host/install-release.sh --undo

**What it sets up**
- A user of its own, `hxrelease` (no login shell, home closed to others), with its own podman store. It shares nothing with `ghrunner` or `hxboxes`.
- A system unit `hexaship-ci-release.service` (`User=hxrelease`, `Delegate=yes`, `Nice=10`) in `hxrelease.slice`: at most 8 CPUs, 5 GB of memory and 1 GB of swap. The unit, the slice and the launcher (`/usr/local/lib/hexaship-ci-release/job`) belong to root.
- A `release` kind in the minter: one single-use runner config waiting in `/var/lib/hexaship-ci-release/spool/release`, labels `self-hosted,hexaship-ci-release` and no others. The script installs and restarts the minter. Each runner takes one job and is gone. The GitHub login stays with you.
- One fresh job container per job, nothing kept between jobs, with podman's default seccomp and capabilities, no device and nothing from the host mounted: a release build needs no nested containers. 4.5 GB, no swap; the install checks that the kernel has that limit on the container and stops if not.
- Firewall rules as for the quick slots' user: no loopback (except DNS), no private or tailnet addresses.

**What keeps everything else off it**
1. The workflow runs on pushed tags `v*` only.
2. The runner's own pre-job hook (`release/guard.sh`, inside the job image, not writable by jobs) refuses anything but job `release` of `.github/workflows/release.yml`, read from the pushed tag, on a push of a tag `v*` in this repository. A branch that writes its own workflow asking for this label is refused, and the hook kills the runner before any step.
3. The quick slots do not carry the label. Their guard (`fork-guard.sh`) also refuses `release.yml`, from the next time their job image is rebuilt (`host/install.sh`).

**What it does not protect against**
- Whoever can push a tag. The workflow that runs is the tagged commit's own, so its steps (and the "tag is on main" check, a guard against mistakes) can be edited in that commit, and it runs here with `contents: write`. The same goes for the code and Go dependencies that commit builds.
- `contents: write` outside this slot. A branch can write its own workflow that asks for that permission and the quick slots' label. This slot keeps the real release away from pull request code; it does not limit who can get such a token. That takes repository settings (who can push, tag rules).
- An old tag whose `release.yml` still asks for `hexaship-ci` runs on the quick slots until their image has the new guard.
- The kernel is shared with the host.
- A branch can still queue jobs for the label. They are refused, but each one uses up the waiting runner, and a real release waits for the next.
- The image store of `hxrelease` is writable by that user: whoever breaks out of a job container to it can replace the image for later jobs.

**Upkeep:** as for the boxes slot: raise `RUNNER_VERSION` and `RUNNER_SHA256` in `install-release.sh`, merge, and run it again. Run it again too after a change to `release/`, the guard or the repository's name (the guard inside the image and the minter both name it). Logs: `sudo journalctl -u hexaship-ci-release`, and `journalctl --user -u hexaship-ci-mint`.
