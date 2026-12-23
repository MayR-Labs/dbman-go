package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Filter on one column
type Filter struct {
	Column string `json:"column"`
	Op     string `json:"op"`
	Value  string `json:"value"`
	Exact  *Value `json:"exact,omitempty"` // instead of Value, for links between rows
}

// RowsQuery asks for a page of a table
type RowsQuery struct {
	Table   string   `json:"table"`
	Limit   int      `json:"limit"`
	Offset  int64    `json:"offset"`
	Sort    string   `json:"sort"`
	Desc    bool     `json:"desc"`
	Filters []Filter `json:"filters"`
	Search  string   `json:"search"`
}

// Key identifies a row: its rowid, or the values of its key columns
type Key struct {
	Rowid string  `json:"r,omitempty"`
	Cols  []Value `json:"k,omitempty"`
}

// Row of a page
type Row struct {
	Key   *Key  `json:"key,omitempty"`
	Cells []any `json:"cells"`
}

// Page of rows. Total is nil when counting takes too long.
type Page struct {
	Columns []string `json:"columns"`
	Rows    []Row    `json:"rows"`
	Total   *int64   `json:"total"`
}

func toInt(v Value) (int64, bool) {
	n, err := strconv.ParseInt(v.V, 10, 64)
	return n, err == nil && v.T != Null
}

func likeEscape(s string) string {
	return strings.NewReplacer("|", "||", "%", "|%", "_", "|_").Replace(s)
}

var compare = map[string]string{"=": "=", "!=": "<>", "<": "<", "<=": "<=", ">": ">", ">=": ">="}

// Ops lists the filters, in the order the UI shows them
var Ops = []string{"contains", "=", "!=", "<", "<=", ">", ">=", "starts", "ends", "null", "notnull"}

