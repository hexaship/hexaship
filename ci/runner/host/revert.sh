#!/bin/bash
# Back to the old long-lived runners. Run: sudo bash revert.sh ; then, as the owner:
#   systemctl --user disable --now hexaship-ci-mint
#   and delete leftover ci-* runners on GitHub.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
U=ghrunner; UID_R=$(id -u $U); H=/home/$U
as() { sudo -u $U XDG_RUNTIME_DIR=/run/user/$UID_R "$@"; }
as systemctl --user disable --now hexaship-ci@quick-1 hexaship-ci@quick-2 || true
as systemctl --user enable --now runner@1 runner@2
rm -rf /var/lib/hexaship-ci
echo "Old runners on. Kept: image localhost/hexaship-ci:1 (remove with: sudo -u $U podman rmi localhost/hexaship-ci:1)"
