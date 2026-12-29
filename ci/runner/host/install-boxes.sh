#!/bin/bash
# The boxes slot on the CI host: the engine's container security tests, on pushes to main only.
#   sudo ci/runner/host/install-boxes.sh          set up, or update in place (safe to run again)
#   sudo ci/runner/host/install-boxes.sh --undo   remove the user, the units and every file
# Run with sudo from your own account, from a clean checkout of what is main on GitHub. Your account runs the minter
# (hexaship-ci-mint), which holds the GitHub login and hands the slot single-use runner configs; the login never reaches
# the boxes user. The pull request slots (user ghrunner) are not touched. See ci/runner/README.md.
# The check that only main is installed guards against mistakes (a stale or edited checkout), not against a compromised
# account: whoever controls your account controls what you run here with sudo.
set -euo pipefail

U=hxboxes
MARK="Hexaship CI boxes slot"
REPO=hexaship/hexaship
RUNNER_VERSION=2.339.1
RUNNER_SHA256=54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f
IMAGE=localhost/hexaship-ci-boxes:1
UNIT=hexaship-ci-boxes.service
SLICE=hxboxes.slice
LIB=/usr/local/lib/hexaship-ci-boxes
SPOOL_ROOT=/var/lib/hexaship-ci-boxes
NFT=/etc/nftables-hexaship-boxes.conf
JOB_CONTAINER=hexaship-ci-boxes-job   # as in host/hexaship-ci-boxes-job
JOB_MEMORY=$((4608 * 1024 * 1024))    # its --memory 4608m, in bytes
FW=hexaship-boxes-firewall.service
# Every file taken from the repository (under ci/runner).
FILES=(Containerfile entry.sh fork-guard.sh boxes/Containerfile boxes/entry.sh boxes/guard.sh host/install-boxes.sh
  host/hexaship-ci-boxes-job "host/$UNIT" "host/$SLICE" host/hexaship-ci-mint host/hexaship-ci-mint.service)

die() { echo "install-boxes: $*" >&2; exit 1; }
step() { echo "== $*"; }

mode=install
case "${1:-}" in
  "") ;;
  --undo) mode=undo ;;
  *) die "usage: sudo $0 [--undo]" ;;
esac
[ "$(id -u)" = 0 ] || die "run with sudo"
umask 022

