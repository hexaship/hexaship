#!/bin/bash
# The Mac part of the release gate, run by a person on the Mac when the gate cannot reach one over ssh. It runs the same steps
# on the same commit and writes one small file, which goes back to whoever runs scripts/release-gate.sh --mac-result.
# docs/releasing.md says how.
#
#   bash release-gate-mac.sh <full 40-character commit>
#
# Needs an Apple-silicon Mac with git 2.41 or newer, Go, podman (with `podman machine init` done), jq, python3 and node.
# It works in a new folder under your home folder, removed at the end, and never touches ~/.hexaship. It runs under the Mac's
# own bash, which is 3.2.
# Exit 0: everything passed. 1: something did not. 2: it did not start.
# Result file: $HOME/hexaship-mac-<first 12 of the commit>.txt
set -euo pipefail

# All in main, and left from the same line: bash reads a script as it goes, and this one runs for a long time.
# shellcheck disable=SC2329 # steps are called by name through run, and cleanup by its trap
main() {
	die() {
		printf '%s\n' "$*" >&2
		exit 2
	}
	usage="Use: bash release-gate-mac.sh <full 40-character commit>"
	[ $# = 1 ] || die "$usage"
	sha=$1
	[[ $sha =~ ^[0-9a-f]{40}$ ]] || die "$usage"
	short=${sha:0:12}

	# The same PATH additions and the same empty environment as the gate gives a Mac over ssh: scripts/release-gate.sh says why.
	# scripts/test-release-gate.sh checks that these lines and the test lists below are the gate's own.
	# shellcheck disable=SC2016 # expanded by the eval
	mac_path=${HEXASHIP_GATE_MAC_PATH:-'/opt/homebrew/bin:/usr/local/go/bin:$HOME/.local/share/hexaship/go/bin'}
	eval "PATH=\"$mac_path:\$PATH\""
	export PATH
	# shellcheck disable=SC2016 # expanded where it runs
	clean_env='for v in $(compgen -v HEXASHIP_); do unset "$v"; done
	clean() {
		local v os arch
		local -a keep
		keep=()
		for v in PATH HOME USER LOGNAME TMPDIR LANG XDG_RUNTIME_DIR XDG_CONFIG_HOME XDG_DATA_HOME XDG_CACHE_HOME \
			DBUS_SESSION_BUS_ADDRESS SSH_AUTH_SOCK HEXASHIP_HOME; do
			[ -z "${!v+x}" ] || keep+=("$v=${!v}")
		done
		os=$(uname -s | tr "[:upper:]" "[:lower:]")
		case $(uname -m) in
		x86_64) arch=amd64 ;;
		*) arch=arm64 ;;
		esac
		env -i "${keep[@]}" GOENV=off GOFLAGS=-mod=readonly GOWORK=off GOOS="$os" GOARCH="$arch" "$@"
	}'
	eval "$clean_env"
	# The only tests that may skip on a Mac, as in the gate.
	live_tests='TestLive|TestLiveRelayRefusesEverythingElse|TestLiveClaudeWithAPlaceholderToken|TestLiveClaudeToolList|TestLiveCodexHasNoWebOrApps|TestLiveChecks'
	allow_linux="$live_tests|TestLiveOneBuildsTheOtherReviews|TestLiveStop|TestLiveReadOnly|TestLiveTicketMerged|TestSandboxVersions|TestHelperClaim|TestSpawnedRunJob|TestSetupTranscript"
	allow_mac="$allow_linux|TestExportCaseTwinsWithTheRealProbe|TestDoctorNamesTheImageNotPodman|TestProxyUnderALongTempFolder|TestInstallFetchesGo|TestExportKeepsCaseTwinsOnACaseSensitiveDisk"
	has_tests='{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}'

	# ---- before anything runs

	[ "$(uname -s)" = Darwin ] || die "This is not a Mac."
	translated=$(sysctl -n sysctl.proc_translated 2>/dev/null || true)
	translated=${translated:-0}
	[ "$translated" = 0 ] || die "This terminal runs under Rosetta. Open a native one."
	[ "$(uname -m)" = arm64 ] || die "This Mac is not Apple silicon (arm64)."
	command -v go >/dev/null || die "Go is missing. Run: brew install go"
	for tool in gofmt git curl tar podman jq python3 node; do
		command -v "$tool" >/dev/null && continue
		case $tool in
		git) hint='xcode-select --install' ;;
		gofmt) hint='brew install go' ;;
		python3) hint='brew install python' ;;
		podman) hint='brew install podman && podman machine init' ;;
		*) hint="brew install $tool" ;;
		esac
		die "$tool is missing. Run: $hint"
	done
	python3 -c '' >/dev/null 2>&1 || die "python3 does not run. Run: brew install python"
	gitv=$(git --version | awk '{print $3}')
	major=${gitv%%.*}
	minor=${gitv#*.}
	minor=${minor%%.*}
	[ "$major" -gt 2 ] || { [ "$major" = 2 ] && [ "$minor" -ge 41 ]; } || die "git $gitv is too old. Run: brew install git"
	[ "$(clean go env GOHOSTARCH)" = arm64 ] || die "Go is not built for arm64. Run: brew reinstall go"

	result=$HOME/hexaship-mac-$short.txt
	kept_log=$HOME/hexaship-mac-$short.log
	rm -f "$result" "$kept_log" # a run that stops part way must not leave an older answer behind
	work=$(mktemp -d "$HOME/hxgate.XXXXXX")
	cleanup() {
		trap '' INT TERM HUP # a second Ctrl-C must not stop the tidying
		# Go's module cache and some tests leave folders without the write bit.
		chmod -R u+w "$work" 2>/dev/null || true
		rm -rf "${work:?}" || echo "Remove this folder by hand: $work" >&2
	}
	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM HUP
	src=$work/src
	log=$work/log
	mkdir "$src" "$work/home"
	: >"$log"
	: >"$work/steps"
	# A Mac that goes to sleep stops the run.
	if command -v caffeinate >/dev/null; then caffeinate -i -w $$ >/dev/null 2>&1 & fi
	exec 3>&1

	# ---- steps

	# run <key> <title> <function>: one step in a shell of its own that stops at the first failure. Sets $code.
	run() {
		local key=$1 title=$2 start=$SECONDS
		shift 2
		echo "== $title"
		printf '\n== %s\n' "$title" >>"$log"
		set +e
		(
			set -e
			cd "$work"
			[ "$key" = send ] || cd "$src"
			export HEXASHIP_HOME="$work/home"
			"$@"
		) >>"$log" 2>&1 </dev/null
		code=$?
		set -e
		printf 'STEP %s %s %s\n' "$key" "$code" "$((SECONDS - start))" >>"$work/steps"
		if [ "$code" = 0 ]; then echo "   PASS"; else echo "   FAIL (exit $code)"; fi
	}

	reach() {
		sw_vers
		clean go version
		podman --version
	}
	send() {
		curl -fsSL --retry 3 -o "$work/src.tar.gz" "https://codeload.github.com/hexaship/hexaship/tar.gz/$sha"
		# The archive's one top folder is named after the commit: check it, so what is tested is that commit.
		mkdir "$work/x"
		tar -xzf "$work/src.tar.gz" -C "$work/x"
		rm "$work/src.tar.gz"
		[ -d "$work/x/hexaship-$sha" ] || {
			echo "The download is not commit $sha" >&3
			return 1
		}
		rmdir "$src"
		mv "$work/x/hexaship-$sha" "$src"
		cd "$src"
		clean go list -m >/dev/null || {
			echo "Go cannot build this commit: brew upgrade go" >&3
			return 1
		}
	}
	machine() {
		if podman info >/dev/null 2>&1; then
			echo "podman is up"
		else
			echo "   starting the podman machine (left running)" >&3
			podman machine start
			podman info >/dev/null
		fi
	}
	image() {
		local tag
		tag=$(sed -n 's/^const DefaultImage = "\(.*\)"$/\1/p' internal/box/box.go)
		[ -n "$tag" ] || {
			echo "internal/box/box.go names no DefaultImage"
			return 1
		}
		clean podman build -q --pull=always -t "$tag" build/box
	}
	formatted() {
		local files
		files=$(clean gofmt -l .)
		[ -z "$files" ] || {
			printf '%s\n' "$files"
			echo "gofmt would change these files"
			return 1
		}
	}
	vet() { clean go vet ./...; }
	tests() {
		local code=0
		clean go list -f "$has_tests" ./... | sed -e '/^$/d' -e 's#^github.com/hexaship/hexaship/##' >"$work/packages"
		# The screen gets one line for each package; the log gets all of it.
		clean HEXASHIP_REQUIRE_BOX=1 go test -json -count=1 -p 1 -timeout 60m ./... | tee "$work/test.json" |
			jq --unbuffered -Rr 'fromjson? | objects | select(.Test == null and (.Action == "pass" or .Action == "fail"))
				| "   " + (if .Action == "pass" then "ok   " else "FAIL " end) + (.Package | ltrimstr("github.com/hexaship/hexaship/"))' >&3 ||
			code=$?
		jq -Rj '. as $line | (try fromjson catch null) as $e
			| if ($e | type) == "object" then $e.Output // "" else $line + "\n" end' "$work/test.json"
		return "$code"
	}
	install_script() {
		/bin/bash -n install.sh
		/bin/bash -n scripts/install-macos.sh
		clean TEST_BASH=/bin/bash /bin/bash scripts/test-install-mac.sh
	}

	echo "Hexaship Mac release check, commit $short."
	echo "It can take more than an hour. Keep the Mac plugged in."
	run reach "reach the Mac" reach
	# Without the source or a running machine nothing after it can say anything.
	if [ "$code" = 0 ]; then run send "get the source" send; fi
	if [ "$code" = 0 ]; then run machine "podman machine" machine; fi
	if [ "$code" = 0 ]; then
		run image "box image" image
		run gofmt "gofmt" formatted
		run vet "go vet" vet
		run test "go test, boxes required (the long one)" tests
		run install "install script, the Mac's bash" install_script
	elif grep -q '^STEP machine ' "$work/steps"; then
		echo "   If there is no machine yet: podman machine init"
	fi

	# ---- the result file, and the same judgement as the gate's

	: >"$work/tests"
	: >"$work/noran"
	if [ -s "$work/test.json" ]; then
		jq -Rr 'fromjson? | objects
			| select(.Test != null and (.Action == "pass" or .Action == "fail" or .Action == "skip"))
			| "TEST \(.Action) \(.Package | ltrimstr("github.com/hexaship/hexaship/")) \(.Test)"' "$work/test.json" >"$work/tests"
		jq -Rr 'fromjson? | objects | select(.Action == "run") | .Package | ltrimstr("github.com/hexaship/hexaship/")' \
			"$work/test.json" | sort -u >"$work/ran"
		sort -u "$work/packages" | comm -23 - "$work/ran" | sed 's/^/NORAN /' >"$work/noran"
	fi
	{
		echo "hexaship-mac-result 1"
		echo "sha $sha"
		echo "date $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
		echo "os $(uname -s)"
		echo "arch $(uname -m)"
		echo "translated $translated"
		echo "gohostarch $(clean go env GOHOSTARCH)"
		echo "sw_vers $(sw_vers | tr -s ' \t\n' ' ')"
		echo "go $(clean go version)"
		echo "podman $(podman --version 2>/dev/null || echo "not found")"
		cat "$work/steps" "$work/tests" "$work/noran"
		echo "END $sha"
	} >"$work/result"
	mv "$work/result" "$result"

	{
		for key in reach send machine image gofmt vet test install; do
			case $(awk -v k="$key" '$2 == k {print $3}' "$work/steps") in
			0) ;;
			'') echo "not run: $key" ;;
			*) echo "failed step: $key" ;;
			esac
		done
		if [ -s "$work/test.json" ]; then
			[ -s "$work/packages" ] || echo "the packages with tests could not be listed"
			awk '$2 == "fail" {print "failed: " $4}' "$work/tests"
			awk '$2 == "skip" {print $4}' "$work/tests" | { grep -Evx "($allow_mac)(/.*)?" || true; } |
				sed 's/^/skipped, not allowed: /'
			sed 's/^NORAN /no test ran in: /' "$work/noran"
		fi
	} >"$work/problems"

	echo
	echo "Result file: ~/${result##*/}"
	if [ ! -s "$work/problems" ]; then
		echo "PASS"
		echo "Send this file back."
		exit 0
	fi
	cp "$log" "$kept_log"
	echo "FAIL"
	awk 'NR <= 12' "$work/problems" | cut -c 1-69
	echo "Send this file back."
	echo "Full log, if asked for: ~/${kept_log##*/}"
	exit 1
}
# shellcheck disable=SC2317 # main leaves by itself; the exit is for a file that changes while bash reads it
{ main "$@"; exit; }
