#!/usr/bin/env bash
# scripts/release-gate.sh's own logic and that of scripts/release-gate-mac.sh, offline and in seconds: a pretend repo whose other
# scripts are stand-ins, and stand-ins for go, gofmt, podman, gh, ssh, curl and the hexaship program. No tests are run, no box is
# made and nothing leaves this computer.
# Needs git, jq and GNU sed (Linux). TEST_BASH=/path/to/bash runs release-gate-mac.sh with that bash (macOS has 3.2).
# shellcheck disable=SC2016,SC2329 # the stand-ins expand their own variables; checks are called through "that"
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp:?}"' EXIT
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
for v in $(compgen -v FAKE_); do unset "$v"; done
unset CODEX_HOME
# Settings of the person's that must not reach any test, here or on the Mac.
export HEXASHIP_SLOW=1 HX_BOX_HELPER=/nowhere STORE_HELPER_DB=/nowhere MODE=broken PORT=1
export GOENV=/nowhere/env GOFLAGS=-mod=mod GOWORK=/nowhere/go.work GOOS=plan9 GOARCH=386
failed=0

mkdir -p "$tmp/bin" "$tmp/macbin" "$tmp/machome" "$tmp/home"
echo stand-in >"$tmp/home/claude.token"

# The gate starts its tests from an empty environment, so a stand-in cannot be told anything through it: what a case asks for
# (the FAKE_ variables) is written to a file that every stand-in reads.
stand_in() { # stand_in <file> <script>
	printf '#!/usr/bin/env bash\nFAKE=%q\n[ ! -f "$FAKE/ctl" ] || . "$FAKE/ctl"\n%s\n' "$tmp" "$2" >"$1"
	chmod +x "$1"
}
controls() {
	local v
	: >"$tmp/ctl"
	for v in $(compgen -v FAKE_); do printf '%s=%q\n' "$v" "${!v}" >>"$tmp/ctl"; done
}

