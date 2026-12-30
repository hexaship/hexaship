#!/usr/bin/env bash
# install.sh's release path on a pretend release served from a folder (file://), or through a stand-in gh that serves the same
# folder: the download, the SHA256SUMS check and the ways it stops. The computer is pretend too: only plain tools are on the
# PATH, so there is no Go, and gh is a stand-in or absent; nothing is installed outside a temporary folder. The Mac runs are
# stand-ins here; CI's macos job also runs this file on a real Mac. The real GitHub is never asked.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
shell=$(command -v bash)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp:?}"' EXIT

mkdir "$tmp/tools" "$tmp/fake" "$tmp/mac" "$tmp/gh" "$tmp/nocurl" "$tmp/stubs"
# The certificates install.sh looks for, so these runs do not depend on where this computer keeps its own.
mkdir -p "$tmp/etc/ssl/certs"
: >"$tmp/etc/ssl/certs/ca-certificates.crt"
for t in awk bash cat chmod cp curl mkdir mktemp mv rm sha256sum tar gzip sed grep head; do
	ln -s "$(command -v "$t")" "$tmp/tools/$t"
done
# shellcheck disable=SC2016 # the stand-ins expand these
{
	printf '#!/bin/sh\ncase $1 in -u) echo "${FAKE_UID:-1000}" ;; -un) echo tester ;; esac\n' >"$tmp/fake/id"
	printf '#!/bin/sh\n[ "$1" = -m ] && { echo "${FAKE_ARCH:-x86_64}"; exit 0; }\necho "${FAKE_OS:-Linux}"\n' >"$tmp/fake/uname"
	printf '#!/bin/sh\necho "${FAKE_ARM:-1}"\n' >"$tmp/mac/sysctl"
	# A Mac's checksum tool, standing on this computer's.
	printf '#!/bin/sh\n[ "$1 $2" = "-a 256" ] || exit 2\necho "$3" >>"$SHASUM_LOG"\nexec %s "$3"\n' "$(command -v sha256sum)" >"$tmp/mac/shasum"
	# A signed-in gh that can only download a release, from the folder GH_RELDIR (as GitHub lays it out), and logs its calls.
	cat >"$tmp/gh/gh" <<'GH'
#!/bin/sh
echo "gh $*" >>"$GH_LOG"
# With GH_SIGNED set, gh is signed in only once that file exists, and "auth login" makes it.
signed() { [ -z "${GH_SIGNED:-}" ] || [ -e "$GH_SIGNED" ]; }
case $1 in
auth)
	case $2 in login) : >"$GH_SIGNED"; exit 0 ;; setup-git) exit 0 ;; esac
	# With no GH_SIGNED, gh can download until "api" has failed once; after that it says it is signed out, as the real one would.
	signed && [ ! -e "$GH_LOG.apifail" ] || { echo "You are not logged into any GitHub hosts. To log in, run: gh auth login" >&2; exit 1; }
	exit "${FAKE_GH_AUTH:-0}" ;;
api | repo) [ -n "${GH_SIGNED:-}" ] && signed && exit 0; [ -n "${GH_SIGNED:-}" ] || : >"$GH_LOG.apifail"; exit 1 ;;
release) ;;
*) exit 1 ;;
esac
if [ "$2" = view ]; then # the draft question
	[ -d "$GH_RELDIR/download/$3" ] || { echo "release not found" >&2; exit 1; }
	if [ -n "${FAKE_GH_DRAFT:-}" ]; then echo true; else echo false; fi
	exit 0
fi
shift 2 # release download
tag=
case $1 in v*) tag=$1; shift ;; esac
while [ $# -gt 0 ]; do
	case $1 in --pattern) pattern=$2 ;; --dir) dir=$2 ;; esac
	shift
