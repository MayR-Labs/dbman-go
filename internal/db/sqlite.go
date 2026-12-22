package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"

	"github.com/MayR-Labs/dbman-go/internal/state"
)

// sqliteEngine is an open SQLite file. Reads use a pool that can't write;
// every change goes through one writer connection.
//
// Nothing here opens the database file by itself: closing any handle on a file
// drops every lock this process holds on it, which can corrupt a database that
// is in use.
type sqliteEngine struct {
	path     string
	readOnly bool
	reader   *sql.DB
	writer   *sql.DB
	conn     *sql.Conn // the writer's only connection

	mark int64 // the writer's data_version when last looked at
}

var openFiles = struct {
	sync.Mutex
	n map[string]int
}{n: map[string]int{}}

// IsOpen reports SQLite files this process has open, which nothing else in the
// process may read directly
func IsOpen(path string) bool {
	openFiles.Lock()
	defer openFiles.Unlock()
	return openFiles.n[realPath(path)] > 0
}

func realPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func openSQLite(ctx context.Context, path string, readOnly, create bool) (*sqliteEngine, error) {
	base := filepath.Base(path)
	st, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist) && !create:
		return nil, fmt.Errorf("%s doesn't exist", path)
	case errors.Is(err, os.ErrNotExist):
		if _, err := os.Stat(filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("the folder %s doesn't exist", filepath.Dir(path))
		}
		// SQLite writes nothing until the first change: make the file now
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, err
		}
		f.Close()
	case err != nil:
		return nil, err
	case st.IsDir():
		return nil, fmt.Errorf("%s is a folder", path)
	}
	e := &sqliteEngine{path: realPath(path), readOnly: readOnly}
	openFiles.Lock()
	openFiles.n[e.path]++
	openFiles.Unlock()
	fail := func(err error) (*sqliteEngine, error) {
		e.close()
		if strings.Contains(err.Error(), "not a database") {
			return nil, fmt.Errorf("%s is not a SQLite database (or it is encrypted)", base)
		}
		return nil, fmt.Errorf("can't open %s: %w", base, e.message(err))
	}
	mode := "rw" // readers of a WAL database may need to create its -shm file
	if readOnly {
		mode = "ro"
	}
	if e.reader, err = sql.Open("sqlite", state.FileURI(e.path, url.Values{"mode": {mode}, "_pragma": {"busy_timeout(4000)", "query_only(1)"}})); err != nil {
		return fail(err)
	}
	e.reader.SetMaxOpenConns(4)
	e.reader.SetConnMaxIdleTime(time.Minute)
	var n int
	if err := e.reader.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&n); err != nil {
		return fail(err)
	}
	if !readOnly {
		if e.writer, err = sql.Open("sqlite", state.FileURI(e.path, url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(4000)", "foreign_keys(1)"}})); err != nil {
			return fail(err)
		}
		e.writer.SetMaxOpenConns(1)
		if e.conn, err = e.writer.Conn(ctx); err != nil {
			return fail(err)
		}
		if e.mark, err = e.dataVersion(ctx); err != nil {
			return fail(err)
		}
	}
	return e, nil
}

func (e *sqliteEngine) identity() string { return e.path }

func (e *sqliteEngine) close() {
	if e.conn != nil {
		e.conn.Close()
	}
	if e.writer != nil {
		e.writer.Close()
	}
	if e.reader != nil {
		e.reader.Close()
	}
	openFiles.Lock()
	if openFiles.n[e.path]--; openFiles.n[e.path] <= 0 {
		delete(openFiles.n, e.path)
	}
	openFiles.Unlock()
}

// dataVersion changes when a connection other than the writer commits
func (e *sqliteEngine) dataVersion(ctx context.Context) (v int64, err error) {
	err = e.conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v)
	return v, err
}

