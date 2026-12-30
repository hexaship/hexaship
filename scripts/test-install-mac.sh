#!/usr/bin/env bash
# install.sh on a pretend Mac: a stand-in uname says Darwin and a stand-in gh serves the Mac installer. It shows the hand-off
# and the ways it stops. CI's macos job also runs it on a real Mac, with the Mac's own /bin/bash.
#
#   scripts/test-install-mac.sh            TEST_BASH=/path/to/bash runs install.sh with that bash (macOS has 3.2)
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
shell=$(command -v "${TEST_BASH:-bash}")
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Only these are on the PATH, so a real gh or brew on this computer is never used.
mkdir "$tmp/tools" "$tmp/fake" "$tmp/gh" "$tmp/home"
ln -s "$(command -v cat)" "$tmp/tools/cat"
ln -s "$(command -v awk)" "$tmp/tools/awk"
for t in sleep rm touch mktemp; do ln -s "$(command -v "$t")" "$tmp/tools/$t"; done # mktemp: install.sh makes a folder for a release download
ln -s "$shell" "$tmp/tools/bash"
printf '#!/bin/sh\necho 501\n' >"$tmp/fake/id"
# The chip: uname -m answers $FAKE_ARCH (default arm64); sysctl answers hw.optional.arm64 with $FAKE_SYSCTL, or fails when it is unset.
# shellcheck disable=SC2016 # the stand-in expands these
printf '#!/bin/sh\n[ "$1" = -m ] && { echo "${FAKE_ARCH:-arm64}"; exit 0; }\necho Darwin\n' >"$tmp/fake/uname"
# shellcheck disable=SC2016 # the stand-in expands these
printf '#!/bin/sh\n[ -n "${FAKE_SYSCTL:-}" ] && { echo "$FAKE_SYSCTL"; exit 0; }\nexit 1\n' >"$tmp/fake/sysctl"
chmod +x "$tmp/fake/sysctl"
cat >"$tmp/gh/gh" <<'GH'
#!/bin/sh
echo "gh $*" >>"$FAKE/log"
case "$1 $2" in
"auth status") [ -z "${SIGNED_OUT:-}" ] ;;
"release download") echo "release not found" >&2; exit 1 ;; # no release: the Mac installer is fetched as before
"repo view") [ -z "${NO_ACCESS:-}" ] || { echo "Could not resolve to a Repository" >&2; exit 1; } ;;
"api --hostname")
	[ "$4" != user ] || { echo sam; exit 0; }
	[ -z "${NO_FETCH:-}" ] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }; cat "$FAKE/mac.sh" ;;
esac
GH
chmod +x "$tmp/fake/uname" "$tmp/fake/id" "$tmp/gh/gh"
echo y >"$tmp/tty"

