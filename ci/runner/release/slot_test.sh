#!/bin/bash
# The release slot without a slot: the real job script and minter with stand-ins for podman, gh and sleep, and the lines that
# wire the guard. Nothing is installed; no image, container or GitHub call. Run: bash ci/runner/release/slot_test.sh
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
mkdir -p "$dir/bin" "$dir/spool"
failed=0
ok() { echo "ok   $1"; }
fail() { echo "FAIL $1"; failed=1; }

cat > "$dir/bin/podman" <<'STUB'
#!/bin/sh
echo "$*" >> "$STUB_LOG"
case " $* " in *" run "*) cat > "$STUB_LOG.stdin" ;; esac
STUB
cat > "$dir/bin/gh" <<'STUB'
#!/bin/sh
echo "$*" >> "$STUB_LOG"
case "$*" in *generate-jitconfig*) echo config ;; esac
STUB
# Both scripts loop for ever; these waits end them, with a status of their own. The job script waits 60s after a container
# that ended at once, the minter 20s after each round.
cat > "$dir/bin/sleep" <<'STUB'
#!/bin/sh
exit 99
STUB
chmod +x "$dir/bin/podman" "$dir/bin/gh" "$dir/bin/sleep"

# The job script: the waiting config goes to the container's stdin, and the container gets nothing extra.
echo config > "$dir/spool/ci-release-1.jit"
code=0
env -i PATH="$dir/bin:$PATH" SPOOL="$dir/spool" STUB_LOG="$dir/log" timeout 20 bash "$here/host/hexaship-ci-release-job" >/dev/null 2>&1 || code=$?
run=$(grep ' run ' "$dir/log" || true)
if [ "$code" = 99 ] && [ -n "$run" ] && [ "$(cat "$dir/log.stdin")" = config ] && [ ! -e "$dir/spool/ci-release-1.jit" ]; then
  ok "one config, one container"
else fail "one config, one container (exit $code): $run"
fi
extra='--cap-add|--privileged|--device|unmask|seccomp|--volume| -v |--mount|--network|--userns|--user |--pid '
if [ -n "$run" ] && ! grep -qE -- "$extra" <<<"$run"; then ok "no extra rights"; else fail "no extra rights: $run"; fi
for want in '--memory 4608m' '--memory-swap 4608m' '--pids-limit 4096' '--cgroups=split' 'localhost/hexaship-ci-release:1'; do
  if grep -qF -- "$want" <<<"$run"; then ok "container: $want"; else fail "container: no $want"; fi
done

# The minter: one config for the release spool, with these two labels and no other.
mkdir -p "$dir/mint"
code=0
env -i PATH="$dir/bin:$PATH" ROOT="$dir/none" BOXES_SPOOL="$dir/none" RELEASE_SPOOL="$dir/mint" STUB_LOG="$dir/gh" \
  timeout 20 bash "$here/host/hexaship-ci-mint" >/dev/null 2>&1 || code=$?
made=$(grep generate-jitconfig "$dir/gh" || true)
labels=$(grep -oE 'labels\[\]=[^ ]+' <<<"$made" | tr '\n' ' ' || true)
if [ "$code" = 99 ] && [ "$labels" = "labels[]=self-hosted labels[]=hexaship-ci-release " ] &&
  [ "$(find "$dir/mint" -name 'ci-release-*.jit' | wc -l)" = 1 ]; then
  ok "minter: one release config, its own labels"
else fail "minter (exit $code): $made"
fi

# The files that wire it together.
has() {
  if grep -qxF -- "$2" "$here/$1"; then ok "$1: $2"; else fail "$1: no line: $2"; fi
}
has release/entry.sh 'export ACTIONS_RUNNER_HOOK_JOB_STARTED=/usr/local/bin/hexaship-ci-release-guard.sh'
has release/Containerfile 'COPY guard.sh /usr/local/bin/hexaship-ci-release-guard.sh'
has release/Containerfile 'COPY entry.sh /usr/local/bin/hexaship-ci-release-entry'
has release/Containerfile '    && touch /etc/hexaship-ci-release-slot'
has release/Containerfile 'USER podman'
has release/Containerfile 'ENTRYPOINT ["/usr/local/bin/hexaship-ci-release-entry"]'
has host/hexaship-ci-release.service 'ExecStart=/usr/local/lib/hexaship-ci-release/job'
has host/hexaship-ci-release.service 'User=hxrelease'
has host/hexaship-ci-release.service 'Slice=hxrelease.slice'
has ../../.github/workflows/release.yml '    runs-on: [self-hosted, hexaship-ci-release]'
# No other workflow asks for the label.
others=$(grep -l 'hexaship-ci-release' "$here"/../../.github/workflows/*.yml | grep -v '/release.yml$' | grep -v '/ci.yml$' || true)
if [ -z "$others" ] && ! grep -qE '^ +runs-on:.*hexaship-ci-release' "$here/../../.github/workflows/ci.yml"; then
  ok "only release.yml asks for the slot"
else fail "another workflow asks for the slot: $others"
fi

# The installer: what it can be asked without root, and every file it takes from the commit is here.
if [ "$(id -u)" != 0 ]; then
  if out=$(bash "$here/host/install-release.sh" 2>&1); then fail "installer without sudo: passed"
  elif [[ $out == *"run with sudo"* ]]; then ok "installer without sudo stops"
  else fail "installer without sudo: $out"
  fi
  if out=$(bash "$here/host/install-release.sh" --what 2>&1); then fail "installer, unknown option: passed"
  elif [[ $out == *usage:* ]]; then ok "installer refuses an unknown option"
  else fail "installer, unknown option: $out"
  fi
fi
# The installer's own list, with its two variables.
missing=$(
  cd "$here"
  eval "$(grep -E '^(UNIT|SLICE)=' host/install-release.sh)"
  eval "$(sed -n '/^FILES=(/,/)$/p' host/install-release.sh)"
  [ "${#FILES[@]}" -gt 5 ] || echo "no list"
  for f in "${FILES[@]}"; do [ -f "$f" ] || echo "$f"; done
)
if [ -z "$missing" ]; then ok "installer: its files are all here"; else fail "installer: missing $missing"; fi
for f in host/install-release.sh host/hexaship-ci-release-job host/hexaship-ci-mint release/entry.sh; do
  if bash -n "$here/$f"; then ok "bash -n $f"; else fail "bash -n $f"; fi
done
exit $failed
