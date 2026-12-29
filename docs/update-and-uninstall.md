# Update and uninstall

For Linux. Run every command as your normal user.

## Update

Run the install line again:

```sh
curl -fsSL https://hexaship.dev/install.sh | bash
```

Run the install line from your repo's checkout, when no job is running. On a machine that already has Hexaship it:

- downloads the latest release, checks it against the release's `SHA256SUMS` and replaces `~/.local/bin/hexaship`. The download uses `gh` when it is signed in, and plain `curl` otherwise. `SHA256SUMS` comes from the same release as the program: it shows the download is whole, not who made it. Signing and attestation are not done yet. For a certain release, set `HEXASHIP_VERSION` (`curl -fsSL https://hexaship.dev/install.sh | HEXASHIP_VERSION=0.1.0 bash`);
- where no release can be downloaded, or with `HEXASHIP_REF` or `HEXASHIP_SRC` set, fetches the source (`main`) into `~/.local/share/hexaship/src` and rebuilds instead (that needs `gh`, signed in, and Go, which it downloads if missing). The steps after a release install, such as `hexaship setup`, still use `gh` too;
- says so when the release is older than the program it replaced, such as a build from `main`, and names any `hexaship run-job`, `watch`, `dashboard` or `mcp` still running the old program: restart those;
- leaves `~/.hexaship` (token, GitHub App, settings, jobs) alone;
- installs only what is missing, and asks for your `sudo` password once, and only if it needs it;
- then starts `hexaship setup`, which skips what is done. It may ask which repo to work on. Press Ctrl-C there if you only wanted the new build, which is already in place. If the next job says the box image is missing, run `hexaship doctor --install`.

If an update changes how the box image is made, `hexaship setup` and `hexaship doctor --install` say that yours is older. They download the ready-made image, or else ask before building it here (`--build-image` builds without asking). On no, or with no terminal, nothing is built: they say the old image is kept and carry on, and jobs go on using it until you build or download the new one. Plain `hexaship doctor` notes it too. An image built here before Hexaship recorded the recipe counts as older once. A build or a download that replaces an older image removes that one, unless it has another name or is in use.

If it says it could not update the source folder, delete that folder and run the line again.

If you installed by hand, from your own clone in `~/hexaship`, update with this instead, then run `hexaship doctor --install` if the box image is missing:

```sh
git -C ~/hexaship pull && ~/hexaship/scripts/install.sh
```

## Which version you have

`hexaship version` prints the version and the commit it was built from, like `hexaship 0.1.0, commit abc1234 of 2026-12-24`. A source build that is not of a release tag says `dev` for the version. `modified` at the end means it was built from a clone with changes of its own.

A build installed before this prints `hexaship 0.1.0-dev` alone. Quote the commit of its source folder too (`~/hexaship` for a hand install):

```sh
git -C ~/.local/share/hexaship/src log -1 --format='%h %cd' --date=short
```

## Uninstall

Do the steps in order.

### 1. Stop the work

```sh
hexaship status
hexaship reject <id> --why "uninstalling"   # for each job with an open pull request: closes it and deletes its branch
hexaship stop --all
```

A job you stopped earlier cannot be rejected. Close its pull request on GitHub.

Press Ctrl-C in any terminal running `hexaship dashboard` or `hexaship watch`, and quit any Claude Code or Codex session that uses Hexaship. Wait a few seconds. This should print nothing:

```sh
pgrep -af 'hexaship (run-job|dashboard|watch|mcp)'
```

If you made a Hexaship App, note its name for step 5:

```sh
grep GITHUB_APP_SLUG ~/.hexaship/app.env
```

### 2. Remove it from your coding agent

Only what you added.

```sh
claude plugin uninstall hexaship@hexaship   # the Claude Code plugin
claude plugin uninstall -s project hexaship@hexaship   # if installed for a project, in that repo
claude plugin marketplace remove hexaship
claude mcp remove hexaship                  # if you added the server by hand, in that repo
codex mcp remove hexaship                   # Codex
```

