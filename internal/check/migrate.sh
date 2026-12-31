#!/bin/sh
# Hexaship's own script for the migrations check. It is written by the host into the check folder and mounted read-only; the
# repository never supplies it. It runs in the one box of the stage: a throwaway Postgres on this box's own loopback, then the
# repo's migrate and rollback commands, then main's tests. Nothing here may need a real database or a login.
#
# /hx       this script and the pinned requirements, read-only
# /main     the main branch, /work the change, both writable copies
# /migrate  where the results go: one line per finished step in result.tsv (key, exit code, seconds), the output of each step
#           in out.<key>, the lines that differ between two schema dumps in diff.<key>
#
# The commands come in the environment (HX_BUILD, HX_MIGRATE, HX_ROLLBACK, HX_TEST), never in this file, so nothing the profile
# says can end up spliced into shell text here.
R=/migrate/result.tsv
: > "$R"
now() { date +%s; }

# done_ key code started: one finished step.
done_() { printf '%s\t%s\t%s\n' "$1" "$2" "$(( $(now) - $3 ))" >> "$R"; }

# in_ key dir command: runs a command of the repo in a folder, with its output kept for the host. It never reads the terminal.
in_() {
  t=$(now)
  ( cd "$2" && sh -c "$3" ) > "/migrate/out.$1" 2>&1 < /dev/null
  c=$?
  done_ "$1" "$c" "$t"
  return $c
}

fail_setup() { printf 'setup\t1\t0\n' >> "$R"; exit 0; }

# 1. The pinned Postgres, from the box's package route, checked against the hashes in /hx/postgres.txt.
t=$(now)
P=/cache/postgres
mkdir -p "$P" /tmp/hx-pg-sock
if ! python3 -m pip install --quiet --no-deps --require-hashes --only-binary=:all: --disable-pip-version-check \
    --target "$P" -r /hx/postgres.txt > /migrate/out.setup 2>&1; then
  echo "could not get the pinned Postgres" >> /migrate/out.setup; done_ setup 1 "$t"; exit 0
fi
B=$(echo "$P"/*/pginstall/bin)
D=/tmp/hx-pg
if ! { "$B/initdb" -D "$D" -U postgres --auth=trust -E UTF8 --locale=C.UTF-8 \
    && "$B/pg_ctl" -D "$D" -w -l /migrate/postgres.log \
      -o "-c listen_addresses=127.0.0.1 -c port=5432 -c unix_socket_directories=/tmp/hx-pg-sock -c fsync=off -c synchronous_commit=off -c full_page_writes=off -c shared_buffers=64MB" start \
    && "$B/createdb" -h 127.0.0.1 -U postgres app; } >> /migrate/out.setup 2>&1; then
  tail -n 20 /migrate/postgres.log >> /migrate/out.setup 2>&1; done_ setup 1 "$t"; exit 0
fi
done_ setup 0 "$t"

# What the repo's commands see: only the throwaway database, on this box's loopback, its tools and `hexaship-sql`.
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=postgres PGDATABASE=app
export DATABASE_URL="postgresql://postgres@127.0.0.1:5432/app"
export PATH="/hx/bin:$B:$PATH"
cleanup() { "$B/pg_ctl" -D "$D" -m immediate -w stop > /dev/null 2>&1; }
trap cleanup EXIT

# dump file: the schema as pg_dump writes it, without the line it adds that differs on every run. A dump that fails is a step
# of its own that failed, so that two failed dumps are never taken for two equal schemas.
dump() {
  if pg_dump --schema-only --no-owner --no-privileges > "$1.raw" 2> /migrate/out.dump; then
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
# 5. Roll back once, and migrate again: the same schema must come back.
if [ -n "$HX_ROLLBACK" ]; then
  in_ rollback /work "$HX_ROLLBACK" || exit 0
  in_ reapply /work "$HX_MIGRATE" || exit 0
  dump /migrate/schema.3 || exit 0
  same reapply_schema /migrate/schema.1 /migrate/schema.3 || exit 0
fi
# 6. Main's own tests against the schema the change left.
if [ -n "$HX_TEST" ]; then
  in_ main_tests /main "$HX_TEST" || exit 0
fi
exit 0
