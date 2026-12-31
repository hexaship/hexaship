package check

import (
	"bytes"
	"encoding/json"
	boxfile "github.com/hexaship/hexaship/build/box"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/explain"
)

var full = core.Profile{Build: "make", Test: "make test", Migrate: "hexaship-sql migrate db", Rollback: "hexaship-sql rollback db"}

// everything is a run in which every step the script has passed.
func everything() migrateRun {
	g := migrateRun{"setup": {}, "end": {}}
	for _, k := range []string{"main_build", "main_migrate", "apply", "again", "again_schema", "rollback", "reapply", "reapply_schema", "main_tests"} {
		g[k] = ran{seconds: 1}
	}
	return g
}

func summary(ms []Migration) string {
	var s []string
	for _, m := range ms {
		s = append(s, m.Status+" "+m.Name)
	}
	return strings.Join(s, "\n")
}

func TestEveryStepOfAGoodMigrationPasses(t *testing.T) {
	ms := migrateLines(full, everything())
	want := []string{"main's build (make)", "main's migrate on an empty database", "the change's migrate on top of main's", "the change's migrate run a second time",
		"rollback (hexaship-sql rollback db)", "migrate again after the rollback", "main's tests on the migrated database (make test)"}
	if len(ms) != len(want) {
		t.Fatalf("%d lines:\n%s", len(ms), summary(ms))
	}
	for i, m := range ms {
		if m.Status != "passed" || m.Reason != "" || !strings.HasPrefix(m.Name, "migrations, ") || !strings.Contains(m.Name, want[i]) {
			t.Errorf("%d: %+v, want %s", i, m, want[i])
		}
	}
	if ms[3].Seconds != 2 { // the run and its comparison are one line
		t.Errorf("seconds %v", ms[3].Seconds)
	}
}

func TestAStepThatFailsIsSaidPlainlyAndTheRestAreNotPassed(t *testing.T) {
	for name, c := range map[string]struct {
		prof   core.Profile
		break_ func(migrateRun)
		line   int    // the failed line
		said   string // in its reason
	}{
		"main's build":                            {full, func(g migrateRun) { g["main_build"] = ran{code: 2, output: "npm ERR"} }, 0, "main's own build failed"},
		"main's migrate":                          {full, func(g migrateRun) { g["main_migrate"] = ran{code: 1, output: "syntax error"} }, 1, "main's own migrations do not apply to an empty database. Fix main first"},
		"the change's migrate":                    {full, func(g migrateRun) { g["apply"] = ran{code: 1, output: `relation "users" does not exist`} }, 2, `The output ended: relation "users" does not exist`},
		"a second run that fails":                 {full, func(g migrateRun) { g["again"] = ran{code: 1, output: "already exists"} }, 3, "failed when run a second time"},
		"a second run that changes the schema":    {full, func(g migrateRun) { g["again_schema"] = ran{code: 1, diff: "> CREATE TABLE public.extra_1"} }, 3, "changed the database again when run a second time. Run twice, it must change nothing. What differs: > CREATE TABLE public.extra_1"},
		"a rollback that fails":                   {full, func(g migrateRun) { g["rollback"] = ran{code: 1, output: "no down file"} }, 4, "rollback command failed"},
		"a migrate after the rollback that fails": {full, func(g migrateRun) { g["reapply"] = ran{code: 1} }, 5, "failed after the rollback"},
		"a rollback that leaves another schema":   {full, func(g migrateRun) { g["reapply_schema"] = ran{code: 1, diff: "< email text"} }, 5, "not the same as before the rollback"},
		"main's tests":                            {full, func(g migrateRun) { g["main_tests"] = ran{code: 1, output: "column name does not exist"} }, 6, "main's own tests fail on the database the change migrated"},
	} {
		t.Run(name, func(t *testing.T) {
			g := everything()
			c.break_(g)
			ms := migrateLines(c.prof, g)
			if c.line >= len(ms) || ms[c.line].Status != "failed" || !strings.Contains(ms[c.line].Reason, c.said) {
				t.Fatalf("%s\n%+v", summary(ms), ms)
			}
			for i, m := range ms {
				switch {
				case i < c.line && m.Status != "passed":
					t.Errorf("before the failure: %s", summary(ms))
				case i > c.line && m.Status != "not_tested":
					t.Errorf("after the failure, %+v counted as %s", m, m.Status)
				}
			}
			if c.line < 6 && ms[len(ms)-1].Status != "not_tested" { // what was not reached is said once
				t.Errorf("%s", summary(ms))
			}
		})
	}
}