// othersWrote reports whether another connection changed the file since the
// last time this was asked
func (e *sqliteEngine) othersWrote(ctx context.Context) bool {
	if e.conn == nil {
		return false
	}
	v, err := e.dataVersion(ctx)
	if err != nil || v == e.mark {
		return false
	}
	e.mark = v
	return true
}

// fileSize includes the write-ahead log
func (e *sqliteEngine) fileSize() int64 {
	var n int64
	for _, suffix := range []string{"", "-wal"} {
		if st, err := os.Stat(e.path + suffix); err == nil {
			n += st.Size()
		}
	}
	return n
}

// stamp changes whenever the file does (and sometimes when only its log was
// folded in, which errs on the side of a warning)
func (e *sqliteEngine) stamp() string {
	var b strings.Builder
	for _, suffix := range []string{"", "-wal"} {
		if st, err := os.Stat(e.path + suffix); err == nil && st.Size() > 0 {
			fmt.Fprintf(&b, "%s:%d:%d;", suffix, st.Size(), st.ModTime().UnixNano())
		}
	}
	return b.String()
}

// ---------- copies ----------

type backuper interface {
	NewBackup(string) (*sqlite.Backup, error)
	NewRestore(string) (*sqlite.Backup, error)
}

func withBackuper(c *sql.Conn, f func(backuper) error) error {
	return c.Raw(func(dc any) error {
		b, ok := dc.(backuper)
		if !ok {
			return errors.New("this SQLite driver can't copy databases")
		}
		return f(b)
	})
}

// copyTo writes a copy of the database's last committed state to file, using
// SQLite's own backup, which keeps rowids and settings as they are
func (e *sqliteEngine) copyTo(ctx context.Context, file string) error {
	c, err := e.reader.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return withBackuper(c, func(b backuper) error {
		bk, err := b.NewBackup(state.FileURI(file, url.Values{"mode": {"rw"}}))
		if err != nil {
			return err
		}
		more, err := bk.Step(-1)
		if ferr := bk.Finish(); err == nil {
			err = ferr
		}
		if err == nil && more {
			err = errors.New("the copy stopped early")
		}
		return err
	})
}

// restoreFrom replaces the whole database with a copy. Other connections see
// it as one transaction.
func (e *sqliteEngine) restoreFrom(ctx context.Context, file string) error {
	if _, err := os.Stat(file); err != nil {
		return errors.New("the snapshot's file is gone")
	}
	return withBackuper(e.conn, func(b backuper) error {
		bk, err := b.NewRestore(state.FileURI(file, url.Values{"mode": {"ro"}}))
		if err != nil {
			return err
		}
		deadline := time.Now().Add(4 * time.Second)
		var more bool
		for {
			more, err = bk.Step(-1)
			if err == nil || !isBusy(err) || time.Now().After(deadline) || ctx.Err() != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if ferr := bk.Finish(); err == nil {
			err = ferr
		}
		if err == nil && more {
			err = errors.New("the restore stopped early")
		}
		return err
	})
}

func isBusy(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code()&0xff == 5 || se.Code()&0xff == 6
	}
	return strings.Contains(err.Error(), "database is locked")
}

// ---------- sessions ----------

type sqliteSession struct {
	conn    *sql.Conn
	done    bool
	release func()
}

func (e *sqliteEngine) read(ctx context.Context) (session, error) {
	c, err := e.reader.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := c.ExecContext(ctx, "BEGIN"); err != nil {
		c.Close()
		return nil, err
	}
	return &sqliteSession{conn: c, release: func() { c.Close() }}, nil
}

