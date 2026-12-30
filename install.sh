#!/usr/bin/env bash
# Install:
#   curl -fsSL https://hexaship.dev/install.sh | bash
#   or: gh api -H 'Accept: application/vnd.github.raw' repos/hexaship/hexaship/contents/install.sh > ~/hexaship-install.sh && bash ~/hexaship-install.sh
#
# It asks for sudo once at most, for what only root can do: apt packages and a range of user ids for containers.
# Everything else stays in your home folder. Safe to run again, which is also how to update.
# If the program's folder is not on your PATH it adds one line to your shell's startup file (HEXASHIP_NO_MODIFY_PATH=1 stops that).
# It downloads the latest release and checks it against the release's SHA256SUMS (with gh when gh is signed in;
# with curl otherwise). Where there is no release it can download, or where you ask for a source build, it builds
# from a clone, which needs gh and Go. Even after a release install the later steps use gh (github_access).
# On a Mac it hands over to scripts/install-macos.sh, which has run on one M3 so far. Homebrew is needed only when podman,
# gh or git 2.41+ is missing (Go comes from go.dev); MacPorts (/opt/local/bin) or any other source is fine. An Intel Mac is not supported yet:
# HEXASHIP_ALLOW_INTEL=1 goes on anyway, for testing only.
#
# HEXASHIP_NO_PROMPT=1 (anything but empty or 0), or no terminal: it never asks and never uses sudo. It prints what you must
# run and exits 10.
# HEXASHIP_VERSION  the release to install, like 0.1.0 (default: the latest).
# HEXASHIP_REF  the branch or tag to build from source.  HEXASHIP_SRC  where the clone is kept. Either one means a source build.
# HEXASHIP_TTY, HEXASHIP_ETC, HEXASHIP_SYSTEM_GO and HEXASHIP_RELEASE_URL are for the tests.
#
# Everything happens in main, called on the last line, so a download cut short runs nothing.
set -euo pipefail

repo=hexaship/hexaship

