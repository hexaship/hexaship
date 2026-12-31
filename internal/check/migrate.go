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

// The Postgres release: pixeltable-pgserver 0.7.2 holds PostgreSQL 16.15. The two hashes are of its CPython 3.13 manylinux wheels
// for x86-64 and arm64, the Python of the box image; a box with another Python finds no wheel with a pinned hash and the step
// says it could not get Postgres. Raise the version and both hashes together, and run the box tests.
const (
	postgresPackage = "pixeltable-pgserver==0.7.2"
	postgresAmd64   = "f0515ed10731b538fc5962d4b9e1c5c373c4baaabcc542046a16ac34ebdd8404"
	postgresArm64   = "028001078d780a988b7e6361dc561c5dd154c234ded60826161cc543016538c0"
)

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

// migrateLines turns what the script left into the check's lines, one per step, in order. Nothing that was not run counts as
// passed: after the first step that did not pass, the steps behind it are one NOT TESTED line.
func migrateLines(p core.Profile, got migrateRun) []Migration {
	setup, ok := got["setup"]
	if !ok || setup.code != 0 {
		why := "no Postgres could be started in the box for this check, so the migrations were not tried."
		if ok {
			why = asked("a throwaway Postgres could not be started in the box, so the migrations were not tried.", setup.output)
		}
		return []Migration{{Name: "migrations, a throwaway database", Status: "not_tested", Reason: why}}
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
		steps = append(steps, one{key: "main_build", name: "migrations, main's build (" + shown(p.Build) + ")",
			bad: "main's own build failed, so main's migrations could not be tried."})
	}
	steps = append(steps,
		one{key: "main_migrate", name: "migrations, main's migrate on an empty database (" + shown(p.Migrate) + ")",
			bad: "main's own migrations do not apply to an empty database. Fix main first; the change was not tried."},
		one{key: "apply", name: "migrations, the change's migrate on top of main's (" + shown(p.Migrate) + ")",
			bad: "the change's migrations do not apply on top of main's."},
		one{key: "again", name: "migrations, the change's migrate run a second time (" + shown(p.Migrate) + ")",
			bad:       "the change's migrate failed when run a second time. Make it safe to run twice, or have the tool skip what it already applied.",
			schema:    "again_schema",
			schemaBad: "the change's migrate changed the database again when run a second time. Run twice, it must change nothing."},
	)
	if p.Rollback == "" {
		steps = append(steps, one{name: "migrations, rollback", why: "the settings name no rollback command"})
	} else {
		steps = append(steps,
			one{key: "rollback", name: "migrations, rollback (" + shown(p.Rollback) + ")",
				bad: "the change's rollback command failed."},
			one{key: "reapply", name: "migrations, migrate again after the rollback (" + shown(p.Migrate) + ")",
				bad:       "the change's migrate failed after the rollback: the rollback left a database it cannot migrate again.",
				schema:    "reapply_schema",
				schemaBad: "after the rollback and a new migrate the schema is not the same as before the rollback. The rollback must undo exactly what the migration did."})
	}
	if p.Test != "" {
		steps = append(steps, one{key: "main_tests", name: "migrations, main's tests on the migrated database (" + shown(p.Test) + ")",
			bad: "main's own tests fail on the database the change migrated: existing code does not work with the new schema."})
	}

	var out []Migration
	// lost is the line of a step that has no result: the schema could not be dumped, or the box ended.
	lost := func(name string) Migration {
		if d, bad := got["dump"]; bad && d.code != 0 {
			return Migration{Name: "migrations, the schema", Status: "not_tested",
				Reason: asked("the schema could not be read from the database, so the runs could not be compared.", d.output)}
		}
		return Migration{Name: name, Status: "not_tested", Reason: "the box ended before it ran"}
	}
	// stop ends the run at step i, with one line for everything behind it.
	stop := func(i int, why string) []Migration {
		if rest := steps[i+1:]; len(rest) > 0 {
			out = append(out, Migration{Name: "migrations, the steps after it", Status: "not_tested", Reason: why})
		}
		return out
	}
	for i, s := range steps {
		if s.why != "" {
			out = append(out, Migration{Name: s.name, Status: "not_tested", Reason: s.why})
			continue
		}
		r, ok := got[s.key]
		if !ok {
			out = append(out, lost(s.name))
			return stop(i, "not run: an earlier step did not run")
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
	}
	return got
}

// migrationsSkipped is for a run that stopped before the migrations could: with a migrate command in the settings that is a
// NOT TESTED line, never a pass. Without one there is nothing to say here.
func (r *runner) migrationsSkipped(why string) {
	if r.prof.Migrate == "" {
		return
	}
	r.res.Migrate = "not_tested"
	r.res.Migrations = []Migration{{Name: "migrations", Status: "not_tested", Reason: why}}
	r.line("not_tested", "migrations", why)
}

// migrations runs the check. main is Hexaship's own plain export of the main branch; the change is r.src, already built.
func (r *runner) migrations(ctx context.Context) {
	p := r.prof
	if p.Migrate == "" {
		r.res.Migrate = "none" // not a failed check and not a line: a repo with no database is not held up (the receipt says "not checked")
		return
	}
	notTested := func(why string) {
		r.res.Migrate = "not_tested"
		r.res.Migrations = []Migration{{Name: "migrations", Status: "not_tested", Reason: why}}
		r.line("not_tested", "migrations", why)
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
	}{"migrate.sh": {migrateScript, 0o644}, "postgres.txt": {postgresRequirements(), 0o644}, "bin/hexaship-sql": {sqlScript, 0o755}} {
		err := os.MkdirAll(filepath.Dir(filepath.Join(hx, name)), 0o700)
		if err == nil {
			err = os.WriteFile(filepath.Join(hx, name), f.body, f.mode)
		}
		if err != nil {
			notTested("could not write the migrations script: " + err.Error())
			return
		}
	}
	env := r.cacheEnv()
	inOut := func(s string) string { return strings.ReplaceAll(s, "{out}", outPath) }
	env["HX_BUILD"], env["HX_MIGRATE"], env["HX_ROLLBACK"], env["HX_TEST"] = inOut(p.Build), inOut(p.Migrate), inOut(p.Rollback), inOut(p.Test)
	mounts, script := r.withNode([]box.Mount{
		{Host: hx, Path: "/hx"}, {Host: res, Path: "/migrate", Write: true},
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
		r.res.Why = &why
		r.res.Migrate = "not_tested"
		r.res.Migrations = []Migration{{Name: "migrations", Status: "not_tested", Reason: why.String()}}
		r.line("not_tested", "migrations", why.String())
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
	r.res.Migrations = migrateLines(p, got)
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
	if r.res.Migrate != "passed" {
		r.blocked("migrations", p.Migrate, blocks.List())
	}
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
