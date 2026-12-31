# macOS (Apple silicon)

Hexaship runs on Macs with Apple silicon and macOS 14 or newer. Linux is where it is tested most: [quickstart](quickstart.md).

**What has run on a real Mac** (one M3 MacBook Pro, 28 and 29-12-2026): the one-line install, `hexaship setup`, the download of the ready-made arm64 image (3 minutes), one job from request to an open pull request, and the container tests of the box and the check (`./internal/box`, `./internal/check`) with `HEXASHIP_REQUIRE_BOX=1`, apart from one test-only failure (`TestProxyUnderALongTempFolder`). In `./internal/agent`, `TestClaudeRunAndLogin` failed there on a test-only path difference (`/var` against `/private/var`). Approving and merging from a Mac, the dashboard and `hexaship mcp` have not been run there yet.

**Known issue on a Mac:** in a test where Codex builds and Claude reviews, Claude sometimes finds no git repository in its box; the cause is not known yet. Hexaship's own review reads plain files, not git, and a reviewer that could not read the change never passes it.

**Intel Macs are not supported yet.** The install line says so and stops. To try it anyway, for testing only: `curl -fsSL https://hexaship.dev/install.sh | HEXASHIP_ALLOW_INTEL=1 bash`. On Intel, Homebrew lives in `/usr/local`, so use `eval "$(/usr/local/bin/brew shellenv)"` where this page says `/opt/homebrew`.

## Install

Homebrew is needed only if one of podman, gh, or git 2.41 or newer is missing, and the installer names which. If all three are already there, from MacPorts (`/opt/local/bin` is looked at and put first on the PATH) or from anywhere else, skip step 1. Go needs no step: if you have none, the installer gets it from go.dev.

