package check

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// Real boxes: a throwaway Postgres, plain SQL migrations in the golang-migrate naming, run one test at a time (each starts a box
// that fetches the pinned Postgres). They skip without a box, and fail when HEXASHIP_REQUIRE_BOX is set (setupBrowser).

const (
	users     = "create table users (id serial primary key, name text not null);\n"
	usersDown = "drop table users;\n"
	// main's test: with a database, read what main's code reads; without one (the ordinary tests box) it has nothing to ask.
	mainTests = `[ -z "$DATABASE_URL" ] || psql -Atc 'select id, name from users' > /dev/null`
)

// tree writes files into a new folder.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// plainSQL is the settings of a repository with plain SQL migrations: Hexaship's own tool applies them.
func plainSQL() core.Profile {
	return core.Profile{Test: mainTests, Migrate: "hexaship-sql migrate migrations", Rollback: "hexaship-sql rollback migrations"}
}

// migrationsRun checks the change in src against main, as an incoming pull request is checked.
func migrationsRun(t *testing.T, p core.Profile, main, src map[string]string) (int, string, Result) {
	t.Helper()
	setupBrowser(t)
	d := t.TempDir()
	if _, err := Prepare(d, p, json.RawMessage(""), "/bin/false", core.Needs{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, code := RunExport(context.Background(), d, tree(t, src), "abc1234", tree(t, main), &out)
	t.Log("\n" + out.String())
	return code, out.String(), res
}

func mainBranch() map[string]string {
	return map[string]string{"migrations/0001_users.up.sql": users, "migrations/0001_users.down.sql": usersDown}
}

// with adds a migration to main's files, as the change would.
func with(extra map[string]string) map[string]string {
	m := mainBranch()
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func line(out, prefix string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

func TestAGoodMigrationPassesOnAFreshDatabase(t *testing.T) {
	good := with(map[string]string{
		"migrations/0002_email.up.sql":   "alter table users add column email text;\n",
		"migrations/0002_email.down.sql": "alter table users drop column email;\n",
	})
	// Twice: what the first run did is gone with its box, so main's migrations apply to an empty database both times.
	for run := 1; run <= 2; run++ {
		code, out, r := migrationsRun(t, plainSQL(), mainBranch(), good)
		if code != 0 || r.Migrate != "passed" || r.Failed != 0 || r.NotTested != 0 || len(r.Migrations) != 6 {
			t.Fatalf("run %d: exit %d %+v\n%s", run, code, r, out)
		}
		for _, m := range r.Migrations {
			if m.Status != "passed" || !strings.HasPrefix(line(out, "PASS  "+m.Name), "PASS  migrations, ") {
				t.Errorf("run %d: %+v\n%s", run, m, out)
			}
		}
	}
}

// seeding is a migrate command whose first part is tracked, as a tool would, and whose second part is a script of the change's that
// nothing tracks: it runs every time.
func seeding() core.Profile {
	p := plainSQL()
	p.Migrate = `hexaship-sql migrate migrations && { [ ! -f seed.sql ] || psql -q -v ON_ERROR_STOP=1 -f seed.sql; }`
	return p
}

func TestAMigrationThatBreaksOnTheSecondRunFails(t *testing.T) {
	// The first run makes the table, the second meets it.
	code, out, r := migrationsRun(t, seeding(), mainBranch(), with(map[string]string{"seed.sql": "create table seeded (id int primary key);\n"}))
	if code != 1 || r.Migrate != "failed" {
		t.Fatalf("exit %d %+v\n%s", code, r, out)
	}
	l := line(out, "FAIL  migrations, the change's migrate run a second time")
	if !strings.Contains(l, "failed when run a second time") || !strings.Contains(l, "already exists") {
		t.Errorf("%s", out)
	}
	if !strings.Contains(out, "PASS  migrations, the change's migrate on top of main's") || !strings.Contains(out, "NOT TESTED  migrations, the steps after it") {
		t.Errorf("%s", out)
	}
}

func TestAMigrationThatChangesTheSchemaOnTheSecondRunFails(t *testing.T) {
	// Each run adds one more table: nothing fails, and the schema is not the same.
	grow := "do $$ begin execute format('create table extra_%s (id int)', (select count(*) from pg_tables where tablename like 'extra_%%')); end $$;\n"
	code, out, r := migrationsRun(t, seeding(), mainBranch(), with(map[string]string{"seed.sql": grow}))
	if code != 1 || r.Migrate != "failed" {
		t.Fatalf("exit %d %+v\n%s", code, r, out)
	}
	if l := line(out, "FAIL  migrations, the change's migrate run a second time"); !strings.Contains(l, "changed the database again when run a second time") || !strings.Contains(l, "extra_") {
		t.Errorf("%s", out)
	}
}

func TestAMigrationThatCannotRollBackFails(t *testing.T) {
	// The down file fails.
	code, out, r := migrationsRun(t, plainSQL(), mainBranch(), with(map[string]string{
		"migrations/0002_email.up.sql":   "alter table users add column email text;\n",
		"migrations/0002_email.down.sql": "drop table not_a_table;\n",
	}))
	if code != 1 || r.Migrate != "failed" || !strings.Contains(line(out, "FAIL  migrations, rollback"), "rollback command failed") {
		t.Fatalf("exit %d %+v\n%s", code, r, out)
	}
	// The down file does nothing: the migrate after it finds the column already there.
	code, out, r = migrationsRun(t, plainSQL(), mainBranch(), with(map[string]string{
		"migrations/0002_email.up.sql":   "alter table users add column email text;\n",
		"migrations/0002_email.down.sql": "select 1;\n",
	}))
	if code != 1 || r.Migrate != "failed" || !strings.Contains(line(out, "FAIL  migrations, migrate again after the rollback"), "failed after the rollback") {
		t.Fatalf("exit %d %+v\n%s", code, r, out)
	}
}

func TestAChangeThatBreaksMainsTestsFails(t *testing.T) {
	code, out, r := migrationsRun(t, plainSQL(), mainBranch(), with(map[string]string{
		"migrations/0002_drop_name.up.sql":   "alter table users drop column name;\n",
		"migrations/0002_drop_name.down.sql": "alter table users add column name text not null default '';\n",
	}))
	if code != 1 || r.Migrate != "failed" {
		t.Fatalf("exit %d %+v\n%s", code, r, out)
	}
	if l := line(out, "FAIL  migrations, main's tests on the migrated database"); !strings.Contains(l, "existing code does not work with the new schema") || !strings.Contains(l, "name") {
		t.Errorf("%s", out)
	}
	// main's own steps before it passed
	if !strings.Contains(out, "PASS  migrations, rollback") {
		t.Errorf("%s", out)
	}
}

func TestNoRollbackCommandIsNotTestedInABox(t *testing.T) {
	p := plainSQL()
	p.Rollback = ""
	code, out, r := migrationsRun(t, p, mainBranch(), with(map[string]string{"migrations/0002_email.up.sql": "alter table users add column email text;\n"}))
	if code != 2 || r.Migrate != "not_tested" || r.Failed != 0 || r.NotTested != 1 || !strings.Contains(out, "NOT TESTED  migrations, rollback: the settings name no rollback command") {
		t.Fatalf("exit %d %+v\n%s", code, r, out)
	}
}

func TestMigrationsAreNotCheckedWithoutAMigrateCommand(t *testing.T) {
	code, out, r := migrationsRun(t, core.Profile{Test: "true"}, mainBranch(), mainBranch())
	if code != 0 || r.Migrate != "none" || len(r.Migrations) != 0 || strings.Contains(out, "migrations") || r.Passed != 1 {
		t.Fatalf("exit %d %+v\n%s", code, r, out)
	}
}

func TestMigrationsWithoutTheMainBranchAreNotTested(t *testing.T) {
	setupBrowser(t)
	d := t.TempDir()
	if _, err := Prepare(d, plainSQL(), nil, "/bin/false", core.Needs{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, code := RunExport(context.Background(), d, tree(t, mainBranch()), "abc1234", "", &out)
	if code != 2 || res.Migrate != "not_tested" || !strings.Contains(out.String(), "NOT TESTED  migrations: no copy of the main branch") {
		t.Fatalf("exit %d %+v\n%s", code, res, out.String())
	}
}
