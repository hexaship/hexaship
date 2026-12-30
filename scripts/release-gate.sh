#!/usr/bin/env bash
# The release gate: the full suite on Linux and on a real Mac, the tests that need real agents, a live Claude job and a live
# Codex job, and one report.
# docs/releasing.md says how to set it up and what green means.
#
#   scripts/release-gate.sh --version X.Y.Z [--mac <ssh host> | --mac-result <file> | --skip-mac "<reason>"]
#                           [--live <owner/repo> --home <dir>] [--out <dir>] [--tag] [--only linux,mac,live]
#
# It runs on the commit this checkout is on, from a clean tree only, and tests a fresh copy of that commit. The report is <out>/gate-<sha>.md and each step's full
# log is in <out>/gate-<sha>/ (out: dist/gate; a relative folder is taken from the repo root). GREEN, and exit 0, only when
# every step of all three parts ran and passed. --tag then makes the annotated tag v<version>; it never pushes.
# A Mac that ssh cannot reach: a person runs scripts/release-gate-mac.sh on it and --mac-result takes the file it writes.
# --skip-mac leaves the Mac out on a person's decision: the verdict is then "GREEN WITHOUT MAC (decision: <reason>)".
# Exit 1: not green, or no tag. Exit 2: it did not start. Runs on Linux (bash 4 or newer).
set -euo pipefail

