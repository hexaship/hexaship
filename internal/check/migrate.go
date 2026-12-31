package check

// The migrations check: the change's database migrations on a fresh database, in one box. See docs/settings.md, "Database
// migrations". It runs only when the check settings have a `migrate` command.
//
// The database is a throwaway Postgres inside the same box as the commands, on that box's own loopback. It is not a new image
// and not a second box: the box image is pinned, and a second box could not also use the package route. Hexaship gets the
// Postgres programs from the box's package route as one pinned PyPI wheel, checked against sha256 hashes that are part of
// Hexaship (pip --require-hashes), so what runs is the release these hashes name and nothing a repository chose. The wheel holds
// postgres, initdb, psql and pg_dump together; the npm packages of Postgres hold no psql and no pg_dump.

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/explain"
)

//go:embed migrate.sh
var migrateScript []byte

// sqlScript is the tool for plain SQL migrations, put in the migrations box as `hexaship-sql`.
//
//go:embed hexaship-sql.sh
var sqlScript []byte

// pgSetupScript fetches the pinned Postgres, in a box that sees nothing of the repository.
//
//go:embed pg-setup.sh
var pgSetupScript []byte

// The Postgres release: pixeltable-pgserver 0.7.2 holds PostgreSQL 16.15. The two hashes are of its CPython 3.13 manylinux wheels
// for x86-64 and arm64, the Python of the box image; a box with another Python finds no wheel with a pinned hash and the step
// says it could not get Postgres. Raise the version and both hashes together, and run the box tests.
const (
	postgresPackage = "pixeltable-pgserver==0.7.2"
	postgresAmd64   = "f0515ed10731b538fc5962d4b9e1c5c373c4baaabcc542046a16ac34ebdd8404"
	postgresArm64   = "028001078d780a988b7e6361dc561c5dd154c234ded60826161cc543016538c0"
)

// postgresPythonTag is the CPython of the box image (Debian trixie) the two wheels are for; a test reads the Containerfile.
const postgresPythonTag = "cp313"

// postgresRequirements is the one line pip is given: the package, and the only files it may take.
func postgresRequirements() []byte {
	return []byte(postgresPackage + " --hash=sha256:" + postgresAmd64 + " --hash=sha256:" + postgresArm64 + "\n")
}

// Migration is the result of one step of the migrations check.
type Migration struct {
	Name    string  `json:"name"`
	Status  string  `json:"status"` // passed, failed, not_tested
	Reason  string  `json:"reason"`
	Seconds float64 `json:"seconds,omitempty"`
}

// ran is what the script found out about one step of its own: its exit code, how long it took, and what it printed.
type ran struct {
	code    int
	seconds float64
	output  string // what the step printed, the end of it
	diff    string // for a schema comparison: the lines that differ
}

// migrateRun is everything the script left, by step.
type migrateRun map[string]ran

// shown is a command as one short piece of a line.
func shown(cmd string) string {
	c := []rune(strings.Join(strings.Fields(strings.ReplaceAll(cmd, "`", "'")), " "))
	if len(c) > 60 {
		c = append(c[:57], []rune("...")...)
	}
	return string(c)
}

// asked ends a reason with what the command printed last, when it printed anything.
func asked(reason, output string) string {
	if output == "" {
		return reason
	}
	return reason + " The output ended: " + output
}

// The fixed words of the lines' names. A command follows in parentheses where there is one. The receipt tells these lines from
// any other by these names alone (MigrationStep), so a browser check that happens to be called "migrations" is not taken for one.
const (
	nameWhole    = "migrations, the check"
	nameSetup    = "migrations, a throwaway database"
	nameBuild    = "migrations, main's build"
	nameMain     = "migrations, main's migrate on an empty database"
	nameApply    = "migrations, the change's migrate on top of main's"
	nameAgain    = "migrations, the change's migrate run a second time"
	nameRollback = "migrations, rollback"
	nameReapply  = "migrations, migrate again after the rollback"
	nameTests    = "migrations, main's tests on the migrated database"
	nameSchema   = "migrations, the schema"
	nameAfter    = "migrations, the steps after it"
	nameRun      = "migrations, the run"
)