Codex has no Hexaship plugin, only the server.

### 3. Containers, volumes and images

```sh
podman ps -aq --filter label=hexaship.box=1 | xargs -r podman rm -f
podman volume ls --filter 'name=^hx-' --filter 'name=^hexaship-'
```

Check that the list holds nothing of your own, then:

```sh
podman volume ls -q --filter 'name=^hx-' --filter 'name=^hexaship-' | xargs -r podman volume rm
podman images -q --filter reference='localhost/hexaship-box*' | xargs -r podman rmi -f
podman images -q --filter reference='ghcr.io/hexaship/hexaship-box*' | xargs -r podman rmi -f
```

The last line removes downloaded images. `rmi -f` also removes any container that uses one of these images.

An image built on this machine (not downloaded) used two public base images. Remove them if nothing else of yours uses them:

```sh
podman rmi docker.io/library/golang@sha256:af1bfc2614ebb1dbd31af514b78740fd678850e76498762b425ecee4c5c6ea80 \
  docker.io/library/node@sha256:28d03803f09ba76560e273af33beb7eda4ed68fa0698bc9bd15e9a6e35693923
```

An older Hexaship may have used other base images: look in `podman images`. `podman image prune` removes leftover untagged layers, including ones that are not Hexaship's.

### 4. Files

```sh
rm -f ~/.local/bin/hexaship
chmod -R u+w ~/.hexaship 2>/dev/null; rm -rf ~/.hexaship ~/.local/share/hexaship ~/.cache/hexaship
rm -f ~/hexaship-install.sh
```

- `~/.hexaship` holds the job database, settings, logs, work copies of your repos, agent sessions, the Claude token and the GitHub App key. If you set `HEXASHIP_HOME`, remove that folder instead.
- If you installed with `PREFIX`, the program is in `$PREFIX/bin`. If you cloned by hand (`~/hexaship`), delete that clone.
- The install may have added one line ending `# added by hexaship` to `~/.bashrc`, `~/.zshrc`, `~/.bash_profile` or `~/.profile`. Delete it.
- A crash can leave folders named `/tmp/hexaship-*` or `/tmp/hx-*`. Delete them.

The install creates no system service or timer.

### 5. GitHub

If you used the App:

1. Uninstall it: https://github.com/settings/installations, **Configure**, **Uninstall**.
2. Delete it, which also kills its key: https://github.com/settings/apps, the App, **Advanced**, **Delete GitHub App**.

If the install signed you in with `gh` and you do not use `gh` for anything else:

```sh
gh auth logout --hostname github.com
git config --global --remove-section credential.https://github.com
git config --global --remove-section credential.https://gist.github.com
```

To cancel the sign-in on GitHub too: https://github.com/settings/applications, **GitHub CLI**, **Revoke**. This signs out `gh` on all your machines.

### 6. Claude token

Revoke it at claude.ai, Settings, Claude Code. Deleting the file does not revoke it. Anthropic does not document how fast this takes effect. Your Codex sign-in was never changed.

## What stays

- Packages the install added with `apt` (git, gh, podman, uidmap, passt, curl, ca-certificates), the user id ranges in `/etc/subuid` and `/etc/subgid`, and Claude Code if you let it install that.
- Go's caches from building (`~/go/pkg/mod`, `~/.cache/go-build`), and any `PATH` line you added to `~/.profile`.
- In your repos: `.hexaship.json`, `.hexaship.rules.json`, job branches, and the `hexaship-pictures` branch. Deleting that branch breaks the pictures in old pull requests.
- On GitHub: milestones, issues and status comments Hexaship wrote.
- The checkout setup cloned into `~/code/<name>`, if you gave it `owner/name`.
- From a hand install: Go in `/usr/local/go` and the git settings you added (`user.name`, `user.email`).
- `~/hexaship-report`, if you made one, and the original file you gave to `--app-env`, which holds or points to the App key.