failed=0
extra= # a folder put first on the PATH, here the one with a stand-in brew
mkdir "$tmp/brew"
# shellcheck disable=SC2016 # the stand-in expands this
printf '#!/bin/sh\necho "brew $*" >>"$FAKE/log"\n' >"$tmp/brew/brew"
chmod +x "$tmp/brew/brew"
# run <with gh: yes|no> VAR=value ... : pipes install.sh into bash, like `curl | bash`. Sets out and code.
run() {
	local path=$tmp/fake:$tmp/tools
	[ "$1" = no ] || path=$tmp/fake:$tmp/gh:$tmp/tools
	[ -z "${extra:-}" ] || path=$extra:$path
	shift
	rm -f "$tmp/log"
	code=0
	out=$(env -i HOME="$tmp/home" PATH="$path" FAKE="$tmp" HEXASHIP_TTY="$tmp/tty" "$@" "$shell" <"$root/install.sh" 2>&1) || code=$?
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
asked() { [[ $(cat "$tmp/log" 2>/dev/null) == *"$1"* ]]; }

# The hand-off: the fetched script runs, with its own exit code, and nothing after it does.
# shellcheck disable=SC2016 # the stand-in installer expands these
echo 'echo "mac installer ran as $0, no prompt ${HEXASHIP_NO_PROMPT:-}"; exit 7' >"$tmp/mac.sh"
run yes HEXASHIP_NO_PROMPT=1
check "hands over to the Mac installer" 7 "mac installer ran as install-macos, no prompt 1"
asked "api --hostname github.com -H Accept: application/vnd.github.raw repos/hexaship/hexaship/contents/scripts/install-macos.sh?ref=main" || { echo "FAIL  fetched from main"; failed=1; }
run yes HEXASHIP_REF=some/branch
check "hands over at a terminal too" 7 "mac installer ran as install-macos"
asked "install-macos.sh?ref=some/branch" || { echo "FAIL  HEXASHIP_REF picks the installer"; failed=1; }

# An older ref's Mac installer does not look at HEXASHIP_SRC before it fetches into it, so install.sh does, before the hand-off.
mkdir "$tmp/gitbin"
for t in git head; do ln -s "$(command -v "$t")" "$tmp/gitbin/$t"; done
src_repo() { # src_repo <folder> <module>: a repo with one commit whose go.mod names <module>
	git init --quiet "$1"
	printf 'module %s\n' "$2" >"$1/go.mod"
	git -C "$1" add -A
	git -C "$1" -c user.name=t -c user.email=t@t.invalid -c commit.gpgsign=false commit --quiet -m one
}
src_repo "$tmp/theirs" github.com/someone/other
src_repo "$tmp/copy" github.com/hexaship/hexaship
extra=$tmp/gitbin
run yes HEXASHIP_REF=v0.1.0 HEXASHIP_SRC="$tmp/theirs"
check "a repo of your own stops before the hand-off" 1 "$tmp/theirs is not a copy of Hexaship, so it was left as it is"
[[ $out != *"mac installer ran"* ]] || { echo "FAIL  a repo of your own: the old ref's Mac installer ran"; failed=1; }
asked "contents/scripts" && { echo "FAIL  a repo of your own: the Mac installer was fetched"; failed=1; }
run yes HEXASHIP_REF=v0.1.0 HEXASHIP_SRC="$tmp/copy"
check "a Hexaship clone is handed over" 7 "mac installer ran"
# Apple's own git (older than the build needs) can still say what the folder is: the Mac installer deals with the version.
mkdir "$tmp/oldgit"
ln -s "$(command -v head)" "$tmp/oldgit/head"
cat >"$tmp/oldgit/git" <<STUB
#!/bin/bash
[ "\${1:-}" = --version ] && { echo "git version 2.39.5 (Apple Git-154)"; exit 0; }
exec $(command -v git) "\$@"
STUB
chmod +x "$tmp/oldgit/git"
extra=$tmp/oldgit
run yes HEXASHIP_REF=v0.1.0 HEXASHIP_SRC="$tmp/copy"
check "an older git still looks at the clone and hands over" 7 "mac installer ran"
run yes HEXASHIP_REF=v0.1.0 HEXASHIP_SRC="$tmp/theirs"
check "an older git still refuses a repo of your own" 1 "$tmp/theirs is not a copy of Hexaship, so it was left as it is"
extra=

# The real installer must start when bash is given it as text. With no sysctl here, its first check of the Mac stops it.
cp "$root/scripts/install-macos.sh" "$tmp/mac.sh"
run yes
check "the real Mac installer starts" 1 "built and tested for Apple silicon"

# An Intel Mac is not supported yet: it stops, without calling gh or brew, unless HEXASHIP_ALLOW_INTEL=1 (testing only), which goes
# on and is passed to the Mac installer. Under Rosetta bash says x86_64 on Apple silicon, so the chip's flag wins.
refused="Hexaship on an Intel Mac is not supported yet (it is built and tested for Apple silicon)."
# shellcheck disable=SC2016 # the stand-in installer expands these
echo 'echo "mac installer ran, allow intel ${HEXASHIP_ALLOW_INTEL:-}"; exit 7' >"$tmp/mac.sh"
for how in yes no; do
	run "$how" FAKE_ARCH=x86_64
	check "Intel is refused, gh $how" 1 "$refused"
	check "Intel is refused with the way to try it" 1 "HEXASHIP_ALLOW_INTEL=1 bash"
	[ ! -e "$tmp/log" ] || { echo "FAIL  Intel refused: gh or brew was called"; failed=1; }
done
extra=$tmp/brew # a Mac with brew: still refused, and brew is never called
run yes FAKE_ARCH=x86_64 HEXASHIP_NO_PROMPT=1
extra=
check "Intel is refused in no-prompt mode too" 1 "$refused"
[ ! -e "$tmp/log" ] || { echo "FAIL  Intel refused: gh or brew was called"; failed=1; }
run yes FAKE_ARCH=x86_64 HEXASHIP_ALLOW_INTEL=1
check "Intel with HEXASHIP_ALLOW_INTEL=1 goes on" 7 "Intel Mac: not supported, testing only."
check "Intel with HEXASHIP_ALLOW_INTEL=1 passes it on" 7 "mac installer ran, allow intel 1"
[[ $out != *"not supported yet"* ]] || { echo "FAIL  Intel allowed: still refused: $out"; failed=1; }
run yes FAKE_ARCH=x86_64 FAKE_SYSCTL=1
check "Apple silicon under Rosetta goes on" 7 "mac installer ran, allow intel"
[[ $out != *"Intel"* ]] || { echo "FAIL  Rosetta: called Intel: $out"; failed=1; }
cp "$root/scripts/install-macos.sh" "$tmp/mac.sh"
# The real installer on Intel: refuses on its own unless told; told, it says so once and goes on (to sw_vers, which this pretend Mac lacks).
run yes FAKE_ARCH=x86_64
check "real Mac installer on Intel refuses" 1 "$refused"
run yes FAKE_ARCH=x86_64 HEXASHIP_ALLOW_INTEL=1
check "real Mac installer on Intel, allowed" 127 "Intel Mac: not supported, testing only."

# Homebrew only for what is missing. install.sh: MacPorts' gh is enough to hand over, and no gh names what to install.
mkdir "$tmp/ports"
cp "$tmp/gh/gh" "$tmp/ports/gh"
echo 'echo "mac installer ran"; exit 7' >"$tmp/mac.sh"
run no HEXASHIP_MACPORTS="$tmp/ports"
check "gh from MacPorts, no Homebrew asked for" 7 "mac installer ran"
# shellcheck disable=SC2016 # the stand-in installer expands this
echo 'echo "ports added: ${HEXASHIP_PORTS_ADDED:-}"; exit 7' >"$tmp/mac.sh"
run no HEXASHIP_MACPORTS="$tmp/ports"
check "the Mac installer is told MacPorts was put on the PATH" 7 "ports added: $tmp/ports"
run no
check "no gh names what to install" 1 "Missing on this Mac: podman gh git."
run no HEXASHIP_NO_PROMPT=1
check "no gh, no prompting, names what to install" 10 "brew install podman gh git"
# macports <folder with these tools> ... runs the real installer's package step alone: fake brew logs, PATH is only the stand-ins.
# shellcheck disable=SC2016 # expanded by the stand-in
printf '#!/bin/sh\necho "$1 $2"\n' >"$tmp/ports/podman"
# shellcheck disable=SC2016
printf '#!/bin/sh\necho "go version go1.27"\n' >"$tmp/ports/go"
ver() { printf '#!/bin/sh\necho "git version %s"\n' "$1" >"$tmp/ports/git" && chmod +x "$tmp/ports/git"; }
chmod +x "$tmp/ports/podman" "$tmp/ports/go"
pkgs() { # pkgs VAR=value ... : hxm_packages alone, with MacPorts' folder, no brew unless HEXASHIP_BREW says so. Sets out and code.
	rm -f "$tmp/log"
	code=0
	# shellcheck disable=SC2016 # the -c text is for the inner shell
	out=$(env -i HOME="$tmp/home" PATH="$tmp/fake:$tmp/tools" FAKE="$tmp" HEXASHIP_MACPORTS="$tmp/ports" HEXASHIP_BREW="$tmp/none" "$@" \
		"$shell" -c '. "$1"; hxm_packages; echo "gh: $(command -v gh)"' x "$root/scripts/install-macos.sh" 2>&1) || code=$?
}
ver 2.51.0
pkgs FAKE_SYSCTL=1
check "podman, gh, git and go from MacPorts skip Homebrew" 0 "gh: $tmp/ports/gh"
[[ $out != *Homebrew* ]] || { echo "FAIL  MacPorts: Homebrew mentioned: $out"; failed=1; }
rm "$tmp/ports/go"
pkgs FAKE_SYSCTL=1
check "a missing go does not ask for Homebrew" 0 "gh: $tmp/ports/gh"
[[ $out != *Homebrew* ]] || { echo "FAIL  no go: Homebrew mentioned: $out"; failed=1; }
mv "$tmp/ports/podman" "$tmp/podman.kept"
pkgs FAKE_SYSCTL=1
check "a missing tool asks for Homebrew and names it" 10 "Missing on this Mac: podman."
check "a missing tool gives the brew command" 10 "brew install podman"
mv "$tmp/podman.kept" "$tmp/ports/podman"
ver 2.39.0
printf '#!/bin/sh\necho "go version go1.27"\n' >"$tmp/ports/go"
chmod +x "$tmp/ports/go"
pkgs FAKE_SYSCTL=1
check "git older than 2.41 counts as missing" 10 "Missing on this Mac: git."
rm "$tmp/ports/git"
pkgs FAKE_SYSCTL=1
check "no git counts as missing" 10 "Missing on this Mac: git."

# A start that passes its limit is stopped: the stop gets HEXASHIP_VM_STOP_TIMEOUT. A stop that finishes says nothing more; a machine
# still listed as running after it gets one line saying to stop it. The stand-in podman: start hangs, stop is quick or hangs (STOP_HANG).
mkdir "$tmp/pm"
cat >"$tmp/pm/podman" <<'PODMAN'
#!/bin/sh
echo "podman $*" >>"$FAKE/log"
case "$2" in
start) touch "$FAKE/running"; exec sleep 30 ;;
stop) [ -z "${STOP_HANG:-}" ] || exec sleep 30; rm -f "$FAKE/running" ;;
list) if [ -e "$FAKE/running" ]; then echo "podman-machine-default* true"; else echo "podman-machine-default* false"; fi ;;
esac
PODMAN
chmod +x "$tmp/pm/podman"
machine() { # machine VAR=value ... : hxm_start alone with the stand-in podman. Sets out and code.
	rm -f "$tmp/log" "$tmp/running"
	code=0
	# shellcheck disable=SC2016 # the -c text is for the inner shell
	out=$(env -i HOME="$tmp/home" PATH="$tmp/pm:$tmp/fake:$tmp/tools" FAKE="$tmp" HEXASHIP_VM_START_TIMEOUT=1 "$@" \
		"$shell" -c '. "$1"; hxm_start podman-machine-default' x "$root/scripts/install-macos.sh" 2>&1) || code=$?
}
still="The podman machine is still running. Run \`podman machine stop\` before trying again."
machine HEXASHIP_VM_STOP_TIMEOUT=5
check "a start over its limit: the stop finishes, the way to start it yourself" 1 "Run \`podman machine start\` yourself"
[[ $out != *"still running"* ]] || { echo "FAIL  stop finished in time: still running said: $out"; failed=1; }
asked "podman machine stop podman-machine-default" || { echo "FAIL  the machine was not stopped"; failed=1; }
machine HEXASHIP_VM_STOP_TIMEOUT=2 STOP_HANG=1
check "a stop over its limit: says to run podman machine stop" 1 "$still"
check "a stop over its limit: still says to start it yourself" 1 "Run \`podman machine start\` yourself"