func TestNoRollbackCommandIsNotTestedNeverPassed(t *testing.T) {
	p := full
	p.Rollback = ""
	g := everything()
	delete(g, "rollback")
	delete(g, "reapply")
	delete(g, "reapply_schema")
	ms := migrateLines(p, g)
	var found bool
	for _, m := range ms {
		if m.Name == "migrations, rollback" {
			found = true
			if m.Status != "not_tested" || m.Reason != "the settings name no rollback command" {
				t.Errorf("%+v", m)
			}
		} else if m.Status != "passed" {
			t.Errorf("%+v", m)
		}
	}
	if !found || len(ms) != 6 {
		t.Fatalf("%s", summary(ms))
	}
}

func TestWithoutABuildOrTestsOnlyTheMigrationStepsRun(t *testing.T) {
	ms := migrateLines(core.Profile{Migrate: "m", Rollback: "r"}, migrateRun{"setup": {}, "end": {}, "main_migrate": {}, "apply": {}, "again": {}, "again_schema": {}, "rollback": {}, "reapply": {}, "reapply_schema": {}})
	if len(ms) != 5 || strings.Contains(summary(ms), "build") || strings.Contains(summary(ms), "tests") {
		t.Fatalf("%s", summary(ms))
	}
}

func TestNothingThatDidNotRunIsPassed(t *testing.T) {
	// Postgres did not start: the one line says whose it is.
	ms := migrateLines(full, migrateRun{"setup": {code: 1, output: "could not get the pinned Postgres"}, "end": {}})
	if len(ms) != 1 || ms[0].Status != "not_tested" || !strings.Contains(ms[0].Reason, "could not be started") || !strings.Contains(ms[0].Reason, "pinned Postgres") {
		t.Fatalf("%+v", ms)
	}
	// Nothing at all came back: the box ended first.
	if ms = migrateLines(full, migrateRun{}); len(ms) != 2 || ms[0].Status != "not_tested" || ms[1].Status != "not_tested" {
		t.Fatalf("%+v", ms)
	}
	// The box ended after the second step.
	ms = migrateLines(full, migrateRun{"setup": {}, "end": {}, "main_build": {}, "main_migrate": {}})
	for _, m := range ms {
		if m.Status == "failed" || m.Status == "passed" && strings.Contains(m.Name, "second time") {
			t.Fatalf("%s", summary(ms))
		}
	}
	if len(ms) != 4 || ms[2].Status != "not_tested" || ms[3].Status != "not_tested" {
		t.Fatalf("%s", summary(ms))
	}
	// pg_dump failed, so no two schemas were compared: not a pass for the second run.
	g := migrateRun{"setup": {}, "end": {}, "main_build": {}, "main_migrate": {}, "apply": {}, "dump": {code: 1, output: "connection refused"}}
	ms = migrateLines(full, g)
	last := ms[len(ms)-2]
	if last.Status != "not_tested" || !strings.Contains(last.Reason, "schema could not be read") || strings.Contains(summary(ms), "passed migrations, the change's migrate run") {
		t.Fatalf("%s\n%+v", summary(ms), ms)
	}
	// A dump that failed after the second run left no comparison: the line is not a pass either.
	g = migrateRun{"setup": {}, "end": {}, "main_build": {}, "main_migrate": {}, "apply": {}, "again": {}, "dump": {code: 1}}
	ms = migrateLines(full, g)
	for _, m := range ms {
		if strings.Contains(m.Name, "second time") {
			t.Fatalf("%s", summary(ms))
		}
	}
}

func TestACommandIsShownShortAndOnOneLine(t *testing.T) {
	long := "psql -c \"select `x`\"\n" + strings.Repeat("a ", 100)
	got := shown(long)
	if strings.ContainsAny(got, "\n`") || len([]rune(got)) > 60 || !strings.HasSuffix(got, "...") {
		t.Fatalf("%q", got)
	}
}

