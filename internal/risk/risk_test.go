package risk

import (
	"strings"
	"testing"
)

func TestAssess(t *testing.T) {
	for file, want := range map[string]string{
		"shop/Billing/charge.go": "payments", "api/checkout.ts": "payments", "web/LoginForm.tsx": "sign-in", "pkg/sso/x.go": "sign-in",
		"models/userProfile.rb": "customer data", "db/users.sql": "customer data", ".github/workflows/ci.yml": "built, tested or shipped",
		"Makefile": "built, tested or shipped", "web/package.json": "built, tested or shipped", "deploy/app.yaml": "built, tested or shipped",
		".hexaship.json": "settings or rules", RulesFile: "settings or rules", "sub/.HEXASHIP.rules.json": "settings or rules",
		"db/migrations/1.sql": "database",
	} {
		got := strings.Join(Assess(Rules{}, []string{file}, nil), "; ")
		if !strings.Contains(got, want) {
			t.Errorf("%s: %q does not say %q", file, got, want)
		}
	}
	for _, file := range []string{"cmd/hexaship/main.go", "docs/lesson.md", "README.md", "internal/tokenizer.go"} {
		if got := Assess(Rules{}, []string{file}, nil); len(got) != 0 {
			t.Errorf("%s: %v", file, got)
		}
	}
	if got := Assess(Rules{}, []string{"a.go"}, []string{"payments", "something-new"}); len(got) != 2 {
		t.Errorf("reviewer findings: %v", got)
	}
}

func TestRepoRules(t *testing.T) {
	r, err := Parse([]byte(`{"payments":["shop/**"],"person":["*.sql","legal/","a/*.txt"]}`))
	if err != nil {
		t.Fatal(err)
	}
	for file, hit := range map[string]bool{"shop/a/b.go": true, "x/y.SQL": true, "legal/a/terms.md": true, "a/b.txt": true,
		"a/b/c.txt": false, "eshop/a.go": false, "main.go": false} {
		if got := len(Assess(r, []string{file}, nil)) > 0; got != hit {
			t.Errorf("%s: %v", file, got)
		}
	}
	// A rule can only add: there is no way to write one that takes a built-in one away.
	for _, bad := range []string{`{"auto":["**"]}`, `{"payments":[]}{"x":1}`, `{"person":[""]}`, `[]`, ``} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if len(Assess(Rules{}, []string{"billing.go"}, nil)) == 0 {
		t.Error("payments let through")
	}
}

