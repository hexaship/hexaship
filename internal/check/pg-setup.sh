#!/bin/sh
# Hexaship's own script, run in a box of its own before the migrations box: it fetches the pinned Postgres into /pg, a fresh
# empty volume, and nothing of the repository is mounted here. The migrations box then mounts /pg read-only, so no command of
# the change can replace the programs it runs the database with.
#
# pip runs from /tmp with -I: from the change's folder the working folder would come first on sys.path, and a folder named pip
# there would run instead of pip, and ahead of the hash check. The target is made new each time: pip --target leaves a folder
# that is already there as it is.
#
# pip's temporary folder is on the volume too. With --target, pip unpacks into a temporary folder and then moves what it made to
# the target; from the box's own /tmp that move crosses filesystems, so each file is copied with its extended attributes, the
# SELinux label among them. Under SELinux (a Mac's podman machine, Fedora) every box has its own label, so the files kept this
# box's and the migrations box could not run them: "Permission denied". Made on the volume, they take the volume's label.
#
# /hx  this script and postgres.txt, the one line pip is allowed (the release and the hashes of the files it may take), read-only
# /pg  where Postgres goes
cd /tmp || exit 1
rm -rf /pg/postgres /pg/tmp
mkdir /pg/postgres /pg/tmp || exit 1
TMPDIR=/pg/tmp python3 -I -m pip install --quiet --no-deps --require-hashes --only-binary=:all: --disable-pip-version-check \
  --no-cache-dir --target /pg/postgres -r /hx/postgres.txt || exit 1
rm -rf /pg/tmp
[ -x /pg/postgres/pixeltable_pgserver/pginstall/bin/postgres ] || { echo "the pinned Postgres has no postgres program"; exit 1; }
