#!/bin/bash
# Installs Hexaship on a Mac with Apple silicon (Intel: not supported yet, HEXASHIP_ALLOW_INTEL=1 for testing). Run on one M3 so far: see docs/macos.md.
#
# The one-line installer (install.sh) fetches this file through gh and runs it on a Mac. It also runs from a clone
# (scripts/install-macos.sh). It never uses sudo: what only you can do is printed, and it exits 10. Safe to run again.
#
# HEXASHIP_NO_PROMPT=1 (anything but empty or 0), or no terminal: it asks nothing.
# HEXASHIP_REF, HEXASHIP_SRC, PREFIX: the branch or tag to build, where the clone is kept, where the program goes.
# HEXASHIP_VM_CPUS, HEXASHIP_VM_MEMORY_MB, HEXASHIP_VM_DISK_GB: the size of a new podman machine.
# HEXASHIP_VM_START_TIMEOUT: the seconds `podman machine start` gets before it is stopped (default 300).
# Homebrew is only for podman, gh and git. With no go on the PATH, Go comes from go.dev into ~/.local/share/hexaship/go.
# HEXASHIP_ALLOW_INTEL=1: go on on an Intel Mac, which is not supported yet (testing only).
# HEXASHIP_TTY, HEXASHIP_BREW and HEXASHIP_MACPORTS are for the tests.
#
# macOS ships bash 3.2, so: no mapfile, no ${x,,}, no associative arrays, no empty "${list[@]}".
set -euo pipefail

hxm_repo=hexaship/hexaship

hxm_have() { command -v "$1" >/dev/null 2>&1; }
hxm_die() {
	printf '%s\n' "$@" >&2
	exit 1
}
hxm_yours() { # hxm_yours "command" ... : what only the person can do
	echo "Run this yourself, then run the installer again:"
	printf '  %s\n' "$@"
	exit 10
}
# hxm_at_least 2.53.0 2.41 -> true. macOS's sort has no version order to rely on.
hxm_at_least() {
	awk -v a="$1" -v b="$2" 'BEGIN { split(a, x, "."); split(b, y, ".")
		for (i = 1; i <= 3; i++) { if (x[i] + 0 > y[i] + 0) exit 0; if (x[i] + 0 < y[i] + 0) exit 1 }
		exit 0 }'
}
# On a Mac with no Command Line Tools, /usr/bin/git is a stub: running it opens Apple's install dialog. So it is not asked
# anything until the tools are there; until then git counts as missing and Homebrew's is installed. Any other git is asked
# (Homebrew's, MacPorts' in /opt/local/bin, your own).
hxm_git_ok() {
	hxm_have git || return 1
	if [ "$(command -v git)" = /usr/bin/git ] && ! xcode-select -p >/dev/null 2>&1; then return 1; fi
	hxm_at_least "$(git --version 2>/dev/null | awk '{print $3}')" 2.41
}
# git with gh's sign-in over https, the person's and the system's git settings left out (as in install.sh).
hxm_ghgit() { GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -c credential.helper= -c 'credential.helper=!gh auth git-credential' "$@"; }

hxm_mac() {
	[ "$(uname -s)" = Darwin ] || hxm_die "This installer is for macOS. On Linux use install.sh or scripts/install.sh."
	[ "$(id -u)" != 0 ] || hxm_die "Run this as your normal user, not with sudo."
	if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" != 1 ]; then
		[ "${HEXASHIP_ALLOW_INTEL:-}" = 1 ] ||
			hxm_die "Hexaship on an Intel Mac is not supported yet (it is built and tested for Apple silicon)." \
				"To try it anyway, for testing only: run this installer again with HEXASHIP_ALLOW_INTEL=1."
		[ -n "${HEXASHIP_INTEL_NOTED:-}" ] || echo "Intel Mac: not supported, testing only."
	fi
	[ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" != 1 ] ||
		hxm_die "This terminal runs under Rosetta. Open a normal terminal and run the installer again."
	local v
	v=$(sw_vers -productVersion)
	hxm_at_least "$v" 14 || hxm_die "Hexaship needs macOS 14 or newer (this is $v). Update macOS, then run the installer again."
}

# MacPorts' folder goes first on the PATH when it holds podman, gh or git, ahead of Apple's git stub.
# hxm_ports_added is that folder when the person's own PATH lacks it (install.sh may have added it first, and says so).
hxm_macports() {
	local d=${HEXASHIP_MACPORTS:-/opt/local/bin} t
	[ -d "$d" ] || return 0
	case ":$PATH:" in *":$d:"*) return 0 ;; esac
	for t in podman gh git; do
		if [ -x "$d/$t" ]; then
			PATH="$d:$PATH"
			export PATH
			hxm_ports_added=$d
			return 0
		fi
	done
}

