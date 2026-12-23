// Package state keeps what belongs to the person rather than the project: the
// undo history, copies of databases, recent queries and preferences. It lives
// in the user's config folder, readable by them alone, and never in the repo.
//
// It is a SQLite database because several dbman processes may use it at once.
package state

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the pure-Go SQLite driver
)

// HomeEnv overrides the folder dbman keeps its state in
const HomeEnv = "DBMAN_HOME"

// Kinds of history entries
const (
	Change = "change" // a change made with dbman
	Manual = "manual" // a snapshot someone asked for
	Back   = "back"   // the state before going back
	Branch = "branch" // the state a Git branch was left in
)

// Entry is one line of a database's history: what happened, and what is
// needed to return to the moment before it.
//
// Entries form a chain, like commits. A change's Parent is the change before
// it, and the head is the newest change that still applies. Going back moves
// the head to an entry's Parent, so earlier changes can be undone next and
// going back can itself be reversed.
type Entry struct {
	ID        int64           `json:"id"`
	DB        string          `json:"-"`
	At        time.Time       `json:"at"`
	What      string          `json:"what"`
	Kind      string          `json:"kind"`
	Parent    int64           `json:"parent"`
	SQL       []string        `json:"sql"`
	Down      []string        `json:"down,omitempty"` // reverses a structure change, for migrations
	Structure bool            `json:"structure,omitempty"`
	File      string          `json:"-"` // a full copy, for SQLite
	Size      int64           `json:"size,omitempty"`
	Log       json.RawMessage `json:"-"` // the rows' earlier values, when there is no copy
	Branch    string          `json:"branch,omitempty"`
	Reason    string          `json:"reason,omitempty"` // why it can't be undone

	to int64 // where going back moves the head
}

// Store is the open state database
type Store struct {
	dir string
	db  *sql.DB
}

// Home returns the folder state is kept in
func Home() (string, error) {
	if d := os.Getenv(HomeEnv); d != "" {
		return filepath.Abs(d)
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("can't find your config folder (set %s): %w", HomeEnv, err)
	}
	return filepath.Join(d, "dbman"), nil
}

// FileURI builds a SQLite URI, escaping what a path may contain
func FileURI(path string, q url.Values) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + (&url.URL{Path: p}).EscapedPath() + "?" + q.Encode()
}

const schema = `
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS heads (db TEXT PRIMARY KEY, label TEXT NOT NULL, head INTEGER NOT NULL DEFAULT 0, branch TEXT NOT NULL DEFAULT '',
  stamp TEXT NOT NULL DEFAULT '', quiet INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS entries (
  id INTEGER PRIMARY KEY AUTOINCREMENT, db TEXT NOT NULL, at INTEGER NOT NULL, what TEXT NOT NULL, kind TEXT NOT NULL,
  parent INTEGER NOT NULL DEFAULT 0, sql TEXT NOT NULL DEFAULT '[]', down TEXT NOT NULL DEFAULT '[]', structure INTEGER NOT NULL DEFAULT 0,
  file TEXT NOT NULL DEFAULT '', size INTEGER NOT NULL DEFAULT 0, log BLOB, branch TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS entries_db ON entries (db, id);
CREATE TABLE IF NOT EXISTS recent (id INTEGER PRIMARY KEY AUTOINCREMENT, db TEXT NOT NULL, at INTEGER NOT NULL, sql TEXT NOT NULL, ok INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS recent_db ON recent (db, id);
`

// Open opens (or creates) the state in dir. An empty dir means Home().
func Open(dir string) (*Store, error) {
	if dir == "" {
		var err error
		if dir, err = Home(); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "copies"), 0o700); err != nil {
		return nil, fmt.Errorf("can't make dbman's folder: %w", err)
	}
	// Copies hold real data: keep the folder private even if it existed
	if err := os.Chmod(dir, 0o700); err != nil && runtime.GOOS != "windows" {
		return nil, err
	}
	path := filepath.Join(dir, "state.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", FileURI(path, url.Values{"_pragma": {"busy_timeout(8000)", "journal_mode(WAL)", "synchronous(NORMAL)"}}))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("can't open dbman's state in %s: %w", dir, err)
	}
	return &Store{dir: dir, db: db}, nil
}

