#!/bin/bash
# Job-started hook of the quick slots: no code from a fork runs on this machine, and no release job on these slots.
# No workflow here sends a pull request to them (ci.yml runs on GitHub-hosted runners), but a fork can edit ci.yml in its own
# pull request.
# This file is in the job image, out of the fork's reach. These variables are set by GitHub; a workflow's env: does not reach a hook.
set -euo pipefail

allowed() {
  local head
  [ -n "${GITHUB_REPOSITORY:-}" ] || return 1
  # The release job has its own slot (release/guard.sh); a tag whose release.yml still asks for this one is refused.
  case "${GITHUB_WORKFLOW_REF:-}" in "$GITHUB_REPOSITORY/.github/workflows/release.yml@"*) return 1 ;; esac
  case "${GITHUB_EVENT_NAME:-}" in
    # Only someone who can write to this repository causes these, on code that is in it.
    push | workflow_dispatch | schedule | merge_group) return 0 ;;
    # A head repository that is missing (deleted fork) or cannot be read counts as a fork.
    pull_request*)
      head=$(jq -r '.pull_request.head.repo.full_name // empty' "${GITHUB_EVENT_PATH:-/nonexistent}" 2>/dev/null) || return 1
      [ "$head" = "$GITHUB_REPOSITORY" ]
      ;;
    *) return 1 ;;
  esac
}

# A failed hook only marks the job failed: steps with "if: always()" would still run. So the runner itself is killed, and
# with it the container. Only inside a slot's container: anywhere else this would kill the caller's own processes.
stop_runner() {
  [ -e /etc/hexaship-ci-slot ] || return 0
  kill -KILL -1
}

guard() {
  if allowed; then return 0; fi
  echo "::error::this runner refused the job: pull requests from forks and the release job do not run here (event=${GITHUB_EVENT_NAME:-?}). See ci/runner/README.md."
  sleep 3   # lets the line above reach the job log
  stop_runner
  return 1
}

# Run as a hook, not when the test sources it.
[ "${BASH_SOURCE[0]}" != "$0" ] || guard || exit 1