done
[ -z "${FAKE_GH_ERR:-}" ] || { echo "$FAKE_GH_ERR" >&2; exit 1; }
if [ -n "$tag" ]; then from=$GH_RELDIR/download/$tag; else from=$GH_RELDIR/latest/download; fi
[ -d "$from" ] || { echo "release not found" >&2; exit 1; }
[ -f "$from/$pattern" ] || { echo "no assets match the file pattern" >&2; exit 1; }
cp "$from/$pattern" "$dir/$pattern"
GH
	# A curl that must not be used: it logs and fails. The gh runs put it first on the PATH.
	# With FAKE_CURL404 it answers "404" instead, as the private repo does to a download with no sign-in.
	printf '#!/bin/sh\n[ -z "${FAKE_CURL404:-}" ] || { printf 404; exit 0; }\necho "curl $*" >>"$CURL_LOG"\nexit 99\n' >"$tmp/nocurl/curl"
	for t in git podman newuidmap passt; do printf '#!/bin/sh\nexit 0\n' >"$tmp/stubs/$t"; done
	printf 'tester:100000:65536\n' >"$tmp/etc.subuid"
}
chmod +x "$tmp/stubs/"* "$tmp/fake/id" "$tmp/fake/uname" "$tmp/mac/sysctl" "$tmp/mac/shasum" "$tmp/gh/gh" "$tmp/nocurl/curl"

# release <version>: makes that release, laid out as GitHub's download addresses, and marks it the latest.
release() {
	local v=$1 dir=$tmp/releases/download/v$1 os_arch
	mkdir -p "$dir" "$tmp/stage"
	printf '#!/bin/sh\necho "hexaship %s"\n' "$v" >"$tmp/stage/hexaship"
	chmod +x "$tmp/stage/hexaship"
	for os_arch in linux_amd64 linux_arm64 darwin_arm64; do
		tar -C "$tmp/stage" -czf "$dir/hexaship_${v}_$os_arch.tar.gz" hexaship
	done
	(cd "$dir" && sha256sum hexaship_* >SHA256SUMS)
	rm -rf "${tmp:?}/releases/latest"
	mkdir -p "$tmp/releases/latest"
	cp -R "$dir" "$tmp/releases/latest/download"
}
release 9.9.8
release 9.9.9

failed=0
extra=
viagh= # 1: no HEXASHIP_RELEASE_URL, and the stand-in gh (and a curl that fails) first on the PATH
hx=$tmp/home/.local/bin/hexaship
# run VAR=value ... : pipes install.sh into bash, like `curl | bash`, with no prompting and a new Home. Sets out and code.
run() {
	rm -rf "${tmp:?}/home"
	mkdir "$tmp/home"
	again "$@"
}
# again: the same, on the Home as the last run left it.
again() {
	local where=$tmp/fake:$tmp/tools url="HEXASHIP_RELEASE_URL=file://$tmp/releases"
	if [ -n "$viagh" ]; then
		where=$tmp/nocurl:$tmp/gh:$where
		url=HEXASHIP_NOURL=1
	fi
	code=0
	rm -f "$tmp/gh.log.apifail"
	out=$(env -i HOME="$tmp/home" PATH="${extra:+$extra:}$where" TMPDIR="$tmp" HEXASHIP_NO_PROMPT=1 HEXASHIP_GH_RETRY_WAIT=0 \
		"$url" HEXASHIP_ETC="$tmp/etc" SHASUM_LOG="$tmp/shasum.log" GH_LOG="$tmp/gh.log" CURL_LOG="$tmp/curl.log" GH_RELDIR="$tmp/releases" GH_SIGNED="${GH_SIGNED:-}" "$@" \
		"$shell" <"$root/install.sh" 2>&1) || code=$?
}
# check <what> <exit code> <text the output must hold>
check() {
	if [ "$code" = "$2" ] && [[ $out == *"$3"* ]]; then
		echo "ok    $1"
	else
		printf 'FAIL  %s: exit %s (wanted %s), wanted "%s" in:\n%s\n' "$1" "$code" "$2" "$3" "$out"
		failed=1
	fi
}
# runs <what> <version>: the installed program answers with that version.
runs() {
	local got
	got=$("$hx" version 2>/dev/null) || got=none
	if [ "$got" = "hexaship $2" ]; then echo "ok    $1"; else
		printf 'FAIL  %s: the program says "%s", wanted %s\n%s\n' "$1" "$got" "$2" "$out"
		failed=1
	fi
}
nothing() {
	if [ -e "$hx" ]; then
		printf 'FAIL  %s: something was installed\n%s\n' "$1" "$out"
		failed=1
	else echo "ok    $1"; fi
}