func TestWhatTheScriptLeftIsReadFromTheFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("result.tsv", "setup\t0\t3\nmain_migrate\t0\t1\napply\t1\t2\nnot a line\nagain\tx\t1\nagain_schema\t1\t0\n")
	write("out.apply", "line one\n\x1b[31mERROR\x1b[0m: it broke\n")
	write("diff.again_schema", "> CREATE TABLE a\n> CREATE TABLE b\n")
	got := readMigrate(dir)
	if len(got) != 4 { // the two bad lines are skipped
		t.Fatalf("%+v", got)
	}
	if got["apply"].code != 1 || got["apply"].seconds != 2 || got["apply"].output != "line one | ERROR: it broke" {
		t.Errorf("%+v", got["apply"])
	}
	if got["again_schema"].diff != "> CREATE TABLE a > CREATE TABLE b" {
		t.Errorf("%+v", got["again_schema"])
	}
	// a link where a file should be is never followed
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("the secret"), 0o600)
	os.Remove(filepath.Join(dir, "out.apply"))
	os.Symlink(secret, filepath.Join(dir, "out.apply"))
	if got = readMigrate(dir); got["apply"].output != "" {
		t.Errorf("followed a link: %+v", got["apply"])
	}
	if len(readMigrate(t.TempDir())) != 0 {
		t.Error("an empty folder has no steps")
	}
}

// The Postgres is the pinned release or nothing: pip is told which files it may take, and takes nothing else.
func TestThePostgresPinIsWellFormed(t *testing.T) {
	req := string(postgresRequirements())
	if !regexp.MustCompile(`^pixeltable-pgserver==\d+\.\d+\.\d+ --hash=sha256:[0-9a-f]{64} --hash=sha256:[0-9a-f]{64}\n$`).MatchString(req) || postgresAmd64 == postgresArm64 {
		t.Fatalf("%q", req)
	}
	if bytes.Count(pgSetupScript, []byte("--require-hashes")) != 1 || !bytes.Contains(pgSetupScript, []byte("--only-binary=:all:")) || !bytes.Contains(pgSetupScript, []byte("--no-deps")) {
		t.Error("the script must install only hash-checked wheels, and no dependencies")
	}
}

func TestTheScriptsAreShellThatParses(t *testing.T) {
	for name, body := range map[string][]byte{"migrate.sh": migrateScript, "hexaship-sql.sh": sqlScript} {
		cmd := exec.Command("sh", "-n")
		cmd.Stdin = bytes.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", name, err, out)
		}
		// the profile's commands arrive in the environment, so none of their text is ever put into the script
		if strings.Contains(string(body), "{out}") {
			t.Errorf("%s names {out}", name)
		}
	}
}

func TestNoMigrateCommandIsNeitherALineNorAFailure(t *testing.T) {
	var out bytes.Buffer
	r := &runner{w: &out, prof: core.Profile{Build: "b", Test: "t"}}
	r.migrations(t.Context())
	r.migrationsSkipped("the build failed")
	if r.res.Migrate != "none" || len(r.res.Migrations) != 0 || out.Len() != 0 || r.res.Passed+r.res.Failed+r.res.NotTested != 0 {
		t.Fatalf("%+v\n%s", r.res, out.String())
	}
}

func TestAMigrateCommandWithNoMainBranchIsNotTested(t *testing.T) {
	var out bytes.Buffer
	r := &runner{w: &out, prof: core.Profile{Migrate: "m"}}
	r.migrations(t.Context())
	if r.res.Migrate != "not_tested" || r.res.NotTested != 1 || r.res.Passed != 0 || !strings.HasPrefix(out.String(), "NOT TESTED  migrations, the check: no copy of the main branch") {
		t.Fatalf("%+v\n%s", r.res, out.String())
	}
}

func TestASkippedMigrationsCheckIsNotTested(t *testing.T) {
	var out bytes.Buffer
	r := &runner{w: &out, prof: core.Profile{Migrate: "m"}}
	r.migrationsSkipped("the build failed, so nothing after it ran")
	if r.res.Migrate != "not_tested" || r.res.NotTested != 1 || out.String() != "NOT TESTED  migrations, the check: the build failed, so nothing after it ran\n" {
		t.Fatalf("%+v\n%s", r.res, out.String())
	}
}

func TestTheProfileKeepsMigrateAndRollbackOutOfAFileThatHasNone(t *testing.T) {
	var p core.Profile
	if err := json.Unmarshal([]byte(`{"build":"b","migrate":"m","rollback":"r"}`), &p); err != nil || p.Migrate != "m" || p.Rollback != "r" {
		t.Fatalf("%+v %v", p, err)
	}
	b, _ := json.Marshal(core.Profile{Build: "b"})
	if strings.Contains(string(b), "migrate") || strings.Contains(string(b), "rollback") {
		t.Fatalf("%s", b)
	}
}