// Close closes the store
func (s *Store) Close() error { return s.db.Close() }

// Dir is the folder the state is in
func (s *Store) Dir() string { return s.dir }

// ID turns a database's identity (a path, or a server address without its
// password) into the name its state is kept under
func ID(identity string) string {
	h := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(h[:10])
}

// ---------- settings ----------

// Setting reads a preference into v; it reports whether there was one
func (s *Store) Setting(key string, v any) bool {
	var text string
	if err := s.db.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&text); err != nil {
		return false
	}
	return json.Unmarshal([]byte(text), v) == nil
}

// SetSetting stores a preference
func (s *Store) SetSetting(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value", key, string(b))
	return err
}

// ---------- history ----------

const cols = "id, db, at, what, kind, parent, sql, down, structure, file, size, log, branch, reason"

func scanEntry(row interface{ Scan(...any) error }) (*Entry, error) {
	var e Entry
	var at int64
	var q, down string
	var log []byte
	if err := row.Scan(&e.ID, &e.DB, &at, &e.What, &e.Kind, &e.Parent, &q, &down, &e.Structure, &e.File, &e.Size, &log, &e.Branch, &e.Reason); err != nil {
		return nil, err
	}
	e.At = time.UnixMilli(at)
	if len(log) > 0 {
		e.Log = log
	}
	if err := json.Unmarshal([]byte(q), &e.SQL); err != nil {
		return nil, err
	}
	return &e, json.Unmarshal([]byte(down), &e.Down)
}

// NewCopy returns the path for a new copy of a database, and makes its folder
func (s *Store) NewCopy(db string) (string, error) {
	dir := filepath.Join(s.dir, "copies", db)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, time.Now().Format("20060102-150405")+"-*.sqlite") // created 0600
	if err != nil {
		return "", err
	}
	return f.Name(), f.Close()
}

// ErrMoved means the history changed since it was read
var ErrMoved = errors.New("another dbman changed this database just now: try again")

// AddBack records going back and moves the head with it. from is the head it
// was decided on, which must still be the head.
func (s *Store) AddBack(e *Entry, label string, from, to int64) error {
	e.Kind, e.to = Back, to
	return s.add(e, label, &from)
}

// Add records an entry. A change becomes the new head.
func (s *Store) Add(e *Entry, label string) error { return s.add(e, label, nil) }

func (s *Store) add(e *Entry, label string, from *int64) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	if e.SQL == nil {
		e.SQL = []string{}
	}
	if e.Down == nil {
		e.Down = []string{}
	}
	q, _ := json.Marshal(e.SQL)
	down, _ := json.Marshal(e.Down)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO heads (db, label) VALUES (?, ?) ON CONFLICT (db) DO UPDATE SET label = excluded.label", e.DB, label); err != nil {
		return err
	}
	if err := tx.QueryRow("SELECT head FROM heads WHERE db = ?", e.DB).Scan(&e.Parent); err != nil {
		return err
	}
	if from != nil && *from != e.Parent {
		return ErrMoved
	}
	res, err := tx.Exec("INSERT INTO entries (db, at, what, kind, parent, sql, down, structure, file, size, log, branch, reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		e.DB, e.At.UnixMilli(), e.What, e.Kind, e.Parent, string(q), string(down), e.Structure, e.File, e.Size, []byte(e.Log), e.Branch, e.Reason)
	if err != nil {
		return err
	}
	if e.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	head := e.Parent
	switch {
	case e.Kind == Change:
		head = e.ID
	case from != nil:
		head = e.to
	}
	if _, err := tx.Exec("UPDATE heads SET head = ? WHERE db = ?", head, e.DB); err != nil {
		return err
	}
	return tx.Commit()
}

