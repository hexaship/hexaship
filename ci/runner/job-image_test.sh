#!/bin/bash
# The pull request slots' job script and an image without the fork guard: the real script, with stand-ins for podman and
# sleep. No image or container is touched. Run: bash ci/runner/job-image_test.sh
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
mkdir -p "$dir/bin" "$dir/spool/quick"
# "image inspect" prints STUB_LABEL and STUB_ENTRY; STUB_LABEL unset, the image is missing. STUB_LATER, when set, is the
# label from the second inspect on: an image replaced while the slot runs. Every call is written down.
cat > "$dir/bin/podman" <<'STUB'
#!/bin/sh
echo "$1 $2" >> "$STUB_LOG"
if [ "$1" = image ]; then
  [ -n "${STUB_LABEL+set}" ] || exit 125
  label=$STUB_LABEL
  [ "$(grep -c '^image ' "$STUB_LOG")" = 1 ] || label=${STUB_LATER-$label}
  echo "$label ${STUB_ENTRY-[\"/usr/local/bin/hexaship-ci-entry\"]}"
fi
[ "$1" != run ] || cat > /dev/null
STUB
# The wait after a refusal returns at once. The script otherwise loops for ever: its wait on an empty spool ends it here,
# with a status of its own.
cat > "$dir/bin/sleep" <<'STUB'
#!/bin/sh
echo "sleep $1" >> "$STUB_LOG"
[ "$1" = 60 ] || exit 99
STUB
chmod +x "$dir/bin/podman" "$dir/bin/sleep"
failed=0

# check <run|refuse> <name> [VAR=value ...], with one runner config waiting.
check() {
  local want=$1 name=$2 out code=0 got
  shift 2
  : > "$dir/log"
  echo config > "$dir/spool/quick/ci-1.jit"
  out=$(env -i PATH="$dir/bin:$PATH" SPOOL="$dir/spool" STUB_LOG="$dir/log" "$@" \
    timeout 20 bash "$here/host/hexaship-ci-job" quick-1 2>&1) || code=$?
  if [ "$code" = 99 ] && grep -q '^run ' "$dir/log"; then got=run
  elif [ "$code" = 1 ] && ! grep -q '^run ' "$dir/log" && [ -e "$dir/spool/quick/ci-1.jit" ] &&
    grep -qx 'sleep 60' "$dir/log" &&
    [[ $out == *"runner image has no fork guard: rebuild with sudo bash ci/runner/host/install.sh"* ]]; then got=refuse
  else got="exit $code"
  fi
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: want $want, got $got: $out"; failed=1; fi
}

check run "image with the guard's label and entry" STUB_LABEL=1
check refuse "image without the label" STUB_LABEL=
check refuse "another entry point" STUB_LABEL=1 'STUB_ENTRY=["/entrypoint.sh"]'
check refuse "no entry point" STUB_LABEL=1 STUB_ENTRY=null
check refuse "no image"
check refuse "image replaced after the start" STUB_LABEL=1 STUB_LATER=

# The stand-in cannot tell what a real image would hold: the files it is built from must still say what the script expects.
has() {
  if grep -qxF "$2" "$here/$1"; then echo "ok   $1: $2"; else echo "FAIL $1: no line: $2"; failed=1; fi
}
has Containerfile 'LABEL hexaship.fork-guard=1'
has Containerfile 'COPY fork-guard.sh /usr/local/bin/hexaship-ci-fork-guard.sh'
has Containerfile 'COPY entry.sh /usr/local/bin/hexaship-ci-entry'
has Containerfile 'ENTRYPOINT ["/usr/local/bin/hexaship-ci-entry"]'
has entry.sh 'export ACTIONS_RUNNER_HOOK_JOB_STARTED=/usr/local/bin/hexaship-ci-fork-guard.sh'

# The minter: what the pull request slots' runners register, and no other label. gh is a stand-in.
cat > "$dir/bin/gh" <<'STUB'
#!/bin/sh
echo "$*" >> "$STUB_LOG"
case "$*" in *generate-jitconfig*) echo config ;; esac
STUB
chmod +x "$dir/bin/gh"
mkdir -p "$dir/mint/quick"
env -i PATH="$dir/bin:$PATH" ROOT="$dir/mint" BOXES_SPOOL="$dir/none" RELEASE_SPOOL="$dir/none" POOL_QUICK=1 STUB_LOG="$dir/gh" \
  timeout 20 bash "$here/host/hexaship-ci-mint" >/dev/null 2>&1 || true
labels=$(grep -oE 'labels\[\]=[^ ]+' "$dir/gh" | tr '\n' ' ' || true)
if [ "$labels" = "labels[]=self-hosted labels[]=hexaship-ci " ]; then echo "ok   minter: the pull request slots' labels"
else echo "FAIL minter: the pull request slots' labels: $labels"; failed=1
fi
exit $failed
