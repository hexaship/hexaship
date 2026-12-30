#!/usr/bin/env bash
# scripts/release-gate.sh's own logic, offline and in seconds: a pretend repo whose other scripts are stand-ins, and stand-ins
# for go, gofmt, podman, gh, ssh and the hexaship program. No tests are run, no box is made and nothing leaves this computer.
# Needs git, jq and GNU sed (Linux).
# shellcheck disable=SC2016,SC2329 # the stand-ins expand their own variables; checks are called through "that"
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp:?}"' EXIT
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export FAKE="$tmp"
unset FAKE_FAIL FAKE_REVIEWER FAKE_MAC_OS
failed=0

mkdir -p "$tmp/bin" "$tmp/macbin" "$tmp/machome" "$tmp/home"

stand_in() { # stand_in <file> <script>
	printf '#!/usr/bin/env bash\n%s\n' "$2" >"$1"
	chmod +x "$1"
}

# FAKE_FAIL names what fails: "go test", or a script of the pretend repo.
stand_in "$tmp/bin/go" 'echo "go $*" >>"$FAKE/log"
case $1 in
version) echo "go version go1.0 linux/amd64" ;;
test)
	[ "${HEXASHIP_REQUIRE_BOX:-}" = 1 ] || { echo "FAIL  no box required"; exit 1; }
	if [ "${FAKE_FAIL:-}" = "go test" ]; then
		printf -- "--- FAIL: TestThing (0.00s)\n    the token was ghp_abcdefghij1234567890\nFAIL\tpkg/bad ghp_abcdefghij1234567890\t0.1s\n"
		exit 1
	fi
	printf "ok  \tpkg/good\t0.1s\n" ;;
build)
	while [ $# -gt 0 ]; do [ "$1" != -o ] || { cp "$FAKE/hexaship" "$2"; exit 0; }; shift; done ;;
esac'
stand_in "$tmp/bin/gofmt" 'exit 0'
stand_in "$tmp/bin/podman" 'echo "podman $*" >>"$FAKE/log"
[ "$1" != --version ] || echo "podman version 0.0"'
stand_in "$tmp/bin/gh" 'echo "gh $*" >>"$FAKE/log"
[ "$1 $2" = "repo clone" ] && git init -q "$4"'
# ssh runs the command here, as the pretend Mac: its own HOME and, first on the PATH, its own tools.
stand_in "$tmp/bin/ssh" 'while [ "$1" = -o ]; do shift 2; done
shift
echo "ssh $*" >>"$FAKE/log"
HOME="$FAKE/machome" exec bash -c "$*"'

stand_in "$tmp/macbin/uname" 'case ${1:-} in -m) echo arm64 ;; *) echo "${FAKE_MAC_OS:-Darwin}" ;; esac'
stand_in "$tmp/macbin/sw_vers" 'echo 15.0'
for t in go gofmt podman; do cp "$tmp/bin/$t" "$tmp/macbin/$t"; done

# The candidate program: what `go build` above "builds". The answers have the shape internal/cli/releasegate_test.go checks.
stand_in "$tmp/hexaship" 'echo "hexaship $* home=$HEXASHIP_HOME" >>"$FAKE/log"
case $1 in
build)
	tool=$4
	echo "$tool" >"$FAKE/tool"
	printf "{\"id\":\"j-%s\",\"state\":\"needs_you\"}\n" "$tool"
	exit 3 ;;
show)
	tool=${2#j-}
	other=codex
	[ "$tool" = claude ] || other=claude
	jq -n --arg id "$2" --arg tool "$tool" --arg reviewer "${FAKE_REVIEWER:-$other (m)}" "{id: \$id, state: \"needs_you\",
		need: \"approval\", builder: \$tool, pr: 7, pr_url: (\"https://example.invalid/pull/\" + \$tool), head: \"abc\",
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
cp "$root/scripts/release-gate.sh" "$root/scripts/release-gate-job.jq" "$repo/scripts/"
for s in ci-shellcheck test-install-mac test-install-release test-release test-release-gate release; do
	printf 'echo "ok    %s"\n[ "${FAKE_FAIL:-}" != %s ] || { echo "FAIL  %s broke"; exit 1; }\n' "$s" "$s" "$s" >"$repo/scripts/$s.sh"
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
that "one row for each step" rows PASS 23
that "both jobs are rejected" rejected_both
that "no job is approved" not_logged '^hexaship approve'
that "jobs use the gate's Home" logged "^hexaship build .* --with codex --wait --json home=$tmp/home\$"
that "the folder on the Mac is removed" test -z "$(ls "$tmp/machome")"
that "no tag without --tag" no_tags

all --only linux
is "a partial run is never green" 1 "# Hexaship release gate: NOT GREEN" "| mac: go test, boxes required | NOT RUN |  | left out by --only |" \
	"| live: claude job | NOT RUN |"
that "every step left out has its row" rows "NOT RUN" 12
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
is "--tag refuses a partial run" 1
that "no tag after a partial run" no_tags

FAKE_MAC_OS=Linux all
is "a host that is not a Mac fails, and nothing after it runs there" 1 "| mac: reach the Mac | FAIL |" "this is not a Mac" \
	"| mac: go test, boxes required | NOT RUN |" "| live: codex job | PASS |"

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
exit "$failed"
