#!/bin/bash
# Switch the CI host to one fresh container per job. Run: sudo bash install.sh  (from this folder)
# Needs: ../Containerfile, ../entry.sh, ../fork-guard.sh, ../actions-runner-linux-x64-2.339.1.tar.gz.
# Revert: sudo bash revert.sh
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
HERE=$(cd "$(dirname "$0")" && pwd)
OWNER=${OWNER:-${SUDO_USER:-}}   # the account that runs the minter and holds the GitHub login
{ [ -n "$OWNER" ] && [ "$OWNER" != root ]; } || { echo "install: run with sudo from the minter's account, or set OWNER" >&2; exit 1; }
U=ghrunner; UID_R=$(id -u $U); H=/home/$U
as() { sudo -u $U XDG_RUNTIME_DIR=/run/user/$UID_R "$@"; }
echo "0/5 close the runner user's loopback path"
bash "$HERE/harden-loopback.sh"
echo "1/5 spool"
install -d -m 0750 -o "$OWNER" -g $U /var/lib/hexaship-ci
install -d -m 2770 -o "$OWNER" -g $U /var/lib/hexaship-ci/spool /var/lib/hexaship-ci/spool/quick
echo "2/5 build context"
install -d -o $U -g $U $H/ci-build $H/bin $H/.config/systemd/user
cp "$HERE/../Containerfile" "$HERE/../entry.sh" "$HERE/../fork-guard.sh" "$HERE"/../actions-runner-linux-x64-*.tar.gz $H/ci-build/
install -m 0755 -o $U -g $U "$HERE/hexaship-ci-job" $H/bin/hexaship-ci-job
install -m 0644 -o $U -g $U "$HERE/hexaship-ci@.service" $H/.config/systemd/user/hexaship-ci@.service
chown -R $U:$U $H/ci-build
echo "3/5 job image (about 3 minutes)"
(cd $H/ci-build && as podman build -q -t localhost/hexaship-ci:1 .)
echo "4/5 old runners off (kept on disk), new slots on"
as systemctl --user disable --now runner@1 runner@2 runner@3 runner@4 2>/dev/null || true
as systemctl --user daemon-reload
as systemctl --user enable --now hexaship-ci@quick-1 hexaship-ci@quick-2
echo "5/5 status"
as systemctl --user --no-pager is-active hexaship-ci@quick-1 hexaship-ci@quick-2
as podman images --format '{{.Repository}}:{{.Tag}} {{.Size}}' | grep hexaship-ci
echo DONE