// The script ends with a line of its own. Without it the run was cut short or interfered with, and nothing it recorded is a pass,
// all steps there or not.
func TestARunWithoutTheScriptsLastLineIsNeverAPass(t *testing.T) {
	g := everything()
	delete(g, "end")
	ms := migrateLines(full, g)
	last := ms[len(ms)-1]
	if last.Name != "migrations, the run" || last.Status != "not_tested" || !strings.Contains(last.Reason, "cannot be relied on") {
		t.Fatalf("%s", summary(ms))
	}
	// the steps it did record are still said as they are; what it did not record is not tested
	g = migrateRun{"setup": {}, "main_migrate": {}, "apply": {}}
	ms = migrateLines(full, g)
	for _, m := range ms[:len(ms)-1] {
		if m.Status == "passed" && !strings.Contains(m.Name, "main's") && !strings.Contains(m.Name, "on top of") {
			t.Errorf("%s", summary(ms))
		}
	}
	if ms[len(ms)-1].Name != "migrations, the run" {
		t.Fatalf("%s", summary(ms))
	}
	// a run that ended as it should has no such line
	if ms = migrateLines(full, everything()); strings.Contains(summary(ms), "the run") {
		t.Fatalf("%s", summary(ms))
	}
}

// hexaship-sql says (exit 3) that the database holds a migration newer than the change's folder. That is not a failure of the
// change and not a pass; main's tests still ran.
func TestARollbackOfABranchBehindMainIsNotTestedAndTheTestsGoOn(t *testing.T) {
	g := everything()
	delete(g, "reapply")
	delete(g, "reapply_schema")
	g["rollback"] = ran{code: 3, output: "hexaship-sql: main has a newer migration than this branch (0003_x): bring the branch up to date to check its rollback"}
	ms := migrateLines(full, g)
	var rollback, reapply, tests Migration
	for _, m := range ms {
		switch {
		case strings.HasPrefix(m.Name, nameRollback):
			rollback = m
		case strings.HasPrefix(m.Name, nameReapply):
			reapply = m
		case strings.HasPrefix(m.Name, nameTests):
			tests = m
		}
	}
	if rollback.Status != "not_tested" || !strings.Contains(rollback.Reason, "main has a newer migration than this branch: bring the branch up to date to check its rollback") ||
		reapply.Status != "not_tested" || tests.Status != "passed" {
		t.Fatalf("%s\n%+v", summary(ms), ms)
	}
	// a command of the repo that happens to exit 3 is an ordinary failure
	g["rollback"] = ran{code: 3, output: "boom"}
	for _, m := range migrateLines(full, g) {
		if strings.HasPrefix(m.Name, nameRollback) && m.Status != "failed" {
			t.Errorf("%+v", m)
		}
	}
}

// The receipt tells these lines from a browser check by their exact names, with or without a command in parentheses.
func TestMigrationStepsAreToldByTheirExactNames(t *testing.T) {
	for _, line := range []string{nameWhole, nameWhole + ": the build failed", nameRollback, nameRollback + " (make down)", nameRollback + ": the settings name none",
		nameMain + " (psql -c 'x: y')", nameAfter + ": not run", nameRun} {
		if !MigrationStep(line) {
			t.Errorf("%q is one", line)
		}
	}
	for _, line := range []string{"migrations page shows the list", "migrations, something else", "the migrations page", "migrationsx", nameRollback + "x", "", "build"} {
		if MigrationStep(line) {
			t.Errorf("%q is not one", line)
		}
	}
	// every name the code makes is one
	for _, ms := range [][]Migration{migrateLines(full, everything()), migrateLines(full, migrateRun{}), migrateLines(full, migrateRun{"setup": {code: 1}})} {
		for _, m := range ms {
			if !MigrationStep(m.Name + ": " + m.Reason) {
				t.Errorf("%q", m.Name)
			}
		}
	}
}

