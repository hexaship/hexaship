// Package store keeps jobs in one SQLite file in Home. It knows nothing about git or agents.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type Store struct {
	db      *sql.DB
	lockDir string

	mu    sync.Mutex
	marks map[string]func() // the places in line this Store holds, by job id: letting go closes the lock file
}

var _ core.Store = (*Store)(nil)

// Open creates the folder (0700) and file (0600) if needed and migrates the schema.
func Open(path string) (*Store, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(filepath.Join(dir, "locks"), 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700) // MkdirAll leaves an existing folder alone; only matters for ours
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()

	dsn := "file:" + path + "?_txlock=immediate&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db, lockDir: filepath.Join(dir, "locks"), marks: map[string]func(){}}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.incomingSchema(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

var migrations = []string{`
CREATE TABLE jobs (
	id TEXT PRIMARY KEY, repo_dir TEXT, remote TEXT, request TEXT, ticket INTEGER,
	builder TEXT, reviewer TEXT, branch TEXT, base TEXT, work_dir TEXT,
	plan TEXT, answers TEXT, state TEXT, need TEXT, reason TEXT, session_id TEXT,
	head TEXT, passed TEXT, pr INTEGER, pr_url TEXT, findings TEXT, created INTEGER, updated INTEGER
);
CREATE TABLE events (seq INTEGER PRIMARY KEY AUTOINCREMENT, job_id TEXT, at INTEGER, kind TEXT, text TEXT);
CREATE INDEX events_job ON events(job_id);
CREATE TABLE decisions (seq INTEGER PRIMARY KEY AUTOINCREMENT, job_id TEXT, head TEXT, action TEXT, by TEXT, why TEXT, at INTEGER);
CREATE INDEX decisions_job ON decisions(job_id);
CREATE TABLE flags (name TEXT PRIMARY KEY, on_ INTEGER);
`, `
ALTER TABLE decisions ADD COLUMN via TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE jobs ADD COLUMN planner TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE jobs ADD COLUMN watch TEXT NOT NULL DEFAULT '';
`}

func (s *Store) migrate() error {
	// Immediate transaction so two processes opening a new file do not both migrate.
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var v int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		if _, err := tx.Exec(migrations[i]); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	if v < len(migrations) {
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(migrations))); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const idAlphabet = "abcdefghjkmnpqrstuvwxyz23456789" // no i, l, o, 0, 1

func newID() string {
	b := make([]byte, idLen)
	for i := range b {
		for {
			var r [1]byte
			rand.Read(r[:])
			if int(r[0]) < 255-255%len(idAlphabet) { // no modulo bias
				b[i] = idAlphabet[int(r[0])%len(idAlphabet)]
				break
			}
		}
	}
	return string(b)
}

const idLen = 4

// ValidID says whether s has the shape of a job id.
func ValidID(s string) bool {
	return len(s) == idLen && strings.Trim(s, idAlphabet) == ""
}

func isConstraint(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && (e.Code()&0xff) == sqlite3.SQLITE_CONSTRAINT
}

const jobCols = `id, repo_dir, remote, request, ticket, builder, reviewer, branch, base, work_dir,
	plan, answers, state, need, reason, session_id, head, passed, pr, pr_url, findings, created, updated, planner, watch`

type scanner interface{ Scan(...any) error }

func scanJob(r scanner) (*core.Job, error) {
	var j core.Job
	var plan, answers, findings, watch string
	var state, need string
	var created, updated int64
	err := r.Scan(&j.ID, &j.RepoDir, &j.Remote, &j.Request, &j.Ticket, &j.Builder, &j.Reviewer, &j.Branch, &j.Base, &j.WorkDir,
		&plan, &answers, &state, &need, &j.Reason, &j.SessionID, &j.Head, &j.Passed, &j.PR, &j.PRURL, &findings, &created, &updated, &j.Planner, &watch)
	if err != nil {
		return nil, err
	}
	j.State, j.Need = core.State(state), core.Need(need)
	if watch != "" {
		j.Watch = new(core.MergeWatch)
		if err := json.Unmarshal([]byte(watch), j.Watch); err != nil {
			// One unreadable watch must not make every job unreadable: the job is shown without it, and says so.
			j.Watch = &core.MergeWatch{Done: true, Result: "The saved record of this merge's watch could not be read, so main was not followed. Look at its CI and deploys yourself."}
		}
	}
	j.Created, j.Updated = time.Unix(0, created), time.Unix(0, updated)
	for _, p := range []struct {
		s string
		v any
	}{{plan, &j.Plan}, {answers, &j.Answers}, {findings, &j.Findings}} {
		if err := json.Unmarshal([]byte(p.s), p.v); err != nil {
			return nil, fmt.Errorf("job %s: %w", j.ID, err)
		}
	}
	return &j, nil
}

func jobArgs(j *core.Job) ([]any, error) {
	plan, err := json.Marshal(j.Plan)
	if err != nil {
		return nil, err
	}
	answers, _ := json.Marshal(j.Answers) // nil slice stores "null", reads back as nil
	findings, _ := json.Marshal(j.Findings)
	watch := []byte{}
	if j.Watch != nil {
		var err error
		if watch, err = json.Marshal(j.Watch); err != nil {
			return nil, err
		}
	}
	return []any{j.ID, j.RepoDir, j.Remote, j.Request, j.Ticket, j.Builder, j.Reviewer, j.Branch, j.Base, j.WorkDir,
		string(plan), string(answers), string(j.State), string(j.Need), j.Reason, j.SessionID, j.Head, j.Passed, j.PR, j.PRURL,
		string(findings), j.Created.UnixNano(), j.Updated.UnixNano(), j.Planner, string(watch)}, nil
}

func (s *Store) CreateJob(ctx context.Context, j *core.Job) error {
	now := time.Now()
	j.Created, j.Updated = now, now
	if j.State == "" {
		j.State = core.Planning
	}
	for try := 0; try < 50; try++ {
		j.ID = newID()
		args, err := jobArgs(j)
		if err != nil {
			return err
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO jobs (`+jobCols+`) VALUES (`+strings.TrimSuffix(strings.Repeat("?,", 25), ",")+`)`, args...)
		if err == nil {
			return nil
		}
		if !isConstraint(err) {
			return err
		}
	}
	return errors.New("could not find a free job id")
}

func (s *Store) Job(ctx context.Context, id string) (*core.Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.ErrNotFound
	}
	return j, err
}

func (s *Store) Jobs(ctx context.Context) ([]*core.Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobCols+` FROM jobs ORDER BY created DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*core.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) Update(ctx context.Context, id string, fn func(*core.Job) error) (*core.Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	j, err := scanJob(tx.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := fn(j); err != nil {
		return nil, err
	}
	j.ID = id
	j.Updated = time.Now()
	args, err := jobArgs(j)
	if err != nil {
		return nil, err
	}
	set := strings.TrimPrefix(strings.ReplaceAll(jobCols, ",", " = ?,")+" = ?", "id = ?,")
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET `+set+` WHERE id = ?`, append(args[1:], id)...); err != nil {
		return nil, err
	}
	return j, tx.Commit()
}

func (s *Store) AddEvent(ctx context.Context, e core.Event) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO events (job_id, at, kind, text) VALUES (?,?,?,?)`, e.JobID, e.At.UnixNano(), e.Kind, e.Text)
	return err
}

func (s *Store) Events(ctx context.Context, jobID string) ([]core.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT job_id, at, kind, text FROM events WHERE job_id = ? ORDER BY seq`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Event
	for rows.Next() {
		var e core.Event
		var at int64
		if err := rows.Scan(&e.JobID, &at, &e.Kind, &e.Text); err != nil {
			return nil, err
		}
		e.At = time.Unix(0, at)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) AddDecision(ctx context.Context, d core.Decision) error {
	if d.At.IsZero() {
		d.At = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO decisions (job_id, head, action, by, via, why, at) VALUES (?,?,?,?,?,?,?)`,
		d.JobID, d.Head, d.Action, d.By, d.Via, d.Why, d.At.UnixNano())
	return err
}

func (s *Store) Decisions(ctx context.Context, jobID string) ([]core.Decision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT job_id, head, action, by, via, why, at FROM decisions WHERE job_id = ? ORDER BY seq`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Decision
	for rows.Next() {
		var d core.Decision
		var at int64
		if err := rows.Scan(&d.JobID, &d.Head, &d.Action, &d.By, &d.Via, &d.Why, &at); err != nil {
			return nil, err
		}
		d.At = time.Unix(0, at)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) Halted(ctx context.Context) (bool, error) {
	var on int
	err := s.db.QueryRowContext(ctx, `SELECT on_ FROM flags WHERE name = 'halted'`).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return on != 0, err
}

func (s *Store) SetHalted(ctx context.Context, on bool) error {
	v := 0
	if on {
		v = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO flags (name, on_) VALUES ('halted', ?) ON CONFLICT(name) DO UPDATE SET on_ = excluded.on_`, v)
	return err
}

// ErrClaimed means another process is already working the job.
var ErrClaimed = core.ErrClaimed

var idRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// Claim takes an flock on a per-job file. The kernel drops it when the process dies.
func (s *Store) Claim(ctx context.Context, id string) (func(), error) {
	if !idRe.MatchString(id) {
		return nil, core.ErrNotFound
	}
	if _, err := s.Job(ctx, id); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.lockDir, id+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrClaimed
		}
		return nil, err
	}
	var once bool
	return func() {
		if once {
			return
		}
		once = true
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// Slot takes one of max places, each a lock file the kernel frees when the process dies. A guard lock is held while looking,
// and every possible place is counted, so the limit also holds right after it was lowered. It knows nothing of the line;
// jobs use Enter.
func (s *Store) Slot(ctx context.Context, max int) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	guard, err := s.lock(guardFile, syscall.LOCK_EX)
	if err != nil {
		return nil, err
	}
	defer guard()
	return s.slotLocked(max)
}