# No gh, Go, git or podman here: the program is in place first, and then the script says what only the person can do.
run
check "the latest release installs" 10 "Installed $hx (hexaship 9.9.9)"
check "then it asks for what only you can do" 10 "Run this yourself, then run the install line again:"
runs "it runs with no Go and no gh" 9.9.9
run HEXASHIP_VERSION=v9.9.8
check "a named release installs" 10 "Downloading hexaship 9.9.8"
runs "the named release is the one in place" 9.9.8
run FAKE_ARCH=aarch64
check "arm64 Linux" 10 "Downloading hexaship 9.9.9"

# A bad download installs nothing, and leaves what was there.
echo tampered >>"$tmp/releases/download/v9.9.9/hexaship_9.9.9_linux_amd64.tar.gz"
run
check "a bad checksum stops" 1 "does not match the release's SHA256SUMS. Nothing was installed."
nothing "a bad checksum installs nothing"
run HEXASHIP_VERSION=9.9.8
again
check "a bad update stops" 1 "does not match"
runs "a bad update keeps the program that was there" 9.9.8
release 9.9.9
rm "$tmp/releases/download/v9.9.9/hexaship_9.9.9_linux_amd64.tar.gz"
run
check "a missing program stops" 1 "Could not download hexaship_9.9.9_linux_amd64.tar.gz"
nothing "a missing program installs nothing"
release 9.9.9

# A program that does not run is never moved into place.
printf '#!/bin/sh\nexit 1\n' >"$tmp/stage/hexaship"
tar -C "$tmp/stage" -czf "$tmp/releases/latest/download/hexaship_9.9.9_linux_amd64.tar.gz" hexaship
(cd "$tmp/releases/latest/download" && sha256sum hexaship_* >SHA256SUMS)
cp "$tmp/releases/latest/download/"* "$tmp/releases/download/v9.9.9/"
run HEXASHIP_VERSION=9.9.8
again
check "a program that does not run stops" 1 "does not run on this computer. Nothing was installed."
runs "a program that does not run keeps the one that was there" 9.9.8
[ ! -e "$tmp/home/.local/bin/.hexaship.new" ] || { echo "FAIL  the program that does not run was left behind"; failed=1; }
release 9.9.9

# An install over a newer hexaship says so and goes on. had <what `hexaship version` said before>
had() {
	rm -rf "${tmp:?}/home"
	mkdir -p "$tmp/home/.local/bin"
	printf '#!/bin/sh\necho "%s"\n' "$1" >"$hx"
	chmod +x "$hx"
}
# gives <what the new release says>
gives() {
	printf '#!/bin/sh\necho "%s"\n' "$1" >"$tmp/stage/hexaship"
	tar -C "$tmp/stage" -czf "$tmp/releases/latest/download/hexaship_9.9.9_linux_amd64.tar.gz" hexaship
	(cd "$tmp/releases/latest/download" && sha256sum hexaship_* >SHA256SUMS)
	cp "$tmp/releases/latest/download/"* "$tmp/releases/download/v9.9.9/"
}
gives "hexaship 9.9.9, commit bbbbbbb of 2026-12-20"
# older <what> <before> <text, or nothing for no note>
older() {
	had "$2"
	again
	check "$1" 10 "Installed $hx (hexaship 9.9.9"
	if [ -n "$3" ]; then
		check "$1: says it" 10 "$3"
	elif [[ $out == *OLDER* ]]; then
		printf 'FAIL  %s: called older:\n%s\n' "$1" "$out"
		failed=1
	fi
}
note="Note: this is OLDER than the hexaship you had."
older "over a newer build from main" "hexaship dev, commit aaaaaaa of 2026-12-24" "$note"
check "it shows both" 10 "  before: hexaship dev, commit aaaaaaa of 2026-12-24"
older "over a higher release" "hexaship 10.0.0, commit aaaaaaa of 2026-12-01" "$note"
older "over a build from main of the same day" "hexaship dev, commit aaaaaaa of 2026-12-20" "may be OLDER"
older "over the same commit" "hexaship dev, commit bbbbbbb of 2026-12-20" ""
older "over an older release" "hexaship 9.9.8, commit aaaaaaa of 2026-12-24" ""
older "over an older build from main" "hexaship dev, commit aaaaaaa of 2026-12-19" ""
older "over one that says no day" "hexaship dev" ""
release 9.9.9