// The pinned Postgres is fetched where the change cannot interfere: from /tmp with python -I (the change's own folder would
// otherwise be first on sys.path, and a folder called pip in it would run instead of pip, before the hash check), into a folder
// that is made new (pip --target leaves one that exists as it is), in a script that runs in a box with none of the repository.
func TestPostgresIsFetchedFromTmpIsolatedIntoAFreshFolder(t *testing.T) {
	s := string(pgSetupScript)
	cd := strings.Index(s, "\ncd /tmp ")
	rm := strings.Index(s, "rm -rf /pg/postgres")
	mk := strings.Index(s, "mkdir /pg/postgres")
	pip := strings.Index(s, "python3 -I -m pip install")
	if cd < 0 || rm < cd || mk < rm || pip < mk || !strings.Contains(s, "--target /pg/postgres") || !strings.Contains(s, "--require-hashes") {
		t.Fatalf("order: cd %d, rm %d, mkdir %d, pip %d\n%s", cd, rm, mk, pip, s)
	}
	// the migrations box runs no pip and no python at all, so nothing of the change can stand in for it there
	if m := string(migrateScript); strings.Contains(m, "pip") || strings.Contains(m, "python") || strings.Contains(m, "/cache") {
		t.Errorf("migrate.sh fetches or reads packages itself")
	}
	if !strings.Contains(string(migrateScript), "/pg/postgres/pixeltable_pgserver/pginstall/bin") {
		t.Error("the programs are not the ones of the read-only volume")
	}
}

