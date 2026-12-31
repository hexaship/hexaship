package check

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

var full = core.Profile{Build: "make", Test: "make test", Migrate: "hexaship-sql migrate db", Rollback: "hexaship-sql rollback db"}

// everything is a run in which every step the script has passed.
func everything() migrateRun {
	g := migrateRun{"setup": {}}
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
	ms := migrateLines(core.Profile{Migrate: "m", Rollback: "r"}, migrateRun{"setup": {}, "main_migrate": {}, "apply": {}, "again": {}, "again_schema": {}, "rollback": {}, "reapply": {}, "reapply_schema": {}})
	if len(ms) != 5 || strings.Contains(summary(ms), "build") || strings.Contains(summary(ms), "tests") {
		t.Fatalf("%s", summary(ms))
	}
}

func TestNothingThatDidNotRunIsPassed(t *testing.T) {
	// Postgres did not start: the one line says whose it is.
	ms := migrateLines(full, migrateRun{"setup": {code: 1, output: "could not get the pinned Postgres"}})
	if len(ms) != 1 || ms[0].Status != "not_tested" || !strings.Contains(ms[0].Reason, "could not be started") || !strings.Contains(ms[0].Reason, "pinned Postgres") {
		t.Fatalf("%+v", ms)
	}
	// Nothing at all came back: the box ended first.
	if ms = migrateLines(full, migrateRun{}); len(ms) != 1 || ms[0].Status != "not_tested" {
		t.Fatalf("%+v", ms)
	}
	// The box ended after the second step.
	ms = migrateLines(full, migrateRun{"setup": {}, "main_build": {}, "main_migrate": {}})
	for _, m := range ms {
		if m.Status == "failed" || m.Status == "passed" && strings.Contains(m.Name, "second time") {
			t.Fatalf("%s", summary(ms))
		}
	}
	if len(ms) != 4 || ms[2].Status != "not_tested" || ms[3].Status != "not_tested" {
		t.Fatalf("%s", summary(ms))
	}
	// pg_dump failed, so no two schemas were compared: not a pass for the second run.
	g := migrateRun{"setup": {}, "main_build": {}, "main_migrate": {}, "apply": {}, "dump": {code: 1, output: "connection refused"}}
	ms = migrateLines(full, g)
	last := ms[len(ms)-2]
	if last.Status != "not_tested" || !strings.Contains(last.Reason, "schema could not be read") || strings.Contains(summary(ms), "passed migrations, the change's migrate run") {
		t.Fatalf("%s\n%+v", summary(ms), ms)
	}
	// A dump that failed after the second run left no comparison: the line is not a pass either.
	g = migrateRun{"setup": {}, "main_build": {}, "main_migrate": {}, "apply": {}, "again": {}, "dump": {code: 1}}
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
	if bytes.Count(migrateScript, []byte("--require-hashes")) != 1 || !bytes.Contains(migrateScript, []byte("--only-binary=:all:")) || !bytes.Contains(migrateScript, []byte("--no-deps")) {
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
	if r.res.Migrate != "not_tested" || r.res.NotTested != 1 || r.res.Passed != 0 || !strings.HasPrefix(out.String(), "NOT TESTED  migrations: no copy of the main branch") {
		t.Fatalf("%+v\n%s", r.res, out.String())
	}
}

func TestASkippedMigrationsCheckIsNotTested(t *testing.T) {
	var out bytes.Buffer
	r := &runner{w: &out, prof: core.Profile{Migrate: "m"}}
	r.migrationsSkipped("the build failed, so nothing after it ran")
	if r.res.Migrate != "not_tested" || r.res.NotTested != 1 || out.String() != "NOT TESTED  migrations: the build failed, so nothing after it ran\n" {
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