# What still runs the old program is named after an install: the person's own long-running hexaship only.
mkdir "$tmp/ps"
cat >"$tmp/ps/ps" <<'PS'
#!/bin/sh
printf ' %s %s\n' 1000 '/home/tester/.local/bin/hexaship run-job 7' 1000 'hexaship watch' 1000 'hexaship watch' 1000 'hexaship mcp' \
	1000 'hexaship status' 1000 'bash -c hexaship dashboard' 2000 'hexaship dashboard'
PS
chmod +x "$tmp/ps/ps"
extra=$tmp/ps
run
check "running processes are named" 10 "Warning: still running the old program: hexaship run-job, hexaship watch, hexaship mcp. Restart them"
printf '#!/bin/sh\nexit 1\n' >"$tmp/ps/ps"
run
check "a ps that fails says nothing and the install goes on" 10 "Installed $hx (hexaship 9.9.9)"
[[ $out != *"still running"* ]] || { echo "FAIL  ps failed: still warned: $out"; failed=1; }
extra=

# No release to download, as while the repo is private: the source build goes on (here to what it lacks), and a named one stops.
mv "$tmp/releases" "$tmp/releases.kept"
run
check "no release falls back to the source build" 10 "No release to download"
nothing "no release downloads nothing"
run HEXASHIP_VERSION=9.9.9
check "a named release that cannot be had stops" 1 "To build it from source instead: HEXASHIP_REF=v9.9.9"
mv "$tmp/releases.kept" "$tmp/releases"

# Asking for a source build downloads nothing.
run HEXASHIP_REF=main
check "HEXASHIP_REF builds from source" 10 "Run this yourself"
nothing "HEXASHIP_REF downloads no release"
run HEXASHIP_VERSION=9.9.9 HEXASHIP_REF=main
check "a version and a ref together are refused" 1 "set only one kind"
run HEXASHIP_VERSION='../x'
check "an odd version is refused" 1 "must be a version like 0.1.0"

# Through gh, as the private repo needs: no curl is used, and the SHA256SUMS check is the same.
viagh=1
rm -f "$tmp/gh.log" "$tmp/curl.log"
run
check "gh: the latest release installs" 10 "Installed $hx (hexaship 9.9.9)"
runs "gh: it runs" 9.9.9
[ ! -e "$tmp/curl.log" ] && [[ $(cat "$tmp/gh.log") == *"release download --repo github.com/hexaship/hexaship --pattern SHA256SUMS"* ]] ||
	{ echo "FAIL  gh: curl was used, or gh was not asked for the latest"; failed=1; }