# The tools can come from anywhere (Homebrew, MacPorts, your own). Homebrew is only for what is missing, and then it is named.
hxm_packages() {
	local brew want='' dir=/opt/homebrew
	hxm_macports
	hxm_have podman || want="$want podman"
	hxm_have gh || want="$want gh"
	hxm_git_ok || want="$want git" # the git from Apple's tools is often too old, or not there at all
	[ -n "$want" ] || return 0

	[ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ] || dir=/usr/local
	brew=${HEXASHIP_BREW:-}
	if [ -z "$brew" ]; then
		brew=$(command -v brew || true)
		[ -n "$brew" ] || brew=$dir/bin/brew
	fi
	if [ ! -x "$brew" ]; then
		# Homebrew's own install line. It asks for your password itself, so it is yours to run.
		echo "Missing on this Mac:$want. Homebrew installs them."
		# shellcheck disable=SC2016
		hxm_yours '/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"' \
			"eval \"\$($dir/bin/brew shellenv)\"" "brew install$want"
	fi
	eval "$("$brew" shellenv)"

	echo "Installing with Homebrew:$want"
	# shellcheck disable=SC2086 # one word per package
	"$brew" install $want || hxm_die "Homebrew did not finish. Fix what it says above, then run the installer again."
	hash -r
	hxm_git_ok || hxm_die "Hexaship needs git 2.41 or newer, and the git on your PATH is older. Run: brew install git" \
		"Then open a new terminal and run the installer again."
}

# hxm_setting key default: a whole number from Hexaship's config.json, else the default.
hxm_setting() {
	local file=${HEXASHIP_HOME:-$HOME/.hexaship}/config.json v=''
	if [ -f "$file" ] && hxm_have plutil; then v=$(plutil -extract "$1" raw -o - "$file" 2>/dev/null || true); fi
	case $v in '' | *[!0-9]*) v=$2 ;; esac
	echo "$v"
}

# The size of a new machine: room for the jobs that run at once, and at least the 4 CPUs the largest check box asks for.
hxm_size() {
	local host_cpus host_mb box_cpus box_mb jobs min_cpus want floor top
	host_cpus=$(sysctl -n hw.ncpu)
	host_mb=$(($(sysctl -n hw.memsize) / 1048576))
	box_cpus=$(hxm_setting box.cpus 2)
	box_mb=$(hxm_setting box.memory_mb 4096)
	jobs=$(hxm_setting jobs.max_running 2)

	min_cpus=4
	[ "$box_cpus" -le "$min_cpus" ] || min_cpus=$box_cpus
	hxm_cpus=$((host_cpus - 2))
	[ "$hxm_cpus" -le 8 ] || hxm_cpus=8
	[ "$hxm_cpus" -ge "$min_cpus" ] || hxm_cpus=$min_cpus

	want=$((jobs * box_mb + 2048))
	floor=$((box_mb + 1024))
	top=$((host_mb * 5 / 8)) # the rest is macOS's
	hxm_mb=$want
	[ "$hxm_mb" -le "$top" ] || hxm_mb=$top
	[ "$hxm_mb" -ge "$floor" ] || hxm_mb=$floor
	hxm_small=0
	[ "$hxm_mb" -ge "$want" ] || hxm_small=1

	hxm_cpus=${HEXASHIP_VM_CPUS:-$hxm_cpus}
	hxm_mb=${HEXASHIP_VM_MEMORY_MB:-$hxm_mb}
	hxm_disk=${HEXASHIP_VM_DISK_GB:-100} # the disk file only takes the room it uses
}