have() { command -v "$1" >/dev/null 2>&1; }
runs() { have "$1" && "$1" --version >/dev/null 2>&1; }
# at_least 2.53.0 2.41 -> true
at_least() { [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n 1)" = "$2" ]; }
die() {
	printf '%s\n' "$@" >&2
	exit 1
}
# git with gh's sign-in over https. The person's and the system's git settings are left out, so a url.insteadOf or another
# credential helper cannot turn it into ssh or a password question.
ghgit() { GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -c credential.helper= -c 'credential.helper=!gh auth git-credential' "$@"; }
# yours "command" ... : no-prompt mode's way out, for what only the person can do.
yours() {
	echo "Run this yourself, then run the install line again:"
	printf '  %s\n' "$@"
	exit 10
}

# What needs root, all in one command so the password is asked once. With no prompting it is only added to main's todo.
root_steps() { # root_steps <prompt: 0|1>
	local etc=${HEXASHIP_ETC:-/etc} user uid free cmd='' migrate='' flags='' pkgs=()
	user=$(id -un)
	uid=$(id -u)

	have git || pkgs+=(git)
	have gh || pkgs+=(gh)
	have podman || pkgs+=(podman)
	have newuidmap || pkgs+=(uidmap)
	have passt || pkgs+=(passt)
	have curl || pkgs+=(curl)
	[ -e "$etc/ssl/certs/ca-certificates.crt" ] || pkgs+=(ca-certificates)

	# The first block no other user holds, so two users' containers never share ids.
	free=$({ cat "$etc/subuid" "$etc/subgid" 2>/dev/null || true; } | awk -F: '{e = $2 + $3} e > m {m = e} END {print (m > 100000 ? m : 100000)}')
	free=${free:-100000}
	has_range() { [ -r "$1" ] && awk -F: -v u="$user" -v i="$uid" '$1 == u || $1 == i {found = 1} END {exit !found}' "$1"; }
	has_range "$etc/subuid" || flags="$flags --add-subuids $free-$((free + 65535))"
	has_range "$etc/subgid" || flags="$flags --add-subgids $free-$((free + 65535))"

	if [ ${#pkgs[@]} = 0 ] && [ -z "$flags" ]; then return 0; fi

	if [ ${#pkgs[@]} != 0 ]; then
		if have apt-get; then
			cmd="apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y ${pkgs[*]}"
		elif [ "$1" = 0 ]; then
			todo+=("# install these with your package manager: ${pkgs[*]}")
		else
			die "Install these with your package manager, then run the line again: ${pkgs[*]}" "Ubuntu 26.04 is the reference."
		fi
	fi
	if [ -n "$flags" ]; then
		# The name goes into a command run as root.
		if [[ $user =~ ^[A-Za-z0-9_][A-Za-z0-9._@-]*$ ]]; then
			cmd="${cmd:+$cmd && }usermod$flags $user"
			migrate="podman system migrate"
		elif [ "$1" = 0 ]; then
			todo+=("# as root: usermod$flags <your user>   then, as yourself: podman system migrate")
		else
			die "Your user name has characters this script will not pass to root." "As root, run: usermod$flags <your user>" \
				"Then run: podman system migrate, and the install line again."
		fi
	fi

	if [ "$1" = 0 ]; then
		[ -z "$cmd" ] || todo+=("sudo sh -c '$cmd'${migrate:+ && $migrate}")
		return 0
	fi

	echo "Hexaship needs sudo once, to:"
	[ ${#pkgs[@]} = 0 ] || echo "  install these packages: ${pkgs[*]}"
	[ -z "$flags" ] || echo "  give $user the user ids $free-$((free + 65535)), so containers can run without root"
	have sudo || die "sudo is not installed. As root, run: $cmd"
	sudo sh -c "$cmd" || die "The step that needs sudo did not finish. Fix what it says above, then run the line again." \
		"If you may not use sudo, ask an admin to run this as root:" "  $cmd"
	if [ -n "$migrate" ]; then
		podman system migrate || die "podman system migrate failed. Fix what it says above, then run the line again."
	fi
}

# Asks GitHub who gh is signed in as: gh api user, and once more after 2 seconds (a blip, or gh renewing its token) before
# calling it failed. HEXASHIP_GH_RETRY_WAIT is for the tests. Any arguments go to gh api, so --jq .login works. Returns
# 0 signed in (the answer is printed), 1 truly not signed in (gh auth status says so too), 2 gh could not check: gh_err
# then holds gh's own error, a line or two.
gh_err=
gh_user() { # gh_user [gh api arguments]
	local errf try out auth wait=${HEXASHIP_GH_RETRY_WAIT:-2}
	errf=$(mktemp 2>/dev/null) || errf=/dev/null
	gh_err=
	for try in 1 2; do
		if out=$(gh api --hostname github.com user "$@" 2>"$errf"); then
			[ "$errf" = /dev/null ] || rm -f "$errf"
			printf '%s\n' "$out"
			return 0
		fi
		[ "$try" = 2 ] || [ "$wait" = 0 ] || sleep "$wait"
	done
	gh_err=$(sed -e 's/^[[:space:]]*//' -e '/^$/d' "$errf" 2>/dev/null | head -n 2)
	[ "$errf" = /dev/null ] || rm -f "$errf"
	[ -n "$gh_err" ] || gh_err="gh api user failed"
	# A bad or expired token is the API saying so. Only the no-account texts of gh auth status count, as they need no network:
	# with the API unreachable, gh auth status also says the token is invalid.
	if grep -qiE 'HTTP 401|Bad credentials' <<<"$gh_err"; then
		return 1
	fi
	if ! auth=$(gh auth status --hostname github.com 2>&1) && grep -qiE 'not logged in|no accounts|no github hosts' <<<"$auth"; then
		return 1
	fi
	return 2
}

# Stops unless the signed-in GitHub user can read the repo.
repo_access() {
	local why who
	if ! why=$(gh repo view "github.com/$repo" --json name 2>&1 >/dev/null); then
		who=$(gh_user --jq .login) || who=
		[ -n "$who" ] || die "Could not reach GitHub to check your access to $repo. gh said: $why"
		die "GitHub user $who is signed in, but $repo could not be reached: run the line again" "(gh said: $why)"
	fi
}

github_access() { # github_access <prompt: 0|1> <tty> [released: then the repo's source is not needed]
	local rc=0
	gh_user >/dev/null || rc=$?
	if [ "$rc" = 2 ]; then
		die "gh could not check your GitHub sign-in. gh said:" "  ${gh_err//$'\n'/$'\n'  }" "Run the line again."
	elif [ "$rc" = 1 ]; then
		echo "Sign in to GitHub. It shows a code to type in your browser."
		gh auth login --hostname github.com --git-protocol https --web <"$2" || die "GitHub sign-in did not finish. Run the line again."
		gh auth setup-git || die "gh auth setup-git failed. Run it yourself, then run the line again."
	elif ! git config --get-urlmatch credential.helper https://github.com >/dev/null 2>&1; then
		gh auth setup-git || die "gh auth setup-git failed. Run it yourself, then run the line again."
	fi
	[ -n "${3:-}" ] || repo_access
	if [ -n "${GH_TOKEN:-}${GITHUB_TOKEN:-}" ] && ! (unset GH_TOKEN GITHUB_TOKEN && gh_user >/dev/null); then
		echo "Your GitHub sign-in is the token in your environment, which your own login (--github own) does not use."
		echo "For your own login: env -u GH_TOKEN -u GITHUB_TOKEN gh auth login"
	fi
}

# Puts Go $2 in $1/go, from the official tarball, checked against the sum go.dev publishes. No sudo.
fetch_go() { # fetch_go <folder> <version>
	local arch name sum
	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "Install Go $2 or newer yourself (https://go.dev/dl), then run the line again." ;;
	esac
	name=go$2
	if [[ $2 =~ ^[0-9]+\.[0-9]+$ ]]; then name=$name.0; fi # go.mod may say 1.27, the file is go1.27.0
	name=$name.linux-$arch.tar.gz
	# shellcheck disable=SC2020 # both braces become newlines
	sum=$(curl -fsSL 'https://go.dev/dl/?mode=json&include=all' | tr -d ' \t\r\n' | tr '{}' '\n\n' |
		grep -F "\"filename\":\"$name\"" | sed -n 's/.*"sha256":"\([0-9a-f]\{64\}\)".*/\1/p' | head -n 1) || sum=
	[ -n "$sum" ] || die "Could not get the checksum of $name from go.dev. Check your connection and run the line again."

	echo "Downloading Go $2 into $1/go (used only to build Hexaship)"
	mkdir -p "$1"
	go_tmp=$(mktemp -d "$1/go-download.XXXXXX") # not local: the trap reads it
	trap 'rm -rf "$go_tmp"' EXIT
	curl -fL --progress-bar -o "$go_tmp/$name" "https://go.dev/dl/$name" || die "Could not download $name. Run the line again."
	echo "$sum  $go_tmp/$name" | sha256sum -c --status ||
		die "The checksum of $name does not match go.dev's. Nothing was installed from it."
	tar -C "$go_tmp" -xzf "$go_tmp/$name"
	rm -rf "$1/go"
	mv "$go_tmp/go" "$1/go"
	rm -rf "$go_tmp"
	trap - EXIT
}

# Whether what `hexaship version` said in $1 is older than in $2: 0 it is, 2 it may be, 1 it is not or cannot be told. Two
# different release numbers decide it; otherwise, as with a build from main ("dev"), the commits' days.
older_than() { # older_than <new> <old>
	awk -v new="$1" -v old="$2" '
		function day(s) { return match(s, / of [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]/) ? substr(s, RSTART + 4, 10) : "" }
		function commit(s) { return match(s, /commit [0-9a-f]+/) ? substr(s, RSTART + 7, RLENGTH - 7) : "" }
		BEGIN {
			split(new, n, " "); split(old, o, " "); sub(/,$/, "", n[2]); sub(/,$/, "", o[2])
			num = "^v?[0-9]+[.][0-9]+[.][0-9]+"
			if (n[2] ~ num && o[2] ~ num) {
				sub(/^v/, "", n[2]); sub(/^v/, "", o[2]); split(n[2], x, "."); split(o[2], y, ".")
				for (i = 1; i <= 3; i++) { if (x[i] + 0 < y[i] + 0) exit 0; if (x[i] + 0 > y[i] + 0) exit 1 }
			}
			a = day(new); b = day(old)
			if (a == "" || b == "") exit 1
			if (a != b) exit (a < b ? 0 : 1)
			exit (o[2] == "dev" && commit(new) != commit(old) ? 2 : 1)
		}'
}

# Long-running hexaship processes keep the old program until restarted: say which. With ps, as not every computer has
# pgrep; where there is no ps (a slim image) nothing is said.
running_old() {
	local left
	left=$(ps -A -o uid= -o args= 2>/dev/null | awk -v me="$(id -u)" '
		$1 == me && $2 ~ /(^|\/)hexaship$/ && $3 ~ /^(run-job|watch|dashboard|mcp)$/ && !seen[$3]++ {s = s ", hexaship " $3}
		END {print substr(s, 3)}') || return 0
	[ -z "$left" ] || echo "Warning: still running the old program: $left. Restart them to use the new one."
}

# Downloads the release program for this computer, checks it against the release's SHA256SUMS and puts it in <bin>. No sudo and no
# Go. With gh installed and signed in the download goes through `gh release download`; otherwise (and for HEXASHIP_RELEASE_URL) it
# is plain curl. Sets released to its version. Returns 1 when there is no release to download, so the caller builds from source; a
# download that fails or does not match stops here. The sums come from the same place as the program: they show the download is
# whole and is that release's, not who made it (there is no signature or attestation yet).
install_release() { # install_release <bin> <linux|darwin> <amd64|arm64> [later: with curl and nothing found, return quietly; gh may come]
	local base=${HEXASHIP_RELEASE_URL:-https://github.com/$repo/releases} want=${HEXASHIP_VERSION:-} from http rc=0 via=curl
	local end=_$2_$3.tar.gz name sum got ver err tag='' old='' older
	local proto=(--proto '=https' --proto-redir '=https')
	want=${want#v}
	released=
	release_via=
	# A file:// address (the tests) is the one thing curl may fetch that is not https, and only when it was asked for by name.
	[ -z "${HEXASHIP_RELEASE_URL:-}" ] || proto=()
	if [ -z "${HEXASHIP_RELEASE_URL:-}" ] && have gh && gh auth status --hostname github.com >/dev/null 2>&1; then
		via=gh
	elif ! have curl; then
		[ -z "$want" ] || [ -n "${4:-}" ] || die "curl is needed to download a release. Install it, then run the line again."
		return 1
	fi
	if ! have mktemp; then
		[ -z "$want" ] || [ -n "${4:-}" ] || die "mktemp is needed to download a release, and this computer has none."
		return 1
	fi
	[ -z "$want" ] || tag=v$want
	release_via=$via
	from=$base/latest/download
	[ -z "$want" ] || from=$base/download/v$want

	release_tmp=$(mktemp -d) || die "Could not make a temporary folder to download the release into. Nothing was installed." # not local: the trap reads it
	trap 'rm -rf "${release_tmp:?}"' EXIT
	if [ "$via" = gh ] && [ -n "$tag" ]; then
		# gh finds a draft by its tag for anyone who can see it; a draft is not out until a person publishes it.
		err=$(gh release view "$tag" --repo "github.com/$repo" --json isDraft --jq .isDraft 2>&1) || rc=$?
		if [ "$rc" != 0 ]; then
			case $err in *"release not found"*) err=none ;; *)
				die "Could not look up release $want with gh: $err" "Run the line again, or build from source: HEXASHIP_REF=v$want" ;;
			esac
		fi
		[ "$err" != true ] || die "Release $want is a draft, not published yet. Nothing was installed."
		rc=0
	fi
	if [ "$via" = gh ]; then
		# "release not found" is the one answer that means there is nothing to download; anything else stops.
		err=$(gh release download ${tag:+"$tag"} --repo "github.com/$repo" --pattern SHA256SUMS --dir "$release_tmp" --clobber 2>&1 >/dev/null) || rc=$?
		if [ "$rc" != 0 ]; then
			case $err in *"release not found"*) http=404 ;; *)
				die "Could not download the release's SHA256SUMS with gh: $err" "Run the line again, or build from source: HEXASHIP_REF=main" ;;
			esac
		else
			http=200
			rc=0
		fi
	else
		http=$(curl "${proto[@]+"${proto[@]}"}" -sSL -o "$release_tmp/SHA256SUMS" -w '%{http_code}' "$from/SHA256SUMS" 2>/dev/null) || rc=$?
	fi
	# 404, or 37 for a file:// address in the tests: nothing is there.
	if [ "$http" = 404 ] || [ "$rc" = 37 ]; then
		rm -rf "${release_tmp:?}"
		trap - EXIT
		[ -z "${4:-}" ] || [ "$via" != curl ] || [ -n "${HEXASHIP_RELEASE_URL:-}" ] || return 1 # asked again after the sign-in
		[ -z "$want" ] || die "Release $want could not be downloaded" \
			"(check the version and your network). To build it from source instead: HEXASHIP_REF=v$want"
		echo "No release to download: building from source."
		return 1
	fi
	case $rc/$http in
	0/200 | 0/000) ;;
	*) die "Could not download the release's SHA256SUMS from $from (HTTP $http, curl exit $rc). Run the line again," \
		"or build from source: HEXASHIP_REF=main" ;;
	esac
	[ -s "$release_tmp/SHA256SUMS" ] || die "The release has no SHA256SUMS. Nothing was installed."

	name=$(awk -v end="$end" 'index($2, "hexaship_") == 1 && substr($2, length($2) - length(end) + 1) == end {print $2; exit}' "$release_tmp/SHA256SUMS")
	sum=$(awk -v n="$name" '$2 == n {print $1; exit}' "$release_tmp/SHA256SUMS")
	ver=${name#hexaship_}
	ver=${ver%"$end"}
	case $ver in '' | *[!0-9A-Za-z.-]*) die "The release has no program for $2 $3. Build from source instead: HEXASHIP_REF=main" ;; esac
	[ -z "$want" ] || [ "$ver" = "$want" ] || die "Asked for release $want, and its SHA256SUMS lists $ver. Nothing was installed."

	echo "Downloading hexaship $ver"
	if [ "$via" = gh ]; then
		gh release download "v$ver" --repo "github.com/$repo" --pattern "$name" --dir "$release_tmp" --clobber >/dev/null ||
			die "Could not download $name. Run the line again."
	else
		curl "${proto[@]+"${proto[@]}"}" -fsSL -o "$release_tmp/$name" "$base/download/v$ver/$name" || die "Could not download $name. Run the line again."
	fi
	if [ "$2" = darwin ]; then
		got=$(shasum -a 256 "$release_tmp/$name" | awk '{print $1}')
	else
		got=$(sha256sum "$release_tmp/$name" | awk '{print $1}')
	fi
	[ -n "$got" ] && [ "$got" = "$sum" ] || die "The checksum of $name does not match the release's SHA256SUMS. Nothing was installed."
	tar -C "$release_tmp" -xzf "$release_tmp/$name" hexaship || die "Could not unpack $name. Nothing was installed."
	# This runs under "|| true" or "if", where set -e is off: every step stops on its own, so a failed copy never says Installed.
	mkdir -p "$1" || die "Could not make $1. Nothing was installed."
	if ! { cp "$release_tmp/hexaship" "$1/.hexaship.new" && chmod 755 "$1/.hexaship.new"; }; then
		rm -f "$1/.hexaship.new"
		die "Could not put hexaship in $1. Nothing was installed."
	fi
	[ ! -x "$1/hexaship" ] || old=$("$1/hexaship" version 2>/dev/null) || old=
	# Run it before it takes the old one's place. From the bin folder: the temporary folder may not allow running.
	if ! got=$("$1/.hexaship.new" version); then
		rm -f "$1/.hexaship.new"
		die "The downloaded hexaship does not run on this computer. Nothing was installed." \
			"Run the line again, or build from source: HEXASHIP_REF=main"
	fi
	if ! mv -f "$1/.hexaship.new" "$1/hexaship"; then # in one step, so a running hexaship is never half written
		rm -f "$1/.hexaship.new"
		die "Could not put hexaship in $1. Nothing was installed."
	fi
	rm -rf "${release_tmp:?}"
	trap - EXIT
	released=$ver
	echo "Installed $1/hexaship ($got)"
	if [ -n "$old" ]; then
		older=0
		older_than "$got" "$old" || older=$?
		if [ "$older" != 1 ]; then
			if [ "$older" = 0 ]; then echo "Note: this is OLDER than the hexaship you had."; else
				echo "Note: this may be OLDER than the hexaship you had: both are from the same day."; fi
			echo "  before: $old"
			echo "  now:    $got"
			echo "For the newest from main: curl -fsSL https://hexaship.dev/install.sh | HEXASHIP_REF=main bash"
		fi
	fi
	running_old
}

# An Intel Mac is not supported yet: it stops unless HEXASHIP_ALLOW_INTEL=1 (for testing only), which is passed on to the Mac installer.
intel_mac() {
	if [ "${HEXASHIP_ALLOW_INTEL:-}" != 1 ]; then
		die "Hexaship on an Intel Mac is not supported yet (it is built and tested for Apple silicon)." \
			"To try it anyway, for testing only:" "  curl -fsSL https://hexaship.dev/install.sh | HEXASHIP_ALLOW_INTEL=1 bash"
	fi
	echo "Intel Mac: not supported, testing only."
	export HEXASHIP_ALLOW_INTEL=1 HEXASHIP_INTEL_NOTED=1
}

# macOS tools may come from anywhere. MacPorts' folder goes first on the PATH when it holds one of them, ahead of Apple's git stub.
mac_ports() {
	local d=${HEXASHIP_MACPORTS:-/opt/local/bin} t
	[ -d "$d" ] || return 0
	case ":$PATH:" in *":$d:"*) return 0 ;; esac
	for t in podman gh git; do
		if [ -x "$d/$t" ]; then
			PATH="$d:$PATH"
			export PATH
			export HEXASHIP_PORTS_ADDED=$d # the Mac installer tells the person to add it
			return 0
		fi
	done
}
# mac_at_least 2.53.0 2.41 -> true. macOS's sort has no version order to rely on.
mac_at_least() {
	awk -v a="$1" -v b="$2" 'BEGIN { split(a, x, "."); split(b, y, ".")
		for (i = 1; i <= 3; i++) { if (x[i] + 0 > y[i] + 0) exit 0; if (x[i] + 0 < y[i] + 0) exit 1 }
		exit 0 }'
}
# git 2.41 or newer, asked in a way that never opens Apple's Command Line Tools dialog: with no tools, /usr/bin/git is a stub.
mac_git_ok() {
	have git || return 1
	if [ "$(command -v git)" = /usr/bin/git ] && ! xcode-select -p >/dev/null 2>&1; then return 1; fi
	mac_at_least "$(git --version 2>/dev/null | awk '{print $3}')" 2.41
}
# What Hexaship needs on a Mac that is not there yet, in words: "podman gh".
mac_missing() {
	local m=''
	have podman || m="$m podman"
	have gh || m="$m gh"
	mac_git_ok || m="$m git"
	echo "${m# }"
}

# Whether <clone>'s HEAD is Hexaship's code. Any owner: the history replacement also moves the repo to a new owner, so the old
# clone names the old one.
is_hexaship() { # is_hexaship <clone>
	case "$(git -C "$1" cat-file blob HEAD:go.mod 2>/dev/null | head -n 1)" in "module github.com/"*/hexaship) ;; *) return 1 ;; esac
}
# HEXASHIP_SRC may name any folder, so a clone that is already there is looked at before anything fetches into it or checks
# out in it: only a Hexaship clone is touched.
not_ours() { # not_ours <folder> : stops, as the folder is not a copy of Hexaship
	local left="$1 is not a copy of Hexaship, so it was left as it is."
	[ -n "${HEXASHIP_SRC:-}" ] || die "$left" "Delete that folder and run the line again."
	die "$left" "Set HEXASHIP_SRC to a new or empty folder, or unset it to use the default, and run the line again."
}
check_clone() { # check_clone <clone>
	is_hexaship "$1" || not_ours "$1"
}