# All in main, and left from the same line: bash reads a script as it goes, and this one runs for hours.
# shellcheck disable=SC2329 # steps are called by name through run, and cleanup by its trap
main() {
	root=$(cd "$(dirname "$0")/.." && pwd -P)
	job_limit=45m

	die() {
		printf '%s\n' "$*" >&2
		exit 2
	}
	usage="Use: scripts/release-gate.sh --version X.Y.Z [--mac <ssh host> | --mac-result <file> | --skip-mac <reason>] [--live <owner/repo> --home <dir>] [--out <dir>] [--tag] [--only linux,mac,live]"

	version='' mac='' mac_result='' skip_mac='' live='' home='' out='' tag='' only=''
	while [ $# -gt 0 ]; do
		case $1 in
		--version | --mac | --mac-result | --skip-mac | --live | --home | --out | --only)
			[ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value. $usage"
			case $1 in
			--version) version=${2#v} ;;
			--mac) mac=$2 ;;
			--mac-result) mac_result=$2 ;;
			--skip-mac) skip_mac=$2 ;;
			--live) live=$2 ;;
			--home) home=$2 ;;
			--out) out=$2 ;;
			--only) only=$2 ;;
			esac
			shift 2
			;;
		--tag)
			tag=1
			shift
			;;
		-h | --help)
			echo "$usage"
			exit 0
			;;
		*) die "$1 is not an option here. $usage" ;;
		esac
	done

	[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || die "Say the version, like --version 1.2.3. $usage"
	# Neither may start with "-": both end up as arguments of ssh and gh.
	[[ -z $mac || $mac =~ ^[A-Za-z0-9_][A-Za-z0-9_.@-]*$ ]] || die "--mac takes an ssh host, like user@host or a name from your ssh config."
	[[ -z $live || $live =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]*/[A-Za-z0-9_.-]+$ ]] || die "--live takes owner/repo."
	[ -z "$live" ] || [ -n "$home" ] || die "--live needs --home, the gate's own Hexaship Home (docs/releasing.md)."
	[ -z "$mac" ] || [ -z "$mac_result" ] || die "Give --mac or --mac-result, not both."
	[ -z "$skip_mac" ] || [ -z "$mac$mac_result" ] || die "--skip-mac leaves the Mac out: do not give it with --mac or --mac-result."
	# It goes into one line of the report and of the tag.
	[[ -z $skip_mac || ($skip_mac =~ [^[:space:]] && $skip_mac != -* && $skip_mac != *[[:cntrl:]]*) ]] ||
		die "--skip-mac takes the reason, on one line, like --skip-mac \"the Mac cannot be reached\"."
	[ -z "$tag" ] || { [ -z "$only" ] && [ -n "$mac$mac_result$skip_mac" ] && [ -n "$live" ]; } ||
		die "--tag needs the whole gate: give --mac (or --mac-result, or --skip-mac) and --live, and leave --only out."
	[ -z "$mac_result" ] || [[ $mac_result = /* ]] || mac_result=$PWD/$mac_result
	[ -z "$mac_result" ] || { [ -f "$mac_result" ] && [ -r "$mac_result" ]; } || die "--mac-result: $mac_result is not a file that can be read."

	want_linux=1 want_mac='' want_live=''
	[ -z "$mac$mac_result" ] || want_mac=1
	[ -z "$live" ] || want_live=1
	if [ -n "$only" ]; then
		want_linux='' want_mac='' want_live=''
		IFS=, read -ra parts <<<"$only"
		for part in "${parts[@]}"; do
			case $part in
			linux) want_linux=1 ;;
			mac)
				[ -n "$mac$mac_result" ] || die "--only mac needs --mac <ssh host> or --mac-result <file>."
				want_mac=1
				;;
			live)
				[ -n "$live" ] || die "--only live needs --live <owner/repo> and --home <dir>."
				want_live=1
				;;
			*) die "--only takes linux, mac and live, not \"$part\"." ;;
			esac
		done
	fi
	[ -z "$home" ] || [[ $home = /* ]] || home=$PWD/$home
	# The gate's jobs, records and settings stay apart from the person's own.
	for own in "$HOME/.hexaship" ${HEXASHIP_HOME:+"$HEXASHIP_HOME"}; do
		[ -z "$home" ] || [ "$(realpath -m "$home")" != "$(realpath -m "$own")" ] ||
			die "--home is your own Hexaship Home: give the gate one of its own (docs/releasing.md)."
	done
	command -v jq >/dev/null || die "jq is needed."

	cd "$root"
	# Put first on the Mac's PATH: a command over ssh does not read the person's shell profile. The variable is for the gate's test.
	# shellcheck disable=SC2016 # the Mac expands $HOME
	mac_path=${HEXASHIP_GATE_MAC_PATH:-'/opt/homebrew/bin:/usr/local/go/bin:$HOME/.local/share/hexaship/go/bin'}
	# Nothing the person has set may narrow or widen what is tested. Every test and build runs through `clean`, which starts from
	# an empty environment with only the names below, and with Go told not to read its own settings (go env -w) or a go.work, and to
	# build for this computer. The Mac gets the same lines: its shell may set anything for a command over ssh.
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

	[ -z "$(git status --porcelain)" ] || die "The tree has changes (git status). The gate runs on a clean checkout only."
	sha=$(git rev-parse HEAD)
	short=${sha:0:12}

	# The file a person brought back from the Mac is read and checked whole before anything runs. It may have been through an
	# email: line ends and blank lines do not matter, anything else that is not a line of the format is refused.
	mac_lines=''
	if [ -n "$mac_result" ]; then
		mac_lines=$(tr -d '\r' <"$mac_result" | sed -e 's/[[:space:]]*$//' -e '/^$/d')
		[ "$(awk 'NR == 1' <<<"$mac_lines")" = "hexaship-mac-result 1" ] ||
			die "--mac-result: unknown format. The first line must be \"hexaship-mac-result 1\" (scripts/release-gate-mac.sh)."
		[ "$(grep -c '^sha ' <<<"$mac_lines" || true)" = 1 ] || die "--mac-result: the file does not name one commit."
		grep -qxF "sha $sha" <<<"$mac_lines" || die "--mac-result: the file is for another commit, not $sha."
		[ "$(awk 'END {print}' <<<"$mac_lines")" = "END $sha" ] ||
			die "--mac-result: the file has no line \"END <commit>\" at its end: it is cut off."
		bad=$(grep -vE -e '^hexaship-mac-result 1$' -e '^(sha|END) [0-9a-f]{40}$' \
			-e '^(date|os|arch|translated|gohostarch|sw_vers|go|podman) .+$' \
			-e '^STEP (reach|send|machine|image|gofmt|vet|test|install) [0-9]{1,3} [0-9]{1,7}$' \
			-e '^TEST (pass|fail|skip) [^ ]+ [^ ]+$' -e '^NORAN [^ ]+$' <<<"$mac_lines" | awk 'NR == 1' | cut -c 1-80) || true
		[ -z "$bad" ] || die "--mac-result: unknown format, at the line: $bad"
		bad=$(awk '$1 == "STEP" {print $2} $1 != "STEP" && $1 != "TEST" && $1 != "NORAN" {print $1}' <<<"$mac_lines" | sort | uniq -d | paste -sd ' ' -)
		[ -z "$bad" ] || die "--mac-result: unknown format, these are there twice: $bad"
	fi

	out=${out:-dist/gate}
	[[ $out = /* ]] || out=$root/$out
	mkdir -p "$out"
	out=$(cd "$out" && pwd -P)
	if [[ $out/ == "$root"/* ]]; then
		git check-ignore -q "$out/gate-$short.md" || die "$out is in the repo and git does not ignore it. Use dist/gate or a folder outside the repo."
	fi
	report=$out/gate-$short.md
	logs=$out/gate-$short

	# Why a tag cannot be made on this commit, or nothing when it can.
	tag_blocker() {
		git fetch -q origin '+refs/heads/main:refs/remotes/origin/main' || {
			echo "origin/main could not be fetched"
			return
		}
		[ "$sha" = "$(git rev-parse refs/remotes/origin/main)" ] || {
			echo "HEAD $short is not origin/main"
			return
		}
		git show "$sha:CHANGELOG.md" | awk -v v="$version" '$1 == "##" && $2 == v {found = 1} END {exit !found}' || {
			echo "CHANGELOG.md has no section \"## $version\""
			return
		}
		if git rev-parse -q --verify "refs/tags/v$version" >/dev/null; then
			echo "the tag v$version already exists here"
			return
		fi
		local code=0
		git ls-remote --exit-code --tags origin "refs/tags/v$version" >/dev/null || code=$?
		case $code in
		2) ;;
		0) echo "the tag v$version already exists on origin" ;;
		*) echo "origin could not be asked for its tags" ;;
		esac
	}
	if [ -n "$tag" ]; then
		blocker=$(tag_blocker)
		[ -z "$blocker" ] || die "No tag can be made: $blocker."
	fi

	# ---- the Mac, over ssh

	ssh_opts=(-o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=30 -o ServerAliveCountMax=10)
	# mac_run <commands>: runs them with the Mac's bash, which is 3.2. The braces make bash read all of it before it starts, and
	# nothing in it can read the rest as its input.
	mac_run() {
		# shellcheck disable=SC2016 # the Mac expands $PATH
		printf 'set -euo pipefail\n%s\nexport PATH="%s:$PATH"\n{\n%s\n} </dev/null\n' "$clean_env" "$mac_path" "$1" |
			ssh "${ssh_opts[@]}" "$mac" /bin/bash -s
	}

	# mac_in <commands>: the same, in the copy of the tree, with a Hexaship Home of this run's own.
	mac_in() {
		local d
		d=$(cat "$tmp/macdir")
		mac_run "cd '$d/src'
	export HEXASHIP_HOME='$d/home'
	$1"
	}

	# Removes the folder this run made on the Mac, and only that.
	mac_clean() {
		[ -s "$tmp/macdir" ] || return 0
		local d
		d=$(cat "$tmp/macdir")
		# Go's module cache and some tests leave folders without the write bit.
		if mac_run "chmod -R u+w '$d' 2>/dev/null || true
	rm -rf '$d'" >>"$logs/mac-cleanup.log" 2>&1 </dev/null; then
			rm -f "$tmp/macdir"
		else
			echo "The folder $d on the Mac could not be removed: remove it by hand." >&2
		fi
	}

	# The job this run started, by the marker in its request; nothing when there is none.
	job_of() {
		HEXASHIP_HOME="$home" "$tmp/hexaship" status --json |
			jq -r --arg m "$1" '[.jobs[] | select(.request | contains($m))][0].id // empty'
	}

	# Rejects any job a live step started and did not finish with, so that no pull request is left open.
	reject_leftovers() {
		local tool id
		for tool in claude codex; do
			[ -s "$tmp/$tool.marker" ] && [ ! -e "$tmp/$tool.done" ] || continue
			id=$(job_of "$(cat "$tmp/$tool.marker")") || {
				echo "The $tool job could not be looked up: look in $live for an open pull request." >&2
				continue
			}
			[ -n "$id" ] || continue
			if HEXASHIP_HOME="$home" "$tmp/hexaship" reject "$id" --why "release gate run" >>"$logs/leftovers.log" 2>&1; then
				echo "$id" >"$tmp/$tool.id"
				: >"$tmp/$tool.closed"
				: >"$tmp/$tool.done"
				echo "Rejected the $tool job $id, which this run had left." >&2
			else
				echo "The $tool job $id could not be rejected: look in $live for its pull request." >&2
			fi
		done
	}

	cleanup() {
		trap '' INT TERM HUP # a second Ctrl-C must not stop the tidying
		reject_leftovers
		mac_clean
		git -C "$root" worktree remove --force "$src" 2>/dev/null || true
		chmod -R u+w "$tmp" 2>/dev/null || true
		rm -rf "${tmp:?}"
		git -C "$root" worktree prune
	}
	rm -rf "${logs:?}"
	rm -f "$report" "$report.part" # a run that stops part way must not leave an older verdict behind
	mkdir -p "$logs"
	tmp=$(mktemp -d)
	src=$tmp/src # what is tested: the commit itself, not the folder someone may be working in
	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM HUP
	mkdir "$tmp/home"
	if [ -n "$mac_result" ]; then
		printf '%s\n' "$mac_lines" >"$tmp/mac-result"
		cp "$tmp/mac-result" "$logs/mac-result.txt" # what the report was made from
	fi
	git worktree add -q --detach "$src" "$sha" || die "A copy of $short could not be made."

	# ---- steps and their rows

	r_step=() r_result=() r_time=() r_note=() r_log=()
	last=''

	row() { # row <step> <result> <time> <note> [log]
		r_step+=("$1")
		r_result+=("$2")
		r_time+=("$3")
		r_note+=("$4")
		r_log+=("${5:-}")
	}

	took() {
		if [ "$1" -lt 60 ]; then echo "${1}s"; else echo "$(($1 / 60))m $(($1 % 60))s"; fi
	}

	skip() { # skip <part> <name> <why>
		row "$1: $2" "NOT RUN" "" "$3"
		last='NOT RUN'
	}

	# run <part> <name> <function> [args]: runs one step in a shell of its own that stops at the first failure, with its output in
	# a log. A line "NOTE ..." in it becomes the row's note, and on a failure a line "REASON ..." says why. It always returns 0 and
	# leaves the result in $last: called inside an if, bash would no longer stop the step at its first failure.
	run() {
		local part=$1 name=$2 log start code note
		shift 2
		log=$(printf '%02d-%s' "$((${#r_step[@]} + 1))" "$(printf '%s %s' "$part" "$name" | tr -cs 'A-Za-z0-9' '-' | sed 's/-$//')").log
		printf '%s: %s ... ' "$part" "$name"
		start=$SECONDS
		set +e
		(
			set -e
			cd "$src"
			[ "$part" != linux ] || export HEXASHIP_HOME="$tmp/home"
			"$@"
		) >"$logs/$log" 2>&1 </dev/null
		code=$?
		set -e
		note=$(sed -n 's/^NOTE //p' "$logs/$log" | awk 'NR <= 3' | paste -sd ';' -)
		last=PASS
		if [ "$code" != 0 ]; then
			last=FAIL
			local why
			why=$(sed -n 's/^REASON //p' "$logs/$log" | awk 'NR <= 8' | paste -sd ';' -)
			note=${why:-exit $code, see the log}${note:+; $note}
		fi
		echo "$last"
		row "$part: $name" "$last" "$(took $((SECONDS - start)))" "$note" "$log"
	}

	fail() {
		echo "REASON $*"
		return 1
	}

	formatted() {
		local files
		files=$(clean gofmt -l .)
		[ -z "$files" ] || {
			printf '%s\n' "$files"
			fail "gofmt would change files"
		}
	}

	# ---- linux

	image=$(sed -n 's/^const DefaultImage = "\(.*\)"$/\1/p' "$src/internal/box/box.go")

	box_image() {
		[ -n "$image" ] || fail "internal/box/box.go names no DefaultImage"
		clean podman build -q --pull=always -t "$image" build/box
	}

	# The tests that need real AI accounts, which the live part runs itself, with the gate's logins. None of them may skip there.
	live_tests='TestLive|TestLiveRelayRefusesEverythingElse|TestLiveClaudeWithAPlaceholderToken|TestLiveClaudeToolList|TestLiveCodexHasNoWebOrApps|TestLiveChecks'
	# The only tests that may skip in `go test ./...`, which has no accounts. Any other SKIP fails the step: a test that did not run
	# has not passed.
	#   the ones in live_tests               the live part runs them
	#   TestLiveOneBuildsTheOtherReviews     each of the two live jobs has one tool build and the other review (the job check
	#                                        refuses a same-tool review); that a reviewer blocks a wrong change is not proven live
	#   TestLiveStop                         stopping a box is tested by TestCancelRemovesContainer and TestCancelKillsABoxThatIgnoresSIGTERM
	#   TestLiveReadOnly                     needs a repo with one certain pull request and issue
	#   TestLiveTicketMerged                 closes a real ticket that a person names for it
	#   TestSandboxVersions                  slow, and needs a sample app that is kept outside the repo
	#   TestHelperClaim, TestSpawnedRunJob   not tests of their own: another test starts the test program again to run them
	#   TestSetupTranscript                  writes what setup prints into a folder, only when one is named
	allow_linux="$live_tests|TestLiveOneBuildsTheOtherReviews|TestLiveStop|TestLiveReadOnly|TestLiveTicketMerged|TestSandboxVersions|TestHelperClaim|TestSpawnedRunJob|TestSetupTranscript"
	# On a Mac also:
	#   TestExportCaseTwinsWithTheRealProbe  its disk folds case
	#   TestDoctorNamesTheImageNotPodman     doctor words a missing image in its own way there
	#   TestProxyUnderALongTempFolder        it pretends to be Linux, which names the owner from /proc; a Mac has no /proc
	#   TestInstallFetchesGo                 a Mac's install never fetches Go (it hands over to the Mac installer first)
	#   TestExportKeepsCaseTwinsOnACaseSensitiveDisk  its disk folds case
	allow_mac="$allow_linux|TestExportCaseTwinsWithTheRealProbe|TestDoctorNamesTheImageNotPodman|TestProxyUnderALongTempFolder|TestInstallFetchesGo|TestExportKeepsCaseTwinsOnACaseSensitiveDisk"

	has_tests='{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}'

	# as_text passes on the events of `go test -json` as the text a person reads.
	as_text() {
		jq --unbuffered -Rj '. as $line | (try fromjson catch null) as $e
			| if ($e | type) == "object" then $e.Output // "" else $line + "\n" end'
	}
	# events <file> <filter>: what the filter finds in each event of the file.
	events() { jq -Rr "fromjson? | objects | $2" "$1"; }
	tests_that() { events "$1" "select(.Action == \"$2\" and .Test != null) | .Test"; } # tests_that <file> <pass|fail|skip>
	unallowed() { tests_that "$1" skip | grep -Evx "($2)(/.*)?" || true; }                # unallowed <file> <allowed>
	some() { awk 'NR <= 20' | paste -sd ' ' -; }

	# check_tests <side> <allowed>: fails on a test that failed or skipped without leave, and on a package with tests of which
	# none started (its test program left before running any, and go calls that ok).
	check_tests() {
		local json=$tmp/$1.json names
		names=$(tests_that "$json" fail | some)
		[ -z "$names" ] || fail "failed: $names"
		names=$(unallowed "$json" "$2" | some)
		[ -z "$names" ] || fail "tests were skipped that may not be: $names"
		[ -s "$tmp/$1-packages" ] || fail "the packages with tests could not be listed"
		names=$(comm -23 <(sort -u "$tmp/$1-packages") <(events "$json" 'select(.Action == "run") | .Package' | sort -u) | some)
		[ -z "$names" ] || fail "no test ran in: $names"
	}

	go_test() {
		local code=0
		clean go list -f "$has_tests" ./... | sed '/^$/d' >"$tmp/linux-packages"
		clean HEXASHIP_REQUIRE_BOX=1 go test -json -count=1 -p 1 -timeout 60m ./... | tee "$tmp/linux.json" | as_text || code=$?
		check_tests linux "$allow_linux"
		return "$code"
	}
	release_build() { clean bash scripts/release.sh "$version" "$tmp/release"; }

	linux_names=("box image" "gofmt" "go vet" "go test, boxes required" "shellcheck" "install on a pretend Mac" "install from a release"
		"release script" "release gate's test" "release build")
	linux_steps=("box_image" "formatted" "clean go vet ./..." "go_test" "clean bash scripts/ci-shellcheck.sh"
		"clean bash scripts/test-install-mac.sh" "clean bash scripts/test-install-release.sh" "clean bash scripts/test-release.sh"
		"clean bash scripts/test-release-gate.sh" "release_build")

	for i in "${!linux_names[@]}"; do
		if [ -n "$want_linux" ]; then
			read -ra step <<<"${linux_steps[$i]}"
			run linux "${linux_names[$i]}" "${step[@]}"
		else
			skip linux "${linux_names[$i]}" "left out by --only"
		fi
	done

	# ---- mac

	mac_reach() {
		# shellcheck disable=SC2016 # the Mac expands these
		mac_run 'os=$(uname -s)
	[ "$os" = Darwin ] || { echo "REASON this is not a Mac: uname says $os"; exit 1; }
	arch=$(uname -m)
	if [ "$arch" != arm64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ]; then
		echo "REASON the shell over ssh runs under Rosetta: it must run as arm64"; exit 1
	fi
	[ "$arch" = arm64 ] || { echo "REASON this Mac is $arch, not arm64"; exit 1; }
	for tool in git go gofmt podman jq python3 node; do
		command -v "$tool" >/dev/null || { echo "REASON $tool is not on the PATH of the Mac"; exit 1; }
	done
	arch=$(clean go env GOHOSTARCH)
	[ "$arch" = arm64 ] || { echo "REASON Go on the Mac is built for $arch, not arm64"; exit 1; }
	echo "FACT macOS $(sw_vers -productVersion), arm64"
	echo "FACT $(clean go version)"
	echo "FACT $(podman --version)"'
	}
	mac_ship() {
		local d
		# shellcheck disable=SC2016 # the Mac expands $HOME
		d=$(mac_run 'mktemp -d "$HOME/hexaship-gate.XXXXXX"' | tail -n 1)
		[[ $d =~ ^/[A-Za-z0-9._/-]+/hexaship-gate\.[A-Za-z0-9]+$ ]] || fail "the Mac did not give a folder to work in"
		printf '%s\n' "$d" >"$tmp/macdir"
		mac_run "mkdir '$d/src' '$d/home'"
		# shellcheck disable=SC2029 # $d is meant to be filled in here
		git archive --format=tar "$sha" | ssh "${ssh_opts[@]}" "$mac" "tar -x -C '$d/src'"
	}
	mac_machine() {
		mac_in 'if podman info >/dev/null 2>&1; then
		echo "podman is up"
	else
		echo "NOTE the podman machine was not running: the gate started it and left it running"
		podman machine start
		podman info >/dev/null
	fi'
	}
	mac_image() { mac_in "clean podman build -q --pull=always -t '$image' build/box"; }
	mac_fmt() {
		# shellcheck disable=SC2016 # the Mac expands $files
		mac_in 'files=$(clean gofmt -l .)
	[ -z "$files" ] || { echo "$files"; echo "REASON gofmt would change files"; exit 1; }'
	}
	mac_vet() { mac_in 'clean go vet ./...'; }
	mac_test() {
		local code=0
		mac_in "clean go list -f '$has_tests' ./..." | sed '/^$/d' >"$tmp/mac-packages"
		mac_in 'clean HEXASHIP_REQUIRE_BOX=1 go test -json -count=1 -p 1 -timeout 60m ./...' | tee "$tmp/mac.json" | as_text || code=$?
		mac_judge "$code"
	}
	# mac_judge <go test's exit code>: the Mac's tests, over ssh or from a result file, from $tmp/mac.json and $tmp/mac-packages.
	mac_judge() {
		check_tests mac "$allow_mac"
		return "$1"
	}
	mac_install() {
		mac_in '/bin/bash -n install.sh
	/bin/bash -n scripts/install-macos.sh
	clean TEST_BASH=/bin/bash /bin/bash scripts/test-install-mac.sh'
	}

	# The same steps from the file of scripts/release-gate-mac.sh, checked above. result_value <name>: a header line's value.
	result_value() { sed -n "s/^$1 //p" "$tmp/mac-result" | awk 'NR == 1'; }
	result_field() { awk -v k="$1" -v n="$2" '$1 == "STEP" && $2 == k {print $n}' "$tmp/mac-result"; } # <step> <3: exit, 4: seconds>
	result_step() {
		local code
		code=$(result_field "$1" 3)
		case $1 in
		reach)
			[ "$(result_value os)" = Darwin ] || fail "this is not a Mac: uname said $(result_value os)"
			[ "$(result_value translated)" = 0 ] || fail "the run on the Mac was under Rosetta: it must run as arm64"
			[ "$(result_value arch)" = arm64 ] || fail "this Mac is $(result_value arch), not arm64"
			[ "$(result_value gohostarch)" = arm64 ] || fail "Go on the Mac is built for $(result_value gohostarch), not arm64"
			echo "FACT run by hand $(result_value date)"
			echo "FACT $(result_value sw_vers), arm64"
			echo "FACT $(result_value go)"
			echo "FACT $(result_value podman)"
			;;
		test)
			# As events of go test -json, so that they are judged and listed as the ssh run's are.
			sed -n 's/^TEST //p' "$tmp/mac-result" | jq -Rc 'split(" ") as [$a, $p, $t]
				| {Action: "run", Package: $p, Test: $t}, {Action: $a, Package: $p, Test: $t}' >"$tmp/mac.json"
			awk '$1 == "TEST" && $2 == "fail" {print "--- FAIL: " $4 " (" $3 ")"}' "$tmp/mac-result"
			# This computer lists the Mac's packages itself, so that a file cannot leave one out.
			clean GOOS=darwin GOARCH=arm64 go list -f "$has_tests" ./... |
				sed -e '/^$/d' -e 's#^github.com/hexaship/hexaship/##' >"$tmp/mac-packages"
			local none
			none=$(sed -n 's/^NORAN //p' "$tmp/mac-result" | some)
			[ -z "$none" ] || fail "no test ran in: $none"
			[ "$code" = 0 ] || echo "REASON go test on the Mac ended with exit $code"
			mac_judge "$code" # on its own: after "||" its first failure would not stop the step
			return
			;;
		esac
		[ "$code" = 0 ] || fail "exit $code on the Mac, see what its screen and log said"
	}

	mac_names=("reach the Mac" "send the tree" "podman machine" "box image" "gofmt" "go vet" "go test, boxes required"
		"install script, the Mac's bash")
	mac_steps=(mac_reach mac_ship mac_machine mac_image mac_fmt mac_vet mac_test mac_install)
	mac_keys=(reach send machine image gofmt vet test install) # their names in a result file

	mac_why=''
	[ -n "$mac$mac_result" ] || mac_why="no --mac given"
	[ -n "$want_mac" ] || mac_why=${mac_why:-left out by --only}
	[ -z "$skip_mac" ] || mac_why="decision: $skip_mac"
	for i in "${!mac_names[@]}"; do
		if [ -n "$mac_why" ]; then
			skip mac "${mac_names[$i]}" "$mac_why"
			continue
		fi
		if [ -n "$mac_result" ]; then
			secs=$(result_field "${mac_keys[$i]}" 4)
			if [ -z "$secs" ]; then
				skip mac "${mac_names[$i]}" "not in the result file"
				continue
			fi
			run mac "${mac_names[$i]}" result_step "${mac_keys[$i]}"
			r_time[${#r_time[@]} - 1]=$(took "$((10#$secs))") # the Mac's time, not the reading of it
			continue
		fi
		run mac "${mac_names[$i]}" "${mac_steps[$i]}"
		# Without the Mac, the tree or a running machine nothing after it can say anything.
		if [ "$last" = FAIL ] && [ "$i" -le 2 ]; then mac_why="\"${mac_names[$i]}\" failed"; fi
	done
	mac_clean

	# ---- live

	live_home() {
		[ -d "$home" ] || fail "--home is not a folder: set it up first (docs/releasing.md)"
		local tool
		for tool in jq gh timeout; do
			command -v "$tool" >/dev/null || fail "$tool is not on the PATH"
		done
		# A job the gate starts must wait for a person, never merge. Hexaship reads the key in any case.
		if [ -e "$home/config.json" ]; then
			jq -e '[to_entries[] | select(.key | ascii_downcase == "approve_for_me") | .value | objects | to_entries[]
				| select(.key | ascii_downcase == "on") | .value] | all(. != true)' "$home/config.json" >/dev/null ||
				fail "\"Approve for me\" is on in the gate's Home, or its config.json cannot be read: switch it off"
		fi
	}
	# The program of the commit under test, built as scripts/release.sh builds it.
	candidate() {
		clean CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -buildid= -X github.com/hexaship/hexaship/internal/cli.Version=$version" \
			-o "$tmp/hexaship" ./cmd/hexaship
	}

	# The tests of live_tests, on the gate's logins: claude's token is the gate Home's, codex's login is where codex keeps it. Each
	# must pass: one that skips, or is not there any more, is a failure.
	live_security() {
		local code=0 name names=''
		[ -f "$home/claude.token" ] || fail "the gate's Home has no claude.token: set it up first (docs/releasing.md)"
		# The tests put the token into a Home of their own under TMPDIR: this folder goes when the gate ends, however it ends.
		mkdir -m 700 "$tmp/t"
		clean TMPDIR="$tmp/t" HEXASHIP_LIVE=1 HEXASHIP_CLAUDE_TOKEN_FILE="$home/claude.token" ${CODEX_HOME:+CODEX_HOME="$CODEX_HOME"} \
			go test -json -count=1 -p 1 -timeout 60m -run "^($live_tests)\$" ./internal/agent ./internal/plan |
			tee "$tmp/live.json" | as_text || code=$?
		for name in ${live_tests//|/ }; do
			tests_that "$tmp/live.json" pass | grep -x "$name" >/dev/null || names+=" $name"
		done
		[ -z "$names" ] || fail "did not pass:$names"
		names=$(tests_that "$tmp/live.json" skip | some)
		[ -z "$names" ] || fail "skipped: $names"
		return "$code"
	}

	# live_job <claude|codex>: one real job on the live repo, which must stop for the person with a pull request that was built
	# and reviewed. The job is rejected afterwards, which closes the pull request. Nothing is ever approved.
	live_job() {
		local tool=$1 bin=$tmp/hexaship dir=$tmp/live-$1 marker request code=0 id='' state='' problems url
		local build_json=$logs/$1-build.json show_json=$logs/$1-show.json
		gh repo clone "$live" "$dir" -- --depth 20 --quiet
		cd "$dir"
		export HEXASHIP_HOME="$home"
		marker="run $(date -u +%Y-%m-%dT%H:%M:%SZ) $$ $tool"
		printf '%s\n' "$marker" >"$tmp/$tool.marker" # from here on there may be a job to reject
		request="Add one line at the end of README.md that says: release gate $marker. Change nothing else."
		# --foreground: Ctrl-C still reaches the job, which then stops its own boxes.
		timeout --foreground --kill-after=60 "$job_limit" "$bin" build "$request" --with "$tool" --wait --json >"$build_json" || code=$?
		id=$(jq -r '.id // empty' "$build_json" 2>/dev/null) || id=''
		if [ -z "$id" ]; then # cut off before it could answer: the job says in its request which run made it
			id=$(job_of "$marker") ||
				fail "build ended with exit $code and its job could not be looked up: look in $live for an open pull request"
		fi
		[ -n "$id" ] || fail "no job was started: build ended with exit $code"
		echo "$id" >"$tmp/$tool.id"

		problems=''
		[ "$code" = 3 ] || problems="build ended with exit $code, not 3 (needs the person)"
		# jq passes over an empty answer without a word, so first: exactly one object, and it is about this job.
		if "$bin" show "$id" --json >"$show_json" &&
			jq -es --arg id "$id" 'length == 1 and (.[0] | type == "object" and .id == $id)' "$show_json" >/dev/null &&
			url=$(jq -r '.pr_url // empty' "$show_json"); then
			echo "$url" >"$tmp/$tool.url"
			state=$(jq -r '.state // empty' "$show_json")
			problems+=${problems:+$'\n'}$(jq -r --arg tool "$tool" -f "$src/scripts/release-gate-job.jq" "$show_json") ||
				problems+=$'\n'"the answer of show could not be checked"
		else
			problems+=${problems:+$'\n'}"show $id did not answer with the job"
		fi
		if [ "$state" = merged ]; then
			problems+=$'\n'"the job was merged, which the gate never asks for: look at it now"
			: >"$tmp/$tool.done"
		elif [ "$state" = stopped ]; then
			: >"$tmp/$tool.done"
		else
			if "$bin" reject "$id" --why "release gate run"; then
				: >"$tmp/$tool.closed"
				: >"$tmp/$tool.done"
			else
				problems+=$'\n'"the job could not be rejected: close its pull request by hand"
			fi
		fi
		problems=$(printf '%s\n' "$problems" | sed '/^$/d')
		[ -z "$problems" ] || {
			printf '%s\n' "$problems" | sed 's/^/REASON /'
			return 1
		}
	}

	live_names=("the gate's Home" "program of this commit" "tests with real agents" "claude job" "codex job")
	live_steps=("live_home" "candidate" "live_security" "live_job claude" "live_job codex")

	live_why=''
	[ -n "$live" ] || live_why="no --live given"
	[ -n "$want_live" ] || live_why=${live_why:-left out by --only}
	for i in "${!live_names[@]}"; do
		if [ -n "$live_why" ]; then
			skip live "${live_names[$i]}" "$live_why"
			continue
		fi
		read -ra step <<<"${live_steps[$i]}"
		run live "${live_names[$i]}" "${step[@]}"
		if [ "$last" = FAIL ] && [ "$i" -le 1 ]; then live_why="\"${live_names[$i]}\" failed"; fi
	done
	reject_leftovers

	# The report is about one commit: a step that wrote into the copy, or moved it, leaves the steps after it testing something else.
	unchanged() {
		[ "$(git rev-parse HEAD)" = "$sha" ] || fail "HEAD moved during the run"
		[ -z "$(git status --porcelain)" ] || {
			git status --porcelain
			fail "the tree changed during the run"
		}
	}
	run end "tree unchanged" unchanged

	# ---- report

	green=1
	for i in "${!r_step[@]}"; do
		[ "${r_result[$i]}" != PASS ] || continue
		# Only the Mac's rows, and only on a person's stated decision, may be left unrun.
		[ -n "$skip_mac" ] && [ "${r_result[$i]}" = "NOT RUN" ] && [[ ${r_step[$i]} == "mac: "* ]] && continue
		green=''
	done
	verdict="NOT GREEN"
	[ -z "$green" ] || verdict=GREEN
	[ -z "$green" ] || [ -z "$skip_mac" ] || verdict="GREEN WITHOUT MAC (decision: $skip_mac)"

	# The shapes of the common tokens and keys (as internal/scrub knows them), cut from everything that goes into the report.
	redact() {
		sed -E -e 's/sk-ant-[A-Za-z0-9_-]{6,}/[removed]/g' -e 's/sk-[A-Za-z0-9_-]{20,}/[removed]/g' \
			-e 's/gh[pousr]_[A-Za-z0-9_]{6,}/[removed]/g' -e 's/github_pat_[A-Za-z0-9_]{6,}/[removed]/g' \
			-e 's/eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_.-]{8,}/[removed]/g' -e 's/xox[a-z]-[A-Za-z0-9-]{6,}/[removed]/g' \
			-e 's/AKIA[0-9A-Z]{8,}/[removed]/g' -e 's#://[^/[:space:]@"]*:[^/[:space:]@"]+@#://[removed]@#g' \
			-e 's/-----BEGIN [A-Z0-9 ]+-----.*/[removed]/g'
	}

	table() {
		local i
		echo "| Step | Result | Time | Note |"
		echo "|---|---|---|---|"
		for i in "${!r_step[@]}"; do
			printf '| %s | %s | %s | %s |\n' "${r_step[$i]}" "${r_result[$i]}" "${r_time[$i]}" "${r_note[$i]//|//}"
		done
	}

	write_report() {
		local i tool lines pattern facts side allowed bad names name
		printf '# Hexaship release gate: %s\n\n' "$verdict"
		printf -- '- Version: %s\n- Commit: %s\n- Date (UTC): %s\n' "$version" "$sha" "$(date -u '+%Y-%m-%d %H:%M')"
		printf -- '- Linux: %s; %s; %s\n' "$(uname -srm)" "$(clean go version 2>/dev/null || echo "go not found")" \
			"$(podman --version 2>/dev/null || echo "podman not found")"
		facts=$(sed -n 's/^FACT //p' "$logs"/*-mac-reach-the-Mac.log 2>/dev/null | paste -sd ';' - | sed 's/;/; /g') || facts=''
		[ -z "$skip_mac" ] || facts="NOT TESTED on a Mac (decision: $skip_mac)"
		printf -- '- Mac: %s\n' "${facts:-no facts, see the mac rows}"
		printf -- '- Live repo: %s\n\n' "$([ -n "$want_live" ] && echo "$live" || echo "not run")"
		table
		printf '\n## Live jobs\n\n'
		for tool in claude codex; do
			if [ -s "$tmp/$tool.id" ]; then
				printf -- '- %s: job %s, pull request %s, %s\n' "$tool" "$(cat "$tmp/$tool.id")" \
					"$(cat "$tmp/$tool.url" 2>/dev/null | grep . || echo "none")" \
					"$([ -e "$tmp/$tool.closed" ] && echo "rejected by the gate" || echo "NOT rejected: look at it")"
			else
				printf -- '- %s: no job\n' "$tool"
			fi
		done
		# Only the lines a test run sums itself up with; everything else stays in the logs.
		printf '\n## Test summaries\n'
		for i in "${!r_step[@]}"; do
			[ -n "${r_log[$i]}" ] || continue
			pattern='^[[:space:]]*(FAIL|--- FAIL)'
			[[ ${r_step[$i]} != *"go test"* ]] || pattern='^(ok[[:space:]]+[^[:space:]]+/|FAIL([[:space:]]|$)|[[:space:]]*--- FAIL)'
			lines=$(grep -m 80 -E "$pattern" "$logs/${r_log[$i]}" | cut -c 1-200) || continue
			# shellcheck disable=SC2016 # literal code fences
			printf '\n### %s\n\n```\n%s\n```\n' "${r_step[$i]}" "$lines"
		done
		printf '\n## Skipped tests\n'
		for side in linux mac; do
			[ -s "$tmp/$side.json" ] || continue
			allowed=$allow_linux
			[ "$side" = linux ] || allowed=$allow_mac
			printf '\n### %s\n\n' "$side"
			bad=" $(unallowed "$tmp/$side.json" "$allowed" | paste -sd ' ' -) "
			names=$(tests_that "$tmp/$side.json" skip)
			[ -n "$names" ] || echo "None."
			while IFS= read -r name; do
				[ -n "$name" ] || continue
				if [[ $bad == *" $name "* ]]; then echo "- $name (NOT ALLOWED)"; else echo "- $name"; fi
			done <<<"$names"
		done
		printf '\nFull logs are next to this file, in gate-%s/. They are not cleaned of secrets: read before you share one.\n' "$short"
	}
	write_report | redact >"$report.part"
	mv "$report.part" "$report" # there is a verdict to read only once all of it is written

	printf '\n%s: %s\n' "$verdict" "$report"

	if [ -z "$green" ]; then
		if [ -n "$tag" ]; then
			echo "No tag: the gate is not green. These steps did not pass:" >&2
			for i in "${!r_step[@]}"; do
				[ "${r_result[$i]}" = PASS ] || printf '  %s: %s\n' "${r_result[$i]}" "${r_step[$i]}" >&2
			done
		fi
		exit 1
	fi

	if [ -n "$tag" ]; then
		blocker=$(tag_blocker) # again: a full run takes long enough for main to move
		[ -z "$blocker" ] || {
			echo "Green, but no tag: $blocker." >&2
			exit 1
		}
		{
			printf 'Hexaship %s\n\nRelease gate %s on %s\n\n' "$version" "$verdict" "$sha" | redact
			table | redact
		} >"$tmp/tag-message"
		git tag -a --cleanup=verbatim -F "$tmp/tag-message" "v$version" "$sha"
		printf 'Made the tag v%s here. Nothing was pushed. To release it, run:\n\n  git push origin v%s\n' "$version" "$version"
	fi
}
main "$@"; exit
