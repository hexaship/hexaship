#!/bin/bash
# Fork pull requests and our own runners: the quick slots' guard with a fake job environment, and ci.yml's runs-on.
# Needs jq. Run: bash ci/runner/fork-guard_test.sh
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
guard=$here/fork-guard.sh
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
echo '{"pull_request":{"head":{"repo":{"full_name":"hexaship/hexaship"}}}}' > "$dir/own.json"
echo '{"pull_request":{"head":{"repo":{"full_name":"someone/hexaship"}}}}' > "$dir/fork.json"
echo '{"pull_request":{"head":{"repo":null}}}' > "$dir/gone.json"
echo 'not json' > "$dir/bad.json"
good=(GITHUB_REPOSITORY=hexaship/hexaship GITHUB_EVENT_NAME=pull_request "GITHUB_EVENT_PATH=$dir/own.json")
failed=0

# check <pass|refuse> <name> [VAR=value ...], as in boxes/guard_test.sh.
check() {
  local want=$1 name=$2 out code=0 got
  shift 2
  # shellcheck disable=SC2016 # expanded by the inner bash
  out=$(env -i PATH="$PATH" "${good[@]}" "$@" bash -c 'source "$1"; sleep() { :; }; stop_runner() { echo STOPPED; }; guard' _ "$guard" 2>&1) || code=$?
  if [ "$code" = 0 ] && [[ $out != *STOPPED* ]]; then got=pass
  elif [ "$code" != 0 ] && [[ $out == *STOPPED* ]]; then got=refuse
  else got="exit $code without the matching stop"
  fi
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: want $want, got $got: $out"; failed=1; fi
}

check pass "pull request from this repository"
check pass "push" GITHUB_EVENT_NAME=push GITHUB_EVENT_PATH=
check pass "manual run" GITHUB_EVENT_NAME=workflow_dispatch GITHUB_EVENT_PATH=
check refuse "pull request from a fork" "GITHUB_EVENT_PATH=$dir/fork.json"
check refuse "review on a fork's pull request" GITHUB_EVENT_NAME=pull_request_review "GITHUB_EVENT_PATH=$dir/fork.json"
check refuse "fork was deleted" "GITHUB_EVENT_PATH=$dir/gone.json"
check refuse "event file not JSON" "GITHUB_EVENT_PATH=$dir/bad.json"
check refuse "no event file" GITHUB_EVENT_PATH=
check refuse "another event" GITHUB_EVENT_NAME=issue_comment
check refuse "no variables" GITHUB_REPOSITORY= GITHUB_EVENT_NAME= GITHUB_EVENT_PATH=
check refuse "the release job of a pushed tag" GITHUB_EVENT_NAME=push GITHUB_EVENT_PATH= GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/release.yml@refs/tags/v0.1.0
check refuse "the release workflow from a branch" GITHUB_EVENT_NAME=push GITHUB_EVENT_PATH= GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/release.yml@refs/heads/x
check pass "ci.yml on a push" GITHUB_EVENT_NAME=push GITHUB_EVENT_PATH= GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/ci.yml@refs/heads/main

# Run as the runner runs it (bash -e <hook>), outside a slot container: refused, and nothing is killed.
if [ ! -e /etc/hexaship-ci-slot ]; then
  if env -i PATH="$PATH" "${good[@]}" "GITHUB_EVENT_PATH=$dir/fork.json" bash -e "$guard" >/dev/null; then echo "FAIL run as a hook: passed"; failed=1; else echo "ok   run as a hook, refused"; fi
  if env -i PATH="$PATH" "${good[@]}" bash -e "$guard" >/dev/null; then echo "ok   run as a hook, passed"; else echo "FAIL run as a hook: refused"; failed=1; fi
fi

# ci.yml runs pull requests, forks' too: every job must ask for a GitHub-hosted runner and none of ours. None may have an
# "if:" (a skipped required check counts as passed), and the two checks the branch rules require must be there.
ci=$here/../../.github/workflows/ci.yml
jobs=$(grep -cE '^  [A-Za-z0-9_-]+:$' <(sed -n '/^jobs:/,$p' "$ci") || true)
hosted=$(grep -cE '^    runs-on: (ubuntu|macos)-[0-9]+(\.[0-9]+)?(-arm)?$' "$ci" || true)
if [ "$jobs" -gt 0 ] && [ "$jobs" = "$hosted" ]; then echo "ok   ci.yml: every job is on a GitHub-hosted runner"; else echo "FAIL ci.yml: $hosted of $jobs jobs ask for a GitHub-hosted runner"; failed=1; fi
if grep -qE '^    if:' "$ci"; then echo "FAIL ci.yml: a job has an if:"; failed=1; else echo "ok   ci.yml: no job can be skipped"; fi
for job in test install; do
  if grep -qx "  $job:" "$ci"; then echo "ok   ci.yml: the job $job"; else echo "FAIL ci.yml: no job $job, which the branch rules require"; failed=1; fi
done
exit $failed