1. Install [Homebrew](https://brew.sh). It asks for your password itself:

   ```sh
   /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"
   eval "$(/opt/homebrew/bin/brew shellenv)"
   ```

2. Sign in to GitHub, then run the install line:

   ```sh
   brew install gh   # skip if gh is already there (MacPorts: sudo port install gh)
   gh auth login
   curl -fsSL https://hexaship.dev/install.sh | bash
   ```

On a Mac the one line hands over to [`scripts/install-macos.sh`](../scripts/install-macos.sh), fetched through your `gh` sign-in. It was run on one M3. It keeps its copy of the code in `~/.local/share/hexaship/src`.

macOS's bash is 3.2. The install line's hand-off was checked with it by hand, in a Linux container (bash 3.2.57). CI runs the same test with a newer bash only.

The installer never uses `sudo`. It:

- installs what is missing with Homebrew: `podman`, `gh`, `git` (2.41 or newer);
- if there is no `go`, downloads it from go.dev into `~/.local/share/hexaship/go`, checked against the checksum go.dev publishes;
- creates a rootless podman machine if you have none, and starts it. Containers on a Mac run inside this small Linux VM. A new one gets up to 8 CPUs, enough memory for two jobs where the Mac has it (at most five eighths of the Mac's memory) and a 100 GB disk that only takes the room it uses. `HEXASHIP_VM_CPUS`, `HEXASHIP_VM_MEMORY_MB` and `HEXASHIP_VM_DISK_GB` change that. A machine you already have is started, never changed. A start that takes more than 300 seconds is stopped, and `HEXASHIP_VM_START_TIMEOUT` (in seconds) changes that limit. A machine that was stopped after a failed start gets up to 120 seconds to stop (`HEXASHIP_VM_STOP_TIMEOUT`); if it is still running then, the installer says to run `podman machine stop` before trying again;
- checks your GitHub access, builds Hexaship into `~/.local/bin` and offers to install Claude Code.

Then follow the [quickstart](quickstart.md) from where it checks the machine and gets the image (`hexaship doctor --install`).

**The box image on Apple silicon.** On the first setup, `hexaship doctor --install` (or `hexaship setup`) downloads the ready-made arm64 image, about 1.2 GB, by the exact digest this version names (when one is published for this version; else it says so and offers to build). That image was built under emulation; it has run on a real M3. The download needs no sign-in. It then prepares the image for your user, once, which takes some minutes. If the download does not work, `hexaship doctor --install --build-image` builds the same recipe on your Mac instead: allow 15 minutes or more.

After a restart of the Mac, run `podman machine start`. `hexaship doctor` at a terminal offers to start it, and `hexaship doctor --install` starts it.

## What is the same

The commands, the job stages, the gate, approve and merge, the two GitHub logins, the dashboard, `hexaship mcp` and the settings are the same code as on Linux.

## What differs inside

- **Containers run in a VM.** `doctor` checks that the machine exists, runs, is rootless and has at least 4 CPUs.
- **The way out of a container.** On Linux a unix socket to Hexaship's proxy is mounted into the container. A socket made on a Mac cannot be opened from inside the VM, so on macOS the proxy listens on the Mac's loopback and a second small container (the relay) makes the socket instead, in a Podman volume made for that one run, and forwards it to that port. The container mounts the volume (read-only) where Linux mounts its folder, and still has no network at all: no card but `lo`, no route, no gateway. The relay has not yet run on a real Mac: the Mac run described at the top of this page predates it. A first version put the container on an internal Podman network; it could still connect to that network's gateway address, which is the VM's, so it was dropped. The machine's SELinux gives each container its own categories, so the relay and the container of one run are given the same random level, or the container could not open the socket; a relay that does not make its socket in 10 seconds counts as a container that could not be made. The same allow-list and relay answer on the Mac. Other programs on your Mac, and any container in the podman machine, can connect to that port too; it gives them only package downloads and the listed hosts, and the model relay answers only calls that carry a login stand-in made at random for each run.
- **Folders.** Containers mount only the job's own folders under `~/.hexaship` and temporary folders. The podman machine shares `/Users`, `/private` and `/var/folders` by default, which covers them. A `HEXASHIP_HOME` or `TMPDIR` outside those three cannot be mounted.
- **Who a container runs as.** Your Mac user id (usually 501), not the image's user.

## What does not hold on macOS yet / not tested

Each rule of [ARCHITECTURE.md](../ARCHITECTURE.md#rules-that-never-bend), and where it stands. "Unknown" means no Mac has run it. "Passed on one M3" means the `./internal/box` and `./internal/check` tests named under [Proving it on a Mac](#proving-it-on-a-mac) passed there.

| Rule | On macOS |
|---|---|
| 1. Not tested counts as failed | **Holds:** same code. |
| 2. Approval belongs to one exact commit | **Holds** for the commit: same code. The check that a person is at a terminal, and the hidden typing of the claude token in `hexaship setup`, are new terminal code for macOS: **not yet checked on a Mac**. If the check is wrong, approve at the terminal is refused, or a program without a terminal is taken for a person. |
| 3. Agents, builds and tests run in containers | **Holds inside the VM only.** |
| 3. No container sees Home, `gh`, SSH or git credentials, or gets a login file | **Partly passed on one M3:** the box and check tests named below passed; `TestBuilderCannotReachHexashipsIdentity` (agent) was not shown passing there. The same folders are mounted as on Linux, and on macOS `~/Library` (keychains, browser data) is refused too, whatever the letter case. The VM itself does see all of `/Users`: see below. |
| 3. Read-only system, no capabilities, seccomp, no new privileges | **Holds inside the VM only:** the same podman options. The VM read the seccomp file from `~/Library/Caches` on the M3; if it cannot, the container does not start. |
| 3. Memory, CPU and process limits | **Holds inside the VM only**, and all containers together are capped by the VM's size. **Not yet checked on a Mac.** |
| 3. Short allow-list to package registries; the app under test has no network | **Unknown.** `--network none` for the app under test, as on Linux. The socket-in-a-volume way is checked so far only by tests that need no container (a fake podman); the box tests of it have not run yet, on Linux or a Mac. See Proving it on a Mac. |
| 3. Only model calls through the relay; the claude token and codex's login stay on the host, added by the relay | **Holds:** same host code. On the M3, codex kept its login in `~/.codex/auth.json`; if it moves it to the macOS keychain, a codex job stops. |
| 4. Checks and `.hexaship.json` come from outside the change | **Holds:** same code. A Mac's disk ignores letter case; Hexaship already refuses `.git` in any case and names that differ only in case. |
| 5. Payments, sign-in, customer data and pipeline changes go to a person | **Holds:** same code. |
| 6. A plan goes to GitHub only when you allowed it | **Holds:** same code. |
| 7. Text is plain and says what to do next | **Holds.** |
| Host git never runs on git data an agent could write | **Partly:** `TestGitCommitWorksButConfigAndHooksAreProtected` (box) passed on the M3; the agent tests for it were not shown passing there. Same code, on a different filesystem. |

Weaker than Linux, or different, and known before any Mac run:

- **The VM sees your home folder.** Containers do not, but a break-out from a container lands in the VM, and from there `/Users` is readable. On Linux a break-out lands as your user, with the same files in reach. Sharing only Hexaship's folders with the VM would be tighter; it is not done.
- **Your podman settings are not pinned out.** On Linux, Hexaship's own `containers.conf` stops your settings adding folders, devices or variables to a container. On macOS the VM's `containers.conf` decides that, and Hexaship cannot set it. Capabilities are still dropped and proxy variables still not passed on. Do not add volumes or variables to the podman machine's settings.
- **Test results may differ from Linux.** The files of a check run sit on a shared Mac folder: the disk ignores letter case, unix sockets or pipes made inside the repo folder may fail, and many small files are slow.
- **Package downloads go through a relay container** and a socket in a volume, and the VM's network, which may be slower than on Linux.
- **Newer podman.** Homebrew installs podman 6; Hexaship is tested with podman 5.7 on Linux.
- **Open podman reports** that may touch this: [containers created at the same moment failing to start](https://github.com/containers/podman/issues/29848).
- **Apps started from the Dock** may not have `/opt/homebrew/bin` on their `PATH`, so Hexaship started by one would not find podman.

## Proving it on a Mac

After the install, on the Mac:

```sh
cd ~/.local/share/hexaship/src
hexaship doctor --install
HEXASHIP_REQUIRE_BOX=1 go test -count=1 -v -p 1 -timeout 30m ./internal/box/ ./internal/check/ ./internal/agent/
```

`HEXASHIP_REQUIRE_BOX=1` matters: without it a test that cannot start a container is skipped and the run looks green. All must pass. The only `SKIP`s expected are the live ones (`TestLive*`, which use your AI accounts), four that do not apply on a Mac (`TestProxyUnderALongTempFolder`, `TestInstallFetchesGo`, `TestExportKeepsCaseTwinsOnACaseSensitiveDisk`, `TestExportCaseTwinsWithTheRealProbe`), and `TestSandboxVersions` (slow: `HEXASHIP_SLOW=1`, plus `HEXASHIP_SANDBOX` and `HEXASHIP_TRIAL_CHECKS` pointing at the sample app's versions and checks).

On Linux, `HEXASHIP_TEST_GOOS=darwin` runs these tests along the macOS paths with the local podman. That checks the logic, including the relay container and its volume; it says nothing about the VM. In this mode on Linux the proxy listens on every address of the computer while a test runs (a container there does not reach the computer's loopback), so it is for a test machine, not one on an open network.

| Rule | Tests that prove it |
|---|---|
| Sees only its own folders; no Home, logins or keys | `TestSeesOnlyItsFolder`, `TestRefusesDangerousMounts`, `TestMountRulesForJobFoldersAndLogins`, `TestNoKeyReachesABox`, `TestSecretsNeverOnCommandLine`, `TestBuilderCannotReachHexashipsIdentity`, `TestCheckBoxesCannotReachHexashipsIdentity` |
| Read-only system | `TestReadOnlyRootAndWritableTmp` |
| Network limits | `TestNoNetworkByDefault`, `TestPackagesNetwork`, `TestTwoBoxesAtOnceAndShareNetwork`, `TestRelayTakesOnlyRequestsMadeToIt`, `TestFetchGoModuleAndNpmPackage`, `TestBoxFetchesARedirectedGoModule`, `TestWayCarriesManyLargeTransfers`, `TestWayLeadsOnlyToTheProxy` |
| Git data stays out of reach | `TestGitCommitWorksButConfigAndHooksAreProtected`, `TestBoxGitAttacksCannotReachTheHost`, `TestNestedGitFoldersAreRefusedAfterTheBox`, `TestPersonsCheckoutIsNeverMounted`, `TestSymlinkedObjectStoreIsRefused` |
| Stops and cleanup | `TestCancelRemovesContainer`, `TestCancelKillsABoxThatIgnoresSIGTERM`, `TestDetachKeysCannotLetGoOfABox`, `TestBoxesOfADeadOwnerAreRemoved`, `TestCachesBelongToOneJobAlone` |

No test checks the memory, CPU or process limits against a running container, on Linux or macOS. On the Mac, check them by hand. This should print `536870912`, `100000 100000` and `512`:

```sh
podman run --rm --memory 512m --cpus 1 --pids-limit 512 localhost/hexaship-box:2 cat /sys/fs/cgroup/memory.max /sys/fs/cgroup/cpu.max /sys/fs/cgroup/pids.max
```

Then by hand: one job from `hexaship build` to merged, approving at the terminal; the dashboard; and `hexaship mcp` from Claude Code.
