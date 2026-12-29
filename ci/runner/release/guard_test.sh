#!/bin/bash
# The release slot's guard with a fake job environment. Run: bash ci/runner/release/guard_test.sh
set -euo pipefail
guard=$(cd "$(dirname "$0")" && pwd)/guard.sh
wf=hexaship/hexaship/.github/workflows/release.yml@refs/tags/v0.1.0
good=(GITHUB_REPOSITORY=hexaship/hexaship GITHUB_EVENT_NAME=push GITHUB_REF=refs/tags/v0.1.0
  "GITHUB_WORKFLOW_REF=$wf" GITHUB_SHA=abc GITHUB_WORKFLOW_SHA=abc GITHUB_JOB=release)
failed=0

# check <pass|refuse> <name> [VAR=value ...]: the guard with the good environment, changed by the given values. stop_runner is
# replaced, so that the test sees whether the runner would have been killed without killing anything.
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

check pass "push of a tag v0.1.0"
check pass "push of a pre-release tag" GITHUB_REF=refs/tags/v0.2.0-rc.1 GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/release.yml@refs/tags/v0.2.0-rc.1
check refuse "a tag that is not v*" GITHUB_REF=refs/tags/x1 GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/release.yml@refs/tags/x1
check refuse "the bare tag v" GITHUB_REF=refs/tags/v GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/release.yml@refs/tags/v
check refuse "push to main" GITHUB_REF=refs/heads/main GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/release.yml@refs/heads/main
check refuse "a branch named v1" GITHUB_REF=refs/heads/v1 GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/release.yml@refs/heads/v1
check refuse "pull request" GITHUB_EVENT_NAME=pull_request GITHUB_REF=refs/pull/1/merge
check refuse "manual dispatch" GITHUB_EVENT_NAME=workflow_dispatch
check refuse "schedule" GITHUB_EVENT_NAME=schedule
check refuse "another workflow file" GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/ci.yml@refs/tags/v0.1.0
check refuse "the workflow file from another ref" GITHUB_WORKFLOW_REF=hexaship/hexaship/.github/workflows/release.yml@refs/heads/x
check refuse "the workflow file from another commit" GITHUB_WORKFLOW_SHA=def
check refuse "no commit" GITHUB_SHA= GITHUB_WORKFLOW_SHA=
check refuse "another job" GITHUB_JOB=other
check refuse "another repository" GITHUB_REPOSITORY=someone/hexaship
check refuse "no variables" GITHUB_REPOSITORY= GITHUB_EVENT_NAME= GITHUB_REF= GITHUB_WORKFLOW_REF= GITHUB_JOB=

# Run as the runner runs it (bash -e <hook>), outside a slot container: refused, and nothing is killed.
if [ ! -e /etc/hexaship-ci-release-slot ]; then
  if env -i PATH="$PATH" GITHUB_EVENT_NAME=pull_request bash -e "$guard" >/dev/null; then echo "FAIL run as a hook: passed"; failed=1; else echo "ok   run as a hook, refused"; fi
  if env -i PATH="$PATH" "${good[@]}" bash -e "$guard" >/dev/null; then echo "ok   run as a hook, passed"; else echo "FAIL run as a hook: refused"; failed=1; fi
fi
exit $failed