const guardFile = "slot-guard.lock"

// slotLocked is Slot with the guard held.
func (s *Store) slotLocked(max int) (func(), error) {
	held, free := 0, func() {}
	found := false
	for i := 0; i < core.MostRunning || i < max; i++ {
		release, err := s.lock(fmt.Sprintf("slot-%d.lock", i), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case errors.Is(err, syscall.EWOULDBLOCK):
			held++
		case err != nil:
			free()
			return nil, err
		case !found && i < max:
			free, found = release, true
		default:
			release()
		}
	}
	if !found || held >= max {
		free()
		return nil, core.ErrNoSlot
	}
	return free, nil
}

// Enter asks for a slot for the claimed job id, in the order jobs asked. With nobody in line and a slot free it takes the
// slot at once and the job is never in line. Otherwise the job is put in line, behind every job already there, and
// ErrNoSlot comes back with how many jobs are ahead; the job asks again later, and each ask is its sign of life. A job in
// line whose last ask is older than stale (the process is stopped or stuck) is passed over, not waited for. All of it is
// decided in one hold of the guard, so two jobs never both think they are first. The place in line is let go by Leave, by
// getting the slot, or when the process dies.
func (s *Store) Enter(ctx context.Context, id string, max int, stale time.Duration) (release func(), ahead int, err error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if !idRe.MatchString(id) {
		return nil, 0, core.ErrNotFound
	}
	guard, err := s.lock(guardFile, syscall.LOCK_EX)
	if err != nil {
		return nil, 0, err
	}
	defer guard()
	s.mu.Lock()
	_, inLine := s.marks[id]
	s.mu.Unlock()
	var mine int64
	line := s.waiting(id, stale)
	for _, w := range line {
		if w.id == id {
			mine = w.place
		}
	}
	for _, w := range line {
		if w.id != id && (!inLine || w.place < mine || w.place == mine && w.id < id) {
			ahead++
		}
	}
	if ahead == 0 {
		release, err := s.slotLocked(max)
		if err == nil {
			s.dropLocked(id)
			return release, 0, nil
		}
		if !errors.Is(err, core.ErrNoSlot) {
			return nil, 0, err
		}
	}
	if inLine {
		now := time.Now()
		_ = os.Chtimes(filepath.Join(s.lockDir, id+".queued"), now, now)
	} else if err := s.enqueueLocked(id); err != nil {
		return nil, 0, err
	}
	return nil, ahead, core.ErrNoSlot
}

