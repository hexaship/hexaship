#!/bin/bash
# Entry of the release slot's job container. Like ../entry.sh: stdin is a single-use runner config, the container runs
# exactly one job and exits.
set -euo pipefail
cfg=$(cat)
[ -n "$cfg" ] || { echo "no runner config on stdin" >&2; exit 2; }
cd /home/podman/runner
# The config goes in the environment, not on the command line, where ps would show it. The runner reads it and takes it
# out of its own environment before it starts a job.
export ACTIONS_RUNNER_INPUT_JITCONFIG=$cfg
# Refuses everything but the release job of a pushed tag, before any step of it runs.
export ACTIONS_RUNNER_HOOK_JOB_STARTED=/usr/local/bin/hexaship-ci-release-guard.sh
exec ./run.sh