# hxm_wait <pid> <seconds> [what]: waits for a background command. After <seconds> it kills it and answers 124. With
# <what>, a line says every 30 s that it is still going on.
hxm_wait() {
	local start=$SECONDS t=0 said=0
	while kill -0 "$1" 2>/dev/null; do
		t=$((SECONDS - start))
		if [ "$t" -ge "$2" ]; then
			{
				kill "$1" || true
				# up to 5 s to finish writing its state, then for good
				while [ $((SECONDS - start - t)) -lt 5 ] && kill -0 "$1"; do sleep 1; done
				kill -9 "$1" || true
				wait "$1" || true
			} 2>/dev/null
			return 124
		fi
		if [ -n "${3:-}" ] && [ $((t / 30)) -gt "$said" ]; then
			said=$((t / 30))
			echo "Still $3 ($((said * 30)) s)..."
		fi
		sleep 1
	done
	wait "$1"
}

# `podman machine start` can hang for ever without a word, so it gets a time limit.
hxm_start() { # hxm_start <machine>
	local limit=${HEXASHIP_VM_START_TIMEOUT:-300} stop_limit=${HEXASHIP_VM_STOP_TIMEOUT:-120} pid code=0
	case $limit in '' | 0 | *[!0-9]*) limit=300 ;; esac
	case $stop_limit in '' | 0 | *[!0-9]*) stop_limit=120 ;; esac
	echo "Starting the podman machine..."
	podman machine start "$1" &
	pid=$!
	# A background command does not get Ctrl-C by itself.
	# Stopped too, so the next run does not find a half-started machine.
	trap 'kill "$pid" 2>/dev/null; podman machine stop "$1" >/dev/null 2>&1; exit 130' INT TERM
	hxm_wait "$pid" "$limit" "starting the podman machine" || code=$?
	trap - INT TERM
	[ "$code" != 0 ] || return 0
	[ "$code" = 124 ] || hxm_die "The podman machine did not start. Fix what it says above, then run the installer again."
	podman machine stop "$1" >/dev/null 2>&1 &
	hxm_wait $! "$stop_limit" || true
	# A stop that needs a hard stop can take longer than the limit: say so, so the next run does not find a machine still running.
	if podman machine list --format '{{.Name}} {{.Running}}' 2>/dev/null | awk -v n="$1" '{sub(/\*$/, "", $1)} $1 == n && $2 == "true" {f = 1} END {exit !f}'; then
		echo "The podman machine is still running. Run \`podman machine stop\` before trying again."
	fi
	hxm_die "The podman machine did not start within $limit s. Run \`podman machine start\` yourself to see why (in a VM, nested virtualisation is a common cause), then run the installer again."
}

