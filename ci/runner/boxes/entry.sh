#!/bin/bash
# Entry of the boxes slot's job container. Starts as root of the container's own user namespace (an unprivileged user on the
# host), and everything from the runner on runs as the podman user. Like ../entry.sh: stdin is a single-use runner config,
# the container runs exactly one job and exits.
set -euo pipefail

# The boxes inside the job need memory, cpu and process limits, so the container's own cgroup is handed to the podman user:
# every process moves into a leaf, the controllers go on for children, and the podman user may make children of its own.
delegate_cgroup() {
  local cg=/sys/fs/cgroup p c
  for c in cpu memory pids; do
    grep -qw "$c" "$cg/cgroup.controllers" || { echo "the $c cgroup controller is not delegated to this container" >&2; exit 2; }
  done
  mkdir -p "$cg/job"
  while read -r p; do echo "$p" > "$cg/job/cgroup.procs" 2>/dev/null || true; done <<<"$(cat "$cg/cgroup.procs")"
  echo "+cpu +memory +pids" > "$cg/cgroup.subtree_control"
  chown podman:podman "$cg" "$cg/cgroup.procs" "$cg/cgroup.subtree_control" "$cg/cgroup.threads" \
    "$cg/job" "$cg/job/cgroup.procs" "$cg/job/cgroup.subtree_control" "$cg/job/cgroup.threads"
}

# Storage for the podman inside the job: overlay, with a fixed place so that a test's fake HOME does not move it.
# It is new in every container and gone with it.
storage() {
  install -d -o podman -g podman /home/podman/.config/containers /home/podman/.local/share/containers
  install -d -m 0700 -o podman -g podman /tmp/podman-run
  cat > /home/podman/.config/containers/storage.conf <<'CONF'
[storage]
driver = "overlay"
graphroot = "/home/podman/.local/share/containers/storage"
runroot = "/tmp/podman-run/containers"
[storage.options.overlay]
mount_program = "/usr/bin/fuse-overlayfs"
CONF
}

cfg=$(cat)
[ -n "$cfg" ] || { echo "no runner config on stdin" >&2; exit 2; }
delegate_cgroup
storage
export ACTIONS_RUNNER_HOOK_JOB_STARTED=/usr/local/bin/hexaship-ci-boxes-guard.sh
cd /home/podman/runner
# The config goes in the environment, not on the command line, where ps would show it. The runner reads it and takes it
# out of its own environment before it starts a job.
export ACTIONS_RUNNER_INPUT_JITCONFIG=$cfg
exec setpriv --reuid=podman --regid=podman --init-groups \
  env HOME=/home/podman USER=podman LOGNAME=podman XDG_RUNTIME_DIR=/tmp/podman-run ./run.sh