# A source build goes beside the installed program and replaces it only when it runs.
mkdir -p "$tmp/build/src"
printf 'module x\n' >"$tmp/build/src/go.mod"
for t in mkdir mv chmod; do ln -s "$(command -v "$t")" "$tmp/tools/$t"; done
printf '#!/bin/sh\nexit 1\n' >"$tmp/fake/git"
chmod +x "$tmp/fake/git"
# The stand-in go: writes $3, as `go build -o <path>` does, and fails when GO_FAIL is set.
cat >"$tmp/build/go" <<'GO'
#!/bin/sh
echo "$3" >"$FAKE/out"
[ -z "${GO_FAIL:-}" ] || { echo half >"$3"; exit 1; }
printf '#!/bin/sh\necho "hexaship 9.9"\n' >"$3"
chmod +x "$3"
GO
chmod +x "$tmp/build/go"
build() { # build VAR=value ... : hxm_build alone over an installed program. Sets out, code and live.
	rm -rf "${tmp:?}/build/bin"
	mkdir "$tmp/build/bin"
	echo old >"$tmp/build/bin/hexaship"
	code=0
	# shellcheck disable=SC2016 # the -c text is for the inner shell
	out=$(env -i HOME="$tmp/home" PATH="$tmp/fake:$tmp/tools" FAKE="$tmp" "$@" "$shell" -c \
		'. "$1"; s=$2 g=$3; hxm_clone() { hxm_src=$s; }; hxm_find_go() { hxm_go=$g; }; hxm_build "$4"' x \
		"$root/scripts/install-macos.sh" "$tmp/build/src" "$tmp/build/go" "$tmp/build/bin" 2>&1) || code=$?
	live=$(cat "$tmp/build/bin/hexaship")
}
build GO_FAIL=1
check "a failed Mac build stops" 1 "The build did not finish."
[ "$live" = old ] && [ ! -e "$tmp/build/bin/.hexaship.new" ] || { echo "FAIL  failed Mac build: the old program was touched"; failed=1; }
build
check "a Mac build" 0 "Built $tmp/build/bin/hexaship (hexaship 9.9)"
[ "$(cat "$tmp/out")" = "$tmp/build/bin/.hexaship.new" ] && [ ! -e "$tmp/build/bin/.hexaship.new" ] ||
	{ echo "FAIL  Mac build: not built beside and moved: $(cat "$tmp/out")"; failed=1; }
