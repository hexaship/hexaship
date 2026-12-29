package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

var _ core.IncomingStore = (*Store)(nil)

// incomingSchema is kept apart from the numbered migrations: it only ever adds tables that are not there yet.
func (s *Store) incomingSchema() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS verdicts (seq INTEGER PRIMARY KEY AUTOINCREMENT, remote TEXT, data TEXT);
CREATE TABLE IF NOT EXISTS records (seq INTEGER PRIMARY KEY AUTOINCREMENT, remote TEXT, pr INTEGER, job_id TEXT, head TEXT, base TEXT,
	action TEXT, by TEXT, why TEXT, at INTEGER);
`)
	return err
}

func (s *Store) SaveVerdict(ctx context.Context, v core.Verdict) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO verdicts (remote, data) VALUES (?,?)`, v.Remote, string(b))
	return err
}

func (s *Store) Verdicts(ctx context.Context, remote string) ([]core.Verdict, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM verdicts WHERE remote = ? ORDER BY seq`, remote)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Verdict
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var v core.Verdict
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			return nil, fmt.Errorf("a stored verdict is not readable: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) AddRecord(ctx context.Context, r core.Record) error {
	if r.At.IsZero() {
		r.At = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO records (remote, pr, job_id, head, base, action, by, why, at) VALUES (?,?,?,?,?,?,?,?,?)`,
		r.Remote, r.PR, r.JobID, r.Head, r.Base, r.Action, r.By, r.Why, r.At.UnixNano())
	return err
}

func (s *Store) Records(ctx context.Context) ([]core.Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT remote, pr, job_id, head, base, action, by, why, at FROM records ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Record
	for rows.Next() {
		var r core.Record
		var at int64
		if err := rows.Scan(&r.Remote, &r.PR, &r.JobID, &r.Head, &r.Base, &r.Action, &r.By, &r.Why, &at); err != nil {
			return nil, err
		}
		r.At = time.Unix(0, at)
		out = append(out, r)
	}
	return out, rows.Err()
}