// Leave takes the job out of line. Doing it again does nothing.
func (s *Store) Leave(id string) {
	if !idRe.MatchString(id) {
		return
	}
	if guard, err := s.lock(guardFile, syscall.LOCK_EX); err == nil {
		defer guard()
	} // without the guard the mark is still let go: a reader meanwhile may see it a moment late
	s.dropLocked(id)
}

// Queue puts the job in line behind every job already there, until release or the process dies. Queued reads that.
func (s *Store) Queue(id string) (func(), error) {
	if !idRe.MatchString(id) {
		return nil, core.ErrNotFound
	}
	guard, err := s.lock(guardFile, syscall.LOCK_EX)
	if err != nil {
		return nil, err
	}
	defer guard()
	if err := s.enqueueLocked(id); err != nil {
		return nil, err
	}
	return func() { s.Leave(id) }, nil
}

// enqueueLocked makes the mark: a lock file that holds the job's place in line, written under the guard so no two places are
// the same number. The caller holds the guard.
func (s *Store) enqueueLocked(id string) error {
	s.mu.Lock()
	_, there := s.marks[id]
	s.mu.Unlock()
	if there {
		return nil
	}
	path := filepath.Join(s.lockDir, id+".queued")
	release, err := s.lock(id+".queued", syscall.LOCK_EX)
	if err != nil {
		return err
	}
	place := time.Now().UnixNano()
	for _, w := range s.waiting(id, 0) {
		if w.id != id && w.place >= place {
			place = w.place + 1 // the clock stepped back: still behind everyone in line
		}
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf("%d\n", place)), 0o600); err != nil {
		os.Remove(path)
		release()
		return err
	}
	s.mu.Lock()
	s.marks[id] = release
	s.mu.Unlock()
	return nil
}