printf '#!/bin/sh\necho " 501 hexaship mcp"\n' >"$tmp/fake/ps"
chmod +x "$tmp/fake/ps"
build
check "a Mac build names what still runs the old program" 0 "Warning: still running the old program: hexaship mcp."
rm "$tmp/fake/git" "$tmp/fake/ps"

brew_first="Install Homebrew (https://brew.sh), then run: brew install podman gh git && gh auth login"
signed_out="gh is not signed in. Run: gh auth login"
run no
check "no gh" 1 "$brew_first"
[[ $out != *"command not found"* ]] || { echo "FAIL  no gh: a cryptic line: $out"; failed=1; }
run yes SIGNED_OUT=1
check "gh not signed in" 1 "$signed_out"
run no HEXASHIP_NO_PROMPT=1
check "no gh, no prompting" 10 "brew install podman gh git"
run yes SIGNED_OUT=1 HEXASHIP_NO_PROMPT=1
check "gh not signed in, no prompting" 10 "gh auth login"
[[ $out != *brew* && $out != *Homebrew* ]] || { echo "FAIL  gh is there, so nothing about Homebrew: $out"; failed=1; }
run yes NO_ACCESS=1
check "no access to the repo" 1 "GitHub user sam is signed in, but hexaship/hexaship could not be reached"
asked "contents/scripts" && { echo "FAIL  no access: still fetched"; failed=1; }
run yes NO_FETCH=1
check "the installer cannot be fetched" 1 "Could not get the Mac installer (main) from hexaship/hexaship."
for bad in 'main&x=1' 'a b' 'x?y' 'v1#2' '-x'; do
	run yes HEXASHIP_REF="$bad"
	check "refuses the ref $bad" 1 "HEXASHIP_REF must be a branch or a tag"
	[ ! -e "$tmp/log" ] || { echo "FAIL  ref $bad: gh was asked"; failed=1; }