# The boxes run in a Linux VM, the "podman machine". A machine you already have is started, never changed.
hxm_machine() {
	if ! podman info >/dev/null 2>&1; then
		local names name
		names=$(podman machine list --quiet 2>/dev/null || true)
		if [ -z "$names" ]; then
			hxm_size
			echo "Creating the podman machine: $hxm_cpus CPUs, $hxm_mb MB of memory, $hxm_disk GB of disk."
			podman machine init --cpus "$hxm_cpus" --memory "$hxm_mb" --disk-size "$hxm_disk" --rootful=false ||
				hxm_die "podman machine init failed. Fix what it says above, then run the installer again."
			[ "$hxm_small" = 0 ] || echo "This Mac has little memory for two jobs at once: set jobs.max_running to 1 (docs/settings.md)."
			name=podman-machine-default
		else
			name=$(printf '%s\n' "$names" | sed -n '/^podman-machine-default\**$/p' | head -n 1)
			[ -n "$name" ] || name=$(printf '%s\n' "$names" | head -n 1)
			name=${name%\*}
		fi
		hxm_start "$name"
		podman info >/dev/null 2>&1 || hxm_die "The podman machine is running but podman cannot use it. Run: podman info"
	fi
	[ "$(podman info --format '{{.Host.Security.Rootless}}')" = true ] ||
		hxm_die "Your podman machine is rootful. Hexaship needs a rootless one. Run these, then run the installer again:" \
			"  podman machine stop" "  podman machine set --rootful=false" "  podman machine start"
	local cpus
	cpus=$(podman info --format '{{.Host.CPUs}}')
	case $cpus in '' | *[!0-9]*) hxm_die "podman did not say how many CPUs its machine has. Run: podman info" ;; esac
	[ "$cpus" -ge 4 ] || hxm_die "Your podman machine has $cpus CPUs and checks need 4. Run these, then run the installer again:" \
		"  podman machine stop" "  podman machine set --cpus 4" "  podman machine start"
	echo "ok       podman machine, rootless, $cpus CPUs"
}

# gh api user, and once more after 2 seconds if it fails (a network blip, or gh renewing its token) before calling it failed.
# HEXASHIP_GH_RETRY_WAIT is for the tests. Arguments go to gh api, so --jq .login works. Returns 0 signed in (the answer is
# printed), 1 truly not signed in (gh auth status says so too), 2 gh could not check: hxm_gh_err then holds gh's own error.
hxm_gh_err=
hxm_gh_user() { # hxm_gh_user [gh api arguments]
	local errf try out auth wait=${HEXASHIP_GH_RETRY_WAIT:-2}
	errf=$(mktemp 2>/dev/null) || errf=/dev/null
	hxm_gh_err=
	for try in 1 2; do
		if out=$(gh api --hostname github.com user "$@" 2>"$errf"); then
			[ "$errf" = /dev/null ] || rm -f "$errf"
			printf '%s\n' "$out"
			return 0
		fi
		[ "$try" = 2 ] || [ "$wait" = 0 ] || sleep "$wait"
	done
	hxm_gh_err=$(sed -e 's/^[[:space:]]*//' -e '/^$/d' "$errf" 2>/dev/null | head -n 2)
	[ "$errf" = /dev/null ] || rm -f "$errf"
	[ -n "$hxm_gh_err" ] || hxm_gh_err="gh api user failed"
	# A bad or expired token is the API saying so. Only the no-account texts of gh auth status count, as they need no network:
	# with the API unreachable, gh auth status also says the token is invalid.
	if grep -qiE 'HTTP 401|Bad credentials' <<<"$hxm_gh_err"; then
		return 1
	fi
	if ! auth=$(gh auth status --hostname github.com 2>&1) && grep -qiE 'not logged in|no accounts|no github hosts' <<<"$auth"; then
		return 1
	fi
	return 2
}

hxm_github() { # hxm_github <prompt: 0|1> <tty>
	local why who rc=0
	hxm_gh_user >/dev/null || rc=$?
	if [ "$rc" = 2 ]; then
		hxm_die "gh could not check your GitHub sign-in. gh said:" "  ${hxm_gh_err//$'\n'/$'\n'  }" "Run the installer again."
	elif [ "$rc" = 1 ]; then
		[ "$1" = 1 ] || hxm_yours "gh auth login" "gh auth setup-git"
		echo "Sign in to GitHub. It shows a code to type in your browser."
		gh auth login --hostname github.com --git-protocol https --web <"$2" || hxm_die "GitHub sign-in did not finish. Run the installer again."
		gh auth setup-git || hxm_die "gh auth setup-git failed. Run it yourself, then run the installer again."
	elif ! git config --get-urlmatch credential.helper https://github.com >/dev/null 2>&1; then
		gh auth setup-git || hxm_die "gh auth setup-git failed. Run it yourself, then run the installer again."
	fi
	if ! why=$(gh repo view "$hxm_repo" --json name 2>&1 >/dev/null); then
		who=$(hxm_gh_user --jq .login) || who=
		[ -n "$who" ] || hxm_die "Could not reach GitHub to check your access to $hxm_repo. gh said: $why"
		hxm_die "GitHub user $who is signed in, but $hxm_repo could not be reached: run the installer again" "(gh said: $why)"
	fi
}