// console uses a connection of its own, opened read-only, so nothing typed
// into the editor can reach the ones dbman relies on
func (e *sqliteEngine) console(ctx context.Context) (session, error) {
	d, err := sql.Open("sqlite", state.FileURI(e.path, url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(4000)", "query_only(1)"}}))
	if err != nil {
		return nil, err
	}
	c, err := d.Conn(ctx)
	if err != nil {
		d.Close()
		return nil, err
	}
	if _, err := c.ExecContext(ctx, "BEGIN"); err != nil {
		c.Close()
		d.Close()
		return nil, err
	}
	return &sqliteSession{conn: c, release: func() { c.Close(); d.Close() }}, nil
}

func (e *sqliteEngine) write(ctx context.Context) (session, error) {
	if e.conn == nil {
		return nil, ErrReadOnly
	}
	if _, err := e.conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return nil, err
	}
	return &sqliteSession{conn: e.conn}, nil
}

func (s *sqliteSession) commit(ctx context.Context) error {
	if _, err := s.conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err // still open: rollback follows
	}
	s.end()
	return nil
}

func (s *sqliteSession) rollback() {
	if s.done {
		return
	}
	// also when the caller's context is over
	_, _ = s.conn.ExecContext(context.Background(), "ROLLBACK")
	s.end()
}

func (s *sqliteSession) end() {
	s.done = true
	if s.release != nil {
		s.release()
	}
}

func (s *sqliteSession) exec(ctx context.Context, q string) (result, error) {
	r, err := s.conn.ExecContext(ctx, q)
	if err != nil {
		return result{}, err
	}
	n, _ := r.RowsAffected()
	id, _ := r.LastInsertId()
	return result{n, id}, nil
}

func fromSQLite(v any) Value {
	switch v := v.(type) {
	case nil:
		return null()
	case int64:
		return intv(v)
	case float64:
		return realv(v)
	case string:
		return text(v)
	case []byte:
		return blob(v)
	case bool:
		return boolv(v)
	case time.Time:
		// only for RETURNING, which can't be asked for the stored text
		return text(v.Format("2006-01-02 15:04:05.999999999Z07:00"))
	}
	return text(fmt.Sprint(v))
}

func (s *sqliteSession) query(ctx context.Context, q string, head func([]ResultColumn), row func([]Value) error) error {
	rows, err := s.conn.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	defer func() { rows.Close() }()
	names, err := rows.Columns()
	if err != nil {
		return err
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	cols := make([]ResultColumn, len(names))
	dates := false
	for i, n := range names {
		t := types[i].DatabaseTypeName()
		cols[i] = ResultColumn{Name: n, Type: strings.ToLower(t)}
		if t != "" {
			cols[i].Class = classOf(t)
		}
		dates = dates || t == "DATE" || t == "DATETIME" || t == "TIMESTAMP"
	}
	if dates {
		// The driver turns text in such columns into a time and loses how it
		// was written. A column without its type comes back as it is stored.
		if sts := split(q, "sqlite"); len(sts) == 1 {
			switch sts[0].first() {
			case "SELECT", "WITH", "VALUES":
				rows.Close()
				var from, to []string
				for i := range names {
					n := "c" + strconv.Itoa(i)
					from, to = append(from, n), append(to, "+"+n)
				}
				if rows, err = s.conn.QueryContext(ctx, "WITH dbman_q("+strings.Join(from, ", ")+") AS ("+sts[0].SQL+"\n) SELECT "+strings.Join(to, ", ")+" FROM dbman_q"); err != nil {
					return err
				}
			}
		}
	}
	if head != nil {
		head(cols)
	}
	vals, ptrs := make([]any, len(names)), make([]any, len(names))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		out := make([]Value, len(vals))
		for i, v := range vals {
			out[i] = fromSQLite(v)
		}
		if err := row(out); err != nil {
			return err
		}
	}
	return rows.Err()
}

// ---------- dialect ----------

func (e *sqliteEngine) kind() string { return "sqlite" }

func (e *sqliteEngine) quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (e *sqliteEngine) rel(t *Table) string { return e.quote(t.Name) }

func (e *sqliteEngine) lock() string { return "" } // BEGIN IMMEDIATE already locks

func (e *sqliteEngine) expr(c *Column, _ bool) string {
	return "+" + e.quote(c.Name) // the plus gives the value as stored; see query
}