var migrationNames = []string{nameWhole, nameSetup, nameBuild, nameMain, nameApply, nameAgain, nameRollback, nameReapply, nameTests, nameSchema, nameAfter, nameRun}

// MigrationStep says whether a line of the check, as it is printed after PASS, FAIL or NOT TESTED, is one of the migrations
// check's: its name is one of the fixed ones, then the end of the line, a command in parentheses, or the colon of the reason.
func MigrationStep(line string) bool {
	for _, n := range migrationNames {
		if rest, ok := strings.CutPrefix(line, n); ok && (rest == "" || strings.HasPrefix(rest, " (") || strings.HasPrefix(rest, ":")) {
			return true
		}
	}
	return false
}

// migrateLines turns what the script left into the check's lines. A run whose last line is not the script's own `end` was stopped
// or killed, and is never a pass. That line is ordinary text a change can write too: this catches an accident, not a change
// written to fool the check (docs/threat-model.md).
func migrateLines(p core.Profile, got migrateRun) []Migration {
	out := migrateSteps(p, got)
	if _, ended := got["end"]; !ended {
		out = append(out, Migration{Name: nameRun, Status: "not_tested",
			Reason: "the migrations script was stopped before its last line, so what it recorded cannot be relied on."})
	}
	return out
}

// migrateSteps turns what the script left into the check's lines, one per step, in order. Nothing that was not run counts as
// passed: after the first step that did not pass, the steps behind it are one NOT TESTED line.
func migrateSteps(p core.Profile, got migrateRun) []Migration {
	setup, ok := got["setup"]
	if !ok || setup.code != 0 {
		why := "no Postgres could be started in the box for this check, so the migrations were not tried."
		if ok {
			why = asked("a throwaway Postgres could not be started in the box, so the migrations were not tried.", setup.output)
		}
		return []Migration{{Name: nameSetup, Status: "not_tested", Reason: why}}
	}
	// A step is: its name, the key the script wrote it under, and what a failure of its command says. A step with a schema is
	// followed by a comparison of two dumps, which is part of the same line.
	type one struct {
		key, name, bad     string
		schema, schemaBad  string
		notConfigured, why string // a step the settings leave out: one NOT TESTED line, and the run goes on
	}
	var steps []one
	if p.Build != "" {
		steps = append(steps, one{key: "main_build", name: nameBuild + " (" + shown(p.Build) + ")",
			bad: "main's own build failed, so main's migrations could not be tried."})
	}
	steps = append(steps,
		one{key: "main_migrate", name: nameMain + " (" + shown(p.Migrate) + ")",
			bad: "main's own migrations do not apply to an empty database. Fix main first; the change was not tried."},
		one{key: "apply", name: nameApply + " (" + shown(p.Migrate) + ")",
			bad: "the change's migrations do not apply on top of main's."},
		one{key: "again", name: nameAgain + " (" + shown(p.Migrate) + ")",
			bad:       "the change's migrate failed when run a second time. Make it safe to run twice, or have the tool skip what it already applied.",
			schema:    "again_schema",
			schemaBad: "the change's migrate changed the database again when run a second time. Run twice, it must change nothing."},
	)
	if p.Rollback == "" {
		steps = append(steps, one{name: nameRollback, why: "the settings name no rollback command"})
	} else {
		steps = append(steps,
			one{key: "rollback", name: nameRollback + " (" + shown(p.Rollback) + ")",
				bad: "the change's rollback command failed."},
			one{key: "reapply", name: nameReapply + " (" + shown(p.Migrate) + ")",
				bad:       "the change's migrate failed after the rollback: the rollback left a database it cannot migrate again.",
				schema:    "reapply_schema",
				schemaBad: "after the rollback and a new migrate the schema is not the same as before the rollback. The rollback must undo exactly what the migration did."})
	}
	if p.Test != "" {
		steps = append(steps, one{key: "main_tests", name: nameTests + " (" + shown(p.Test) + ")",
			bad: "main's own tests fail on the database the change migrated: existing code does not work with the new schema."})
	}

	var out []Migration
	behind := false
	// lost is the line of a step that has no result: the schema could not be dumped, or the box ended.
	lost := func(name string) Migration {
		if d, bad := got["dump"]; bad && d.code != 0 {
			return Migration{Name: nameSchema, Status: "not_tested",
				Reason: asked("the schema could not be read from the database, so the runs could not be compared.", d.output)}
		}
		return Migration{Name: name, Status: "not_tested", Reason: "the box ended before it ran"}
	}
	// stop ends the run at step i, with one line for everything behind it.
	stop := func(i int, why string) []Migration {
		if rest := steps[i+1:]; len(rest) > 0 {
			out = append(out, Migration{Name: nameAfter, Status: "not_tested", Reason: why})
		}
		return out
	}
	for i, s := range steps {
		if s.why != "" {
			out = append(out, Migration{Name: s.name, Status: "not_tested", Reason: s.why})
			continue
		}
		if s.key == "reapply" && behind {
			out = append(out, Migration{Name: s.name, Status: "not_tested", Reason: "the rollback was not tried, so there was nothing to migrate again"})
			continue
		}
		r, ok := got[s.key]
		if !ok {
			out = append(out, lost(s.name))
			return stop(i, "not run: an earlier step did not run")
		}
		// hexaship-sql says, with exit 3, that the database holds a migration newer than the change's folder: main moved on and
		// the change was made before. That is not the change's fault and not a pass, and the steps that need no rollback go on.
		if s.key == "rollback" && r.code == 3 && strings.Contains(r.output, "main has a newer migration") {
			behind = true
			out = append(out, Migration{Name: s.name, Status: "not_tested", Reason: "main has a newer migration than this branch: bring the branch up to date to check its rollback."})
			continue
		}
		if r.code != 0 {
			out = append(out, Migration{Name: s.name, Status: "failed", Reason: asked(s.bad, r.output), Seconds: r.seconds})
			return stop(i, "not run: an earlier step failed")
		}
		secs := r.seconds
		if s.schema != "" {
			c, ok := got[s.schema]
			if !ok { // a dump that was to be compared failed, or the box ended
				out = append(out, lost(s.name))
				return stop(i, "not run: an earlier step did not run")
			}
			secs += c.seconds
			if c.code != 0 {
				reason := s.schemaBad
				if c.diff != "" {
					reason += " What differs: " + c.diff
				}
				out = append(out, Migration{Name: s.name, Status: "failed", Reason: reason, Seconds: secs})
				return stop(i, "not run: an earlier step failed")
			}
		}
		out = append(out, Migration{Name: s.name, Status: "passed", Seconds: secs})
	}
	return out
}