done

# A source install whose history was replaced upstream (no commit in common) is reset to the new one. Real git, two local
# bare repos standing in for GitHub through url.insteadOf.
up=$tmp/up
mkdir "$up"
g() { env GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -c user.name=t -c user.email=t@t.invalid "$@"; }
publish() { # publish <old|new>: a bare repo with one commit and no parent
	local w=$up/work-$1
	g init --quiet "$w"
	g -C "$w" symbolic-ref HEAD refs/heads/main
	printf 'module github.com/hexaship/hexaship\n\ngo 1.27\n' >"$w/go.mod"
	echo "$1" >"$w/which"
	g -C "$w" add -A
	g -C "$w" commit --quiet -m "$1"
	g clone --quiet --bare "$w" "$up/$1.git"
}
publish old
publish new
clone() { # clone <old|new>: runs hxm_clone against that bare repo, on the clone as it is
	code=0
	# shellcheck disable=SC2016 # the inner shell expands these
	out=$(env -i HOME="$up" PATH="$PATH" HEXASHIP_REF=main HEXASHIP_SRC="${src_var-$up/src}" GIT_CONFIG_COUNT=1 \
		"GIT_CONFIG_KEY_0=url.file://$up/$1.git.insteadOf" GIT_CONFIG_VALUE_0=https://github.com/hexaship/hexaship.git \
		"$shell" -c '. "$1"; hxm_clone' x "$root/scripts/install-macos.sh" 2>&1) || code=$?
}
at() { g -C "$up/src" log -1 --format=%s; }
clone old
check "a first Mac clone" 0 "Cloning hexaship/hexaship"
: >"$up/src/mine"
clone new
check "Mac: replaced history with changes of your own stops" 1 "has changes of your own, so it was not reset"
[ "$(at)" = old ] || { echo "FAIL  Mac replaced history: the changed clone was reset"; failed=1; }
rm "$up/src/mine"
g -C "$up/src" commit --quiet --allow-empty -m own
clone new
check "Mac: replaced history, a commit of your own on a clean tree stops" 1 "has changes of your own, so it was not reset"
[ "$(at)" = own ] || { echo "FAIL  Mac: replaced history: the commit of your own was lost"; failed=1; }
g -C "$up/src" reset --quiet --hard HEAD~1
was=$(g -C "$up/src" rev-parse HEAD)
clone new
check "Mac: replaced history, says how to recover" 0 "recover with: git -C $up/src reset --hard $was"
g -C "$up/src" reset --quiet --hard "$was"
clone new
check "Mac: replaced history resets the clone" 0 "history was replaced, so the copy in $up/src was reset"
[ "$(at)" = new ] || { echo "FAIL  Mac replaced history: the clone is not at the new commit"; failed=1; }
g -C "$up/src" commit --quiet --allow-empty -m local
g -C "$up/work-new" commit --quiet --allow-empty -m newer
g -C "$up/work-new" push --quiet "$up/new.git" main
clone new
check "Mac: diverged with a merge base still refuses" 1 "Could not update $up/src"
[ "$(at)" = local ] || { echo "FAIL  Mac: a diverged clone lost its commit"; failed=1; }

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
clone new
check "Mac: a repo of your own is refused" 1 "$up/src is not a copy of Hexaship, so it was left as it is"
untouched "Mac: a repo of your own"
check "Mac: and says to name another folder" 1 "Set HEXASHIP_SRC to a new or empty folder, or unset it"