func (e *sqliteEngine) like(c *Column, pattern string) string {
	return e.quote(c.Name) + " LIKE " + quoteText(pattern) + " ESCAPE '|'"
}

func (e *sqliteEngine) compare(c *Column) string { return e.quote(c.Name) }

func (e *sqliteEngine) place(_ *Schema, name string) *Table { return &Table{Name: name, rel: name} }

func (e *sqliteEngine) recount(*Table, *Column) string { return "" } // it counts by itself

func (e *sqliteEngine) types() []string {
	return []string{"INTEGER", "TEXT", "REAL", "BOOLEAN", "DATETIME", "DATE", "NUMERIC", "BLOB"}
}

func (e *sqliteEngine) literal(v Value, _ *Column) (string, error) {
	switch v.T {
	case Null:
		return "NULL", nil
	case Bool:
		if v.V == "true" {
			return "1", nil
		}
		return "0", nil
	case Int:
		n, err := strconv.ParseInt(v.V, 10, 64)
		if err != nil {
			return "", fmt.Errorf("%s is too large for SQLite, whose whole numbers are 64-bit", v.V)
		}
		return strconv.FormatInt(n, 10), nil
	case Num, Real:
		f, err := strconv.ParseFloat(v.V, 64)
		switch {
		case v.special() && f != f:
			return "NULL", nil // SQLite has no NaN
		case v.special() && f > 0:
			return "9e999", nil
		case v.special():
			return "-9e999", nil
		case err != nil:
			return "", fmt.Errorf("%s is too large", v.V)
		}
		return formatReal(f), nil
	case Text:
		if strings.IndexByte(v.V, 0) >= 0 { // SQL text can't hold a NUL
			return "CAST(X'" + hexOf(v.V) + "' AS TEXT)", nil
		}
		return quoteText(v.V), nil
	case Bytes:
		return "CAST(X'" + hexOf(v.V) + "' AS TEXT)", nil
	case Blob:
		return "X'" + hexOf(v.V) + "'", nil
	}
	return "", fmt.Errorf("unknown value type %q", v.T)
}

func (e *sqliteEngine) version(ctx context.Context, s session) string {
	if v, err := one(ctx, s, "SELECT sqlite_version()"); err == nil && len(v) == 1 {
		return "SQLite " + v[0].V
	}
	return "SQLite"
}

func (e *sqliteEngine) size(context.Context, session) int64 { return e.fileSize() }

// explain shows SQLite's query plan as an indented tree
func (e *sqliteEngine) explain(ctx context.Context, s session, q string) (string, error) {
	depth := map[string]int{}
	var b strings.Builder
	err := s.query(ctx, "EXPLAIN QUERY PLAN "+q, nil, func(v []Value) error {
		if len(v) < 4 {
			return nil
		}
		d := 0
		if p, ok := depth[v[1].V]; ok {
			d = p + 1
		}
		depth[v[0].V] = d
		b.WriteString(strings.Repeat("  ", d) + v[3].V + "\n")
		return nil
	})
	return strings.TrimRight(b.String(), "\n"), err
}

var sqliteNoise = regexp.MustCompile(`^(?:SQL logic error|constraint failed|datatype mismatch|attempt to write a readonly database): (.+)$`)
var sqliteCode = regexp.MustCompile(` \(\d+\)$`)

func (e *sqliteEngine) message(err error) error {
	if err == nil {
		return nil
	}
	if isBusy(err) {
		return errors.New("another program is writing to this database: try again in a moment")
	}
	var se *sqlite.Error
	if !errors.As(err, &se) || err != error(se) {
		return err
	}
	msg := sqliteCode.ReplaceAllString(se.Error(), "")
	if m := sqliteNoise.FindStringSubmatch(msg); m != nil {
		msg = m[1]
	}
	switch msg {
	case "FOREIGN KEY constraint failed":
		msg = "a link between tables would break: a row points to one that doesn't exist, or other rows still point to this one"
	}
	return errors.New(msg)
}