run HEXASHIP_VERSION=9.9.8
check "gh: a named release installs" 10 "Downloading hexaship 9.9.8"
runs "gh: the named release is in place" 9.9.8
[[ $(cat "$tmp/gh.log") == *"release download v9.9.8 "* ]] || { echo "FAIL  gh: the tag was not asked for"; failed=1; }
echo tampered >>"$tmp/releases/download/v9.9.9/hexaship_9.9.9_linux_amd64.tar.gz"
run
check "gh: a bad checksum stops" 1 "does not match the release's SHA256SUMS. Nothing was installed."
nothing "gh: a bad checksum installs nothing"
release 9.9.9
run FAKE_GH_ERR="HTTP 502: bad gateway"
check "gh: another error stops, and says it" 1 "Could not download the release's SHA256SUMS with gh: HTTP 502"
mv "$tmp/releases" "$tmp/releases.kept"
run
check "gh: no release falls back to the source build" 10 "No release to download"
run HEXASHIP_VERSION=9.9.9
check "gh: a named release that cannot be had stops" 1 "To build it from source instead: HEXASHIP_REF=v9.9.9"
mv "$tmp/releases.kept" "$tmp/releases"
# Not signed in: curl, the public way (here the failing one, so it is seen to be asked).
rm -f "$tmp/curl.log"
run FAKE_GH_AUTH=1
check "gh not signed in: curl is tried" 1 "Could not download the release's SHA256SUMS from"
[ -s "$tmp/curl.log" ] || { echo "FAIL  gh not signed in: curl was not used"; failed=1; }
# A named release that is still a draft is not out: gh would fetch it by its tag, so it is asked first.
run HEXASHIP_VERSION=9.9.8 FAKE_GH_DRAFT=1
check "gh: a draft release is refused" 1 "Release 9.9.8 is a draft, not published yet. Nothing was installed."
nothing "gh: a draft installs nothing"
run HEXASHIP_VERSION=9.8.0
check "gh: a named release that is not there stops" 1 "could not be downloaded"
# First run while the repo is private: gh is not signed in yet, so curl finds nothing (404) and says nothing; after the sign-in
# the release is downloaded with gh, not built from source. The folder has what root_steps looks for, and a terminal answers.
mkdir -p "$tmp/etc"
cp "$tmp/etc.subuid" "$tmp/etc/subuid"
cp "$tmp/etc.subuid" "$tmp/etc/subgid"
echo n >"$tmp/tty"
extra=$tmp/stubs
rm -f "$tmp/signed"
run FAKE_CURL404=1 GH_SIGNED="$tmp/signed" HEXASHIP_TTY="$tmp/tty" HEXASHIP_NO_PROMPT=
check "first run: the release comes through gh after the sign-in" 0 "Installed $hx (hexaship 9.9.9)"
[[ $out != *"building from source"* && $out != *"No release to download"* ]] || { echo "FAIL  first run: it went on to a source build: $out"; failed=1; }
runs "first run: the program is in place" 9.9.9
rm -f "$tmp/signed"
run FAKE_CURL404=1 GH_SIGNED="$tmp/signed" HEXASHIP_TTY="$tmp/tty" HEXASHIP_NO_PROMPT= HEXASHIP_VERSION=9.9.8
check "first run: a named release comes through gh after the sign-in" 0 "Installed $hx (hexaship 9.9.8)"
runs "first run: the named program is in place" 9.9.8
extra=
# HEXASHIP_RELEASE_URL names where to download from, so gh is not asked even when it is signed in.
viagh=
rm -f "$tmp/gh.log"
extra=$tmp/gh
run
check "a release address is used, not gh" 10 "Installed $hx (hexaship 9.9.9)"
[[ $(cat "$tmp/gh.log" 2>/dev/null) != *"release download"* ]] || { echo "FAIL  gh was asked for a release despite HEXASHIP_RELEASE_URL"; failed=1; }
extra=

# A failed copy into the bin folder never says Installed.
rm -rf "${tmp:?}/home"
mkdir -p "$tmp/home/.local"
: >"$tmp/home/.local/bin" # a file where the folder should be
again
check "no bin folder stops" 1 "Could not make $tmp/home/.local/bin. Nothing was installed."
[[ $out != *Installed* ]] || { echo "FAIL  no bin folder: it said Installed: $out"; failed=1; }
if [ "$(id -u)" != 0 ]; then # root can write anywhere
	rm -rf "${tmp:?}/home"
	mkdir -p "$tmp/home/.local/bin"
	chmod 555 "$tmp/home/.local/bin"
	again
	check "a bin folder that cannot be written stops" 1 "Could not put hexaship in $tmp/home/.local/bin. Nothing was installed."
	[[ $out != *Installed* ]] || { echo "FAIL  read-only bin folder: it said Installed: $out"; failed=1; }
	chmod 755 "$tmp/home/.local/bin"
fi

# A named release with no release program to use stops, and does not build main.
run FAKE_ARCH=riscv64 HEXASHIP_VERSION=9.9.9
check "a named release on an unsupported chip stops" 1 "there is none for riscv64"
nothing "an unsupported chip installs nothing"
run FAKE_ARCH=riscv64
check "no version on an unsupported chip goes on to the source build" 10 "Run this yourself"

# A Mac: checked with shasum, installed, and only then is gh asked for, to fetch the rest of the Mac install.
extra=$tmp/mac
run FAKE_OS=Darwin FAKE_ARCH=arm64
check "Mac installs the release before it needs gh" 10 "Installed $hx (hexaship 9.9.9)"
runs "the Mac program is in place" 9.9.9
[[ $(cat "$tmp/shasum.log" 2>/dev/null) == *darwin_arm64.tar.gz* ]] || { echo "FAIL  Mac: shasum was not used"; failed=1; }
echo tampered >>"$tmp/releases/download/v9.9.9/hexaship_9.9.9_darwin_arm64.tar.gz"
run FAKE_OS=Darwin FAKE_ARCH=arm64
check "Mac: a bad checksum stops" 1 "does not match"
nothing "Mac: a bad checksum installs nothing"

