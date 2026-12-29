package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// A database made before the `via` column (one migration applied, with a decision in it) upgrades in order and keeps its rows.
func TestAnOlderDatabaseUpgradesAndKeepsItsDecisions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hexaship.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(migrations[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO decisions (job_id, head, action, by, why, at) VALUES ('j1','abc1234','approve','person','old',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != len(migrations) {
		t.Fatalf("version %d, want %d: %v", v, len(migrations), err)
	}
	ctx := context.Background()
	if err := s.AddDecision(ctx, core.Decision{JobID: "j1", Head: "abc1234", Action: "allow-push", By: "person", Via: core.ViaDashboard}); err != nil {
		t.Fatal(err)
	}
	ds, err := s.Decisions(ctx, "j1")
	if err != nil || len(ds) != 2 || ds[0].Why != "old" || ds[0].Via != "" || ds[1].Via != core.ViaDashboard {
		t.Fatalf("%+v %v", ds, err)
	}
}