# Whether <clone>'s HEAD is Hexaship's code. Any owner: the history replacement also moves the repo to a new owner, so the old
# clone names the old one.
hxm_is_hexaship() { # hxm_is_hexaship <clone>
	case "$(git -C "$1" cat-file blob HEAD:go.mod 2>/dev/null | head -n 1)" in "module github.com/"*/hexaship) ;; *) return 1 ;; esac
}
# HEXASHIP_SRC may name any folder, so a clone that is already there is looked at before anything fetches into it or checks
# out in it: only a Hexaship clone is touched.
hxm_not_ours() { # hxm_not_ours <folder> : stops, as the folder is not a copy of Hexaship
	local left="$1 is not a copy of Hexaship, so it was left as it is."
	[ -n "${HEXASHIP_SRC:-}" ] || hxm_die "$left" "Delete that folder and run the installer again."
	hxm_die "$left" "Set HEXASHIP_SRC to a new or empty folder, or unset it to use the default, and run the installer again."
}
hxm_check_clone() { # hxm_check_clone <clone>
	hxm_is_hexaship "$1" || hxm_not_ours "$1"
}

# Brings the clone's branch up to what was just fetched; a replaced history (no commit in common) resets it. As in install.sh.
hxm_update_branch() { # hxm_update_branch <clone> <branch>
	local src=$1 to=refs/remotes/origin/$2 rc=0 was changes
	local stuck="Could not update $src. Delete that folder and run the installer again."
	git -C "$src" merge-base HEAD "$to" >/dev/null 2>&1 || rc=$?
	# 1 is "no merge base"; a shallow clone can say so only because its history is cut short.
	if [ "$rc" != 1 ] || [ "$(git -C "$src" rev-parse --is-shallow-repository)" != false ]; then
		hxm_ghgit -C "$src" merge --quiet --ff-only "$to" || hxm_die "$stuck"
		return 0
	fi
	hxm_is_hexaship "$src" || hxm_die "$stuck"
	changes=$(git -C "$src" status --porcelain --untracked-files=normal) || hxm_die "$stuck"
	# @{1} is where origin was before the history changed: a commit that is not in it is the person's own.
	if [ -n "$changes" ] || ! git -C "$src" merge-base --is-ancestor HEAD "$to@{1}" >/dev/null 2>&1; then
		hxm_die "The project's history was replaced, and $src has changes of your own, so it was not reset." \
			"Move them out, delete that folder and run the installer again."
	fi
	was=$(git -C "$src" rev-parse HEAD)
	hxm_ghgit -C "$src" reset --quiet --hard "$to" || hxm_die "$stuck"
	echo "The project's history was replaced, so the copy in $src was reset to the new one (it was at $was); recover with: git -C $src reset --hard $was"
}

