#!/bin/sh
# Hexaship's own script for the migrations check. It is written by the host into the check folder and mounted read-only; the
# repository never supplies it. It runs in the one box of the stage: a throwaway Postgres on this box's own loopback, then the
# repo's migrate and rollback commands, then main's tests. Nothing here may need a real database or a login.
#
# /hx       this script, hexaship-sql and the other scripts, read-only
# /pg       the pinned Postgres, read-only (put there by pg-setup.sh in a box that saw none of the repository)
# /main     the main branch, /work the change, both writable copies
# /migrate  where the results go: one line per finished step in result.tsv (key, exit code, seconds), the output of each step
#           in out.<key>, the lines that differ between two schema dumps in diff.<key>. The last line is `end`: a run whose
#           last line is not `end` was stopped or killed, and the host trusts none of it. (A command of the change can write
#           that line too; this catches an accident, not a change written to fool the check.)
#
# The commands come in the environment (HX_BUILD, HX_MIGRATE, HX_ROLLBACK, HX_TEST), never in this file, so nothing the profile
# says can end up spliced into shell text here.
#
# Two roles. The superuser `postgres` is only for this script (setup, pg_dump), and only over a unix socket in a folder that is
# made new and closed to others. The repository's commands connect over the loopback as `app`, which owns the database, may create
# others (test runners make their own: Django's test_<name>, Rails' db:create, Prisma's shadow database) and is no superuser: COPY ... TO PROGRAM and the server's files are not theirs. This is a guard against a mistake, not a wall: the
# commands run as the same user as this script and can reach what it reaches (docs/threat-model.md, Known gaps).
R=/migrate/result.tsv
: > "$R"
now() { date +%s; }

# done_ key code started: one finished step.
done_() { printf '%s\t%s\t%s\n' "$1" "$2" "$(( $(now) - $3 ))" >> "$R"; }

B=/pg/postgres/pixeltable_pgserver/pginstall/bin
D=/tmp/hx-pg
S=$(mktemp -d /tmp/hx-sock.XXXXXX)
chmod 700 "$S"
up=
finish() {
  [ -z "$up" ] || "$B/pg_ctl" -D "$D" -m immediate -w stop > /dev/null 2>&1
  printf 'end\t0\t0\n' >> "$R"
}
trap finish EXIT

# in_ key dir command: runs a command of the repo in a folder, with its output kept for the host. It never reads the terminal.
in_() {
  t=$(now)
  ( cd "$2" && sh -c "$3" ) > "/migrate/out.$1" 2>&1 < /dev/null
  c=$?
  done_ "$1" "$c" "$t"
  return $c
}

# 1. Postgres from /pg: an empty database, the owner role, and no way in over the loopback but as that role.
t=$(now)
if ! { { "$B/postgres" --version > /dev/null || { echo "Postgres cannot run from its folder (/pg): $(ls -l "$B/postgres" 2>&1)"; false; }; } \
    && "$B/initdb" -D "$D" -U postgres --auth=trust -E UTF8 --locale=C.UTF-8 \
    && printf 'local all postgres trust\nhost all app 127.0.0.1/32 trust\n' > "$D/pg_hba.conf" \
    && "$B/pg_ctl" -D "$D" -w -l /migrate/postgres.log \
      -o "-c listen_addresses=127.0.0.1 -c port=5432 -c unix_socket_directories=$S -c fsync=off -c synchronous_commit=off -c full_page_writes=off -c shared_buffers=64MB" start \
    && "$B/psql" -X -h "$S" -U postgres -d postgres -v ON_ERROR_STOP=1 -c 'create role app login nosuperuser createdb nocreaterole' \
    && "$B/createdb" -h "$S" -U postgres -O app app; } > /migrate/out.setup 2>&1; then
  [ ! -f /migrate/postgres.log ] || tail -n 20 /migrate/postgres.log >> /migrate/out.setup 2>&1; done_ setup 1 "$t"; exit 0
fi
up=1
done_ setup 0 "$t"

# What the repo's commands see: only the throwaway database, on this box's loopback, as its owner, with its tools and
# `hexaship-sql`.
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=app PGDATABASE=app
export DATABASE_URL="postgresql://app@127.0.0.1:5432/app"
export PATH="/hx/bin:$B:$PATH"

# dump file: the schema as pg_dump writes it, read as the superuser so nothing of the schema is hidden from it, without the
# line it adds that differs on every run. A dump that fails is a step of its own that failed, so that two failed dumps are never
# taken for two equal schemas.
dump() {
  if PGHOST="$S" PGUSER=postgres "$B/pg_dump" --schema-only --no-owner --no-privileges > "$1.raw" 2> /migrate/out.dump; then
    grep -v '^\\\(un\)\{0,1\}restrict ' "$1.raw" > "$1"; return 0
  fi
  printf 'dump\t1\t0\n' >> "$R"; return 1
}

# same key a b: step "key" passes when the two dumps are the same; the differing lines go to diff.<key>.
same() {
  t=$(now)
  if cmp -s "$2" "$3"; then done_ "$1" 0 "$t"; else
    diff "$2" "$3" | grep '^[<>]' | grep -v '^[<>] *\(--.*\)\{0,1\}$' | head -n 12 > "/migrate/diff.$1"; done_ "$1" 1 "$t"; return 1
  fi
}

# 2. Main's build, when the profile has one: its tools are what main's migrate and main's tests use.
if [ -n "$HX_BUILD" ]; then
  in_ main_build /main "$HX_BUILD" || exit 0
fi
# 3. Main's migrations on the empty database, then the change's on top of them.
in_ main_migrate /main "$HX_MIGRATE" || exit 0
in_ apply /work "$HX_MIGRATE" || exit 0
dump /migrate/schema.1 || exit 0
# 4. The change's migrate again: it must do nothing, or fail cleanly (a failure is a failure here).
in_ again /work "$HX_MIGRATE" || exit 0
dump /migrate/schema.2 || exit 0
same again_schema /migrate/schema.1 /migrate/schema.2 || exit 0
# 5. Roll back once, and migrate again: the same schema must come back. A rollback that says (exit 3, hexaship-sql) the database
# holds a migration newer than the change's folder was not tried, and what follows it is not either; main's tests still are.
if [ -n "$HX_ROLLBACK" ]; then
  in_ rollback /work "$HX_ROLLBACK"
  rc=$?
  if [ "$rc" != 3 ]; then
    [ "$rc" = 0 ] || exit 0
    in_ reapply /work "$HX_MIGRATE" || exit 0
    dump /migrate/schema.3 || exit 0
    same reapply_schema /migrate/schema.1 /migrate/schema.3 || exit 0
  fi
fi
# 6. Main's own tests against the schema the change left.
if [ -n "$HX_TEST" ]; then
  in_ main_tests /main "$HX_TEST" || exit 0
fi
exit 0