// The repo's commands connect as an owner that is no superuser; the superuser is for the script alone, on a socket of its own.
func TestTheRepositorysCommandsAreNotSuperuser(t *testing.T) {
	m := string(migrateScript)
	for _, want := range []string{"export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=app PGDATABASE=app", `DATABASE_URL="postgresql://app@127.0.0.1:5432/app"`,
		"create role app login nosuperuser createdb nocreaterole", `"$B/createdb" -h "$S" -U postgres -O app app`, "host all app 127.0.0.1/32 trust", "local all postgres trust",
		`PGHOST="$S" PGUSER=postgres "$B/pg_dump"`, "chmod 700"} {
		if !strings.Contains(m, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Contains(m, "PGUSER=postgres PGDATABASE") || strings.Contains(m, "postgresql://postgres") {
		t.Error("a command of the repo would connect as the superuser")
	}
	// every way out of the script passes through the line that ends it
	if !strings.Contains(m, "trap finish EXIT") || !strings.Contains(m, `printf 'end\t0\t0\n'`) {
		t.Error("no last line")
	}
}

// The pin is for the Python of the box image. This fails when the image moves off Debian trixie (Python 3.13), before a run does.
func TestThePinMatchesThePythonOfTheBoxImage(t *testing.T) {
	cf := string(boxfile.Containerfile)
	last := cf[strings.LastIndex(cf, "\nFROM "):]
	line, _, _ := strings.Cut(strings.TrimPrefix(last, "\n"), "\n")
	if !strings.Contains(line, "-trixie") || !strings.Contains(cf, "python3 ") {
		t.Fatalf("the box image is no longer Debian trixie with its python3 (%s): the Postgres wheel pinned in migrate.go is for CPython 3.13; pin the wheel of the new Python, with its hashes", line)
	}
	if !strings.Contains(postgresPythonTag, "313") {
		t.Fatal(postgresPythonTag)
	}
}

// A run that ends early says so for the migrations too, never nothing: the check settings have a migrate command. This needs no
// box: the image does not exist, so nothing can start.
func TestARunThatEndsEarlyStillSaysWhatHappenedToTheMigrations(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	old := image
	image = "localhost/hexaship-no-such-image:0"
	t.Cleanup(func() { image = old })
	for _, c := range []struct {
		name  string
		prof  core.Profile
		lines string
		code  int
	}{
		{"with migrate", core.Profile{Build: "b", Test: "t", Migrate: "m"}, "NOT TESTED  migrations, the check: the check ended before the migrations could be tried", 2},
		{"without", core.Profile{Build: "b", Test: "t"}, "", 2},
	} {
		d := t.TempDir()
		if _, err := Prepare(d, c.prof, nil, "/bin/false", core.Needs{}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		res, code := RunExport(t.Context(), d, t.TempDir(), "abc1234", t.TempDir(), &out)
		if code != c.code || c.lines != "" && !strings.Contains(out.String(), c.lines) || (c.lines == "") != (res.Migrate == "none") ||
			c.lines == "" && strings.Contains(out.String(), "migrations") {
			t.Errorf("%s: exit %d %+v\n%s", c.name, code, res, out.String())
		}
		if c.lines != "" && (res.Migrate != "not_tested" || len(res.Migrations) != 1 || res.NotTested != 2) {
			t.Errorf("%s: %+v", c.name, res)
		}
	}
}

// `end` is ordinary text a change can write; it counts only as the very last line, so anything written after it voids it.
func TestEndCountsOnlyAsTheLastLine(t *testing.T) {
	for name, c := range map[string]struct {
		tsv   string
		ended bool
	}{
		"last":               {"setup\t0\t1\nend\t0\t0\n", true},
		"nothing after it":   {"setup\t0\t1\napply\t0\t1\nend\t0\t0", true},
		"a line after it":    {"setup\t0\t1\nend\t0\t0\napply\t0\t1\n", false},
		"missing":            {"setup\t0\t1\napply\t0\t1\n", false},
		"twice, then a step": {"end\t0\t0\nend\t0\t0\nrollback\t0\t1\n", false},
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "result.tsv"), []byte(c.tsv), 0o600)
		if _, ok := readMigrate(dir)["end"]; ok != c.ended {
			t.Errorf("%s: ended %v", name, ok)
		}
	}
}

// The fetch box has no part of the repository and none of the caches the builds share: the scripts, read-only, and a volume that
// is new for this run, and nothing else.
func TestThePostgresFetchBoxMountsOnlyTheScriptsAndItsOwnVolume(t *testing.T) {
	s := fetchSpec("/tmp/hexaship-hx", "hx-0123456789abcdef-pg")
	want := []box.Mount{{Host: "/tmp/hexaship-hx", Path: "/hx"}, {Host: "hx-0123456789abcdef-pg", Path: "/pg", Write: true}}
	if !slices.Equal(s.Mounts, want) {
		t.Fatalf("%+v", s.Mounts)
	}
	if s.Dir != "/tmp" || s.Net != box.NetPackages || s.NetOf != "" || s.Repo != "" || s.Relay != nil || len(s.Env) != 1 ||
		!slices.Equal(s.Cmd, []string{"sh", "/hx/pg-setup.sh"}) {
		t.Fatalf("%+v", s)
	}
}

// A migrations box that cannot be made does not overwrite what the tests' box already said: the gate reads the stage from it.
func TestAMigrationsBoxNotMadeLeavesAnEarlierExplanation(t *testing.T) {
	old := box.Podman
	fake := filepath.Join(t.TempDir(), "podman")
	os.WriteFile(fake, []byte("#!/bin/sh\necho 'Error: no space left on device' >&2\nexit 125\n"), 0o755)
	box.Podman = fake
	t.Cleanup(func() { box.Podman = old })
	tmp := t.TempDir()
	for _, tests := range []string{"none", "passed"} {
		var out bytes.Buffer
		r := &runner{w: &out, prof: core.Profile{Migrate: "m", Test: "t"}, main: tmp, tmp: t.TempDir(), src: tmp, vol: "v"}
		r.res.Tests = tests
		earlier := &explain.Failure{Stage: "tests", Box: true, Text: "the tests' box"}
		r.res.Why = earlier
		r.migrations(t.Context())
		if r.res.Why != earlier || r.res.Migrate != "not_tested" || r.res.NotTested != 1 {
			t.Fatalf("%+v\n%s", r.res, out.String())
		}
	}
	// with no earlier explanation, the migrations' own is kept
	r := &runner{w: &bytes.Buffer{}, prof: core.Profile{Migrate: "m"}, main: tmp, tmp: t.TempDir(), src: tmp, vol: "v"}
	r.res.Tests = "none"
	r.migrations(t.Context())
	if r.res.Why == nil || !r.res.Why.Box {
		t.Fatalf("%+v", r.res)
	}
}

// What had already run, for the explanation of a box that was not made: the migrations come after the tests, as the app does.
func TestTheMigrationsStepNamesWhatRanBeforeIt(t *testing.T) {
	r := &runner{}
	r.res.Build, r.res.Tests = "none", "passed"
	for step, want := range map[string]string{"build": "", "tests": "", "app": "the tests", "migrations": "the tests"} {
		if got := r.ran(step); got != want {
			t.Errorf("%s: %q, want %q", step, got, want)
		}
	}
}