rm -rf "${up:?}/src"
g clone --quiet "$up/new.git" "$up/src"
g -C "$up/src" reset --quiet --hard HEAD~1
: >"$up/src/.DS_Store"
clone new
check "Mac: a Hexaship clone with a stray file still updates" 0 ""
[ "$(g -C "$up/src" rev-parse HEAD)" = "$(g -C "$up/new.git" rev-parse main)" ] ||
	{ echo "FAIL  Mac: the Hexaship clone was not updated"; failed=1; }

rm -rf "${up:?}/src"
mkdir "$up/src"
clone new
check "Mac: an empty folder is cloned into" 0 "Cloning hexaship/hexaship"

# With HEXASHIP_SRC unset it is the default folder that is broken, say a clone stopped midway.
rm -rf "${up:?}/src" "${up:?}/.local"
mkdir -p "$up/.local/share/hexaship/src"
: >"$up/.local/share/hexaship/src/half"
src_var='' clone new
check "Mac: a broken default folder says to delete it" 1 "Delete that folder and run the installer again"
[[ $out != *"unset it"* ]] || { echo "FAIL  Mac: a broken default folder: it speaks of HEXASHIP_SRC"; failed=1; }

rm -rf "${up:?}/src"
mkdir "$up/src"
: >"$up/src/keep"
clone new
check "Mac: a folder with files and no clone is refused" 1 "$up/src is not a copy of Hexaship, so it was left as it is"
[[ $out != *fatal:* ]] && [ -e "$up/src/keep" ] && [ ! -e "$up/src/.git" ] ||
	{ echo "FAIL  Mac: a folder with files and no clone: $out"; failed=1; }

# A .git that is a file, as in a worktree or a submodule.
rm -rf "${up:?}/src"
g init --quiet "$up/theirs"
g -C "$up/theirs" commit --quiet --allow-empty -m theirs
g -C "$up/theirs" worktree add --quiet -b feature "$up/src"
before=$(state)
clone new
check "Mac: a worktree of your own is refused" 1 "$up/src is not a copy of Hexaship, so it was left as it is"
untouched "Mac: a worktree of your own"

exit "$failed"
