package db

import (
	"context"
	"encoding/json"
	"errors"
)

// ResultColumn describes a column of a query's result
type ResultColumn struct {
	Name  string `json:"name"`
	Type  string `json:"type,omitempty"`
	Class string `json:"class,omitempty"`
}

// session runs SQL on one connection, inside a transaction
type session interface {
	// query calls head once, then row for each row. Values are only valid
	// until row returns an error, which stops the query and is returned.
	query(ctx context.Context, sql string, head func([]ResultColumn), row func([]Value) error) error
	exec(ctx context.Context, sql string) (result, error)
	commit(ctx context.Context) error
	// rollback ends the session. It is safe to call after commit.
	rollback()
}

// limiter is a session that can tell the server how many rows are wanted. It
// asks for one more than the limit, to know whether there are more.
type limiter interface {
	limited(ctx context.Context, st statement, n int, head func([]ResultColumn), row func([]Value) error) error
}

type result struct {
	affected int64
	lastID   int64 // SQLite and MySQL: the number given to an inserted row
}

// engine is what differs between databases: connecting, quoting, reading the
// schema, and the SQL for structure changes
type engine interface {
	kind() string
	// read starts a transaction the database itself keeps from writing
	read(ctx context.Context) (session, error)
	// console is read for SQL someone typed
	console(ctx context.Context) (session, error)
	write(ctx context.Context) (session, error)
	close()

	quote(name string) string
	rel(t *Table) string
	literal(v Value, c *Column) (string, error)
	// expr selects a column so its stored value arrives unchanged. exact asks
	// for every digit of numbers the database would otherwise shorten.
	expr(c *Column, exact bool) string
	// like matches a column as text, ignoring case. The pattern is a literal
	// that escapes with |.
	like(c *Column, pattern string) string

	// compare is how filters and sorting refer to a column
	compare(c *Column) string

	// tables reads the schema, or only the table named
	tables(ctx context.Context, s session, only string) ([]*Table, error)
	version(ctx context.Context, s session) string
	size(ctx context.Context, s session) int64
	types() []string

	// structure writes the SQL for a structure change into w
	structure(w *work, sc *Schema, op Op) error
	// place is where a table named name would be created
	place(sc *Schema, name string) *Table
	// recount is run after writing values into a column the database numbers,
	// so that its own numbers don't meet them. It may be empty.
	recount(t *Table, c *Column) string
	// lock is added to a SELECT to keep the rows from changing under us
	lock() string
	explain(ctx context.Context, s session, sql string) (string, error)
	// message makes a driver's error readable
	message(err error) error
}

// errStop ends a query early without an error
var errStop = errors.New("stop")

// all collects a query's rows
func all(ctx context.Context, s session, sql string) ([][]Value, error) {
	var out [][]Value
	err := s.query(ctx, sql, nil, func(v []Value) error { out = append(out, v); return nil })
	return out, err
}

// one returns a query's only row, or nil when there is none
func one(ctx context.Context, s session, sql string) ([]Value, error) {
	var out []Value
	err := s.query(ctx, sql, nil, func(v []Value) error {
		if out != nil {
			return errors.New("more than one row matched")
		}
		out = v
		return nil
	})
	return out, err
}

// jsonStrings reads a JSON list of names; anything else is an empty list
func jsonStrings(s string) []string {
	out := []string{}
	_ = json.Unmarshal([]byte(s), &out)
	return out
}
