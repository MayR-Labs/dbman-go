// Package db opens a database and does everything dbman offers with it:
// browse, change, query, import, export, snapshot and undo.
//
// The code here is the same for every database. What differs (connecting,
// quoting, reading the schema, structure changes) is behind the engine
// interface, with one file or two for each of SQLite, PostgreSQL and MySQL.
//
// SQL is always built from quoted literals, never placeholders, so the text
// shown in a review is exactly the text that runs.
package db

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

// Errors the server and commands tell apart
var (
	ErrReadOnly = errors.New("this connection is read-only")
	// ErrConflict means a row is no longer what the user was looking at
	ErrConflict = errors.New("someone else changed this data since you loaded it")
	// ErrReview means the SQL would differ from what was reviewed
	ErrReview = errors.New("the change is no longer what you reviewed: look at it again")
	// ErrNeedsWrite means SQL that only reads was expected
	ErrNeedsWrite = errors.New("this SQL changes the database")
	// ErrOthersWrote means going back would remove what other programs wrote
	ErrOthersWrote = errors.New("another program changed this database after that moment")
)

// Options for Open
type Options struct {
	ReadOnly bool
	Create   bool // make a SQLite file when it doesn't exist
	Limits   config.Limits
	Store    *state.Store // nil turns history off (diff, list)
	Timeout  time.Duration
	Branch   func() string                    // the project's current Git branch
	Env      func(name string) (string, bool) // the variables of the terminal, when they aren't this process's
}

// DB is an open database
type DB struct {
	Conn config.Connection // resolved
	e    engine
	o    Options
	id   string // what its history is kept under
	lite *sqliteEngine

	mu sync.Mutex // held for every change and restore

	quiet    time.Time // no other program has written since this moment
	external time.Time // when another program's change was last noticed
}

// Open opens the database a resolved connection points to
func Open(ctx context.Context, c config.Connection, o Options) (*DB, error) {
	if o.Timeout == 0 {
		o.Timeout = 30 * time.Second
	}
	if o.Limits.Keep == 0 {
		o.Limits = (*config.File)(nil).Limits()
	}
	o.ReadOnly = o.ReadOnly || c.ReadOnly
	d := &DB{Conn: c, o: o, quiet: now()}
	var identity string
	var err error
	switch c.Type {
	case config.SQLite:
		var e *sqliteEngine
		if e, err = openSQLite(ctx, c.Path, o.ReadOnly, o.Create && !o.ReadOnly); err == nil {
			d.e, d.lite, identity = e, e, "sqlite:"+e.identity()
		}
	case config.PgSQL:
		d.e, identity, err = openPgSQL(ctx, c, o.ReadOnly, o.Env)
	case config.MySQL:
		d.e, identity, err = openMySQL(ctx, c, o.ReadOnly)
	default:
		err = fmt.Errorf("unknown database type %q", c.Type)
	}
	if err != nil {
		return nil, err
	}
	d.id = state.ID(identity)
	if d.lite != nil && o.Store != nil {
		// unchanged since dbman last closed it: nobody else has written
		if since, ok := o.Store.Watched(d.id, d.lite.stamp()); ok {
			d.quiet = since
		}
	}
	return d, nil
}

// now is the time as history keeps it, in whole milliseconds
func now() time.Time { return time.Now().Truncate(time.Millisecond) }

// Close closes every connection
func (d *DB) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notice(context.Background())
	d.e.close()
	if d.lite != nil && d.o.Store != nil && !d.lite.replaced() {
		_ = d.o.Store.SetWatched(d.id, d.lite.stamp(), d.quiet)
	}
}

// Replaced reports whether another program put a different file in the place of
// the one that is open. The database has to be opened again then.
func (d *DB) Replaced() bool { return d.lite != nil && d.lite.replaced() }

// Type is sqlite, pgsql or mysql
func (d *DB) Type() string { return d.e.kind() }

// ReadOnly reports whether changes are refused
func (d *DB) ReadOnly() bool { return d.o.ReadOnly }

// ID is what the database's history is kept under
func (d *DB) ID() string { return d.id }

// timeout limits how long reading may take
func (d *DB) timeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d.o.Timeout)
}

// reading runs f in a read-only transaction
func (d *DB) reading(ctx context.Context, f func(session) error) error {
	s, err := d.e.read(ctx)
	if err != nil {
		return d.fail(ctx, err)
	}
	defer s.rollback()
	return d.fail(ctx, f(s))
}

// fail makes an error readable
func (d *DB) fail(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("this took too long, so dbman stopped it")
	}
	return d.e.message(err)
}

// table reads one table's definition
func (d *DB) table(ctx context.Context, s session, name string) (*Table, error) {
	ts, err := d.e.tables(ctx, s, name)
	if err != nil {
		return nil, err
	}
	if len(ts) == 0 {
		return nil, fmt.Errorf("there is no table named %q", name)
	}
	ts[0].finish()
	return ts[0], nil
}

// Table reads one table's definition
func (d *DB) Table(ctx context.Context, name string) (t *Table, err error) {
	err = d.reading(ctx, func(s session) error { t, err = d.table(ctx, s, name); return err })
	return t, err
}

const exactRows = 50_000 // tables estimated to be larger show the estimate

// Schema reads the whole schema. counts adds row counts, which stop after a
// short time.
func (d *DB) Schema(ctx context.Context, counts bool) (*Schema, error) {
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	out := &Schema{Type: d.Type(), Types: d.e.types()}
	err := d.reading(ctx, func(s session) error {
		var err error
		out, err = d.schema(ctx, s)
		if err != nil {
			return err
		}
		out.Version, out.Size = d.e.version(ctx, s), d.e.size(ctx, s)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if counts {
		d.count(ctx, out)
	}
	return out, nil
}

func (d *DB) schema(ctx context.Context, s session) (*Schema, error) {
	ts, err := d.e.tables(ctx, s, "")
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		t.finish()
	}
	if ts == nil {
		ts = []*Table{}
	}
	return &Schema{Type: d.Type(), Types: d.e.types(), Tables: ts}, nil
}

// count fills in row counts within a short time. A table that can't be counted
// in time shows no count, or the database's own estimate.
func (d *DB) count(ctx context.Context, sc *Schema) {
	cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	var s session
	defer func() {
		if s != nil {
			s.rollback()
		}
	}()
	for _, t := range sc.Tables {
		if t.Kind == "view" || t.Approx && t.Rows != nil && *t.Rows > exactRows {
			continue // a view can be any query, however slow
		}
		if cctx.Err() != nil {
			return
		}
		if s == nil {
			var err error
			if s, err = d.e.read(cctx); err != nil {
				s = nil
				return
			}
		}
		v, err := one(cctx, s, "SELECT count(*) FROM "+d.e.rel(t))
		if err != nil || len(v) != 1 {
			s.rollback()
			s = nil
			continue
		}
		if n, ok := toInt(v[0]); ok {
			t.Rows, t.Approx = &n, false
		}
	}
}

// Ping checks that the database answers
func (d *DB) Ping(ctx context.Context) error {
	return d.reading(ctx, func(s session) error { _, err := one(ctx, s, "SELECT 1"); return err })
}

// Revision changes whenever the data may have: after every change made with
// dbman and, for SQLite, any other program's
func (d *DB) Revision(ctx context.Context) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notice(ctx)
	last := int64(0)
	if d.o.Store != nil {
		last = d.o.Store.Latest(d.id)
	}
	return fmt.Sprintf("%d.%d", last, d.external.UnixMilli())
}