// readMigrate reads what the script left in dir, a folder a box wrote to: every read refuses links and big files.
func readMigrate(dir string) migrateRun {
	got := migrateRun{}
	b, err := box.ReadFile(filepath.Join(dir, "result.tsv"), 64<<10)
	if err != nil {
		return got
	}
	last := ""
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 3 {
			continue
		}
		code, err1 := strconv.Atoi(f[1])
		secs, err2 := strconv.ParseFloat(f[2], 64)
		if err1 != nil || err2 != nil {
			continue
		}
		x := ran{code: code, seconds: secs}
		if o, err := box.ReadFile(filepath.Join(dir, "out."+f[0]), 4<<20); err == nil {
			x.output = (&tail{b: o}).last()
		}
		if code != 0 {
			if d, err := box.ReadFile(filepath.Join(dir, "diff."+f[0]), 64<<10); err == nil {
				x.diff = explain.Line(strings.Join(strings.Fields(string(d)), " "))
				if len(x.diff) > 300 {
					x.diff = strings.ToValidUTF8(x.diff[:300], "") + "..."
				}
			}
		}
		got[f[0]] = x
		last = f[0]
	}
	// `end` counts only as the last line: one with anything after it was not the script's last word.
	if last != "end" {
		delete(got, "end")
	}
	return got
}

// migrationsSkipped is for a run that stopped before the migrations could: with a migrate command in the settings that is a
// NOT TESTED line, never a pass. Without one there is nothing to say here.
func (r *runner) migrationsSkipped(why string) {
	r.migrationsSaid = true
	if r.prof.Migrate == "" {
		return
	}
	r.res.Migrate = "not_tested"
	r.res.Migrations = []Migration{{Name: nameWhole, Status: "not_tested", Reason: why}}
	r.line("not_tested", nameWhole, why)
}