# Brings the clone's branch up to what was just fetched. No commit in common means the project's history was replaced: the
# clone is then reset to it. Only a Hexaship clone with no changes of its own, as HEXASHIP_SRC may name any folder.
update_branch() { # update_branch <clone> <branch>
	local src=$1 to=refs/remotes/origin/$2 rc=0 was changes
	local stuck="Could not update $src. Delete that folder and run the line again."
	git -C "$src" merge-base HEAD "$to" >/dev/null 2>&1 || rc=$?
	# 1 is "no merge base"; a shallow clone can say so only because its history is cut short.
	if [ "$rc" != 1 ] || [ "$(git -C "$src" rev-parse --is-shallow-repository)" != false ]; then
		ghgit -C "$src" merge --quiet --ff-only "$to" || die "$stuck"
		return 0
	fi
	is_hexaship "$src" || die "$stuck"
	changes=$(git -C "$src" status --porcelain --untracked-files=normal) || die "$stuck"
	# @{1} is where origin was before the history changed: a commit that is not in it is the person's own.
	if [ -n "$changes" ] || ! git -C "$src" merge-base --is-ancestor HEAD "$to@{1}" >/dev/null 2>&1; then
		die "The project's history was replaced, and $src has changes of your own, so it was not reset." \
			"Move them out, delete that folder and run the line again."
	fi
	was=$(git -C "$src" rev-parse HEAD)
	ghgit -C "$src" reset --quiet --hard "$to" || die "$stuck"
	echo "The project's history was replaced, so the copy in $src was reset to the new one (it was at $was); recover with: git -C $src reset --hard $was"
}

