#!/usr/bin/env bash
# CI: runs install.sh the way a new person's `curl | bash` does, with no prompting, on the code of this checkout, with an
# empty Home. No sudo, no containers, no GitHub token. It asks for a source build (HEXASHIP_REF), so a published release never
# stands in for the code being checked; the release download is scripts/test-install-release.sh.
#
# Stand-ins: gh only says "signed in, with access", podman only says "rootless", its helpers newuidmap and passt are only there
# (and the user id ranges are a file of this run's own), so the computer's setup does not decide the result, and git is told (GIT_CONFIG_*, which install.sh's own git settings keep)
# to read the repo's GitHub address from a copy of this checkout.
# NOT covered: apt and sudo, signing in to GitHub, downloading Go, installing Claude Code, the Mac path, and `hexaship setup`
# past its first refusal (it needs a person for the claude token and the GitHub App). No container is started.
set -euo pipefail

src=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'chmod -R u+w "$tmp" 2>/dev/null || true; rm -rf "$tmp"' EXIT
die() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}
step() { printf '\n== %s\n' "$*"; }

mkdir "$tmp/bin" "$tmp/home" "$tmp/repo"
cat >"$tmp/bin/gh" <<'GH'
#!/bin/sh
case "$1 $2" in
"api --hostname" | "repo view") ;;
"auth setup-git") git config --global credential.https://github.com.helper '!gh auth git-credential' ;;
*) exit 1 ;;
esac
GH
# Containers are not tried here, so podman only answers that it is rootless.
# shellcheck disable=SC2016
printf '#!/bin/sh\n[ "$1" = info ] && echo true\n' >"$tmp/bin/podman"
printf '#!/bin/sh\n' | tee "$tmp/bin/newuidmap" >"$tmp/bin/passt"
chmod +x "$tmp/bin/gh" "$tmp/bin/podman" "$tmp/bin/newuidmap" "$tmp/bin/passt"
mkdir -p "$tmp/etc/ssl/certs"
: >"$tmp/etc/ssl/certs/ca-certificates.crt"
printf '%s:100000:65536\n' "$(id -un)" | tee "$tmp/etc/subuid" >"$tmp/etc/subgid"
echo "Skipped: containers. gh and podman are stand-ins here; no container is started."

# A one-commit repo of the files here stands in for GitHub: CI's own checkout is shallow and on no branch.
tar -C "$src" --exclude=./.git -cf - . | tar -C "$tmp/repo" -xf -
git -C "$tmp/repo" init --quiet --initial-branch=main
git -C "$tmp/repo" add -A
git -C "$tmp/repo" -c user.name=ci -c user.email=ci@localhost -c commit.gpgsign=false commit --quiet -m ci

gobin=$(dirname "$(command -v go)")
cd "$tmp/home"
# clean <command>: nothing from the job's environment gets in but TMPDIR.
clean() {
	env -i HOME="$tmp/home" PATH="$tmp/bin:$gobin:/usr/local/bin:/usr/bin:/bin" TMPDIR="${TMPDIR:-/tmp}" GOFLAGS=-modcacherw \
		GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.$tmp/repo.insteadOf" GIT_CONFIG_VALUE_0=https://github.com/hexaship/hexaship.git \
		HEXASHIP_NO_PROMPT=1 HEXASHIP_REF=main HEXASHIP_ETC="$tmp/etc" "$@"
}
hx=$tmp/home/.local/bin/hexaship

step "install.sh, piped into bash"
clean bash <"$src/install.sh" || die "install.sh exited $?"
[ -x "$hx" ] || die "no program at $hx"
built=$(git -C "$tmp/home/.local/share/hexaship/src" rev-parse HEAD)
[ "$built" = "$(git -C "$tmp/repo" rev-parse HEAD)" ] || die "it built $built, not this checkout"

step "install.sh again after a new commit, which is how to update"
git -C "$tmp/repo" -c user.name=ci -c user.email=ci@localhost -c commit.gpgsign=false commit --quiet --allow-empty -m update
clean bash <"$src/install.sh" || die "install.sh exited $? the second time"
new=$(git -C "$tmp/repo" rev-parse HEAD)
got=$(git -C "$tmp/home/.local/share/hexaship/src" rev-parse HEAD)
[ "$got" = "$new" ] || die "the update left the clone at $got, not $new"

step "hexaship version"
clean "$hx" version

step "hexaship doctor --json"
code=0
out=$(clean "$hx" doctor --json) || code=$?
printf '%s\n' "$out"
# 1 is doctor saying something is missing, which it is here: there is no container image.
[ "$code" = 0 ] || [ "$code" = 1 ] || die "doctor exited $code"
printf '%s' "$out" | jq -e '.tools | length > 0' >/dev/null || die "doctor did not list its checks"

step "hexaship setup with no terminal"
code=0
out=$(clean "$hx" setup </dev/null 2>&1) || code=$?
printf '%s\n' "$out"
[ "$code" = 2 ] || die "setup exited $code, not 2"
case $out in *"run it in a terminal: hexaship setup"*) ;; *) die "setup did not say how to run it" ;; esac

printf '\nPassed. Not covered here: apt and sudo, GitHub sign-in, the Go download, Claude Code, macOS, setup itself, containers.\n'