// migrations runs the check. main is Hexaship's own plain export of the main branch; the change is r.src, already built.
func (r *runner) migrations(ctx context.Context) {
	r.migrationsSaid = true
	p := r.prof
	if p.Migrate == "" {
		r.res.Migrate = "none" // not a failed check and not a line: a repo with no database is not held up (the receipt says "not checked")
		return
	}
	notTested := func(why string) {
		r.res.Migrate = "not_tested"
		r.res.Migrations = []Migration{{Name: nameWhole, Status: "not_tested", Reason: why}}
		r.line("not_tested", nameWhole, why)
	}
	if r.main == "" {
		notTested("no copy of the main branch was given, so its migrations and tests could not be run against the change's")
		return
	}
	work := filepath.Join(r.tmp, "main")
	if b, err := exec.CommandContext(ctx, "cp", "-a", r.main, work).CombinedOutput(); err != nil {
		notTested("could not copy the main branch: " + strings.TrimSpace(string(b)))
		return
	}
	hx, res := filepath.Join(r.tmp, "migrate-hx"), filepath.Join(r.tmp, "migrate")
	outMain := filepath.Join(r.tmp, "out-main")
	for _, d := range []string{hx, res, outMain} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			notTested("could not make a work folder: " + err.Error())
			return
		}
	}
	if err := os.MkdirAll(filepath.Join(outMain, filepath.Base(outPath)), 0o700); err != nil {
		notTested("could not make a work folder: " + err.Error())
		return
	}
	for name, f := range map[string]struct {
		body []byte
		mode os.FileMode
	}{"migrate.sh": {migrateScript, 0o644}, "pg-setup.sh": {pgSetupScript, 0o644}, "postgres.txt": {postgresRequirements(), 0o644}, "bin/hexaship-sql": {sqlScript, 0o755}} {
		err := os.MkdirAll(filepath.Dir(filepath.Join(hx, name)), 0o700)
		if err == nil {
			err = os.WriteFile(filepath.Join(hx, name), f.body, f.mode)
		}
		if err != nil {
			notTested("could not write the migrations script: " + err.Error())
			return
		}
	}
	// Postgres is fetched first, in a box of its own that has no part of the repository and writes into a volume made for this run
	// alone. The migrations box mounts that volume read-only. Fetching it there, from the change's folder or into the cache the
	// builds share, would let the change decide which programs run.
	pg := "hx-" + randHex(8) + "-pg"
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		box.RemoveVolume(c, pg)
	}()
	if got, ok := r.fetchPostgres(ctx, hx, res, pg); !ok {
		if ctx.Err() != nil {
			notTested("ran out of time")
			return
		}
		r.finishMigrations(got, nil)
		return
	}
	env := r.cacheEnv()
	inOut := func(s string) string { return strings.ReplaceAll(s, "{out}", outPath) }
	env["HX_BUILD"], env["HX_MIGRATE"], env["HX_ROLLBACK"], env["HX_TEST"] = inOut(p.Build), inOut(p.Migrate), inOut(p.Rollback), inOut(p.Test)
	mounts, script := r.withNode([]box.Mount{
		{Host: hx, Path: "/hx"}, {Host: pg, Path: "/pg"}, {Host: res, Path: "/migrate", Write: true},
		{Host: r.src, Path: "/work", Write: true}, {Host: work, Path: "/main", Write: true},
		{Host: outMain, Path: outMount, Write: true}, {Host: r.vol, Path: "/cache", Write: true},
	}, "sh /hx/migrate.sh")
	blocks := &box.Blocks{}
	boxName := box.NamePrefix + randHex(6)
	cmd, done, err := box.Command(ctx, box.Spec{
		Image: image, Dir: "/work", Env: env, Net: box.NetPackages, MemoryMB: r.memory, CPUs: 4,
		Name: boxName, Repo: r.prof.Repo, Blocks: blocks, Mounts: mounts, Cmd: []string{"sh", "-c", script},
	})
	if err != nil {
		why := explain.NotMade("migrations", err, r.ran("migrations"))
		if r.res.Why == nil { // an earlier stage's explanation stays: the gate reads the stage from it
			r.res.Why = &why
		}
		r.res.Migrate = "not_tested"
		r.res.Migrations = []Migration{{Name: nameWhole, Status: "not_tested", Reason: why.String()}}
		r.line("not_tested", nameWhole, why.String())
		return
	}
	defer done()
	t := &tail{}
	cmd.Stdout, cmd.Stderr = t, t
	cmd.Run() // what happened is in the files the script wrote, never in this exit code
	got := readMigrate(res)
	if ctx.Err() != nil {
		notTested("ran out of time")
		return
	}
	r.writeMigrateLog(res, got)
	r.finishMigrations(got, blocks)
}

