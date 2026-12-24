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
	"runtime"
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
	file     os.FileInfo // the file that was opened, which another may replace
	readOnly bool
	reader   *sql.DB
	writer   *sql.DB
	conn     *sql.Conn // the writer's only connection

	mark int64 // the writer's data_version when last looked at
	used bool  // someone's own SQL ran on the writer, so it needs a new connection
}

// errReplaced means the path leads to another file than the one that is open.
// Changes would go to the old one, which nobody will see again.
var errReplaced = errors.New("another program replaced this database's file: try again to use the new one")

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

// Closed runs read while a SQLite file isn't open in this process, and keeps it
// from being opened meanwhile. It returns false, without reading, when the file
// is open: several projects may use the same one.
func Closed(path string, read func()) bool {
	openFiles.Lock()
	defer openFiles.Unlock()
	if openFiles.n[realPath(path)] > 0 {
		return false
	}
	read()
	return true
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
	if e.file, err = os.Stat(e.path); err != nil {
		return fail(err)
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
		if e.writer, e.conn, err = e.openWriter(ctx); err != nil {
			return fail(err)
		}
		if e.mark, err = dataVersion(ctx, e.conn); err != nil {
			return fail(err)
		}
	}
	if e.replaced() {
		return fail(errReplaced)
	}
	return e, nil
}