# A command as the boxes user, with its runtime folder and podman.
as() {
  local uid; uid=$(id -u "$U")
  (cd "$H" && sudo -u "$U" env HOME="$H" XDG_RUNTIME_DIR="/run/user/$uid" \
    DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$uid/bus" PATH=/usr/local/bin:/usr/bin:/bin "$@")
}

# The user name is ours only if we made it.
ours() { [ "$(getent passwd "$U" | cut -d: -f5)" = "$MARK" ]; }

undo() {
  local uid=""
  if getent passwd "$U" >/dev/null; then
    ours || die "user $U exists but was not made by this script; nothing removed"
    uid=$(id -u "$U"); H=$(getent passwd "$U" | cut -d: -f6)
  fi
  step "stop the slot"
  systemctl disable --now "$UNIT" 2>/dev/null || true
  rm -f "/etc/systemd/system/$UNIT"
  # Without the spool the minter stops making boxes runners.
  rm -rf "$SPOOL_ROOT"
  if [ -n "$uid" ]; then
    step "remove the user $U and its files"
    as podman rm -af -v --time 0 >/dev/null 2>&1 || true
    loginctl disable-linger "$U" || true
    loginctl terminate-user "$U" 2>/dev/null || true
    for _ in $(seq 10); do pgrep -u "$uid" >/dev/null || break; pkill -KILL -u "$uid" || true; sleep 1; done
    userdel -r "$U"
    rm -rf "/tmp/storage-run-$uid" "/tmp/containers-user-$uid" "/tmp/podman-run-$uid"
  fi
  step "remove the limits, the launcher and the firewall rules"
  systemctl stop "$SLICE" 2>/dev/null || true
  rm -f "/etc/systemd/system/$SLICE"
  rm -rf "$LIB"
  systemctl disable --now "$FW" 2>/dev/null || true
  nft delete table inet hexaship_boxes 2>/dev/null || true
  rm -f "/etc/systemd/system/$FW" "$NFT"
  systemctl daemon-reload
  echo "DONE. The minter removes a leftover ci-boxes-* runner from GitHub within 15 minutes."
}
[ "$mode" = undo ] && { undo; exit 0; }

step "0/5 checks"
OWNER=${SUDO_USER:-}
{ [ -n "$OWNER" ] && [ "$OWNER" != root ]; } || die "run with sudo from your own account, not as root: the minter runs there"
OWNER_HOME=$(getent passwd "$OWNER" | cut -d: -f6)
OWNER_UID=$(id -u "$OWNER")
for c in podman nft curl python3 /usr/bin/git sha256sum loginctl realpath; do
  command -v "$c" >/dev/null || die "$c is not installed"
done
[ -e /dev/fuse ] || die "/dev/fuse is missing"
[ -S "/run/user/$OWNER_UID/bus" ] || die "$OWNER has no user service manager running"
TOP=$(cd "$(dirname "$0")/../../.." && pwd -P)

# A command as the person who ran sudo, with their gh login and user services.
owner() {
  (cd / && sudo -u "$OWNER" -H env PATH="$OWNER_HOME/.local/bin:/usr/local/bin:/usr/bin:/bin" \
    XDG_RUNTIME_DIR="/run/user/$OWNER_UID" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$OWNER_UID/bus" "$@")
}
owner_git() { owner /usr/bin/git --no-replace-objects -C "$TOP" "$@"; }

# Only what is on main is installed: a clean checkout whose HEAD is main on GitHub. This catches mistakes; it is no defence
# against a compromised account, which could change this script or the gh it asks.
dirty=$(owner_git status --porcelain --untracked-files=all) || die "cannot read the checkout at $TOP"
[ -z "$dirty" ] || die "the checkout at $TOP is not clean:
$dirty"
head=$(owner_git rev-parse HEAD) || die "cannot read HEAD of $TOP"
main=$(owner gh api "repos/$REPO/git/ref/heads/main" --jq .object.sha) || die "$OWNER's gh cannot read $REPO (check: gh auth status)"
[ "$head" = "$main" ] || die "HEAD is $head but main on GitHub is $main: check out main and pull"
owner gh api "repos/$REPO/actions/runners" --jq .total_count >/dev/null || die "$OWNER's gh cannot manage runners of $REPO"
echo "installing commit $head"

# The files come out of that commit, not out of the working folder.
export_dir=$(mktemp -d)
trap 'rm -rf "$export_dir"' EXIT
owner_git archive "$head" ci/runner | tar -x --no-same-owner -C "$export_dir"
chmod -R a+rX "$export_dir"
SRC=$(realpath -e "$export_dir/ci/runner")
for f in "${FILES[@]}"; do
  { [ -f "$SRC/$f" ] && [ "$(realpath -e "$SRC/$f")" = "$SRC/$f" ]; } || die "ci/runner/$f is missing, or is a symlink"
done
cmp -s "$0" "$SRC/host/install-boxes.sh" || die "this script differs from the one in commit $head"

step "1/5 user $U"
if getent passwd "$U" >/dev/null; then
  ours || die "user $U exists but was not made by this script"
else
  useradd --create-home --user-group --shell /usr/sbin/nologin --comment "$MARK" "$U"
fi
H=$(getent passwd "$U" | cut -d: -f6)
UID_B=$(id -u "$U")
chmod 0700 "$H"
for kind in uid gid; do
  if ! grep -q "^$U:" "/etc/sub$kind"; then
    start=$(awk -F: 'BEGIN{m=100000} $2+$3>m{m=$2+$3} END{print m}' "/etc/sub$kind")
    usermod "--add-sub${kind}s" "$start-$((start + 65535))" "$U"
  fi
done

step "2/5 limits and firewall"
install -m 0644 "$SRC/host/$SLICE" "/etc/systemd/system/$SLICE"
# As for the pull request runner user: no loopback (except DNS), no private or tailnet ranges.
cat > "$NFT.new" <<CONF
table inet hexaship_boxes
delete table inet hexaship_boxes
table inet hexaship_boxes {
  chain out {
    type filter hook output priority 0; policy accept;
    meta skuid $UID_B oifname "lo" ip daddr 127.0.0.53 udp dport 53 accept
    meta skuid $UID_B oifname "lo" ip daddr 127.0.0.53 tcp dport 53 accept
    meta skuid $UID_B oifname "lo" counter drop
    meta skuid $UID_B ip daddr { 10.0.0.0/8, 100.64.0.0/10, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16 } counter drop
    meta skuid $UID_B ip6 daddr { fc00::/7, fe80::/10 } counter drop
  }
}
CONF
nft -c -f "$NFT.new"
mv "$NFT.new" "$NFT"
nft -f "$NFT"   # replaces the table in one step; a restart of the service would also restart the slot
cat > "/etc/systemd/system/$FW" <<CONF
[Unit]
Description=Block the Hexaship boxes slot user from this machine and private networks
After=network-pre.target
Before=network.target
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/sbin/nft -f $NFT
ExecStop=/usr/sbin/nft delete table inet hexaship_boxes
[Install]
WantedBy=multi-user.target
CONF
systemctl daemon-reload
systemctl enable -q "$FW"
systemctl start "$FW"
loginctl enable-linger "$U"
systemctl start "user@$UID_B.service"
for _ in $(seq 30); do [ -S "/run/user/$UID_B/bus" ] && break; sleep 1; done
[ -S "/run/user/$UID_B/bus" ] || die "the user manager of $U did not start"
# Proof before anything runs as this user: a port that does listen on loopback stays out of its reach.
coproc listener { exec timeout 30 python3 -c 'import socket,sys,time
s=socket.socket(); s.bind(("127.0.0.1",0)); s.listen(); print(s.getsockname()[1]); sys.stdout.flush(); time.sleep(25)'; }
pid=$!
read -r port <&"${listener[0]}" || die "could not open a port to test the firewall with"
timeout 5 bash -c "</dev/tcp/127.0.0.1/$port" || die "could not reach the firewall test port at all"
if as timeout 5 bash -c "</dev/tcp/127.0.0.1/$port" 2>/dev/null; then die "the firewall does not hold: $U reaches loopback"; fi
kill "$pid" 2>/dev/null || true
as getent hosts github.com >/dev/null || die "$U cannot resolve github.com"
as timeout 10 bash -c '</dev/tcp/github.com/443' || die "$U cannot reach github.com:443"

step "3/5 job image (first time about 5 minutes)"
# Root's folders: the build context and the launcher are not the boxes user's to change.
install -d -m 0755 "$LIB" "$LIB/build" "$LIB/build/boxes"
tarball=actions-runner-linux-x64-$RUNNER_VERSION.tar.gz
find "$LIB/build" -maxdepth 1 -name 'actions-runner-linux-x64-*.tar.gz' ! -name "$tarball" -delete
if ! echo "$RUNNER_SHA256  $LIB/build/$tarball" | sha256sum -c --quiet - 2>/dev/null; then
  curl -fsSL --retry 3 -o "$LIB/build/$tarball" "https://github.com/actions/runner/releases/download/v$RUNNER_VERSION/$tarball"
  echo "$RUNNER_SHA256  $LIB/build/$tarball" | sha256sum -c --quiet - || die "the runner download does not match its checksum"
fi
chmod 0644 "$LIB/build/$tarball"
install -m 0644 "$SRC/Containerfile" "$LIB/build/Containerfile"
install -m 0755 "$SRC/entry.sh" "$SRC/fork-guard.sh" "$LIB/build/"
install -m 0644 "$SRC/boxes/Containerfile" "$LIB/build/boxes/Containerfile"
install -m 0755 "$SRC/boxes/entry.sh" "$SRC/boxes/guard.sh" "$LIB/build/boxes/"
as podman build -q --build-arg "RUNNER_VERSION=$RUNNER_VERSION" -t localhost/hexaship-ci:1 "$LIB/build"
as podman build -q -t "$IMAGE" "$LIB/build/boxes"
as podman image prune -f >/dev/null
as podman system migrate   # the slot's service starts its own podman processes, inside its own limits

step "4/5 slot"
install -m 0755 "$SRC/host/hexaship-ci-boxes-job" "$LIB/job"
sed "s/@UID@/$UID_B/g" "$SRC/host/$UNIT" > "/etc/systemd/system/$UNIT"
# The minter (the owner) writes runner configs here; the slot (group) takes and deletes them.
install -d -m 0750 -o "$OWNER" -g "$U" "$SPOOL_ROOT" "$SPOOL_ROOT/spool"
install -d -m 2770 -o "$OWNER" -g "$U" "$SPOOL_ROOT/spool/boxes"
# An earlier version of the boxes slot left its spool beside the pull request one; nothing uses it.
if [ -e /var/lib/hexaship-ci/spool/boxes ]; then
  rm -rf /var/lib/hexaship-ci/spool/boxes
  echo "removed the unused /var/lib/hexaship-ci/spool/boxes"
fi
systemctl daemon-reload
systemctl enable -q "$UNIT"
systemctl restart "$UNIT"

step "5/5 minter ($OWNER)"
owner install -D -m 0755 "$SRC/host/hexaship-ci-mint" "$OWNER_HOME/.local/bin/hexaship-ci-mint"
owner install -D -m 0644 "$SRC/host/hexaship-ci-mint.service" "$OWNER_HOME/.config/systemd/user/hexaship-ci-mint.service"
owner systemctl --user daemon-reload
owner systemctl --user enable -q hexaship-ci-mint
owner systemctl --user restart hexaship-ci-mint

online=""
for _ in $(seq 60); do
  online=$(owner gh api "repos/$REPO/actions/runners" --paginate \
    --jq '.runners[] | select((.name|startswith("ci-boxes-")) and .status=="online") | .name') || online=""
  [ -n "$online" ] && break
  sleep 3
done
[ -n "$online" ] || die "no boxes runner came online; see: sudo journalctl -u $UNIT, and as $OWNER: journalctl --user -u hexaship-ci-mint"
# The limit on the job container, as the kernel has it: the first one set, going up from the container's first process.
pid=0
for _ in $(seq 20); do
  pid=$(as podman inspect -f '{{.State.Pid}}' "$JOB_CONTAINER" 2>/dev/null) && [ "${pid:-0}" -gt 0 ] && break
  sleep 3
done
[ "${pid:-0}" -gt 0 ] || die "the job container $JOB_CONTAINER is not running, so its memory limit cannot be checked"
cg=$(sed -n 's/^0:://p' "/proc/$pid/cgroup")
limit=max
while [ -n "$cg" ] && [ "$limit" = max ]; do
  limit=$(cat "/sys/fs/cgroup$cg/memory.max" 2>/dev/null || echo max)
  cg=${cg%/*}
done
[ "$limit" = "$JOB_MEMORY" ] ||
  die "the job container's memory.max is $limit, not $JOB_MEMORY (4608m): the limit did not take. The slot is running; stop it with: sudo systemctl disable --now $UNIT"
echo "DONE: commit $head; a runner with label hexaship-ci-boxes is online"