// finishMigrations writes the lines of a run, and the blocked hosts of one that did not pass.
func (r *runner) finishMigrations(got migrateRun, blocks *box.Blocks) {
	r.res.Migrations = migrateLines(r.prof, got)
	r.res.Migrate = "passed"
	for _, m := range r.res.Migrations {
		switch {
		case m.Status == "failed":
			r.res.Migrate = "failed"
		case m.Status == "not_tested" && r.res.Migrate != "failed":
			r.res.Migrate = "not_tested"
		}
		r.line(m.Status, m.Name, m.Reason)
	}
	if r.res.Migrate != "passed" && blocks != nil {
		r.blocked("migrations", r.prof.Migrate, blocks.List())
	}
}

// fetchSpec is the box that fetches the pinned Postgres. It mounts the folder of Hexaship's scripts, read-only, and the new volume
// the programs go into, and nothing else: no part of the repository, no cache the builds share.
func fetchSpec(hx, pg string) box.Spec {
	return box.Spec{
		Image: image, Dir: "/tmp", Env: map[string]string{"LANG": "C.UTF-8"}, Net: box.NetPackages, MemoryMB: 1024, CPUs: 2,
		Name: box.NamePrefix + randHex(6), Timeout: 5 * time.Minute,
		Mounts: []box.Mount{{Host: hx, Path: "/hx"}, {Host: pg, Path: "/pg", Write: true}},
		Cmd:    []string{"sh", "/hx/pg-setup.sh"},
	}
}

// fetchPostgres runs pg-setup.sh in a box with only the script and the new volume pg. When it did not work, got is what
// migrateLines is to say (the setup failed, with the end of what it printed), and ok is false.
func (r *runner) fetchPostgres(ctx context.Context, hx, res, pg string) (got migrateRun, ok bool) {
	fail := func(output string) (migrateRun, bool) {
		return migrateRun{"setup": {code: 1, output: output}, "end": {}}, false
	}
	t := &tail{}
	cmd, done, err := box.Command(ctx, fetchSpec(hx, pg))
	if err != nil {
		why := explain.NotMade("migrations", err, r.ran("migrations"))
		if r.res.Why == nil {
			r.res.Why = &why
		}
		return fail(why.String())
	}
	defer done()
	cmd.Stdout, cmd.Stderr = t, t
	if err := cmd.Run(); err != nil {
		os.WriteFile(filepath.Join(res, "out.setup"), t.b, 0o600)
		return fail("could not get the pinned Postgres. " + t.last())
	}
	return nil, true
}

// writeMigrateLog keeps what every step printed, in the order it ran, for the log the person and the builder read.
func (r *runner) writeMigrateLog(res string, got migrateRun) {
	var b strings.Builder
	for _, k := range []string{"setup", "main_build", "main_migrate", "apply", "again", "dump", "rollback", "reapply", "main_tests"} {
		if o, err := box.ReadFile(filepath.Join(res, "out."+k), 1<<20); err == nil && len(o) > 0 {
			if len(o) > 32<<10 {
				o = o[len(o)-32<<10:]
			}
			fmt.Fprintf(&b, "== %s\n%s\n", k, strings.TrimSpace(string(o)))
		}
	}
	os.WriteFile(filepath.Join(r.dir, "migrations.log"), []byte(b.String()), 0o600)
}
