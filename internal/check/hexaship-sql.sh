#!/bin/sh
# hexaship-sql: applies plain SQL migrations, in the check's box only. Written by the host next to migrate.sh; a repository never
# supplies it. For golang-migrate style pairs, <version>_<name>.up.sql and <version>_<name>.down.sql, in one folder.
#
#   hexaship-sql migrate DIR    applies every .up.sql not yet recorded, in name order, each in one transaction with its record
#   hexaship-sql rollback DIR   undoes the latest recorded one with its .down.sql
#
# The record is the table schema_migrations in the database psql connects to (PGHOST, PGDATABASE and the rest are set by the
# check). Run again, migrate finds nothing new and does nothing.
set -eu
LC_ALL=C
export LC_ALL
what="${1:-}"
dir="${2:-migrations}"
psql() { command psql -X -q -v ON_ERROR_STOP=1 "$@"; }
die() { echo "hexaship-sql: $*" >&2; exit 1; }
[ -d "$dir" ] || die "no folder $dir"

psql -c 'create table if not exists schema_migrations (name text primary key, applied_at timestamptz not null default now())'

# A name is put into SQL text, so it may hold only these.
safe() { case "$1" in *[!A-Za-z0-9_.-]*|"") die "the file name $1 may only hold letters, digits, _ . and -";; esac; }

case "$what" in
migrate)
  for p in "$dir"/*.up.sql; do # the shell sorts the names, in the C locale set above
    [ -e "$p" ] || continue
    f="${p##*/}"; n="${f%.up.sql}"; safe "$n"
    [ "$(psql -Atc "select 1 from schema_migrations where name = '$n'")" = 1 ] && continue
    echo "applying $n"
    psql -1 -f "$p" -c "insert into schema_migrations (name) values ('$n')"
  done
  ;;
rollback)
  n="$(psql -Atc 'select name from schema_migrations order by name collate "C" desc limit 1')"
  [ -n "$n" ] || { echo "nothing applied, nothing to roll back"; exit 0; }
  safe "$n"
  [ -f "$dir/$n.down.sql" ] || die "$n has no $n.down.sql, so it cannot be rolled back"
  echo "rolling back $n"
  psql -1 -f "$dir/$n.down.sql" -c "delete from schema_migrations where name = '$n'"
  ;;
*) die "usage: hexaship-sql migrate|rollback DIR";;
esac
