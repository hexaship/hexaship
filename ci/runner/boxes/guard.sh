#!/bin/bash
# Job-started hook of the boxes slot. This slot can nest containers, so it runs only job "boxes" of main's own
# .github/workflows/boxes.yml, on a push to main. These variables are set by GitHub; a workflow's env: does not reach a hook.
# GITHUB_WORKFLOW_REF ending in @refs/heads/main means GitHub read the workflow file from main.
set -euo pipefail

REPO=hexaship/hexaship
WORKFLOW=$REPO/.github/workflows/boxes.yml@refs/heads/main

allowed() {
  [ "${GITHUB_REPOSITORY:-}" = "$REPO" ] &&
    [ "${GITHUB_EVENT_NAME:-}" = push ] &&
    [ "${GITHUB_REF:-}" = refs/heads/main ] &&
    [ "${GITHUB_WORKFLOW_REF:-}" = "$WORKFLOW" ] &&
    [ -n "${GITHUB_SHA:-}" ] && [ "${GITHUB_WORKFLOW_SHA:-}" = "$GITHUB_SHA" ] &&
    [ "${GITHUB_JOB:-}" = boxes ]
}

# A failed hook only marks the job failed: steps with "if: always()" would still run. So the runner itself is killed, and
# with it the container. Only inside the slot's container: anywhere else this would kill the caller's own processes.
stop_runner() {
  [ -e /etc/hexaship-ci-boxes-slot ] || return 0
  kill -KILL -1
}

guard() {
  if allowed; then
    echo "boxes slot: main's reviewed workflow on a push to main, going ahead"
    return 0
  fi
  echo "::error::boxes slot refused: only job 'boxes' of $WORKFLOW on a push to main may run here (got event=${GITHUB_EVENT_NAME:-?} ref=${GITHUB_REF:-?} workflow=${GITHUB_WORKFLOW_REF:-?} job=${GITHUB_JOB:-?})"
  sleep 3   # lets the line above reach the job log
  stop_runner
  return 1
}

# Run as a hook, not when the test sources it.
[ "${BASH_SOURCE[0]}" != "$0" ] || guard || exit 1