func TestUntested(t *testing.T) {
	r, err := Parse([]byte(`{"not_tested":{"wall tests":["/internal/box","/build/box"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := Untested(r, []string{"a.go", "internal/box/box.go"}); len(got) != 1 || got[0] != "wall tests (this change touches internal/box/box.go)" {
		t.Errorf("%q", got)
	}
	if got := Untested(r, []string{"internal/boxes/x.go"}); got != nil {
		t.Errorf("%q", got)
	}
	for _, bad := range []string{`{"not_tested":{"x":[]}}`, `{"not_tested":{"":["a"]}}`, `{"not_tested":{"x":["../a"]}}`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestReserved(t *testing.T) {
	for _, c := range []struct {
		name    string
		rules   []byte
		files   []string
		touches []string
		kept    bool
	}{
		{name: "plain", files: []string{"app.go"}},
		{name: "in a hexaship folder", files: []string{"web/.HexaShip/checks.txt"}, kept: true},
		{name: "by name", files: []string{"src/auth/x.go"}, kept: true},
		{name: "by the plan", files: []string{"app.go"}, touches: []string{"database"}, kept: true},
		{name: "by the repo", rules: []byte(`{"person":["app.go"]}`), files: []string{"app.go"}, kept: true},
		{name: "empty rules file", rules: []byte{}, files: []string{"app.go"}, kept: true},
	} {
		if got := Reserved(c.rules, c.files, c.touches); (len(got) > 0) != c.kept {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// A path says where a change is, not what it does (Intel, 28-12): an "author" page is not sign-in, lesson text is not
// customer data. The real ones still are.
func TestPathsNoLongerOverFlag(t *testing.T) {
	for _, file := range []string{
		"apps/api/src/domains/activity/whats-new/entries/author-data-from-airtable.json", "docs/reference/author-management.md",
		"apps/admin/src/app/(internal)/programs/[slug]/components/lesson-text-editor.tsx", "src/accounting/ledger-view.md",
		"src/personalisedGreeting.tsx", "src/authorBio.tsx", "docs/authors.md", "src/authorship.go",
	} {
		if got := Assess(Rules{}, []string{file}, nil); len(got) != 0 {
			t.Errorf("%s: %v", file, got)
		}
	}
	for file, want := range map[string]string{
		"src/auth/x.go": "sign-in", "src/authentication/flow.ts": "sign-in", "lib/Authorization.java": "sign-in",
		"api/oauthCallback.ts": "sign-in", "src/sessions/store.go": "sign-in", "app/accounts/merge.rb": "customer data", "src/lib/Authorization.go": "sign-in",
		"app/models/member.rb": "customer data", "web/UserProfile.tsx": "customer data",
	} {
		if got := strings.Join(Assess(Rules{}, []string{file}, nil), "; "); !strings.Contains(got, want) {
			t.Errorf("%s: %q does not say %q", file, got, want)
		}
	}
}

func TestSecrets(t *testing.T) {
	for _, file := range []string{".env", "web/.env.production", "deploy/prod.env", "certs/server.pem", "keys/id_ed25519", "config/credentials.yml",
		"infra/prod.tfvars", "src/secrets/loader.go", "android/release.keystore"} {
		if got := strings.Join(Assess(Rules{}, []string{file}, nil), "; "); !strings.Contains(got, "secret") {
			t.Errorf("%s: %q", file, got)
		}
	}
	for _, file := range []string{".env.example", "web/.env.sample", "config/app.env.template"} {
		if got := strings.Join(Assess(Rules{}, []string{file}, nil), "; "); strings.Contains(got, "secret") {
			t.Errorf("%s: %q", file, got)
		}
	}
	key := "github_pat_" + strings.Repeat("A1b2", 10)
	for _, line := range []string{
		`const token = "` + key + `"`, `  "apiKey": "AbCdEf1234567890xyz",`, `DB_PASSWORD="Tr0ub4dor&3horse"`, "-----BEGIN OPENSSH PRIVATE KEY-----",
	} {
		patch := "diff --git a/src/app.ts b/src/app.ts\n--- a/src/app.ts\n+++ b/src/app.ts\n@@ -1 +1,2 @@\n x\n+" + line + "\n"
		if got := strings.Join(AssessChange(Rules{}, []string{"src/app.ts"}, []byte(patch), true), "; "); !strings.Contains(got, "secret (src/app.ts)") &&
			!strings.Contains(got, "a key or a password (src/app.ts)") {
			t.Errorf("%q: %q", line, got)
		}
	}
	for _, line := range []string{`const key = process.env.API_KEY`, `password: "${DB_PASSWORD}"`, `password: ""`, `apiKey: config.apiKey,`} {
		patch := "diff --git a/src/app.ts b/src/app.ts\n--- a/src/app.ts\n+++ b/src/app.ts\n@@ -1 +1,2 @@\n x\n+" + line + "\n"
		if got := AssessChange(Rules{}, []string{"src/app.ts"}, []byte(patch), true); len(got) != 0 {
			t.Errorf("%q: %q", line, got)
		}
	}
	// A removed line takes a secret away; it adds none.
	patch := "diff --git a/src/app.ts b/src/app.ts\n--- a/src/app.ts\n+++ b/src/app.ts\n@@ -1,2 +1 @@\n x\n-const token = \"" + key + "\"\n"
	if got := AssessChange(Rules{}, []string{"src/app.ts"}, []byte(patch), true); len(got) != 0 {
		t.Errorf("removed: %q", got)
	}
}

func migration(file, sql string) []byte {
	var b strings.Builder
	b.WriteString("diff --git a/" + file + " b/" + file + "\nnew file mode 100644\n--- /dev/null\n+++ b/" + file + "\n@@ -0,0 +1 @@\n")
	for _, l := range strings.Split(sql, "\n") {
		b.WriteString("+" + l + "\n")
	}
	return []byte(b.String())
}

// Add-only database changes and ones that change what is stored are told apart; add-only is only said when the whole
// change was read.
func TestDatabaseAltersOrAddsOnly(t *testing.T) {
	const f = "packages/database/prisma/migrations/20270724150000_x/migration.sql"
	for _, sql := range []string{
		`UPDATE "Author" SET "financeEmail" = 'a@b.c' WHERE id = 1;`, "DELETE FROM sessions WHERE expired;", `ALTER TABLE "User" DROP COLUMN "age";`,
		"ALTER TABLE users\n  ALTER COLUMN age TYPE bigint;", `ALTER TABLE "Lesson" ALTER COLUMN "text" SET NOT NULL;`, "DROP TABLE old_things;",
		"ALTER TABLE a RENAME TO b;", "TRUNCATE audit;", "ALTER TABLE a RENAME COLUMN x TO y;",
	} {
		got := strings.Join(AssessChange(Rules{}, []string{f}, migration(f, sql), true), "; ")
		if !strings.Contains(got, "changes or removes data already in the database") || strings.Contains(got, "it changes the database") {
			t.Errorf("%q: %q", sql, got)
		}
	}
	for _, sql := range []string{
		`CREATE TABLE "LessonText" (id text PRIMARY KEY, body text);`, `ALTER TABLE "Lesson" ADD COLUMN "text" TEXT;`,
		"CREATE INDEX lesson_text_idx ON lesson(text);", "-- we never UPDATE here\nINSERT INTO kinds (name) VALUES ('a');",
	} {
		got := strings.Join(AssessChange(Rules{}, []string{f}, migration(f, sql), true), "; ")
		if !strings.Contains(got, "it changes the database, adding only ("+f+")") || strings.Contains(got, "already") {
			t.Errorf("%q: %q", sql, got)
		}
		if got := strings.Join(AssessChange(Rules{}, []string{f}, migration(f, sql), false), "; "); got != "it changes the database ("+f+")" {
			t.Errorf("part of the patch, %q: %q", sql, got)
		}
	}
	// Rails and Alembic say it in their own words; an UPDATE in application code is not a migration.
	if got := strings.Join(AssessChange(Rules{}, []string{"db/migrate/1_x.rb"}, migration("db/migrate/1_x.rb", "remove_column :users, :age"), true), "; "); !strings.Contains(got, "already") {
		t.Errorf("rails: %q", got)
	}
	if got := AssessChange(Rules{}, []string{"src/repo.ts"}, migration("src/repo.ts", "await db.query(`UPDATE lessons SET text = $1`)"), true); len(got) != 0 {
		t.Errorf("code: %q", got)
	}
}

// From review: lower-case glued names still flag; only the known harmless words are taken out.
func TestGluedNamesStillFlag(t *testing.T) {
	for file, want := range map[string]string{
		"pkg/basicauth.go": "sign-in", "middleware/sessionstore.go": "sign-in", "internal/usersession.go": "sign-in",
		"models/userprofile.go": "customer data", "models/useraccount.go": "customer data", "src/pages/unauthorized.tsx": "sign-in",
		"src/authguard.ts": "sign-in", "lib/nextauth.config.ts": "sign-in", "src/myaccount/index.tsx": "customer data",
		"src/personaldata.go": "customer data", "src/authority.go": "sign-in", "lib/passport.js": "sign-in", "src/authorize.ts": "sign-in",
		"web/signUp.tsx": "sign-in",
	} {
		if got := strings.Join(Assess(Rules{}, []string{file}, nil), "; "); !strings.Contains(got, want) {
			t.Errorf("%s: %q does not say %q", file, got, want)
		}
	}
	for _, file := range []string{"certs/distribution.p12", "ios/dist.p12", ".envrc", "deploy/kubeconfig", "keys/id_rsa_deploy", "AuthKey_X.p8"} {
		if got := strings.Join(Assess(Rules{}, []string{file}, nil), "; "); !strings.Contains(got, "secret") {
			t.Errorf("%s: %q", file, got)
		}
	}
}

func dbPatch(file, old, new string, created bool) []byte {
	from := "a/" + file
	if created {
		from = "/dev/null"
	}
	var b strings.Builder
	b.WriteString("diff --git a/" + file + " b/" + file + "\n--- " + from + "\n+++ b/" + file + "\n@@ -1 +1 @@\n")
	for _, l := range strings.Split(old, "\n") {
		if l != "" {
			b.WriteString("-" + l + "\n")
		}
	}
	for _, l := range strings.Split(new, "\n") {
		if l != "" {
			b.WriteString("+" + l + "\n")
		}
	}
	return []byte(b.String())
}

// From review: "adding only" is said only for new SQL files whose every statement adds; a removed line, a deleted file, a
// statement not known and a forged header all lose it.
func TestAddingOnlyIsEarned(t *testing.T) {
	const f = "db/migrations/2_x.sql"
	says := func(patch []byte, files ...string) string {
		return strings.Join(AssessChange(Rules{}, files, patch, true), "; ")
	}
	if got := says(dbPatch("prisma/schema.prisma", "  age Int", "  name String?", false), "prisma/schema.prisma"); !strings.Contains(got, "already in the database") {
		t.Errorf("dropped field: %q", got)
	}
	del := []byte("diff --git a/" + f + " b/" + f + "\ndeleted file mode 100644\n--- a/" + f + "\n+++ /dev/null\n@@ -1 +0,0 @@\n-CREATE TABLE a (id int);\n")
	if got := says(del, f); !strings.Contains(got, "already in the database") {
		t.Errorf("deleted migration: %q", got)
	}
	if got := says(dbPatch("prisma/schema.prisma", "", "  name String?", false), "prisma/schema.prisma"); got != "it changes the database (prisma/schema.prisma)" {
		t.Errorf("not SQL, nothing removed: %q", got)
	}
	for _, sql := range []string{
		"ALTER TABLE u MODIFY COLUMN a INT;", "ALTER TABLE u CHANGE a b INT;", "RENAME TABLE a TO b;", "INSERT INTO a VALUES (1) ON DUPLICATE KEY UPDATE x=1;",
		"EXEC sp_rename 'a', 'b';", "INSERT INTO a VALUES ('--'); DROP TABLE users;", "INSERT INTO a (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET v = 2;",
	} {
		if got := says(dbPatch(f, "", sql, true), f); !strings.Contains(got, "already in the database") {
			t.Errorf("%q: %q", sql, got)
		}
	}
	for file, code := range map[string]string{
		"app/migrations/0002.py": "migrations.RemoveField(model_name='u', name='age'),", "db/migrate/2_x.js": "await queryInterface.removeColumn('u', 'age')",
		"migrations/2_x.js": "table.string('name').alter()", "priv/repo/migrations/2_x.exs": "  remove :age",
	} {
		if got := says(dbPatch(file, "", code, true), file); !strings.Contains(got, "already in the database") {
			t.Errorf("%s: %q", file, got)
		}
	}
	if got := says(dbPatch(f, "", "GRANT SELECT ON a TO b;", true), f); got != "it changes the database ("+f+")" {
		t.Errorf("unknown statement: %q", got)
	}
	forged := []byte("diff --git a/" + f + " b/" + f + "\nnew file mode 100644\n--- /dev/null\n+++ b/" + f + "\n@@ -0,0 +1,4 @@\n+/*\n+++ b/README.md\n+*/\n+DROP TABLE users;\n")
	if got := says(forged, f); !strings.Contains(got, "already in the database ("+f+")") {
		t.Errorf("forged header: %q", got)
	}
	quoted := []byte("diff --git \"a/db/caf\\303\\251.sql\" \"b/db/caf\\303\\251.sql\"\n--- /dev/null\n+++ \"b/db/caf\\303\\251.sql\"\n@@ -0,0 +1 @@\n+DROP TABLE x;\n")
	if got := says(quoted, "db/café.sql"); !strings.Contains(got, "already in the database (db/café.sql)") {
		t.Errorf("quoted name: %q", got)
	}
	for _, line := range []string{`password: "correcthorsebattery"`, `db_password = "horse-battery-st"`} {
		if got := says(dbPatch("src/cfg.ts", "", line, false), "src/cfg.ts"); !strings.Contains(got, "secret") {
			t.Errorf("passphrase %q: %q", line, got)
		}
	}
	if got := says(dbPatch("src/i18n.ts", "", `passwordLabel: "Enter password"`, false), "src/i18n.ts"); strings.Contains(got, "secret") {
		t.Errorf("a label is no password: %q", got)
	}
	if got := says(dbPatch("src/routes.ts", "", `const passwordResetPath = "/password/reset"`, false), "src/routes.ts"); strings.Contains(got, "secret") {
		t.Errorf("a path is no password: %q", got)
	}
}