# More Mac cases: a named release that cannot be used on this Mac stops, and does not build main.
run FAKE_OS=Darwin FAKE_ARCH=x86_64 FAKE_ARM=0 HEXASHIP_ALLOW_INTEL=1 HEXASHIP_VERSION=9.9.9
check "Mac: a named release on an Intel Mac stops" 1 "there is none for this Mac"
run FAKE_OS=Darwin FAKE_ARCH=arm64 FAKE_UID=0 HEXASHIP_VERSION=9.9.9
check "Mac: a named release as root stops" 1 "there is none for this Mac"
nothing "Mac: no release program, nothing installed"
release 9.9.9
rm -rf "${tmp:?}/home"
mkdir -p "$tmp/home/.local"
: >"$tmp/home/.local/bin"
again FAKE_OS=Darwin FAKE_ARCH=arm64
check "Mac: no bin folder stops" 1 "Could not make"
[[ $out != *Installed* ]] || { echo "FAIL  Mac no bin folder: it said Installed: $out"; failed=1; }

# A source install whose history was replaced upstream (no commit in common) is reset to the new one. Real git, two local
# bare repos standing in for GitHub through url.insteadOf; go and the repo's build script are stand-ins.
up=$tmp/up
mkdir -p "$up/gobin"
printf '#!/bin/sh\necho go1.99.0\n' >"$up/gobin/go"
chmod +x "$up/gobin/go"
sed '$d' "$root/install.sh" >"$up/lib.sh" # without the call to main
g() { env GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -c user.name=t -c user.email=t@t.invalid "$@"; }
publish() { # publish <old|new>: a bare repo with one commit and no parent
	local w=$up/work-$1
	g init --quiet -b main "$w"
	mkdir "$w/scripts"
	printf 'module github.com/hexaship/hexaship\n\ngo 1.27\n' >"$w/go.mod"
	printf 'echo built %s\n' "$1" >"$w/scripts/install.sh"
	g -C "$w" add -A
	g -C "$w" commit --quiet -m "$1"
	g clone --quiet --bare "$w" "$up/$1.git"
}
publish old
publish new
build() { # build <old|new>: runs build_source against that bare repo, on the clone as it is
	code=0
	# shellcheck disable=SC2016 # the inner shell expands these
	out=$(env -i HOME="$up" PATH="$up/gobin:$PATH" HEXASHIP_SRC="${src_var-}" GIT_CONFIG_COUNT=1 "GIT_CONFIG_KEY_0=url.file://$up/$1.git.insteadOf" \
		GIT_CONFIG_VALUE_0=https://github.com/hexaship/hexaship.git \
		"$shell" -c '. "$1"; build_source "$2/bin" "$2/src" "$2/own" main' _ "$up/lib.sh" "$up" 2>&1) || code=$?
}
head_of() { g -C "$up/src" log -1 --format=%s; }
build old
check "a first source install" 0 "built old"
: >"$up/src/mine"
build new
check "replaced history with changes of your own stops" 1 "has changes of your own, so it was not reset"
[ "$(head_of)" = old ] || { echo "FAIL  replaced history: the changed clone was reset"; failed=1; }
rm "$up/src/mine"
g -C "$up/src" commit --quiet --allow-empty -m own
build new
check "replaced history, a commit of your own on a clean tree stops" 1 "has changes of your own, so it was not reset"
[ "$(head_of)" = own ] || { echo "FAIL  replaced history: the commit of your own was lost"; failed=1; }
g -C "$up/src" reset --quiet --hard HEAD~1
was=$(g -C "$up/src" rev-parse HEAD)
build new
check "replaced history, says how to recover" 0 "recover with: git -C $up/src reset --hard $was"
g -C "$up/src" reset --quiet --hard "$was"
build new
check "replaced history resets the clone" 0 "history was replaced, so the copy in $up/src was reset"
check "and builds from the new one" 0 "built new"
g -C "$up/src" commit --quiet --allow-empty -m local
g -C "$up/work-new" commit --quiet --allow-empty -m newer
g -C "$up/work-new" push --quiet "$up/new.git" main
build new
check "diverged with a merge base still refuses" 1 "Could not update $up/src"
[ "$(head_of)" = local ] || { echo "FAIL  a diverged clone lost its commit"; failed=1; }