// dropLocked takes the mark away: the file goes, then the lock. The caller holds the guard.
func (s *Store) dropLocked(id string) {
	s.mu.Lock()
	release, ok := s.marks[id]
	delete(s.marks, id)
	s.mu.Unlock()
	if ok {
		os.Remove(filepath.Join(s.lockDir, id+".queued"))
		release()
	}
}

type waiter struct {
	id    string
	place int64
}

// waiting lists the jobs in line, in no order. A mark nobody holds (its process died) is deleted. With stale above zero, jobs
// whose last sign of life is older are left out, except self. The caller holds the guard.
func (s *Store) waiting(self string, stale time.Duration) (out []waiter) {
	marks, _ := filepath.Glob(filepath.Join(s.lockDir, "*.queued"))
	for _, m := range marks {
		id := strings.TrimSuffix(filepath.Base(m), ".queued")
		if !s.Queued(id) {
			os.Remove(m)
			continue
		}
		if st, err := os.Stat(m); err != nil || stale > 0 && id != self && time.Since(st.ModTime()) > stale {
			continue
		}
		var place int64
		if b, err := os.ReadFile(m); err == nil {
			fmt.Sscan(string(b), &place)
		}
		out = append(out, waiter{id, place})
	}
	return out
}

// Queued tries a shared lock, so two processes looking at once do not see each other as the one waiting.
func (s *Store) Queued(id string) bool {
	if !idRe.MatchString(id) {
		return false
	}
	f, err := os.Open(filepath.Join(s.lockDir, id+".queued"))
	if err != nil {
		return false
	}
	defer f.Close() // closing drops the lock
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// lock takes an flock on a file in the lock folder. The returned func lets go; calling it again does nothing.
func (s *Store) lock(name string, how int) (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.lockDir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err = syscall.Flock(int(f.Fd()), how); !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { f.Close() }) }, nil
}