// Cancel removes an entry whose change didn't go through
func (s *Store) Cancel(e *Entry) {
	if e.Kind == Back {
		_, _ = s.db.Exec("UPDATE heads SET head = ? WHERE db = ? AND head = ?", e.Parent, e.DB, e.to)
	}
	_ = s.Delete(e.DB, e.ID)
}

// Head returns the newest change that still applies, or 0
func (s *Store) Head(db string) int64 {
	var n int64
	_ = s.db.QueryRow("SELECT head FROM heads WHERE db = ?", db).Scan(&n)
	return n
}

// Latest is the newest entry of a database, whatever its kind
func (s *Store) Latest(db string) int64 {
	var n int64
	_ = s.db.QueryRow("SELECT coalesce(max(id), 0) FROM entries WHERE db = ?", db).Scan(&n)
	return n
}

// LastBranch returns the Git branch a database was last used on
func (s *Store) LastBranch(db string) string {
	var b string
	_ = s.db.QueryRow("SELECT branch FROM heads WHERE db = ?", db).Scan(&b)
	return b
}

// SetBranch records the Git branch a database is used on
func (s *Store) SetBranch(db, label, branch string) error {
	_, err := s.db.Exec("INSERT INTO heads (db, label, branch) VALUES (?, ?, ?) ON CONFLICT (db) DO UPDATE SET branch = excluded.branch", db, label, branch)
	return err
}

// SetWatched records what a file looked like when dbman closed it, and since
// when no other program had written to it
func (s *Store) SetWatched(db, stamp string, quiet time.Time) error {
	_, err := s.db.Exec("UPDATE heads SET stamp = ?, quiet = ? WHERE db = ?", stamp, quiet.UnixMilli(), db)
	return err
}

// Watched returns that moment when the file still looks the same
func (s *Store) Watched(db, stamp string) (time.Time, bool) {
	var have string
	var quiet int64
	if err := s.db.QueryRow("SELECT stamp, quiet FROM heads WHERE db = ?", db).Scan(&have, &quiet); err != nil || have == "" || have != stamp {
		return time.Time{}, false
	}
	return time.UnixMilli(quiet), true
}