# <bin> is not on the PATH: one line in the shell's startup file puts it there for new terminals, added once. Ubuntu's
# ~/.profile adds ~/.local/bin only if it was there at login, so a new terminal alone would not find it. The same function is
# in install.sh, scripts/install.sh and scripts/install-macos.sh, as each runs without the others; a test keeps them alike.
add_to_path() { # add_to_path <bin>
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

# Builds from a clone of the repo into <bin>, with a Go from go.dev when the computer's own is missing or too old.
build_source() { # build_source <bin> <clone> <folder for Go> <branch or tag>
	local bin=$1 src=$2 own=$3 ref=$4
	local url=https://github.com/$repo.git branch
	if [ ! -e "$src/.git" ]; then
		[ ! -d "$src" ] || [ -z "$(ls -A "$src")" ] || not_ours "$src"
		echo "Cloning $repo into $src"
		mkdir -p "$(dirname "$src")"
		ghgit clone --quiet "$url" "$src" || die "Could not clone $repo into $src."
	else
		check_clone "$src"
	fi
	# The address is named, not "origin": a clone made earlier may have an ssh one.
	ghgit -C "$src" fetch --quiet --tags --force "$url" '+refs/heads/*:refs/remotes/origin/*' || die "Could not fetch $repo into $src."
	git -C "$src" checkout --quiet "$ref" -- || die "Could not check out $ref in $src."
	if branch=$(git -C "$src" symbolic-ref --quiet --short HEAD); then
		update_branch "$src" "$branch"
	fi

	# The Go version comes from the clone's go.mod, which is why Go is looked at only now.
	local want go='' candidate got
	want=$(awk '$1 == "go" {print $2; exit}' "$src/go.mod")
	for candidate in "$(command -v go || true)" "${HEXASHIP_SYSTEM_GO:-/usr/local/go/bin/go}" "$own/go/bin/go"; do
		[ -n "$candidate" ] && [ -x "$candidate" ] || continue
		# Asked outside the repo and without toolchain downloads, so this is the Go that is really there.
		got=$(cd / && GOTOOLCHAIN=local "$candidate" env GOVERSION 2>/dev/null) || continue
		if at_least "${got#go}" "$want"; then
			go=$candidate
			break
		fi
	done
	if [ -z "$go" ]; then
		fetch_go "$own" "$want"
		go=$own/go/bin/go
	fi

	PATH="$(dirname "$go"):$PATH" HEXASHIP_FROM_BOOTSTRAP=1 bash "$src/scripts/install.sh" ||
		die "The build did not finish. Fix what it says above, then run the line again."
}

main() {
	# Piped into bash, stdin is this script, so questions are asked on the terminal.
	local tty=${HEXASHIP_TTY:-/dev/tty} prompt=1
	case ${HEXASHIP_NO_PROMPT:-} in '' | 0) ;; *) prompt=0 ;; esac
	if ! (: <"$tty") 2>/dev/null; then prompt=0; fi
	local ref=${HEXASHIP_REF:-main} released='' source_asked=${HEXASHIP_REF:-}${HEXASHIP_SRC:-}
	local bin=${PREFIX:-$HOME/.local}/bin
	if [ -n "${HEXASHIP_VERSION:-}" ]; then
		[ -z "$source_asked" ] || die "HEXASHIP_VERSION picks a release, HEXASHIP_REF and HEXASHIP_SRC a source build: set only one kind."
		case ${HEXASHIP_VERSION#v} in '' | *[!0-9A-Za-z.-]*) die "HEXASHIP_VERSION must be a version like 0.1.0." ;; esac
	fi
	case $ref in -* | *[!A-Za-z0-9._/-]*)
		die "HEXASHIP_REF must be a branch or a tag: letters, digits, and . _ / - only, not starting with -." ;;
	esac

	# macOS's bash is 3.2, and it reads this whole file before running any of it.
	case $(uname -s) in Darwin)
		local mac
		# Before gh is called. A bash under Rosetta says x86_64 on Apple silicon, so the chip's own flag is the truth and uname
		# is the fallback.
		case $(sysctl -n hw.optional.arm64 2>/dev/null || true) in
		1) ;;
		*) case $(uname -m) in
			arm64) ;;
			*) intel_mac ;;
			esac ;;
		esac
		mac_ports
		# The release program first: it needs no gh. An Intel Mac has none.
		if [ -z "$source_asked" ] && [ "$(id -u)" != 0 ] &&
			{ [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ] || [ "$(uname -m)" = arm64 ]; }; then
			if install_release "$bin" darwin arm64; then
				export HEXASHIP_BIN_INSTALLED=1 # the Mac installer does not build
				ref=v$released                  # and is the one of that release
			fi
		elif [ -n "${HEXASHIP_VERSION:-}" ]; then
			die "HEXASHIP_VERSION installs a release program, and there is none for this Mac: it is for Apple silicon, as your normal user." \
				"To build that version from source instead: HEXASHIP_REF=v${HEXASHIP_VERSION#v}"
		fi
		# The Mac installer is fetched with gh, so gh has to be there and signed in first. Homebrew is
		# only for what is missing.
		if ! { have gh && gh auth status --hostname github.com >/dev/null 2>&1; }; then
			local missing
			missing=$(mac_missing)
			if have gh; then
				[ "$prompt" = 1 ] || yours "gh auth login"
				die "gh is not signed in. Run: gh auth login" "Then run this line again."
			fi
			if [ "$prompt" = 0 ]; then
				yours "# missing: $missing" "# install Homebrew first: https://brew.sh" "brew install $missing" "gh auth login"
			fi
			die "Missing on this Mac: $missing." "Install Homebrew (https://brew.sh), then run: brew install $missing && gh auth login" \
				"Then run this line again."
		fi
		repo_access
		# The Mac installer of an older ref does not look at a clone before it fetches into it, so it is looked at here.
		if [ -n "${HEXASHIP_SRC:-}" ] && [ -e "$HEXASHIP_SRC/.git" ]; then
			# Any real git can say what the folder is; Apple's git stub only opens a dialog. The version the build needs is
			# the Mac installer's to check, and it can install it.
			if ! have git || { [ "$(command -v git)" = /usr/bin/git ] && ! xcode-select -p >/dev/null 2>&1; }; then
				die "git is needed to look at $HEXASHIP_SRC." "Run: brew install git" "Then run this line again."
			fi
			check_clone "$HEXASHIP_SRC"
		fi
		mac=$(gh api --hostname github.com -H 'Accept: application/vnd.github.raw' "repos/$repo/contents/scripts/install-macos.sh?ref=$ref") ||
			die "Could not get the Mac installer ($ref) from $repo. Fix what gh says above, then run this line again."
		exec bash -c "$mac" install-macos ;;
	esac
	[ "$(uname -s)" = Linux ] || die "Hexaship needs Linux. Ubuntu 26.04 is the reference."
	[ "$(id -u)" != 0 ] || die "Run this as your normal user, not with sudo. It asks for sudo itself, and only if it needs it."

	local own=$HOME/.local/share/hexaship src
	src=${HEXASHIP_SRC:-$own/src}
	[[ $src != -* ]] || die "HEXASHIP_SRC must be a folder."

	local rc arch='' todo=() # what only the person can do, gathered so it is all said at once
	if [ "$prompt" = 0 ]; then
		# There may still be a terminal, so git, ssh and gh are told not to ask either.
		export GIT_TERMINAL_PROMPT=0 GH_PROMPT_DISABLED=1 GIT_SSH_COMMAND="ssh -oBatchMode=yes"
	fi
	# The release program first: with it, `hexaship version` works before anything needs sudo or gh.
	if [ -z "$source_asked" ]; then
		case $(uname -m) in
		x86_64 | amd64) arch=amd64 ;;
		aarch64 | arm64) arch=arm64 ;;
		*) [ -z "${HEXASHIP_VERSION:-}" ] ||
			die "HEXASHIP_VERSION installs a release program, and there is none for $(uname -m) (amd64 and arm64 only)." \
				"To build that version from source instead: HEXASHIP_REF=v${HEXASHIP_VERSION#v}" ;;
		esac
		# "later": on a first run gh is not here or signed in yet, so curl is tried first and gh after the sign-in.
		[ -z "$arch" ] || install_release "$bin" linux "$arch" later || true
	fi
	root_steps "$prompt"
	if [ "$prompt" = 0 ]; then
		rc=1 # gh itself is not here yet, so nobody is signed in
		if have gh; then
			rc=0
			gh_user >/dev/null || rc=$?
		fi
		[ "$rc" != 2 ] || die "gh could not check your GitHub sign-in. gh said:" "  ${gh_err//$'\n'/$'\n'  }" "Run the line again."
		[ "$rc" = 0 ] || todo+=("gh auth login" "gh auth setup-git")
		[ ${#todo[@]} = 0 ] || yours "${todo[@]}"
	fi
	github_access "$prompt" "$tty" "$released"
	# gh is now installed and signed in: a release that curl could not download can be tried with gh.
	if [ -z "$released" ] && [ -n "$arch" ] && [ "$release_via" != gh ] && [ -z "${HEXASHIP_RELEASE_URL:-}" ] && gh auth status --hostname github.com >/dev/null 2>&1; then
		install_release "$bin" linux "$arch" || true
	fi
	[ -n "$released" ] || build_source "$bin" "$src" "$own" "$ref"

	local found
	found=$(command -v hexaship || true)
	if [ -n "$found" ] && ! [ "$found" -ef "$bin/hexaship" ]; then
		echo "Warning: typing hexaship runs $found. The one just built is $bin/hexaship."
	fi

	local shell_path=$PATH
	if [ -n "$released" ]; then # a source build's own script does this
		case ":$PATH:" in
		*":$bin:"*) ;;
		*) add_to_path "$bin" ;;
		esac
	fi
	export PATH="$PATH:$HOME/.local/bin:$bin"
	if ! runs claude && ! runs codex; then
		local answer=n
		if [ "$prompt" = 1 ]; then
			printf 'Install Claude Code, the coding tool that does the work? [Y/n] '
			read -r answer <"$tty" || answer=n
			echo
		fi
		case $answer in
		'' | [Yy] | [Yy]es)
			curl -fsSL https://claude.ai/install.sh | bash || die "Claude Code did not install. Run the line again."
			;;
		*) echo "No coding tool yet. Before your first job install Claude Code (curl -fsSL https://claude.ai/install.sh | bash) or Codex." ;;
		esac
	fi

	if [ "$prompt" = 0 ]; then
		local version
		version=$("$bin/hexaship" version)
		echo "Installed: $bin/hexaship (${version#hexaship })"
		echo "Next: hexaship setup"
		return 0
	fi
	# setup tells the person how to find hexaship when their shell will not.
	case ":$shell_path:" in
	*":$bin:"*) ;;
	*) export HEXASHIP_PATH_ADD=$bin ;;
	esac
	exec "$bin/hexaship" setup <"$tty"
}

# Nothing main runs may read the rest of a piped script.
main "$@" </dev/null