# FAKE_FAIL names what fails: "go test", or a script of the pretend repo. `go test` answers as -json does.
stand_in "$tmp/bin/go" 'echo "go $*" >>"$FAKE/log"
of() { printf "{\"Action\":\"%s\",\"Package\":\"example.invalid/%s\",\"Test\":\"%s\"}\n" "$1" "$2" "$3"; }
say() { printf "{\"Action\":\"output\",\"Package\":\"example.invalid/%s\",\"Output\":\"%s\"}\n" "$1" "$2"; }
case $1 in
version) echo "go version go1.0 linux/amd64" ;;
env) echo "${FAKE_GOHOSTARCH:-arm64}" ;;
list) printf "example.invalid/good\nexample.invalid/other\n\n" ;;
build)
	while [ $# -gt 0 ]; do [ "$1" != -o ] || { cp "$FAKE/hexaship" "$2"; exit 0; }; shift; done ;;
test)
	for v in HX_BOX_HELPER STORE_HELPER_DB MODE PORT HEXASHIP_SLOW; do
		[ -z "${!v:-}" ] || { echo "the setting $v of the person reached the tests"; exit 1; }
	done
	os=$(uname -s | tr "[:upper:]" "[:lower:]")
	[ "${GOENV:-}" = off ] && [ "${GOFLAGS:-}" = -mod=readonly ] && [ "${GOWORK:-}" = off ] && [ "${GOOS:-}" = "$os" ] &&
		[ -n "${GOARCH:-}" ] && [ "$GOARCH" != 386 ] || { echo "the Go settings of the person reached the tests"; exit 1; }
	all="$*"
	if [[ $all == *" -run "* ]]; then
		echo "live tests: live=${HEXASHIP_LIVE:-} token=${HEXASHIP_CLAUDE_TOKEN_FILE:-} codex=${CODEX_HOME:-} tmp=${TMPDIR:-}" >>"$FAKE/log"
		names=${all#*"-run ^("}
		names=${names%%")"*}
		for n in ${names//|/ }; do
			[ "$n" != "${FAKE_LIVE_MISSING:-}" ] || continue
			of run live "$n"
			if [ "$n" = "${FAKE_LIVE_SKIP:-}" ]; then of skip live "$n"; else of pass live "$n"; fi
		done
		exit 0
	fi
	echo "go test in $PWD home=${HEXASHIP_HOME:-}" >>"$FAKE/log"
	[ "${HEXASHIP_REQUIRE_BOX:-}" = 1 ] || { echo "no box required"; exit 1; }
	echo "a line that is not an event"
	for p in good other; do
		[ "$p" = "${FAKE_SILENT:-}" ] || { of run "$p" TestOne; of pass "$p" TestOne; }
		say "$p" "ok  \texample.invalid/$p\t0.1s\n"
	done
	for n in TestLiveStop TestSetupTranscript ${FAKE_SKIP:-}; do
		of skip good "$n"
		say good "--- SKIP: $n (0.00s)\n"
	done
	if [ "${FAKE_FAIL:-}" = "go test" ]; then
		of fail good TestThing
		say good "--- FAIL: TestThing (0.00s)\n"
		say good "    the token was ghp_abcdefghij1234567890\n"
		say good "FAIL\tpkg/bad ghp_abcdefghij1234567890\t0.1s\n"
		exit 1
	fi ;;
esac'
stand_in "$tmp/bin/gofmt" 'exit 0'
stand_in "$tmp/bin/podman" 'echo "podman $*" >>"$FAKE/log"
[ "$1" != --version ] || echo "podman version 0.0"
[ "$1" != info ] || [ -z "${FAKE_PODMAN_DOWN:-}" ] || [ -e "$FAKE/machine-up" ] || exit 1
[ "$1 $2" != "machine start" ] || : >"$FAKE/machine-up"'
stand_in "$tmp/bin/gh" 'echo "gh $*" >>"$FAKE/log"
[ "$1 $2" = "repo clone" ] && git init -q "$4"'
# ssh runs the command here, as the pretend Mac: its own HOME and, first on the PATH, its own tools.
stand_in "$tmp/bin/ssh" 'while [ "$1" = -o ]; do shift 2; done
shift
echo "ssh $*" >>"$FAKE/log"
# As a ~/.zshenv on the Mac would.
HOME="$FAKE/machome" HEXASHIP_SLOW=1 HX_BOX_HELPER=/elsewhere GOFLAGS=-mod=mod GOWORK=/elsewhere GOOS=ios exec bash -c "$*"'

stand_in "$tmp/macbin/uname" 'case ${1:-} in -m) echo "${FAKE_MAC_ARCH:-arm64}" ;; *) echo "${FAKE_MAC_OS:-Darwin}" ;; esac'
stand_in "$tmp/macbin/sysctl" 'case ${2:-} in sysctl.proc_translated) echo "${FAKE_TRANSLATED:-0}" ;; *) echo 1 ;; esac'
stand_in "$tmp/macbin/sw_vers" 'echo 15.0'
# What the Mac script downloads: the source of the commit, as GitHub packs it.
stand_in "$tmp/macbin/curl" 'echo "curl $*" >>"$FAKE/log"
url=${!#}
out=""
while [ $# -gt 0 ]; do [ "$1" != -o ] || out=$2; shift; done
[[ $url == https://codeload.github.com/hexaship/hexaship/tar.gz/* ]] && cp "$FAKE/src.tar.gz" "$out"'
for t in go gofmt podman; do cp "$tmp/bin/$t" "$tmp/macbin/$t"; done
for t in python3 node; do stand_in "$tmp/macbin/$t" 'exit 0'; done
stand_in "$tmp/macbin/jq" "exec $(printf %q "$(command -v jq)") \"\$@\""

# The candidate program: what `go build` above "builds". The answers have the shape internal/cli/releasegate_test.go checks.
stand_in "$tmp/hexaship" 'echo "hexaship $* home=$HEXASHIP_HOME" >>"$FAKE/log"
case $1 in
build)
	tool=$4
	echo "$2" >"$FAKE/request-$tool"
	[ "${FAKE_BUILD:-}" != slow ] || { : >"$FAKE/building"; sleep 30; }
	[ "${FAKE_BUILD:-}" != silent ] || exit 124 # cut off before it answered
	printf "{\"id\":\"j-%s\",\"state\":\"needs_you\"}\n" "$tool"
	exit 3 ;;
status)
	[ "${FAKE_STATUS:-}" != fail ] || exit 1
	jq -n --arg claude "$(cat "$FAKE/request-claude" 2>/dev/null)" --arg codex "$(cat "$FAKE/request-codex" 2>/dev/null)" \
		"{jobs: [{id: \"j-claude\", request: \$claude}, {id: \"j-codex\", request: \$codex}]}" ;;
show)
	[ "${FAKE_SHOW:-}" != empty ] || exit 0
	tool=${2#j-}
	url=https://example.invalid/pull/$tool
	[ "${FAKE_SHOW:-}" != nopr ] || url=""
	
	other=codex
	[ "$tool" = claude ] || other=claude
jq -n --arg id "$2" --arg tool "$tool" --arg url "$url" --arg reviewer "${FAKE_REVIEWER:-$other (m)}" "{id: \$id, state: \"needs_you\",
		need: \"approval\", builder: \$tool, pr: 7, pr_url: \$url, head: \"abc\",
		open_findings: [], receipt: {head: \"abc\", checks: [{name: \"the build\", status: \"passed\"}], builder: (\$tool + \" (m)\"),
		reviewer: \$reviewer, review: \"passed\"}}" ;;
reject) echo "Rejected." ;;
esac'

# The pretend repo, with its origin.
repo=$tmp/repo
git init -q -b main "$repo"
git init -q --bare -b main "$tmp/origin.git"
git -C "$repo" config user.name t
git -C "$repo" config user.email t@t.invalid
git -C "$repo" config commit.gpgsign false
git -C "$repo" config tag.gpgsign false
git -C "$repo" remote add origin "$tmp/origin.git"
mkdir -p "$repo/scripts" "$repo/internal/box" "$repo/build/box"
cp "$root/scripts/release-gate.sh" "$root/scripts/release-gate-mac.sh" "$root/scripts/release-gate-job.jq" "$repo/scripts/"
for s in ci-shellcheck test-install-mac test-install-release test-release test-release-gate release; do
	stand_in "$repo/scripts/$s.sh" "echo \"ok    $s\"
[ \"\${FAKE_FAIL:-}\" != $s ] || { echo \"FAIL  $s broke\"; exit 1; }"
done
: >"$repo/install.sh"
: >"$repo/scripts/install-macos.sh"
echo 'const DefaultImage = "localhost/pretend-box:1"' >"$repo/internal/box/box.go"
echo 'FROM scratch' >"$repo/build/box/Containerfile"
printf '# Changelog\n\n## 1.2.3\n\nThings.\n' >"$repo/CHANGELOG.md"
echo '/dist/' >"$repo/.gitignore"
git -C "$repo" add -A
git -C "$repo" commit -q -m one
git -C "$repo" push -q origin main

# gate <args>: runs the gate. Sets out and code.
gate() {
	: >"$tmp/log"
	rm -f "$tmp"/request-* "$tmp/building"
	controls
	code=0
	out=$(PATH="$tmp/bin:$PATH" HEXASHIP_GATE_MAC_PATH="$tmp/macbin" bash "$repo/scripts/release-gate.sh" "$@" 2>&1) || code=$?
}
all() { gate --version 1.2.3 --mac mac --live owner/repo --home "$tmp/home" "$@"; }
report() { cat "$repo"/dist/gate/gate-*.md 2>/dev/null || true; }
ok() { echo "ok    $1"; }
bad() {
	printf 'FAIL  %s: exit %s\n%s\n%s\n' "$1" "$code" "$out" "$(report)"
	failed=1
}
is() { # is <what> <exit code> [text the report must hold]...
	local what=$1 want=$2 text
	shift 2
	[ "$code" = "$want" ] || { bad "$what (wanted exit $want)"; return 0; }
	for text in "$@"; do
		[[ $(report) == *"$text"* ]] || { bad "$what (the report lacks: $text)"; return 0; }
	done
	ok "$what"
}
that() { # that <what> <command>...: ok when the command succeeds
	local what=$1
	shift
	if "$@"; then ok "$what"; else bad "$what"; fi
}
said() { [[ $out == *"$1"* ]]; }
rows() { [ "$(report | grep -c "^| .* | $1 |" || true)" = "$2" ]; }
no_tags() { [ -z "$(git -C "$repo" tag)$(git -C "$tmp/origin.git" tag)" ]; }
logged() { grep -q -- "$1" "$tmp/log"; }
not_logged() { ! logged "$1"; }
rejected_both() { [ "$(grep -c '^hexaship reject' "$tmp/log")" = 2 ]; }

echo change >>"$repo/CHANGELOG.md"
all
is "a dirty tree is refused" 2
that "a dirty tree is refused and says why" said "clean checkout only"
that "a refused run writes nothing" test ! -e "$repo/dist"
git -C "$repo" checkout -q CHANGELOG.md

all
is "everything passing is green" 0 "# Hexaship release gate: GREEN" "- Commit: $(git -C "$repo" rev-parse HEAD)" \
	"| linux: go test, boxes required | PASS |" "| mac: go test, boxes required | PASS |" "| live: claude job | PASS |" \
	"| live: codex job | PASS |" "| end: tree unchanged | PASS |" "- Mac: macOS 15.0, arm64; go version go1.0" \
	"job j-claude, pull request https://example.invalid/pull/claude, rejected by the gate" \
	"job j-codex, pull request https://example.invalid/pull/codex, rejected by the gate"
that "one row for each step" rows PASS 24
that "both jobs are rejected" rejected_both
that "no job is approved" not_logged '^hexaship approve'
that "jobs use the gate's Home" logged "^hexaship build .* --with codex --wait --json home=$tmp/home\$"
# The first go test of a run is the Linux one.
first_test() { grep -m 1 '^go test in ' "$tmp/log"; }
tests_apart() { [[ $(first_test) != "go test in $repo "* && $(first_test) != *"$tmp/machome"* ]]; }
that "the Linux tests run on a copy of the commit" tests_apart
own_home() { [[ $(first_test) == *"/src home="*/home && $(first_test) != *"home=$tmp/home" ]]; }
that "the Linux tests get a Home of the run's own" own_home
one_tree() { [ "$(git -C "$repo" worktree list | wc -l)" = 1 ]; }
that "the copy is removed" one_tree
that "the folder on the Mac is removed" test -z "$(ls "$tmp/machome")"
that "no tag without --tag" no_tags
that "the live tests get the gate's token where it is, and a temp folder of the run's own" \
	logged "^live tests: live=1 token=$tmp/home/claude.token codex= tmp=.*/t\$"
CODEX_HOME="$tmp/codex" all
that "codex is told where the person keeps it" logged "^live tests: .* codex=$tmp/codex "

all --only linux
is "a partial run is never green" 1 "# Hexaship release gate: NOT GREEN" "| mac: go test, boxes required | NOT RUN |  | left out by --only |" \
	"| live: claude job | NOT RUN |"
that "every step left out has its row" rows "NOT RUN" 13
gate --version 1.2.3
is "linux alone, with no Mac and no live repo, is not green" 1 "no --mac given" "no --live given"

FAKE_FAIL="go test" all
is "a failing test makes it red" 1 "# Hexaship release gate: NOT GREEN" "| linux: go test, boxes required | FAIL |" \
	"| linux: shellcheck | PASS |" "--- FAIL: TestThing"
clean_report() { [[ $(report) != *ghp_abc* && $(report) != *"the token was"* ]]; }
that "no token and no log text in the report" clean_report
FAKE_FAIL=test-release all --tag
is "--tag refuses when a step fails" 1 "| linux: release script | FAIL |"
that "--tag names the failing step" said "FAIL: linux: release script"
that "no tag after a red run" no_tags

all --only linux --tag
is "--tag with --only is refused at the start" 2
that "before any step runs" not_logged '^go '
gate --version 1.2.3 --live owner/repo --home "$tmp/home" --tag
is "--tag without --mac is refused at the start" 2
gate --version 1.2.3 --mac mac --tag
is "--tag without --live is refused at the start" 2
that "no tag from any of them" no_tags

mkdir -p "$tmp/me/.hexaship"
ln -s "$tmp/me/.hexaship" "$tmp/link"
for h in "$tmp/me/.hexaship" "$tmp/link"; do
	HOME="$tmp/me" gate --version 1.2.3 --live owner/repo --home "$h"
	is "the person's own Hexaship Home is refused (${h##*/})" 2
done
HEXASHIP_HOME="$tmp/own" gate --version 1.2.3 --live owner/repo --home "$tmp/own"
is "the Home that HEXASHIP_HOME names is refused" 2

FAKE_SKIP=TestBox/walls all
is "a test that may not skip makes it red" 1 "| linux: go test, boxes required | FAIL | " "| mac: go test, boxes required | FAIL | " \
	"tests were skipped that may not be: TestBox/walls" "- TestBox/walls (NOT ALLOWED)" "- TestLiveStop"
for name in TestExportCaseTwinsWithTheRealProbe TestProxyUnderALongTempFolder TestInstallFetchesGo TestExportKeepsCaseTwinsOnACaseSensitiveDisk; do
	FAKE_SKIP=$name all
	is "$name may skip on a Mac, not on Linux" 1 "| linux: go test, boxes required | FAIL | " "| mac: go test, boxes required | PASS |"
done
FAKE_SILENT=other all
is "a package whose tests never started is red" 1 "no test ran in: example.invalid/other"

FAKE_LIVE_SKIP=TestLiveClaudeToolList all
is "a security test that skips is red" 1 "| live: tests with real agents | FAIL | " "did not pass: TestLiveClaudeToolList" \
	"| live: claude job | PASS |"
FAKE_LIVE_MISSING=TestLiveCodexHasNoWebOrApps all
is "a security test that is gone is red" 1 "did not pass: TestLiveCodexHasNoWebOrApps"
mv "$tmp/home/claude.token" "$tmp/token.kept"
all
is "a gate Home with no claude token is red" 1 "the gate's Home has no claude.token"
mv "$tmp/token.kept" "$tmp/home/claude.token"

for how in empty nopr; do
	FAKE_SHOW=$how all
	want="show j-claude did not answer with the job"
	[ "$how" = empty ] || want="there is no pull request"
	is "a show answer that is $how is red" 1 "| live: claude job | FAIL | " "$want"
	that "and both jobs are still rejected ($how)" rejected_both
done

FAKE_BUILD=silent all
is "a build that was cut off is red" 1 "| live: claude job | FAIL | " "build ended with exit 124"
that "and its job is found by its request and rejected" rejected_both
FAKE_BUILD=silent FAKE_STATUS=fail all
is "a job that cannot be looked up is said so" 1 "look in owner/repo for an open pull request"
that "and said again at the end" said "The claude job could not be looked up"

# Stopped from outside in the middle of a live job: TERM to the whole process group, as closing a session does.
: >"$tmp/log"
rm -f "$tmp"/request-* "$tmp/building"
FAKE_BUILD=slow controls
PATH="$tmp/bin:$PATH" HEXASHIP_GATE_MAC_PATH="$tmp/macbin" setsid bash "$repo/scripts/release-gate.sh" \
	--version 1.2.3 --live owner/repo --home "$tmp/home" >"$tmp/stopped.log" 2>&1 &
pid=$!
for _ in $(seq 100); do
	[ ! -e "$tmp/building" ] || break
	sleep 0.1
done
kill -TERM -- "-$pid"
code=0
wait "$pid" || code=$?
out=$(cat "$tmp/stopped.log")
that "a stopped run does not exit 0" test "$code" = 143
that "a stopped run rejects the job it started" logged '^hexaship reject j-claude '
that "a stopped run leaves no report" test -z "$(report)"
that "a stopped run removes its copy" one_tree

FAKE_MAC_OS=Linux all
is "a host that is not a Mac fails, and nothing after it runs there" 1 "| mac: reach the Mac | FAIL |" "this is not a Mac" \
	"| mac: go test, boxes required | NOT RUN |" "| live: codex job | PASS |"
FAKE_MAC_ARCH=x86_64 all
is "a shell under Rosetta on the Mac fails" 1 "| mac: reach the Mac | FAIL |" "runs under Rosetta"
FAKE_GOHOSTARCH=amd64 all
is "an Intel Go on the Mac fails" 1 "| mac: reach the Mac | FAIL |" "Go on the Mac is built for amd64"

FAKE_REVIEWER="claude (m)" all
is "a job that reviewed its own work is red" 1 "| live: claude job | FAIL | " "the reviewer is the builder" "| live: codex job | PASS |"
that "a failing job is rejected too" rejected_both

echo '{"Approve_For_Me": {"on": true, "said": "yes", "date": "2026-01-01T00:00:00Z"}}' >"$tmp/home/config.json"
all
is "Approve for me in the gate's Home stops the live jobs" 1 "| live: the gate's Home | FAIL |" "| live: claude job | NOT RUN |"
that "no job is started then" not_logged '^hexaship build'
rm "$tmp/home/config.json"

git -C "$repo" commit -q --allow-empty -m "not pushed"
all --tag
is "--tag refuses a commit that is not on origin/main" 2
that "and says so" said "is not origin/main"
that "no tag off main" no_tags
git -C "$repo" push -q origin main

all --tag
is "--tag after a green run on origin/main" 0 "# Hexaship release gate: GREEN"
that "it prints the push for the person" said "git push origin v1.2.3"
annotated() {
	[ "$(git -C "$repo" cat-file -t v1.2.3 2>/dev/null)" = tag ] &&
		[[ $(git -C "$repo" cat-file -p v1.2.3) == *"| live: codex job | PASS |"* ]]
}
that "the tag is annotated and holds the verdict table" annotated
that "the tag is not pushed" test -z "$(git -C "$tmp/origin.git" tag)"
all --tag
is "--tag refuses a version that is tagged already" 2
git -C "$repo" tag -d v1.2.3 >/dev/null
rm -rf "${repo:?}/dist" # the reports of earlier commits: report() reads every one

# ---- the Mac run by hand: scripts/release-gate-mac.sh writes the file, --mac-result reads it

# The two scripts must judge alike: the lines they share are the same, letter for letter.
shared() { # shared <file>
	sed -n -E "/^[[:space:]]*(mac_path|live_tests|allow_linux|allow_mac|has_tests)=/p; /^[[:space:]]*clean_env='/,/^[[:space:]]*}'\$/p" \
		"$1" | sed 's/^[[:space:]]*//'
}
same_lines() {
	[ "$(shared "$root/scripts/release-gate.sh" | grep -cE '^(mac_path|live_tests|allow_linux|allow_mac|has_tests|clean_env)=')" = 6 ] &&
		[ "$(shared "$root/scripts/release-gate.sh")" = "$(shared "$root/scripts/release-gate-mac.sh")" ]
}
that "the Mac script's allow lists, PATH and clean environment are the gate's" same_lines

sha=$(git -C "$repo" rev-parse HEAD)
git -C "$repo" archive --format=tar.gz --prefix="hexaship-$sha/" -o "$tmp/src.tar.gz" "$sha"
mkdir "$tmp/byhand"
file=$tmp/byhand/hexaship-mac-${sha:0:12}.txt
# mac_script: runs it as a person on the pretend Mac would. Sets out and code.
mac_script() {
	: >"$tmp/log"
	rm -f "$tmp/machine-up"
	controls
	code=0
	out=$(HOME="$tmp/byhand" PATH="$tmp/bin:$PATH" HEXASHIP_GATE_MAC_PATH="$tmp/macbin" "${TEST_BASH:-bash}" "$root/scripts/release-gate-mac.sh" "${1:-$sha}" 2>&1) ||
		code=$?
}
# with <file>: the whole gate, the Mac from that file.
with() {
	local f=$1
	shift
	gate --version 1.2.3 --mac-result "$f" --live owner/repo --home "$tmp/home" "$@"
}
short_lines() { [ -z "$(awk 'length > 69' <<<"$out")" ]; }
only_the_file() { [ "$(ls -A "$tmp/byhand")" = "${file##*/}" ]; }

mac_script
that "the Mac script passes" test "$code" = 0
that "and says so, and to send the file back" said $'PASS\nSend this file back.'
that "its screen lines are short" short_lines
that "it leaves the result file and nothing else" only_the_file
that "it builds the image and requires the boxes" logged '^podman build -q --pull=always -t localhost/pretend-box:1 build/box$'
in_file() { grep -qx -- "$1" "$file"; }
that "the file names the commit at both ends" in_file "END $sha"
that "the file holds the tests" in_file "TEST pass example.invalid/good TestOne"
that "the file holds no test output" test -z "$(grep -E 'SKIP|a line that is not' "$file")"
cp "$file" "$tmp/good.txt"

with "$tmp/good.txt"
is "a good result file is green" 0 "# Hexaship release gate: GREEN" "| mac: reach the Mac | PASS |" \
	"| mac: go test, boxes required | PASS |" "| mac: install script, the Mac's bash | PASS |" "- Mac: run by hand " \
	"15.0, arm64; go version go1.0" "### mac"
that "one row for each step from a file too" rows PASS 24
that "nothing goes over ssh then" not_logged '^ssh '
sed 's/$/\r/' "$tmp/good.txt" >"$tmp/mail.txt"
printf '\r\n' >>"$tmp/mail.txt"
with "$tmp/mail.txt"
is "a file that went through an email still reads" 0 "# Hexaship release gate: GREEN"

# refused <what> <text of the refusal> <sed expression that spoils the good file>
refused() {
	sed -E "$3" "$tmp/good.txt" >"$tmp/spoilt.txt"
	with "$tmp/spoilt.txt"
	is "$1 is refused" 2
	that "and says why ($1)" said "$2"
	that "before anything runs ($1)" not_logged '^go '
}
refused "a file for another commit" "for another commit" "s/$sha/$(printf '%040d' 0)/"
refused "a file with no END line" "it is cut off" '/^END /d'
refused "a file of another format" "unknown format" 's/^hexaship-mac-result 1$/hexaship-mac-result 2/'
refused "a line broken in two" "unknown format, at the line" 's/^(TEST pass) /\1\n/'
refused "a step that is there twice" "there twice: test" 's/^(STEP test .*)$/\1\n\1/'

# spoilt <what> <sed expression> [text the report must hold]...: the gate must not be green.
spoilt() {
	local what=$1
	sed -E "$2" "$tmp/good.txt" >"$tmp/spoilt.txt"
	shift 2
	with "$tmp/spoilt.txt"
	is "$what" 1 "# Hexaship release gate: NOT GREEN" "$@"
}
spoilt "a failed test in the file is red" 's/^TEST pass (.*good) TestOne$/TEST fail \1 TestOne/' \
	"| mac: go test, boxes required | FAIL | " "failed: TestOne" "--- FAIL: TestOne"
spoilt "a skip that is not allowed is red" 's/^(END .*)$/TEST skip example.invalid\/good TestBox\/walls\n\1/' \
	"tests were skipped that may not be: TestBox/walls" "- TestBox/walls (NOT ALLOWED)"
spoilt "a NORAN line is red" 's/^(END .*)$/NORAN example.invalid\/other\n\1/' "no test ran in: example.invalid/other"
spoilt "a package left out of the file is red" '/^TEST [a-z]+ example.invalid\/other /d' "no test ran in: example.invalid/other"
spoilt "a failed step is red" 's/^STEP vet 0 /STEP vet 1 /' "| mac: go vet | FAIL | " "exit 1 on the Mac"
spoilt "go test ending badly is red" 's/^STEP test 0 /STEP test 1 /' "| mac: go test, boxes required | FAIL | " "ended with exit 1"
spoilt "a step that is not in the file is red" '/^STEP install /d' "| mac: install script, the Mac's bash | NOT RUN |  | not in the result file |"
spoilt "an x86_64 Mac is red" 's/^arch .*/arch x86_64/' "| mac: reach the Mac | FAIL | " "not arm64"
spoilt "a run under Rosetta is red" 's/^translated 0$/translated 1/' "| mac: reach the Mac | FAIL | " "Rosetta"
spoilt "an Intel Go is red" 's/^gohostarch .*/gohostarch amd64/' "Go on the Mac is built for amd64"
sed -E 's/^(END .*)$/TEST skip example.invalid\/good TestInstallFetchesGo\n\1/' "$tmp/good.txt" >"$tmp/skips.txt"
with "$tmp/skips.txt"
is "a skip that a Mac is allowed passes" 0 "# Hexaship release gate: GREEN" "- TestInstallFetchesGo"

FAKE_FAIL="go test" mac_script
that "a failing test fails the Mac script" test "$code" = 1
that "and names it" said "failed: TestThing"
that "and the file holds it, without its output" in_file "TEST fail example.invalid/good TestThing"
that "no test output or token in the file" test -z "$(grep -E 'ghp_|the token was' "$file")"
with "$file"
is "that file makes the gate red" 1 "| mac: go test, boxes required | FAIL | " "failed: TestThing"
FAKE_SILENT=other mac_script
that "a package with no test run fails the Mac script" said "no test ran in: example.invalid/other"
that "and the file says NORAN" in_file "NORAN example.invalid/other"
FAKE_SKIP=TestBox/walls mac_script
that "a skip that is not allowed fails the Mac script" said "skipped, not allowed: TestBox/walls"
FAKE_SKIP=TestInstallFetchesGo mac_script
that "an allowed Mac skip passes the Mac script" test "$code" = 0
FAKE_FAIL=test-install-mac mac_script
that "a failing install script fails the Mac script" said "failed step: install"
FAKE_PODMAN_DOWN=1 mac_script
that "a stopped podman machine is started, and said" said "starting the podman machine"
FAKE_TRANSLATED=1 mac_script
that "the Mac script refuses Rosetta" said "runs under Rosetta"
FAKE_MAC_OS=Linux mac_script
that "and a computer that is not a Mac" said "This is not a Mac."
mac_script main
that "and anything but a full commit" test "$code" = 2
that "no temporary folder is left on the Mac" test -z "$(find "$tmp/byhand" -maxdepth 1 -name 'hxgate.*')"

# ---- the Mac left out by a person

gate --version 1.2.3 --mac mac --skip-mac "no way in" --live owner/repo --home "$tmp/home"
is "--skip-mac with --mac is refused" 2
gate --version 1.2.3 --mac-result "$tmp/good.txt" --skip-mac "no way in"
is "--skip-mac with --mac-result is refused" 2
gate --version 1.2.3 --skip-mac "  "
is "--skip-mac with no reason is refused" 2
gate --version 1.2.3 --skip-mac --tag
is "--skip-mac that swallows an option is refused" 2
FAKE_FAIL="go test" gate --version 1.2.3 --skip-mac "no way in" --live owner/repo --home "$tmp/home" --tag
is "--skip-mac does not excuse a failing step" 1 "# Hexaship release gate: NOT GREEN"
that "and makes no tag" no_tags
gate --version 1.2.3 --skip-mac "no way in"
is "--skip-mac does not excuse the live part" 1 "# Hexaship release gate: NOT GREEN"
gate --version 1.2.3 --skip-mac "no way in" --live owner/repo --home "$tmp/home" --tag
is "--skip-mac is green without the Mac, and says whose call" 0 "# Hexaship release gate: GREEN WITHOUT MAC (decision: no way in)" \
	"| mac: reach the Mac | NOT RUN |  | decision: no way in |" "| mac: go test, boxes required | NOT RUN |  | decision: no way in |" \
	"- Mac: NOT TESTED on a Mac (decision: no way in)"
that "eight Mac rows are not run" rows "NOT RUN" 8
that "the tag states the decision" grep -q "Release gate GREEN WITHOUT MAC (decision: no way in) on" <<<"$(git -C "$repo" cat-file -p v1.2.3)"
exit "$failed"