func (e *sqliteEngine) openWriter(ctx context.Context) (*sql.DB, *sql.Conn, error) {
	w, err := sql.Open("sqlite", state.FileURI(e.path, url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(4000)", "foreign_keys(1)"}}))
	if err != nil {
		return nil, nil, err
	}
	w.SetMaxOpenConns(1)
	c, err := w.Conn(ctx)
	if err != nil {
		w.Close()
		return nil, nil, err
	}
	return w, c, nil
}

// renew gives the writer a new connection, without the temporary tables and
// settings that someone's own SQL may have left on the old one
func (e *sqliteEngine) renew(ctx context.Context) error {
	w, c, err := e.openWriter(ctx)
	if err != nil {
		return err
	}
	v, err := dataVersion(ctx, c)
	if err != nil {
		c.Close()
		w.Close()
		return err
	}
	// Ask the old one last: what is written from here on shows on the new one
	if old, err := dataVersion(ctx, e.conn); err == nil && old != e.mark {
		v-- // so that it still counts as another program's
	}
	e.conn.Close()
	e.writer.Close()
	e.writer, e.conn, e.mark, e.used = w, c, v, false
	return nil
}

// replaced reports whether the path no longer leads to the file that is open
func (e *sqliteEngine) replaced() bool {
	st, err := os.Stat(e.path)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return e.file != nil && !os.SameFile(e.file, st)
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

// dataVersion changes when a connection other than c commits
func dataVersion(ctx context.Context, c *sql.Conn) (v int64, err error) {
	err = c.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v)
	return v, err
}

// othersWrote reports whether another connection changed the file since the
// last time this was asked
func (e *sqliteEngine) othersWrote(ctx context.Context) bool {
	if e.conn == nil {
		return false
	}
	v, err := dataVersion(ctx, e.conn)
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

// fileInfo is os.Stat with a time and size that are up to date. Windows only
// brings what a folder says of a file up to date once the file is closed.
// Elsewhere the file must not be opened, as said above, nor need it be.
func fileInfo(path string) (os.FileInfo, error) {
	if runtime.GOOS != "windows" {
		return os.Stat(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

// stamp changes whenever the file does (and sometimes when only its log was
// folded in, which errs on the side of a warning)
func (e *sqliteEngine) stamp() string {
	var b strings.Builder
	for _, suffix := range []string{"", "-wal"} {
		if st, err := fileInfo(e.path + suffix); err == nil && st.Size() > 0 {
			fmt.Fprintf(&b, "%s:%d:%d;", suffix, st.Size(), st.ModTime().UnixNano())
		}
	}
	return b.String()
}

// settled is stamp for a moment when the write lock is held. File times move in
// small steps, so a write soon after the last one could go unseen: wait for the
// next step first.
func (e *sqliteEngine) settled() string {
	const step = 20 * time.Millisecond
	for _, suffix := range []string{"", "-wal"} {
		if st, err := fileInfo(e.path + suffix); err == nil {
			if age := time.Since(st.ModTime()); age >= 0 && age < step {
				time.Sleep(step - age)
			}
		}
	}
	return e.stamp()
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

// errMoved means another program wrote between a copy and the restore
var errMoved = errors.New("another program keeps writing to this database: stop it first")

// restoreFrom replaces the whole database with a copy. Other connections see
// it as one transaction. Once nobody else can write, it checks that the file
// still has the given stamp, and calls record before anything changes.
func (e *sqliteEngine) restoreFrom(ctx context.Context, file, stamp string, record func() error) error {
	if _, err := os.Stat(file); err != nil {
		return errors.New("the snapshot's file is gone")
	}
	return withBackuper(e.conn, func(b backuper) error {
		bk, err := b.NewRestore(state.FileURI(file, url.Values{"mode": {"ro"}}))
		if err != nil {
			return err
		}
		more := false
		step := func(pages int32) error {
			deadline := time.Now().Add(4 * time.Second)
			for {
				more, err = bk.Step(pages)
				if err == nil || !isBusy(err) || time.Now().After(deadline) || ctx.Err() != nil {
					return err
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		// no pages yet: this only takes the write lock, which is kept to the end
		err = step(0)
		if err == nil && e.stamp() != stamp {
			err = errMoved
		}
		if err == nil {
			err = record()
		}
		if err == nil {
			err = step(-1)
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
	e       *sqliteEngine // for the writer's
	writing bool
	conn    *sql.Conn
	done    bool
	release func()
}

// begin starts a transaction. When the caller leaves at that very moment,
// SQLite may have started it although it reports an error, and it would stay
// open and lock everyone else out.
func begin(ctx context.Context, c *sql.Conn, how string) error {
	_, err := c.ExecContext(ctx, how)
	if err != nil {
		_, _ = c.ExecContext(context.Background(), "ROLLBACK")
	}
	return err
}

func (e *sqliteEngine) read(ctx context.Context) (session, error) {
	if e.replaced() {
		return nil, errReplaced
	}
	c, err := e.reader.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if err := begin(ctx, c, "BEGIN"); err != nil {
		c.Close()
		return nil, err
	}
	return &sqliteSession{conn: c, release: func() { c.Close() }}, nil
}

// console uses a connection of its own, opened read-only, so nothing typed
// into the editor can reach the ones dbman relies on
func (e *sqliteEngine) console(ctx context.Context) (session, error) {
	if e.replaced() {
		return nil, errReplaced
	}
	d, err := sql.Open("sqlite", state.FileURI(e.path, url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(4000)", "query_only(1)"}}))
	if err != nil {
		return nil, err
	}
	c, err := d.Conn(ctx)
	if err != nil {
		d.Close()
		return nil, err
	}
	if err := begin(ctx, c, "BEGIN"); err != nil {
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
	if e.used {
		if err := e.renew(ctx); err != nil {
			return nil, err
		}
	}
	if err := begin(ctx, e.conn, "BEGIN IMMEDIATE"); err != nil {
		return nil, err
	}
	if e.replaced() { // asked now, because taking the lock may have waited
		_, _ = e.conn.ExecContext(context.Background(), "ROLLBACK")
		return nil, errReplaced
	}
	return &sqliteSession{conn: e.conn, writing: true, e: e}, nil
}

// taint marks the connection as used by someone's own SQL
func (s *sqliteSession) taint() {
	if s.e != nil {
		s.e.used = true
	}
}

func (s *sqliteSession) writes() bool { return s.writing }

// errZero is for SQL that SQLite would stop reading halfway
var errZero = errors.New("the SQL holds a zero byte, and SQLite would ignore everything after it")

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
	if strings.IndexByte(q, 0) >= 0 {
		return result{}, errZero
	}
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
	if strings.IndexByte(q, 0) >= 0 {
		return errZero
	}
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