// Entries lists a database's history, newest first, without the row logs
func (s *Store) Entries(db string) ([]*Entry, error) {
	rows, err := s.db.Query("SELECT "+strings.Replace(cols, " log,", " CASE WHEN log IS NULL OR length(log) = 0 THEN NULL ELSE X'7b7d' END,", 1)+
		" FROM entries WHERE db = ? ORDER BY id DESC", db)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Entry{}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ErrNoEntry means the history has no such entry
var ErrNoEntry = errors.New("there is no such snapshot (it may have been cleaned up)")

// Entry returns one entry in full
func (s *Store) Entry(db string, id int64) (*Entry, error) {
	e, err := scanEntry(s.db.QueryRow("SELECT "+cols+" FROM entries WHERE db = ? AND id = ?", db, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoEntry
	}
	return e, err
}

// Delete removes an entry and its copy. What came after it then follows what
// came before it, so the changes that still apply stay known.
func (s *Store) Delete(db string, id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var file string
	var parent int64
	err = tx.QueryRow("SELECT file, parent FROM entries WHERE db = ? AND id = ?", db, id).Scan(&file, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoEntry
	}
	if err != nil {
		return err
	}
	for _, q := range []string{
		"UPDATE entries SET parent = ? WHERE db = ? AND parent = ?",
		"UPDATE heads SET head = ? WHERE db = ? AND head = ?",
	} {
		if _, err := tx.Exec(q, parent, db, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("DELETE FROM entries WHERE db = ? AND id = ?", db, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.removeCopy(file)
}

func (s *Store) removeCopy(file string) error {
	if file == "" {
		return nil
	}
	// only ever delete inside our own folder
	rel, err := filepath.Rel(filepath.Join(s.dir, "copies"), file)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("refusing to delete %s", file)
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Total is the disk space every copy takes together
func (s *Store) Total() int64 {
	var n int64
	_ = s.db.QueryRow("SELECT coalesce(sum(size), 0) FROM entries WHERE file <> ''").Scan(&n)
	return n
}

// Kept is the size of the snapshots people took themselves, which nothing
// deletes for them
func (s *Store) Kept() int64 {
	var n int64
	_ = s.db.QueryRow("SELECT coalesce(sum(size), 0) FROM entries WHERE kind = 'manual'").Scan(&n)
	return n
}

// Prune deletes the oldest automatic entries of a database past keep, then the
// oldest automatic copies of any database until all copies fit in maxTotal.
// Snapshots people took themselves are never deleted, nor is the newest entry
// of db. For each branch, only the newest copy is kept.
func (s *Store) Prune(db string, keep int, maxTotal int64) error {
	type old struct {
		db string
		id int64
	}
	collect := func(q string, args ...any) ([]old, error) {
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []old
		for rows.Next() {
			var o old
			if err := rows.Scan(&o.db, &o.id); err != nil {
				return nil, err
			}
			out = append(out, o)
		}
		return out, rows.Err()
	}
	gone, err := collect(`SELECT db, id FROM entries WHERE db = ? AND kind IN ('change', 'back') ORDER BY id DESC LIMIT -1 OFFSET ?`, db, max(keep, 1))
	if err != nil {
		return err
	}
	branches, err := collect(`SELECT db, id FROM entries e WHERE db = ? AND kind = 'branch'
		AND EXISTS (SELECT 1 FROM entries n WHERE n.db = e.db AND n.kind = 'branch' AND n.branch = e.branch AND n.id > e.id)`, db)
	if err != nil {
		return err
	}
	for _, o := range append(gone, branches...) {
		if err := s.Delete(o.db, o.id); err != nil && !errors.Is(err, ErrNoEntry) {
			return err
		}
	}
	for s.Total() > maxTotal {
		next, err := collect(`SELECT db, id FROM entries WHERE file <> '' AND kind <> 'manual'
			AND id <> (SELECT max(id) FROM entries WHERE db = ?) ORDER BY id LIMIT 1`, db)
		if err != nil || len(next) == 0 {
			return err
		}
		if err := s.Delete(next[0].db, next[0].id); err != nil {
			return err
		}
	}
	return nil
}

// ---------- recent queries ----------

// Query someone ran in the SQL editor
type Query struct {
	At  time.Time `json:"at"`
	SQL string    `json:"sql"`
	OK  bool      `json:"ok"`
}

const keepQueries = 100

// AddQuery remembers a query; running the same one again moves it to the top
func (s *Store) AddQuery(db, q string, ok bool) error {
	q = strings.TrimSpace(q)
	if q == "" || len(q) > 100_000 {
		return nil
	}
	if _, err := s.db.Exec("DELETE FROM recent WHERE db = ? AND sql = ?", db, q); err != nil {
		return err
	}
	if _, err := s.db.Exec("INSERT INTO recent (db, at, sql, ok) VALUES (?, ?, ?, ?)", db, time.Now().UnixMilli(), q, ok); err != nil {
		return err
	}
	_, err := s.db.Exec("DELETE FROM recent WHERE db = ? AND id NOT IN (SELECT id FROM recent WHERE db = ? ORDER BY id DESC LIMIT ?)", db, db, keepQueries)
	return err
}

// Queries lists a database's recent queries, newest first
func (s *Store) Queries(db string, limit int) ([]Query, error) {
	rows, err := s.db.Query("SELECT at, sql, ok FROM recent WHERE db = ? ORDER BY id DESC LIMIT ?", db, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Query{}
	for rows.Next() {
		var q Query
		var at int64
		if err := rows.Scan(&at, &q.SQL, &q.OK); err != nil {
			return nil, err
		}
		q.At = time.UnixMilli(at)
		out = append(out, q)
	}
	return out, rows.Err()
}

// ClearQueries forgets a database's recent queries
func (s *Store) ClearQueries(db string) error {
	_, err := s.db.Exec("DELETE FROM recent WHERE db = ?", db)
	return err
}
