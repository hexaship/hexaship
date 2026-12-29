#!/bin/bash
# Job-started hook of the release slot (see "The release job" in ci/runner/README.md). A release job has
# contents: write, so the slot runs only job "release" of release.yml, on a push of a tag v*. These variables are set by GitHub;
# a workflow's env: does not reach a hook. For a tag push GITHUB_WORKFLOW_REF ends in the tag, so it must equal GITHUB_REF.
# This does not check that the tag is on main: the workflow that runs is the tagged commit's own, and only people who can push
# tags can start it.
set -euo pipefail

REPO=hexaship/hexaship

allowed() {
  [ "${GITHUB_REPOSITORY:-}" = "$REPO" ] &&
    [ "${GITHUB_EVENT_NAME:-}" = push ] &&
    case ${GITHUB_REF:-} in refs/tags/v?*) true ;; *) false ;; esac &&
    [ "${GITHUB_WORKFLOW_REF:-}" = "$REPO/.github/workflows/release.yml@$GITHUB_REF" ] &&
    [ -n "${GITHUB_SHA:-}" ] && [ "${GITHUB_WORKFLOW_SHA:-}" = "$GITHUB_SHA" ] &&
    [ "${GITHUB_JOB:-}" = release ]
}

# A failed hook only marks the job failed: steps with "if: always()" would still run. So the runner itself is killed, and
# with it the container. Only inside the slot's container: anywhere else this would kill the caller's own processes.
stop_runner() {
  [ -e /etc/hexaship-ci-release-slot ] || return 0
  kill -KILL -1
}

guard() {
  if allowed; then
    echo "release slot: job release of release.yml on a push of $GITHUB_REF, going ahead"
    return 0
  fi
  echo "::error::release slot refused: only job 'release' of release.yml on a push of a tag v* may run here (got event=${GITHUB_EVENT_NAME:-?} ref=${GITHUB_REF:-?} workflow=${GITHUB_WORKFLOW_REF:-?} job=${GITHUB_JOB:-?})"
  sleep 3   # lets the line above reach the job log
  stop_runner
  return 1
}

# Run as a hook, not when the test sources it.
[ "${BASH_SOURCE[0]}" != "$0" ] || guard || exit 1