func (d *DB) where(t *Table, q RowsQuery) (string, error) {
	var parts []string
	for _, f := range q.Filters {
		c := t.Column(f.Column)
		if c == nil {
			return "", fmt.Errorf("%s has no column %q", t.Name, f.Column)
		}
		name := d.e.quote(c.Name)
		switch f.Op {
		case "null":
			parts = append(parts, name+" IS NULL")
		case "notnull":
			parts = append(parts, name+" IS NOT NULL")
		case "contains":
			parts = append(parts, d.e.like(c, "%"+likeEscape(f.Value)+"%"))
		case "starts":
			parts = append(parts, d.e.like(c, likeEscape(f.Value)+"%"))
		case "ends":
			parts = append(parts, d.e.like(c, "%"+likeEscape(f.Value)))
		default:
			op, ok := compare[f.Op]
			if !ok {
				return "", fmt.Errorf("unknown filter %q", f.Op)
			}
			v := text(f.Value)
			if f.Exact != nil {
				v = *f.Exact
				if err := v.check(); err != nil {
					return "", err
				}
			} else if c.Class != ClassText && c.Class != ClassEnum && c.Class != ClassJSON {
				// a column with no type compares numbers as numbers
				was := &Value{T: Int}
				got, err := c.FromText(f.Value, was)
				if err != nil {
					return "", err
				}
				if got.T != Null {
					v = got
				}
			}
			lit, err := d.e.literal(v, c)
			if err != nil {
				return "", err
			}
			parts = append(parts, d.e.compare(c)+" "+op+" "+lit)
		}
	}
	if q.Search != "" {
		var some []string
		for i := range t.Columns {
			if t.Columns[i].Class != ClassBlob {
				some = append(some, d.e.like(&t.Columns[i], "%"+likeEscape(q.Search)+"%"))
			}
		}
		if len(some) > 0 {
			parts = append(parts, "("+strings.Join(some, " OR ")+")")
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(parts, " AND "), nil
}

// columns lists what a SELECT reads for a row: the rowid when there is one,
// then every column
func (d *DB) columns(t *Table, exact bool) string {
	var cols []string
	if t.rowid != "" {
		cols = append(cols, t.rowid)
	}
	for i := range t.Columns {
		cols = append(cols, d.e.expr(&t.Columns[i], exact))
	}
	return strings.Join(cols, ", ")
}

func (d *DB) selectSQL(t *Table, q RowsQuery, exact bool) (string, error) {
	where, err := d.where(t, q)
	if err != nil {
		return "", err
	}
	var order []string
	if q.Sort != "" {
		c := t.Column(q.Sort)
		if c == nil {
			return "", fmt.Errorf("%s has no column %q", t.Name, q.Sort)
		}
		dir := ""
		if q.Desc {
			dir = " DESC"
		}
		order = append(order, d.e.compare(c)+dir)
	}
	if t.rowid != "" {
		order = append(order, t.rowid)
	} else {
		for _, k := range t.key {
			if k != q.Sort {
				order = append(order, d.e.quote(k))
			}
		}
	}
	s := "SELECT " + d.columns(t, exact) + " FROM " + d.e.rel(t) + where
	if len(order) > 0 {
		s += " ORDER BY " + strings.Join(order, ", ")
	}
	return s, nil
}

// skip is how many values come before a row's columns
func (t *Table) skip() int {
	if t.rowid != "" {
		return 1
	}
	return 0
}

// rowKey finds a row's key in the values read for it
func (t *Table) rowKey(vals []Value) *Key {
	if t.rowid != "" {
		if vals[0].T != Int {
			return nil
		}
		return &Key{Rowid: vals[0].V}
	}
	if len(t.key) == 0 {
		return nil
	}
	k := &Key{}
	for _, n := range t.key {
		for i := range t.Columns {
			if t.Columns[i].Name == n {
				k.Cols = append(k.Cols, vals[i])
			}
		}
	}
	return k
}

// keyWhere finds the row a key names
func (d *DB) keyWhere(t *Table, k *Key) (string, error) {
	missing := errors.New("the row's key is missing")
	if k == nil {
		return "", missing
	}
	if t.rowid != "" {
		if !whole.MatchString(k.Rowid) {
			return "", missing
		}
		name := t.rowid
		if c := t.rowidAlias(); c != "" { // show the column people know
			name = d.e.quote(c)
		}
		return name + " = " + k.Rowid, nil
	}
	if len(t.key) == 0 || len(t.key) != len(k.Cols) {
		return "", missing
	}
	parts := make([]string, len(t.key))
	for i, n := range t.key {
		if k.Cols[i].T == Null {
			parts[i] = d.e.quote(n) + " IS NULL"
			continue
		}
		if err := k.Cols[i].check(); err != nil {
			return "", err
		}
		lit, err := d.e.literal(k.Cols[i], t.Column(n))
		if err != nil {
			return "", err
		}
		parts[i] = d.e.quote(n) + " = " + lit
	}
	return strings.Join(parts, " AND "), nil
}

// rowidAlias is the INTEGER PRIMARY KEY column, which is the rowid itself
func (t *Table) rowidAlias() string {
	if pk := t.PrimaryKey(); t.rowid != "" && len(pk) == 1 {
		if c := t.Column(pk[0]); strings.EqualFold(c.Type, "INTEGER") && c.Auto {
			return c.Name
		}
	}
	return ""
}

// row reads one row for changing it: exactly, and locked where possible
func (d *DB) row(ctx context.Context, s session, t *Table, k *Key, exact bool) ([]Value, error) {
	where, err := d.keyWhere(t, k)
	if err != nil {
		return nil, err
	}
	return one(ctx, s, "SELECT "+d.columns(t, exact)+" FROM "+d.e.rel(t)+" WHERE "+where+d.lockIn(s))
}

// Rows returns a page of a table
func (d *DB) Rows(ctx context.Context, q RowsQuery) (*Page, error) {
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	if q.Limit <= 0 || q.Limit > 1000 {
		q.Limit = 100
	}
	p := &Page{Rows: []Row{}, Columns: []string{}}
	err := d.reading(ctx, func(s session) error {
		t, err := d.table(ctx, s, q.Table)
		if err != nil {
			return err
		}
		sql, err := d.selectSQL(t, q, false)
		if err != nil {
			return err
		}
		for _, c := range t.Columns {
			p.Columns = append(p.Columns, c.Name)
		}
		err = s.query(ctx, fmt.Sprintf("%s LIMIT %d OFFSET %d", sql, q.Limit, max(q.Offset, 0)), nil, func(vals []Value) error {
			r := Row{Key: t.rowKey(vals), Cells: make([]any, len(t.Columns))}
			for i := range t.Columns {
				r.Cells[i] = vals[i+t.skip()].Present(false)
			}
			p.Rows = append(p.Rows, r)
			return nil
		})
		if err != nil {
			return err
		}
		if n := int64(len(p.Rows)); n < int64(q.Limit) && (n > 0 || q.Offset <= 0) {
			n += max(q.Offset, 0)
			p.Total = &n // the last page: no need to count
			return nil
		}
		where, err := d.where(t, q)
		if err != nil {
			return err
		}
		cctx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		if v, err := one(cctx, s, "SELECT count(*) FROM "+d.e.rel(t)+where); err == nil && len(v) == 1 {
			if n, ok := toInt(v[0]); ok {
				p.Total = &n
			}
		}
		return nil
	})
	return p, err
}

// Current reads rows again by their keys. One that is gone is left out.
func (d *DB) Current(ctx context.Context, table string, keys []*Key) (*Page, error) {
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	p := &Page{Rows: []Row{}, Columns: []string{}}
	err := d.reading(ctx, func(s session) error {
		t, err := d.table(ctx, s, table)
		if err != nil {
			return err
		}
		for _, c := range t.Columns {
			p.Columns = append(p.Columns, c.Name)
		}
		for _, k := range keys {
			vals, err := d.row(ctx, s, t, k, false)
			if err != nil {
				return err
			}
			if vals == nil {
				continue
			}
			r := Row{Key: k, Cells: make([]any, len(t.Columns))}
			for i := range t.Columns {
				r.Cells[i] = vals[i+t.skip()].Present(false)
			}
			p.Rows = append(p.Rows, r)
		}
		return nil
	})
	return p, err
}

// Cell returns one value in full
func (d *DB) Cell(ctx context.Context, table, column string, k *Key) (any, error) {
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	var out any
	err := d.reading(ctx, func(s session) error {
		t, err := d.table(ctx, s, table)
		if err != nil {
			return err
		}
		c := t.Column(column)
		if c == nil {
			return fmt.Errorf("%s has no column %q", table, column)
		}
		where, err := d.keyWhere(t, k)
		if err != nil {
			return err
		}
		v, err := one(ctx, s, "SELECT "+d.e.expr(c, false)+" FROM "+d.e.rel(t)+" WHERE "+where)
		if err != nil {
			return err
		}
		if v == nil {
			return ErrConflict
		}
		out = v[0].Present(true)
		return nil
	})
	return out, err
}

// Link from another table to a row
type Link struct {
	Table   string   `json:"table"`
	Column  string   `json:"column"`
	Count   int64    `json:"count"`
	More    bool     `json:"more,omitempty"` // there are more than Count
	Filters []Filter `json:"filters"`
}

const maxLinks = 1000 // links are counted up to here

// Linked counts the rows of other tables that point to a row
func (d *DB) Linked(ctx context.Context, table string, k *Key) ([]Link, error) {
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	out := []Link{}
	err := d.reading(ctx, func(s session) error {
		sc, err := d.schema(ctx, s)
		if err != nil {
			return err
		}
		t := sc.Table(table)
		if t == nil {
			return fmt.Errorf("there is no table named %q", table)
		}
		row, err := d.row(ctx, s, t, k, false)
		if err != nil {
			return err
		}
		if row == nil {
			return ErrConflict
		}
		for _, in := range sc.incoming(t) {
			where, filters, ok, err := d.linkWhere(in.from, in.fk, t, row)
			if err != nil {
				return err
			}
			l := Link{Table: in.from.Name, Column: strings.Join(in.fk.Columns, ", "), Filters: filters}
			if ok {
				v, err := one(ctx, s, fmt.Sprintf("SELECT count(*) FROM (SELECT 1 AS x FROM %s WHERE %s LIMIT %d) AS q", d.e.rel(in.from), where, maxLinks+1))
				if err != nil {
					return err
				}
				if n, _ := toInt(v[0]); n > maxLinks {
					l.Count, l.More = maxLinks, true
				} else {
					l.Count = n
				}
			}
			out = append(out, l)
		}
		return nil
	})
	return out, err
}

type incoming struct {
	from *Table
	fk   ForeignKey
}

// incoming lists the foreign keys that point to t
func (s *Schema) incoming(t *Table) []incoming {
	var out []incoming
	for _, o := range s.Tables {
		for _, f := range o.FKs {
			if strings.EqualFold(f.Table, t.Name) && len(f.To) == len(f.Columns) {
				out = append(out, incoming{o, f})
			}
		}
	}
	return out
}

var collates = regexp.MustCompile(`(?i)\bCOLLATE\b`)

// linkWhere finds the rows of from that point to t's row; ok is false when the
// row's own values are NULL, so nothing can point to it
func (d *DB) linkWhere(from *Table, f ForeignKey, t *Table, row []Value) (where string, filters []Filter, ok bool, err error) {
	filters = []Filter{}
	var parts []string
	for i, col := range f.Columns {
		at := -1
		for j := range t.Columns {
			if strings.EqualFold(t.Columns[j].Name, f.To[i]) {
				at = j + t.skip()
			}
		}
		c := from.Column(col)
		if at < 0 || c == nil {
			return "", filters, false, nil
		}
		v := row[at]
		if v.T == Null {
			return "", filters, false, nil
		}
		lit, err := d.e.literal(v, c)
		if err != nil {
			return "", filters, false, err
		}
		part := d.e.quote(col) + " = " + lit
		if d.lite != nil && collates.MatchString(t.SQL) {
			// SQLite compares links by the rules of the column they point to,
			// and a comparison by those of the column on its left
			to := "p__." + d.e.quote(f.To[i])
			part = fmt.Sprintf("EXISTS (SELECT 1 FROM %s AS p__ WHERE %s = %s AND %s = %s.%s)", d.e.rel(t), to, lit, to, d.e.rel(from), d.e.quote(col))
		}
		parts = append(parts, part)
		filters = append(filters, Filter{Column: col, Op: "=", Value: v.Plain(), Exact: &v})
	}
	return strings.Join(parts, " AND "), filters, true, nil
}

// Scan reads a table's rows in key order, for exports and comparisons
func (d *DB) Scan(ctx context.Context, q RowsQuery, head func(*Table) error, row func([]Value) error) error {
	return d.reading(ctx, func(s session) error {
		t, err := d.table(ctx, s, q.Table)
		if err != nil {
			return err
		}
		if err := head(t); err != nil {
			return err
		}
		sql, err := d.selectSQL(t, q, true)
		if err != nil {
			return err
		}
		if q.Limit > 0 {
			sql += fmt.Sprintf(" LIMIT %d OFFSET %d", q.Limit, max(q.Offset, 0))
		}
		return s.query(ctx, sql, nil, func(v []Value) error { return row(v[t.skip():]) })
	})
}

// raw is a value as JSON
func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
