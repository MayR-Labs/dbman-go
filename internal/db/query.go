package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Result of one statement
type Result struct {
	SQL      string         `json:"sql"`
	Columns  []ResultColumn `json:"columns,omitempty"`
	Rows     [][]any        `json:"rows,omitempty"`
	More     bool           `json:"more,omitempty"` // the result was cut at the limit
	Affected *int64         `json:"affected,omitempty"`
	MS       int64          `json:"ms"`
}

// Run is what running SQL gave
type Run struct {
	Results []Result `json:"results"`
	Saved   *Saved   `json:"saved,omitempty"`
}

// ScriptError says which statement failed
type ScriptError struct {
	N   int // from 1
	Of  int
	SQL string
	Err error
}

func (e *ScriptError) Error() string {
	if e.Of > 1 {
		return fmt.Sprintf("statement %d: %v", e.N, e.Err)
	}
	return e.Err.Error()
}

func (e *ScriptError) Unwrap() error { return e.Err }

func (d *DB) statements(sql string) ([]statement, error) {
	if strings.IndexByte(sql, 0) >= 0 { // what is after it may not run
		return nil, errors.New("the SQL holds a zero byte: take it out first")
	}
	sts := split(sql, d.Type())
	if len(sts) == 0 {
		return nil, errors.New("there is no SQL to run")
	}
	for i, st := range sts {
		if why := st.refused(); why != "" {
			return nil, &ScriptError{i + 1, len(sts), st.SQL, errors.New(why)}
		}
	}
	return sts, nil
}

// Query runs SQL that only reads. SQL that would change something returns
// ErrNeedsWrite without running any of it.
func (d *DB) Query(ctx context.Context, sql string, limit int) (*Run, error) {
	sts, err := d.statements(sql)
	if err != nil {
		return nil, err
	}
	for _, st := range sts {
		if !st.reads() {
			return nil, ErrNeedsWrite
		}
	}
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	s, err := d.e.console(ctx)
	if err != nil {
		return nil, d.fail(ctx, err)
	}
	defer s.rollback()
	return d.runAll(ctx, s, sts, limit)
}

func (d *DB) runAll(ctx context.Context, s session, sts []statement, limit int) (*Run, error) {
	out := &Run{Results: []Result{}}
	for i, st := range sts {
		r, err := d.runOne(ctx, s, st, limit)
		if err != nil {
			return out, &ScriptError{i + 1, len(sts), st.SQL, d.fail(ctx, err)}
		}
		out.Results = append(out.Results, *r)
	}
	return out, nil
}

// returnsRows reports statements to read rows from. Asking for rows from one
// that has none is harmless, but the count of changed rows would be lost.
func (st statement) returnsRows() bool {
	switch st.first() {
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "MERGE":
		return st.has("RETURNING")
	case "WITH":
		return !st.writesData() || st.has("RETURNING")
	case "SELECT", "VALUES", "TABLE", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "PRAGMA", "CALL", "CHECK", "ANALYZE", "OPTIMIZE", "HELP":
		return st.first() != "ANALYZE" || st.kind == "mysql"
	}
	return false
}

func (d *DB) runOne(ctx context.Context, s session, st statement, limit int) (*Result, error) {
	start := time.Now()
	r := &Result{SQL: st.SQL}
	if !st.returnsRows() {
		x, err := s.exec(ctx, st.SQL)
		if err != nil {
			return nil, err
		}
		if !st.changesStructure() {
			r.Affected = &x.affected
		}
		r.MS = time.Since(start).Milliseconds()
		return r, nil
	}
	r.Rows = [][]any{}
	head := func(c []ResultColumn) { r.Columns = c }
	// Where SQL may write, every row has to be read: a function called for each
	// row would otherwise only run for the first ones.
	w, ok := s.(interface{ writes() bool })
	writes := ok && w.writes()
	each := func(v []Value) error {
		if limit > 0 && len(r.Rows) >= limit {
			r.More = true
			if writes {
				return nil
			}
			return errStop
		}
		row := make([]any, len(v))
		for i := range v {
			row[i] = v[i].Present(false)
		}
		r.Rows = append(r.Rows, row)
		return nil
	}
	var err error
	if l, ok := s.(limiter); ok && limit > 0 && !writes {
		err = l.limited(ctx, st, limit+1, head, each)
	} else {
		err = s.query(ctx, st.SQL, head, each)
	}
	if err != nil && !errors.Is(err, errStop) {
		return nil, err
	}
	r.MS = time.Since(start).Milliseconds()
	return r, nil
}

// PlanScript says what is known about SQL that changes things, before it runs
func (d *DB) PlanScript(ctx context.Context, sql string) (*Plan, error) {
	return d.plan(ctx, d.script(sql, 0, nil))
}

// Script runs SQL that may change anything, in one transaction
func (d *DB) Script(ctx context.Context, sql string, limit int, o ChangeOptions) (*Run, error) {
	out := &Run{Results: []Result{}}
	saved, err := d.change(ctx, o, false, d.script(sql, limit, out))
	if err != nil {
		return nil, err
	}
	out.Saved = saved
	return out, nil
}

func (d *DB) script(sql string, limit int, out *Run) builder {
	return func(ctx context.Context, s session, w *work) error {
		sts, err := d.statements(sql)
		if err != nil {
			return err
		}
		atOnce := false
		for _, st := range sts {
			w.Statements = append(w.Statements, Statement{SQL: st.SQL + ";"})
			w.structure = w.structure || st.changesStructure()
			atOnce = atOnce || st.commitsAtOnce()
		}
		if len(sts) == 1 {
			w.What = "Ran " + short(strings.Join(strings.Fields(sts[0].SQL), " "))
		} else {
			w.What = fmt.Sprintf("Ran %d statements", len(sts))
		}
		switch {
		case d.lite != nil:
			w.noUndo("this database is too large to copy first, and dbman can't tell which rows your own SQL changes")
		default:
			w.noUndo("dbman can't tell which rows your own SQL changes. Edits made in the grid can be undone")
		}
		if atOnce && len(sts) > 1 {
			w.warn("MySQL saves structure changes at once. If a later statement fails, the earlier ones stay.")
		}
		w.run = func(ctx context.Context, s session, _ *work) error {
			// temporary tables and settings must not reach dbman's own SQL
			if t, ok := s.(interface{ taint() }); ok {
				t.taint()
			}
			r, err := d.runAll(ctx, s, sts, limit)
			if out != nil && r != nil {
				out.Results = r.Results
			}
			return err
		}
		return nil
	}
}

// Explain shows how the database would run a query, without running it
func (d *DB) Explain(ctx context.Context, sql string) (string, error) {
	sts, err := d.statements(sql)
	if err != nil {
		return "", err
	}
	if len(sts) > 1 {
		return "", errors.New("explain one statement at a time: select it first")
	}
	q := sts[0]
	if q.first() == "EXPLAIN" {
		return "", errors.New("leave out EXPLAIN: the button adds it")
	}
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	s, err := d.e.console(ctx)
	if err != nil {
		return "", d.fail(ctx, err)
	}
	defer s.rollback()
	out, err := d.e.explain(ctx, s, q.SQL)
	return out, d.fail(ctx, err)
}
