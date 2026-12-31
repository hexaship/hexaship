package learn

import (
	"testing"
	"testing/fstest"
)

func sqlFiles(names ...string) fstest.MapFS {
	m := fstest.MapFS{}
	for _, n := range names {
		m[n] = &fstest.MapFile{Data: []byte("select 1;\n")}
	}
	return m
}

func TestPlainSQLMigrationsAreFoundByTheirPairs(t *testing.T) {
	for name, c := range map[string]struct {
		fs   fstest.MapFS
		dir  string
		all  bool
		cmds [2]string
	}{
		"pairs": {sqlFiles("db/migrations/0001_a.up.sql", "db/migrations/0001_a.down.sql", "db/migrations/0002_b.up.sql", "db/migrations/0002_b.down.sql"),
			"db/migrations", true, [2]string{"hexaship-sql migrate db/migrations", "hexaship-sql rollback db/migrations"}},
		"a missing down file": {sqlFiles("migrations/1_a.up.sql", "migrations/1_a.down.sql", "migrations/2_b.up.sql"),
			"migrations", false, [2]string{"hexaship-sql migrate migrations", ""}},
		"the folder with the most":        {sqlFiles("a/1_x.up.sql", "a/1_x.down.sql", "b/1_x.up.sql", "b/2_y.up.sql", "b/1_x.down.sql", "b/2_y.down.sql"), "b", true, [2]string{"hexaship-sql migrate b", "hexaship-sql rollback b"}},
		"a tie goes to the shallower":     {sqlFiles("x/y/1_x.up.sql", "x/y/1_x.down.sql", "z/1_x.up.sql", "z/1_x.down.sql"), "z", true, [2]string{"hexaship-sql migrate z", "hexaship-sql rollback z"}},
		"other people's code":             {sqlFiles("node_modules/pkg/1_x.up.sql", "vendor/a/1_x.up.sql", ".git/1_x.up.sql"), "", false, [2]string{}},
		"a name the shell would split":    {sqlFiles("my migrations/1_x.up.sql", "my migrations/1_x.down.sql", "semi;colon/1_x.up.sql"), "", false, [2]string{}},
		"no sql":                          {sqlFiles("README.md", "src/main.go"), "", false, [2]string{}},
		"a name with no version":          {sqlFiles("m/init.up.sql", "m/init.down.sql"), "", false, [2]string{}},
		"one such file spoils the folder": {sqlFiles("m/1_a.up.sql", "m/1_a.down.sql", "m/seed.up.sql"), "", false, [2]string{}},
		"a version as a number only":      {sqlFiles("m/20260101120000_a.up.sql", "m/20260101120000_a.down.sql"), "m", true, [2]string{"hexaship-sql migrate m", "hexaship-sql rollback m"}},
		"a down file with no version":     {sqlFiles("m/1_a.up.sql", "m/1_a.down.sql", "m/undo.down.sql"), "", false, [2]string{}},
		"only down files":                 {sqlFiles("m/1_x.down.sql"), "", false, [2]string{}},
		"too deep":                        {sqlFiles("a/b/c/d/e/1_x.up.sql"), "", false, [2]string{}},
	} {
		dir, all := PlainSQL(c.fs)
		if dir != c.dir || all != c.all {
			t.Errorf("%s: %q %v", name, dir, all)
			continue
		}
		if dir == "" {
			continue
		}
		m, r, src := MigrateCommands(dir, all)
		if m != c.cmds[0] || r != c.cmds[1] || src[Migrate] == "" || src[Rollback] == "" {
			t.Errorf("%s: %q %q %v", name, m, r, src)
		}
	}
}
