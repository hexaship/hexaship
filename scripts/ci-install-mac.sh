#!/usr/bin/env bash
# CI, on a real Mac: runs install.sh the way `curl | bash` does, with no prompting and an empty Home, on a release built from
# this checkout and served from a folder. So the Mac's own tools do the download, the SHA256SUMS check and the install, and the
# program runs. With gh not signed in, the script then stops where only a person can go on (exit 10).
# NOT covered: the GitHub sign-in, Homebrew and the podman machine (a hosted Mac cannot run its virtual machine, and
# install.sh has no way to leave it out), and the source build.
set -euo pipefail

src=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp:?}"' EXIT
die() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

version=0.0.0-ci
name=hexaship_${version}_darwin_arm64.tar.gz
rel=$tmp/releases/latest/download
mkdir -p "$tmp/stage" "$tmp/home" "$rel" "$tmp/releases/download"
(cd "$src" && go build -o "$tmp/stage/hexaship" -ldflags "-X github.com/hexaship/hexaship/internal/cli.Version=$version" ./cmd/hexaship)
tar -C "$tmp/stage" -czf "$rel/$name" hexaship
(cd "$rel" && shasum -a 256 "$name" >SHA256SUMS)
cp -R "$rel" "$tmp/releases/download/v$version"

# Nothing from the job's environment gets in, so no token signs gh in.
code=0
out=$(cd "$tmp/home" && env -i HOME="$tmp/home" PATH="$PATH" TMPDIR="$tmp" HEXASHIP_NO_PROMPT=1 \
	HEXASHIP_RELEASE_URL="file://$tmp/releases" /bin/bash <"$src/install.sh" 2>&1) || code=$?
printf '%s\n' "$out"
[ "$code" = 10 ] || die "install.sh exited $code, not 10"
case $out in *"gh auth login"*) ;; *) die "install.sh did not say to sign in" ;; esac
hx=$tmp/home/.local/bin/hexaship
[ -x "$hx" ] || die "no program at $hx"
got=$("$hx" version)
case $got in "hexaship $version"*) ;; *) die "the installed program says: $got" ;; esac
printf '\nPassed: %s. Not covered here: GitHub sign-in, Homebrew, the podman machine, the source build.\n' "$got"