# Sets hxm_src to a clone of Hexaship: the one this script is in, else a new or updated one.
hxm_clone() {
	local here=${BASH_SOURCE[0]:-} ref=${HEXASHIP_REF:-main} url=https://github.com/$hxm_repo.git branch
	if [ -z "${HEXASHIP_SRC:-}" ] && [ -z "${HEXASHIP_REF:-}" ] && [ -n "$here" ] && [ -f "$(dirname "$here")/../go.mod" ] &&
		grep -q "^module github.com/$hxm_repo\$" "$(dirname "$here")/../go.mod"; then
		hxm_src=$(cd "$(dirname "$here")/.." && pwd)
		return 0
	fi
	hxm_src=${HEXASHIP_SRC:-$HOME/.local/share/hexaship/src}
	case $ref in -*) hxm_die "HEXASHIP_REF must be a branch or a tag." ;; esac
	case $hxm_src in -*) hxm_die "HEXASHIP_SRC must be a folder." ;; esac
	if [ ! -e "$hxm_src/.git" ]; then
		[ ! -d "$hxm_src" ] || [ -z "$(ls -A "$hxm_src")" ] || hxm_not_ours "$hxm_src"
		echo "Cloning $hxm_repo into $hxm_src"
		mkdir -p "$(dirname "$hxm_src")"
		hxm_ghgit clone --quiet "$url" "$hxm_src" || hxm_die "Could not clone $hxm_repo into $hxm_src."
	else
		hxm_check_clone "$hxm_src"
	fi
	hxm_ghgit -C "$hxm_src" fetch --quiet --tags --force "$url" '+refs/heads/*:refs/remotes/origin/*' ||
		hxm_die "Could not fetch $hxm_repo into $hxm_src."
	git -C "$hxm_src" checkout --quiet "$ref" -- || hxm_die "Could not check out $ref in $hxm_src."
	if branch=$(git -C "$hxm_src" symbolic-ref --quiet --short HEAD); then
		hxm_update_branch "$hxm_src" "$branch"
	fi
}

# Puts Go $2 in $1/go, from go.dev's own tarball, checked against the sum go.dev publishes. No sudo. As in install.sh.
hxm_fetch_go() { # hxm_fetch_go <folder> <version>
	local arch name sum got
	case $(uname -m) in
	x86_64) arch=amd64 ;;
	arm64) arch=arm64 ;;
	*) hxm_die "Install Go $2 or newer yourself (https://go.dev/dl), then run the installer again." ;;
	esac
	name=go$2
	if [[ $2 =~ ^[0-9]+\.[0-9]+$ ]]; then name=$name.0; fi # go.mod may say 1.27, the file is go1.27.0
	name=$name.darwin-$arch.tar.gz
	# shellcheck disable=SC2020 # both braces become newlines
	sum=$(curl -fsSL 'https://go.dev/dl/?mode=json&include=all' | tr -d ' \t\r\n' | tr '{}' '\n\n' |
		grep -F "\"filename\":\"$name\"" | sed -n 's/.*"sha256":"\([0-9a-f]\{64\}\)".*/\1/p' | head -n 1) || sum=
	[ -n "$sum" ] || hxm_die "Could not get the checksum of $name from go.dev. Check your connection and run the installer again."

	echo "Downloading Go $2 into $1/go (used only to build Hexaship)"
	mkdir -p "$1"
	hxm_go_tmp=$(mktemp -d "$1/go-download.XXXXXX") # not local: the trap reads it
	trap 'rm -rf "$hxm_go_tmp"' EXIT
	curl -fL --progress-bar -o "$hxm_go_tmp/$name" "https://go.dev/dl/$name" || hxm_die "Could not download $name. Run the installer again."
	got=$(shasum -a 256 "$hxm_go_tmp/$name" | awk '{print $1}')
	[ "$got" = "$sum" ] || hxm_die "The checksum of $name does not match go.dev's. Nothing was installed from it. Run the installer again."
	tar -C "$hxm_go_tmp" -xzf "$hxm_go_tmp/$name" || hxm_die "Could not unpack $name. Run the installer again."
	rm -rf "$1/go"
	mv "$hxm_go_tmp/go" "$1/go"
	rm -rf "$hxm_go_tmp"
	trap - EXIT
}

