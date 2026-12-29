#!/bin/bash
# Runs one GitHub Actions job from a just-in-time config passed on stdin, then exits.
# HEXASHIP_CI_KIND=quick: no fuse device and no box image, so podman inside uses plain vfs storage.
set -euo pipefail
case "${HEXASHIP_CI_KIND:-quick}" in
  quick) printf '[storage]\ndriver = "vfs"\n' > "$HOME/.config/containers/storage.conf" ;;
  *) echo "unknown kind" >&2; exit 2 ;;
esac
cfg=$(cat)
[ -n "$cfg" ] || { echo "no runner config on stdin" >&2; exit 2; }
cd /home/podman/runner
# The config goes in the environment, not on the command line, where ps would show it. The runner reads it and takes it
# out of its own environment before it starts a job.
export ACTIONS_RUNNER_INPUT_JITCONFIG=$cfg
# Refuses a pull request from a fork before any step of it runs.
export ACTIONS_RUNNER_HOOK_JOB_STARTED=/usr/local/bin/hexaship-ci-fork-guard.sh
exec ./run.sh
