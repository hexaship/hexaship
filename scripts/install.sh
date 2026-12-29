#!/usr/bin/env bash
# Builds hexaship from this clone into ~/.local/bin (or $PREFIX/bin). See docs/quickstart.md.
#
# If that folder is not on your PATH it adds one line to your shell's startup file; HEXASHIP_NO_MODIFY_PATH=1 stops that.
# It installs no system packages and never uses sudo: for anything missing it prints the command and stops.
# Safe to run again.
set -euo pipefail

src=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
bin=${PREFIX:-$HOME/.local}/bin
missing=0

ok() { printf 'ok       %s\n' "$1"; }
need() { # need "what is wrong" "command" ...
	printf 'missing  %s\n' "$1"
	shift
	printf '           %s\n' "$@"
	missing=1
}
have() { command -v "$1" >/dev/null 2>&1; }
# at_least 2.53.0 2.41 -> true
at_least() { [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n 1)" = "$2" ]; }

# gh api user, and once more after 2 seconds if it fails (a network blip, or gh renewing its token), so one bad moment is not
# reported as "not signed in". HEXASHIP_GH_RETRY_WAIT is for the tests. Returns 0 signed in, 1 truly not signed in (gh auth
# status says so too), 2 gh could not check: gh_err then holds gh's own error, a line or two.
gh_err=
gh_signed_in() {
	local errf try auth wait=${HEXASHIP_GH_RETRY_WAIT:-2}
	errf=$(mktemp 2>/dev/null) || errf=/dev/null
	gh_err=
	for try in 1 2; do
		if gh api --hostname github.com user >/dev/null 2>"$errf"; then
			[ "$errf" = /dev/null ] || rm -f "$errf"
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

# Long-running hexaship processes keep the old program until restarted: say which. With ps, as not every computer has
# pgrep; where there is no ps (a slim image) nothing is said.
running_old() {
	local left
	left=$(ps -A -o uid= -o args= 2>/dev/null | awk -v me="$(id -u)" '
		$1 == me && $2 ~ /(^|\/)hexaship$/ && $3 ~ /^(run-job|watch|dashboard|mcp)$/ && !seen[$3]++ {s = s ", hexaship " $3}
		END {print substr(s, 3)}') || return 0
	[ -z "$left" ] || echo "Warning: still running the old program: $left. Restart them to use the new one."
}

# The build prints nothing for minutes: say every so often that it is still going. It ends by itself if this script does.
still_building() {
	local n=0 every=30
	[ ! -t 1 ] || every=15
	while kill -0 $$ 2>/dev/null; do
		sleep 1 2>/dev/null || return 0
		n=$((n + 1))
		[ $((n % every)) != 0 ] || echo "  still building (${n}s)"
	done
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

if [ "$(uname -s)" != Linux ]; then
	echo "Hexaship needs Linux. Ubuntu 26.04 is the reference." >&2
	exit 1
fi
if [ "$(id -u)" = 0 ]; then
	echo "Run this as your normal user, not with sudo. Hexaship needs rootless podman." >&2
	exit 1
fi

have curl || need "curl (used by the install commands below)" "sudo apt update && sudo apt install -y curl"

if ! have git; then
	need "git 2.41 or newer" "sudo apt update && sudo apt install -y git"
else
	v=$(git --version | awk '{print $3}')
	if at_least "$v" 2.41; then ok "git $v"; else
		need "git 2.41 or newer (found $v)" "sudo apt update && sudo apt install -y git" "Ubuntu 26.04 ships a new enough git."
	fi
fi

gh_rc=0
if have gh; then gh_signed_in || gh_rc=$?; fi # one call as the login in use, as doctor asks
if ! have gh; then
	need "gh, the GitHub command line" "sudo apt update && sudo apt install -y gh" "Newer versions: https://github.com/cli/cli/blob/trunk/docs/install_linux.md"
elif [ "$gh_rc" = 1 ]; then
	need "gh is not signed in" "gh auth login" "gh auth setup-git"
elif [ "$gh_rc" = 2 ]; then
	need "gh could not check your GitHub sign-in" "${gh_err//$'\n'/$'\n'           }" "Run this again; if it keeps failing, check your network."
elif have git && ! git config --get-urlmatch credential.helper https://github.com >/dev/null 2>&1; then
	need "git cannot use your GitHub sign-in" "gh auth setup-git"
else
	ok "gh, signed in"
	# The one-line installer has said this already.
	if [ "${HEXASHIP_FROM_BOOTSTRAP:-}" != 1 ] && [ -n "${GH_TOKEN:-}${GITHUB_TOKEN:-}" ] &&
		! (unset GH_TOKEN GITHUB_TOKEN && gh_signed_in); then
		echo "         That is the token in your environment, which your own login (--github own) does not use."
		echo "         For your own login: env -u GH_TOKEN -u GITHUB_TOKEN gh auth login"
	fi
fi

if ! have podman || ! have newuidmap; then
	need "podman (rootless)" "sudo apt update && sudo apt install -y podman uidmap passt"
elif [ "$(podman info --format '{{.Host.Security.Rootless}}' 2>/dev/null || true)" != true ]; then
	# The first block no other user holds, so two users' containers never share ids.
	free=$({ cat /etc/subuid /etc/subgid 2>/dev/null || true; } | awk -F: '{e = $2 + $3} e > m {m = e} END {print (m > 100000 ? m : 100000)}')
	free=${free:-100000}
	need "podman does not work for your user" "podman info    # read the error it prints" \
		"If it names subuid or subgid: sudo usermod --add-subuids $free-$((free + 65535)) --add-subgids $free-$((free + 65535)) $(id -un) && podman system migrate"
else
	ok "podman, rootless"
fi

want=$(awk '$1 == "go" {print $2; exit}' "$src/go.mod")
go=$(command -v go || true)
if [ -z "$go" ] && [ -x /usr/local/go/bin/go ]; then go=/usr/local/go/bin/go; fi
got=
# Asked outside the repo and without toolchain downloads, so this is the Go that is really installed.
if [ -n "$go" ]; then got=$(cd / && GOTOOLCHAIN=local "$go" env GOVERSION 2>/dev/null | sed 's/^go//') || got=; fi
if [ -n "$got" ] && at_least "$got" "$want"; then
	ok "go $got"
else
	case $(uname -m) in aarch64 | arm64) arch=arm64 ;; *) arch=amd64 ;; esac
	tarball=go$want
	if [[ $want =~ ^[0-9]+\.[0-9]+$ ]]; then tarball=$tarball.0; fi # go.mod may say 1.28, the file is go1.28.0
	tarball=$tarball.linux-$arch.tar.gz
	# shellcheck disable=SC2016 # $PATH is printed for the person to run, not expanded here
	need "Go $want or newer (found ${got:-none})" \
		"curl -fLO https://go.dev/dl/$tarball" \
		"sha256sum $tarball    # compare with the sum listed for it on https://go.dev/dl/" \
		"sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf $tarball" \
		'grep -q /usr/local/go/bin ~/.profile || echo '\''export PATH=/usr/local/go/bin:$PATH'\'' >> ~/.profile; export PATH=/usr/local/go/bin:$PATH'
fi

tools=
for t in claude codex; do
	if have "$t" && "$t" --version >/dev/null 2>&1; then tools="$tools $t"; fi
done
if [ -n "$tools" ]; then
	ok "coding tools:$tools"
elif [ "${HEXASHIP_FROM_BOOTSTRAP:-}" = 1 ]; then # the one-line installer offers one after the build
	:
elif [ -x "$HOME/.local/bin/claude" ] && "$HOME/.local/bin/claude" --version >/dev/null 2>&1; then
	# shellcheck disable=SC2016 # printed for the person to run
	need "Claude Code is installed, but not on your PATH" 'export PATH="$HOME/.local/bin:$PATH"'
else
	# shellcheck disable=SC2016
	need "a coding tool on your PATH: Claude Code or Codex" \
		"curl -fsSL https://claude.ai/install.sh | bash" \
		'export PATH="$HOME/.local/bin:$PATH"' \
		"Or Codex: https://developers.openai.com/codex/cli then: codex login"
fi

if [ "$missing" != 0 ]; then
	echo
	echo "Run the commands above, then run this script again. Nothing was built."
	exit 1
fi

echo
echo "Building hexaship from source, about 3 to 5 minutes..."
mkdir -p "$bin"
# A build of a release's tag carries its version.
stamp=
tag=$(git -C "$src" describe --tags --exact-match --match 'v[0-9]*' 2>/dev/null) || tag=
[ -z "$tag" ] || stamp="-X github.com/hexaship/hexaship/internal/cli.Version=${tag#v}"
# Built beside the old program and moved over it in one step, so a running hexaship is never half written.
new=$bin/.hexaship.new
rm -f "$new"
still_building &
ticker=$!
result=0
{ (cd "$src" && "$go" build -o "$new" -ldflags "$stamp" ./cmd/hexaship) && built=$("$new" version) && mv -f "$new" "$bin/hexaship"; } || result=$?
kill "$ticker" 2>/dev/null || true
wait "$ticker" 2>/dev/null || true
if [ "$result" != 0 ]; then
	rm -f "$new"
	echo "The build did not finish. $bin/hexaship was not changed." >&2
	exit 1
fi
echo "Built $bin/hexaship ($built)"
running_old

case ":$PATH:" in
*":$bin:"*) ;;
*) add_to_path "$bin" ;;
esac

# The one-line installer goes on to `hexaship setup`, which does these.
[ "${HEXASHIP_FROM_BOOTSTRAP:-}" != 1 ] || exit 0

cat <<NEXT

Next steps. Details for each: $src/docs/quickstart.md
  1. Get the container image (about 3 GB):     hexaship doctor --install
  2. If you use claude, make and save a token:  claude setup-token
                                                hexaship init --claude-token-file -
  3. In your repo, choose the GitHub login:     hexaship init --github own   (your gh login)
                                            or  hexaship init --github app   (a Hexaship App)
     It saves your check settings; the first job's pull request adds .hexaship.json.
  4. Start your first job:                      hexaship build "what you want"
NEXT