# Sets hxm_go: the go on the PATH, else one from go.dev, kept for the next run. Never Homebrew.
hxm_find_go() {
	local own=$HOME/.local/share/hexaship want
	hxm_go=go
	# Go before 1.21 ignores GOTOOLCHAIN=auto and cannot build a newer go.mod, so it does not count.
	if hxm_have go && hxm_at_least "$(go env GOVERSION 2>/dev/null | sed 's/^go//')" 1.21; then return 0; fi
	hxm_go=$own/go/bin/go
	[ -x "$hxm_go" ] && return 0
	want=$(awk '$1 == "go" {print $2; exit}' "$hxm_src/go.mod")
	[ -n "$want" ] || hxm_die "Could not read the Go version from $hxm_src/go.mod."
	hxm_fetch_go "$own" "$want"
}

# Long-running hexaship processes keep the old program until restarted: say which. With ps, as not every computer has
# pgrep; where there is no ps (a slim image) nothing is said.
hxm_running_old() {
	local left
	left=$(ps -A -o uid= -o args= 2>/dev/null | awk -v me="$(id -u)" '
		$1 == me && $2 ~ /(^|\/)hexaship$/ && $3 ~ /^(run-job|watch|dashboard|mcp)$/ && !seen[$3]++ {s = s ", hexaship " $3}
		END {print substr(s, 3)}') || return 0
	[ -z "$left" ] || echo "Warning: still running the old program: $left. Restart them to use the new one."
}

hxm_build() { # hxm_build <bin>
	local tag stamp='' new=$1/.hexaship.new built
	hxm_clone
	hxm_find_go

	echo "Building hexaship..."
	mkdir -p "$1"
	# A build of a release's tag carries its version.
	tag=$(git -C "$hxm_src" describe --tags --exact-match --match 'v[0-9]*' 2>/dev/null) || tag=
	[ -z "$tag" ] || stamp="-X github.com/hexaship/hexaship/internal/cli.Version=${tag#v}"
	# auto: when the Go here is older than go.mod asks, Go fetches the right one and checks it.
	# Built beside the old program and moved over it in one step, so a running hexaship is never half written.
	rm -f "$new"
	if ! { (cd "$hxm_src" && GOTOOLCHAIN=auto "$hxm_go" build -o "$new" -ldflags "$stamp" ./cmd/hexaship) &&
		built=$("$new" version) && mv -f "$new" "$1/hexaship"; }; then
		rm -f "$new"
		hxm_die "The build did not finish. Fix what it says above, then run the installer again."
	fi
	echo "Built $1/hexaship ($built)"
	hxm_running_old
}

# <bin> is not on the PATH: one line in the shell's startup file puts it there for new terminals, added once. Ubuntu's
# ~/.profile adds ~/.local/bin only if it was there at login, so a new terminal alone would not find it. The same function is
# in install.sh, scripts/install.sh and scripts/install-macos.sh, as each runs without the others; a test keeps them alike.
hxm_add_to_path() { # hxm_add_to_path <bin>
	local bin=$1 rc line now
	now="export PATH=\"$bin:\$PATH\""
	echo
	echo "$bin is not on your PATH."
	case ${SHELL:-} in
	*/fish)
		echo "No file was changed. In fish, run this once: fish_add_path $bin"
		return 0
		;;
	*/zsh) rc=${ZDOTDIR:-$HOME}/.zshrc ;;
	*/bash)
		rc=$HOME/.bashrc
		# A Mac's terminals start login shells, which do not read .bashrc.
		if [ "$(uname -s)" = Darwin ]; then
			rc=$HOME/.profile
			[ ! -e "$HOME/.bash_profile" ] || rc=$HOME/.bash_profile
		elif [ ! -e "$rc" ] && [ -e "$HOME/.bash_profile" ]; then
			rc=$HOME/.bash_profile
		fi
		;;
	*) rc=$HOME/.profile ;;
	esac
	line="case \":\$PATH:\" in *\":$bin:\"*) ;; *) $now ;; esac # added by hexaship"
	# A folder with characters the shell would read as its own is left for the person to add.
	case ${HEXASHIP_NO_MODIFY_PATH:-}:$bin in
	:/*[\"\$\`\\:]* | 0:/*[\"\$\`\\:]*) ;;
	:/* | 0:/*)
		if grep -qxF -- "$line" "$rc" 2>/dev/null; then
			echo "$rc already adds it, in new terminals."
		elif { printf '\n%s\n' "$line" >>"$rc"; } 2>/dev/null; then
			echo "Added one line to $rc, so new terminals find hexaship."
		else
			echo "Could not write $rc. Add this line to it yourself: $now"
		fi
		echo "For this terminal, run: $now"
		return 0
		;;
	esac
	echo "No file was changed. Add it to your shell's startup file, and for this terminal run: $now"
}

hexaship_install_macos() {
	local tty=${HEXASHIP_TTY:-/dev/tty} prompt=1 bin=${PREFIX:-$HOME/.local}/bin shell_path=$PATH answer
	case ${HEXASHIP_NO_PROMPT:-} in '' | 0) ;; *) prompt=0 ;; esac
	if ! (: <"$tty") 2>/dev/null; then prompt=0; fi
	if [ "$prompt" = 0 ]; then
		export GIT_TERMINAL_PROMPT=0 GH_PROMPT_DISABLED=1 NONINTERACTIVE=1
	fi

	hxm_mac
	hxm_packages
	hxm_machine
	hxm_github "$prompt" "$tty"
	# install.sh has put a release's program in place: nothing to clone or build.
	if [ "${HEXASHIP_BIN_INSTALLED:-}" != 1 ]; then
		hxm_build "$bin"
	fi
	case ":$shell_path:" in
	*":$bin:"*) ;;
	*) hxm_add_to_path "$bin" ;;
	esac
	if [ -n "${hxm_ports_added:=${HEXASHIP_PORTS_ADDED:-}}" ]; then
		echo "Warning: $hxm_ports_added (MacPorts) is not on your PATH. Run this line:"
		echo "  echo 'export PATH=\"$hxm_ports_added:\$PATH\"' >> ~/.zprofile && export PATH=\"$hxm_ports_added:\$PATH\""
	fi

	export PATH="$PATH:$HOME/.local/bin:$bin"
	if ! { hxm_have claude && claude --version >/dev/null 2>&1; } && ! { hxm_have codex && codex --version >/dev/null 2>&1; }; then
		answer=n
		if [ "$prompt" = 1 ]; then
			printf 'Install Claude Code, the coding tool that does the work? [Y/n] '
			read -r answer <"$tty" || answer=n
			echo
		fi
		case $answer in
		'' | [Yy] | [Yy]es)
			curl -fsSL https://claude.ai/install.sh | bash || hxm_die "Claude Code did not install. Run the installer again."
			;;
		*) echo "No coding tool yet. Before your first job install Claude Code (curl -fsSL https://claude.ai/install.sh | bash) or Codex." ;;
		esac
	fi

	local hxm_docs=https://github.com/$hxm_repo/blob/main/docs/
	[ -z "${hxm_src:-}" ] || hxm_docs=$hxm_src/docs/
	# A hexaship with `setup` walks through the rest itself.
	if [ "$prompt" = 1 ] && "$bin/hexaship" help 2>/dev/null | grep '^  setup ' >/dev/null; then
		exec "$bin/hexaship" setup <"$tty"
	fi
	cat <<NEXT

Next steps. Details: ${hxm_docs}macos.md and ${hxm_docs}quickstart.md
  1. Get the container image (about 3 GB):     hexaship doctor --install
  2. If you use claude, make and save a token:  claude setup-token
                                                hexaship init --claude-token-file -
  3. In your repo, choose the GitHub login:     hexaship init --github own   (or --github app)
  4. Start your first job:                      hexaship build "what you want"
After a restart of the Mac, start the machine first: podman machine start
NEXT
}

# Run when executed, not when sourced. Everything happens in functions, so a download cut short runs nothing.
if [ "${BASH_SOURCE[0]:-$0}" = "$0" ]; then
	hexaship_install_macos "$@" </dev/null
fi