# HEXASHIP_SRC may name any folder: a repo that is not a Hexaship clone is refused before anything is fetched into it or
# checked out in it.
state() { # state: HEAD, the branch it is on, and every ref
	g -C "$up/src" rev-parse HEAD
	g -C "$up/src" symbolic-ref HEAD
	g -C "$up/src" for-each-ref
}
untouched() { # untouched <what>
	[ "$(state)" = "$before" ] && [ ! -e "$(g -C "$up/src" rev-parse --absolute-git-dir)/FETCH_HEAD" ] ||
		{ echo "FAIL  $1: the folder was touched"; failed=1; }
}
rm -rf "${up:?}/src"
g init --quiet "$up/src"
g -C "$up/src" symbolic-ref HEAD refs/heads/feature
printf 'module github.com/someone/other\n' >"$up/src/go.mod"
g -C "$up/src" add -A
g -C "$up/src" commit --quiet -m theirs
g -C "$up/src" branch main # what the installer would check out
g -C "$up/src" commit --quiet --allow-empty -m ahead
before=$(state)
src_var=$up/src build new
check "a repo of your own is refused" 1 "$up/src is not a copy of Hexaship, so it was left as it is"
untouched "a repo of your own"
check "and says to name another folder" 1 "Set HEXASHIP_SRC to a new or empty folder, or unset it"

rm -rf "${up:?}/src"
g clone --quiet "$up/new.git" "$up/src"
g -C "$up/src" reset --quiet --hard HEAD~1
: >"$up/src/.DS_Store"
build new
check "a Hexaship clone with a stray file still updates" 0 ""
check "and builds from it" 0 "built new"
[ "$(g -C "$up/src" rev-parse HEAD)" = "$(g -C "$up/new.git" rev-parse main)" ] ||
	{ echo "FAIL  the Hexaship clone was not updated"; failed=1; }

rm -rf "${up:?}/src"
mkdir "$up/src"
build new
check "an empty folder is cloned into" 0 "Cloning hexaship/hexaship"

# With HEXASHIP_SRC unset it is the default folder that is broken, say a clone stopped midway.
rm -rf "${up:?}/src" "${up:?}/.local"
mkdir -p "$up/src"
: >"$up/src/half"
build new
check "a broken default folder says to delete it" 1 "Delete that folder and run the line again"
[[ $out != *"unset it"* ]] || { echo "FAIL  a broken default folder: it speaks of HEXASHIP_SRC"; failed=1; }

rm -rf "${up:?}/src"
mkdir "$up/src"
: >"$up/src/keep"
src_var=$up/src build new
check "a folder with files and no clone is refused" 1 "$up/src is not a copy of Hexaship, so it was left as it is"
[[ $out != *fatal:* ]] && [ -e "$up/src/keep" ] && [ ! -e "$up/src/.git" ] ||
	{ echo "FAIL  a folder with files and no clone: $out"; failed=1; }

# A .git that is a file, as in a worktree or a submodule.
rm -rf "${up:?}/src"
g init --quiet "$up/theirs"
g -C "$up/theirs" commit --quiet --allow-empty -m theirs
g -C "$up/theirs" worktree add --quiet -b feature "$up/src"
before=$(state)
src_var=$up/src build new
check "a worktree of your own is refused" 1 "$up/src is not a copy of Hexaship, so it was left as it is"
untouched "a worktree of your own"

# A release install puts its folder on the PATH as a source build does. Every tool is a stand-in that says yes.
mkdir "$tmp/ready"
for t in gh git podman newuidmap passt claude; do
	printf '#!/bin/sh\nexit 0\n' >"$tmp/ready/$t"
	chmod +x "$tmp/ready/$t"
done
mkdir -p "$tmp/etc"
printf 'tester:100000:65536\n' | tee "$tmp/etc/subuid" >"$tmp/etc/subgid"
ln -sf "$(command -v grep)" "$tmp/ready/grep"
ln -sf "$(command -v tee)" "$tmp/ready/tee"
release 9.9.9
extra=$tmp/ready
run SHELL=/bin/bash
check "a release install adds its folder to the PATH" 0 "Added one line to $tmp/home/.bashrc"
again SHELL=/bin/bash
check "and only once" 0 "$tmp/home/.bashrc already adds it"
extra=

exit "$failed"
