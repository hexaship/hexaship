#!/bin/sh
# hexaship-sql: applies plain SQL migrations, in the check's box only. Written by the host next to migrate.sh; a repository never
# supplies it. For golang-migrate style pairs, <version>_<name>.up.sql and <version>_<name>.down.sql, in one folder.
#
#   hexaship-sql migrate DIR    applies every .up.sql not yet recorded, in version order, each in one transaction with its record
#   hexaship-sql rollback DIR   undoes the latest recorded one with its .down.sql
#
# The version is the number before the first _, and it orders as a number, as golang-migrate does: 2_ comes before 10_.
# The record is the table schema_migrations in the database psql connects to (PGHOST, PGDATABASE and the rest are set by the
# check). Run again, migrate finds nothing new and does nothing.
#
# Each file runs under psql -1, one transaction with its record. A file that holds its own BEGIN; or COMMIT; ends or splits that
# transaction itself: what it does before its COMMIT stays even if a later statement of the file fails, and the record is then
# written on its own. Leave transaction control out of the files and let this tool do it.
#
# rollback exits 3 when the newest recorded migration has no file in DIR at all, neither up nor down: the database came from a
# newer folder (the main branch's), and this folder cannot undo it.
set -eu
LC_ALL=C
export LC_ALL
what="${1:-}"
dir="${2:-migrations}"
psql() { command psql -X -q -v ON_ERROR_STOP=1 "$@"; }
die() { echo "hexaship-sql: $*" >&2; exit 1; }
[ -d "$dir" ] || die "no folder $dir"

psql -c 'create table if not exists schema_migrations (name text primary key, applied_at timestamptz not null default now())'

# A name is put into SQL text, so it may hold only these, and it starts with its version, a number.
safe() {
  case "$1" in *[!A-Za-z0-9_.-]*|"") die "the file name $1 may only hold letters, digits, _ . and -";; esac
  case "${1%%_*}" in ""|*[!0-9]*) die "the file name $1 must start with a version number and an underscore, such as 0007_add_users";; esac
}

# by_version reads names, one a line, and prints them in version order, lowest first (-r: highest first).
by_version() { while read -r n; do printf '%s\t%s\n' "${n%%_*}" "$n"; done | sort -n -k1,1 -k2,2 "$@" | cut -f2; }

case "$what" in
migrate)
  names=""
  for p in "$dir"/*.up.sql; do
    [ -e "$p" ] || continue
    f="${p##*/}"; n="${f%.up.sql}"; safe "$n"
    names="$names$n
"
  done
  [ -n "$names" ] || exit 0
  for n in $(printf '%s' "$names" | by_version); do
    [ "$(psql -Atc "select 1 from schema_migrations where name = '$n'")" = 1 ] && continue
    echo "applying $n"
    psql -1 -f "$dir/$n.up.sql" -c "insert into schema_migrations (name) values ('$n')"
  done
  ;;
rollback)
  applied="$(psql -Atc 'select name from schema_migrations')"
  [ -n "$applied" ] || { echo "nothing applied, nothing to roll back"; exit 0; }
  for n in $applied; do safe "$n"; done
  n="$(printf '%s\n' "$applied" | by_version -r | head -n 1)"
  if [ ! -f "$dir/$n.up.sql" ] && [ ! -f "$dir/$n.down.sql" ]; then
    echo "hexaship-sql: main has a newer migration than this branch ($n): bring the branch up to date to check its rollback" >&2
    exit 3
  fi
  [ -f "$dir/$n.down.sql" ] || die "$n has no $n.down.sql, so it cannot be rolled back"
  echo "rolling back $n"
  psql -1 -f "$dir/$n.down.sql" -c "delete from schema_migrations where name = '$n'"
  ;;
*) die "usage: hexaship-sql migrate|rollback DIR";;
esac
