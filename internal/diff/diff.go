// Package diff compares two databases: their tables, columns, indexes and
// links, and then the rows of the tables both have.
package diff

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/MayR-Labs/dbman-go/internal/db"
)

// Options for Compare
type Options struct {
	Tables     []string // all of them when empty
	SchemaOnly bool
	Examples   int // changed rows to describe for each table
	MaxRows    int // tables with more rows than this only have their schema compared
}

// Result says how B differs from A
type Result struct {
	Same   bool     `json:"same"`   // false as well when that couldn't be checked in full
	Tables []Table  `json:"tables"` // only the ones that differ, or couldn't be compared in full
	Notes  []string `json:"notes"`
}

// Table that differs
type Table struct {
	Name     string   `json:"name"`
	Only     string   `json:"only,omitempty"` // a or b, when the other doesn't have it
	Rows     *int64   `json:"rows,omitempty"` // of a table only one has
	Schema   []Change `json:"schema"`
	Added    int64    `json:"added"`
	Removed  int64    `json:"removed"`
	Changed  int64    `json:"changed"`
	Examples []Row    `json:"examples"`
	Note     string   `json:"note,omitempty"`    // about how its rows were compared
	Skipped  bool     `json:"skipped,omitempty"` // its rows weren't compared, so they may differ
}

// Change to a table's definition. A or B is empty when that side doesn't have it.
type Change struct {
	What string `json:"what"` // column, index or foreign key
	Name string `json:"name"`
	A    string `json:"a,omitempty"`
	B    string `json:"b,omitempty"`
}

// Row that differs
type Row struct {
	Kind   string  `json:"kind"` // added, removed or changed
	Key    string  `json:"key"`
	Values []Value `json:"values,omitempty"` // of a changed row
}

// Value that differs
type Value struct {
	Column string `json:"column"`
	A      string `json:"a"`
	B      string `json:"b"`
}

// Compare says what is different in b, as seen from a
func Compare(ctx context.Context, a, b *db.DB, o Options) (*Result, error) {
	if o.MaxRows == 0 {
		o.MaxRows = 500_000
	}
	sa, err := a.Schema(ctx, false)
	if err != nil {
		return nil, err
	}
	sb, err := b.Schema(ctx, false)
	if err != nil {
		return nil, err
	}
	for _, name := range o.Tables {
		if sa.Table(name) == nil && sb.Table(name) == nil {
			return nil, fmt.Errorf("neither has a table named %q", name)
		}
	}
	c := &comparison{a: a, b: b, o: o, alike: sa.Type == sb.Type}
	out := &Result{Same: true, Tables: []Table{}, Notes: []string{}}
	if !c.alike {
		out.Notes = append(out.Notes, "these are different kinds of database, so types are compared by what they hold, and defaults, indexes and links aren't compared")
	}
	var names []string
	for _, s := range []*db.Schema{sa, sb} {
		for _, t := range s.Tables {
			if t.Kind != "virtual" && !slices.Contains(names, t.Name) && (len(o.Tables) == 0 || slices.Contains(o.Tables, t.Name)) {
				names = append(names, t.Name)
			}
		}
	}
	slices.Sort(names)
	for _, name := range names {
		ta, tb := sa.Table(name), sb.Table(name)
		if ta == nil || tb == nil {
			t := Table{Name: name, Only: "a", Schema: []Change{}, Examples: []Row{}}
			d, have := a, ta
			if ta == nil {
				t.Only, d, have = "b", b, tb
			}
			if have.Kind == "table" {
				if t.Rows, err = count(ctx, d, name); err != nil {
					return nil, err
				}
			}
			out.Tables, out.Same = append(out.Tables, t), false
			continue
		}
		t := Table{Name: name, Schema: c.schema(ta, tb), Examples: []Row{}}
		if !o.SchemaOnly && ta.Kind == "table" && tb.Kind == "table" {
			if err := c.rows(ctx, ta, tb, &t); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		differs := len(t.Schema) > 0 || t.Added+t.Removed+t.Changed > 0
		if differs || t.Skipped {
			out.Same = false
		}
		if differs || t.Note != "" {
			out.Tables = append(out.Tables, t)
		}
	}
	return out, nil
}

func count(ctx context.Context, d *db.DB, table string) (*int64, error) {
	p, err := d.Rows(ctx, db.RowsQuery{Table: table, Limit: 1})
	if err != nil {
		return nil, err
	}
	return p.Total, nil
}

type comparison struct {
	a, b  *db.DB
	o     Options
	alike bool // the same type of database
}

func (c *comparison) schema(a, b *db.Table) []Change {
	out := []Change{}
	add := func(what, name, x, y string) {
		if x != y {
			out = append(out, Change{what, name, x, y})
		}
	}
	if a.Kind != b.Kind {
		add("kind", a.Name, a.Kind, b.Kind)
	}
	if a.Kind == "view" && b.Kind == "view" && c.alike {
		add("definition", a.Name, squeeze(a.SQL), squeeze(b.SQL))
		if len(out) > 0 {
			return out // its columns follow from that
		}
	}
	for i := range a.Columns {
		x := &a.Columns[i]
		y := b.Column(x.Name)
		if y == nil {
			add("column", x.Name, c.column(x), "")
			continue
		}
		add("column", x.Name, c.column(x), c.column(y))
	}
	for i := range b.Columns {
		if y := &b.Columns[i]; a.Column(y.Name) == nil {
			add("column", y.Name, "", c.column(y))
		}
	}
	if !c.alike {
		return out
	}
	each(indexes(a), indexes(b), func(name, x, y string) { add("index", name, x, y) })
	each(links(a), links(b), func(name, x, y string) { add("foreign key", name, x, y) })
	return out
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

// each visits the keys of both maps in order
func each(a, b map[string]string, f func(name, x, y string)) {
	var names []string
	for n := range a {
		names = append(names, n)
	}
	for n := range b {
		if _, ok := a[n]; !ok {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		f(n, a[n], b[n])
	}
}

func (c *comparison) column(x *db.Column) string {
	s := x.Type
	if !c.alike {
		s = x.Class
	}
	if s == "" {
		s = "any"
	}
	if x.PK > 0 {
		s += " primary key"
	} else if x.NotNull {
		s += " not null"
	}
	if c.alike && x.Default != nil {
		s += " default " + *x.Default
	}
	if x.Generated {
		s += " generated"
	}
	return s
}

func indexes(t *db.Table) map[string]string {
	out := map[string]string{}
	for _, x := range t.Indexes {
		s := "on " + strings.Join(x.Columns, ", ")
		if x.Unique {
			s = "unique " + s
		}
		if x.Partial {
			_, where, _ := strings.Cut(strings.ToLower(x.SQL), " where ")
			s += " where " + squeeze(where)
		}
		name := x.Name
		if x.Auto { // their names are made up by the database
			name = strings.Join(x.Columns, ", ")
		}
		if x.Primary {
			continue // shown on the columns
		}
		out[name] = s
	}
	return out
}

func links(t *db.Table) map[string]string {
	out := map[string]string{}
	for _, f := range t.FKs {
		s := "to " + f.Table
		if len(f.To) > 0 {
			s += " (" + strings.Join(f.To, ", ") + ")"
		}
		for _, x := range [][2]string{{"on delete ", f.OnDelete}, {"on update ", f.OnUpdate}} {
			if x[1] != "" && !strings.EqualFold(x[1], "NO ACTION") {
				s += " " + x[0] + strings.ToLower(x[1])
			}
		}
		out[strings.Join(f.Columns, ", ")] = s
	}
	return out
}

type sum = [16]byte

var errTooMany = errors.New("too many rows")

// rows compares the columns both tables have. A row's identity is its primary
// key; without one, only whole rows can be matched.
func (c *comparison) rows(ctx context.Context, a, b *db.Table, t *Table) error {
	var cols, key []string
	for i := range a.Columns {
		if b.Column(a.Columns[i].Name) != nil {
			cols = append(cols, a.Columns[i].Name)
		}
	}
	if len(cols) == 0 {
		return nil
	}
	if k := a.PrimaryKey(); len(k) > 0 && slices.Equal(k, b.PrimaryKey()) {
		key = k
	}
	id := key
	if key == nil {
		id = cols
		if len(a.PrimaryKey())+len(b.PrimaryKey()) > 0 {
			t.Note = "the primary keys differ, so only whole rows are matched"
		}
	}
	type seen struct {
		hash sum
		n    int64
	}
	have := map[sum]*seen{}
	scan := func(d *db.DB, table *db.Table, f func(id, all sum, row []db.Value, at []int) error) error {
		at, idAt := make([]int, len(cols)), make([]int, len(id))
		for i, n := range cols {
			at[i] = slices.IndexFunc(table.Columns, func(c db.Column) bool { return c.Name == n })
		}
		for i, n := range id {
			idAt[i] = slices.IndexFunc(table.Columns, func(c db.Column) bool { return c.Name == n })
		}
		return d.Scan(ctx, db.RowsQuery{Table: table.Name}, func(*db.Table) error { return nil }, func(row []db.Value) error {
			return f(c.hash(row, idAt), c.hash(row, at), row, at)
		})
	}
	total := 0
	err := scan(c.a, a, func(id, all sum, _ []db.Value, _ []int) error {
		if total++; total > c.o.MaxRows {
			return errTooMany
		}
		if s := have[id]; s != nil {
			s.n++
			return nil
		}
		have[id] = &seen{all, 1}
		return nil
	})
	if errors.Is(err, errTooMany) {
		t.Note, t.Skipped = fmt.Sprintf("its rows weren't compared: there are more than %d", c.o.MaxRows), true
		return nil
	}
	if err != nil {
		return err
	}
	want := map[sum][]db.Value{} // changed rows of b to describe
	err = scan(c.b, b, func(id, all sum, row []db.Value, at []int) error {
		s := have[id]
		switch {
		case s == nil || s.n == 0:
			t.Added++
			if len(t.Examples) < c.o.Examples {
				t.Examples = append(t.Examples, Row{Kind: "added", Key: describe(b, row, id0(key, cols))})
			}
		default:
			if s.n--; s.hash == all {
				break
			}
			t.Changed++
			if len(want) < c.o.Examples {
				values := make([]db.Value, len(at))
				for i, x := range at {
					values[i] = row[x]
				}
				want[id] = values
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, s := range have {
		t.Removed += s.n
	}
	if c.o.Examples == 0 || (t.Removed == 0 && len(want) == 0) {
		return nil
	}
	left := c.o.Examples
	var changed, removed []Row
	err = scan(c.a, a, func(id, _ sum, row []db.Value, at []int) error {
		if s := have[id]; s != nil && s.n > 0 && left > 0 {
			s.n--
			left--
			removed = append(removed, Row{Kind: "removed", Key: describe(a, row, id0(key, cols))})
		}
		if now, ok := want[id]; ok {
			r := Row{Kind: "changed", Key: describe(a, row, key)}
			for i, x := range at {
				if c.canon(row[x]) != c.canon(now[i]) {
					r.Values = append(r.Values, Value{cols[i], show(row[x]), show(now[i])})
				}
			}
			delete(want, id)
			changed = append(changed, r)
		}
		return nil
	})
	t.Examples = append(append(changed, removed...), t.Examples...)
	return err
}

func id0(key, cols []string) []string {
	if key != nil {
		return key
	}
	return cols[:min(3, len(cols))]
}

func describe(t *db.Table, row []db.Value, cols []string) string {
	var out []string
	for _, n := range cols {
		i := slices.IndexFunc(t.Columns, func(c db.Column) bool { return c.Name == n })
		out = append(out, n+" "+show(row[i]))
	}
	return strings.Join(out, ", ")
}

func show(v db.Value) string {
	if v.T == db.Null || v.T == "" {
		return "NULL"
	}
	s := []rune(strings.ToValidUTF8(v.Plain(), "\uFFFD"))
	if len(s) > 60 {
		return string(s[:59]) + "…"
	}
	return string(s)
}

func (c *comparison) hash(row []db.Value, at []int) (out sum) {
	h := sha256.New()
	var n [8]byte
	for _, i := range at {
		s := c.canon(row[i])
		binary.LittleEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	copy(out[:], h.Sum(nil))
	return out
}

// canon is a value in a form that is the same in both databases. Between
// different kinds of database, 1, 1.0 and true are the same.
func (c *comparison) canon(v db.Value) string {
	switch v.T {
	case db.Null, "":
		return "-"
	case db.Bool:
		if v.V == "true" {
			return "n1"
		}
		return "n0"
	case db.Int, db.Num, db.Real:
		if !c.alike || v.T != db.Int {
			if r, ok := new(big.Rat).SetString(v.V); ok && len(v.V) < 400 && !strings.ContainsAny(v.V, "eE") {
				return "n" + r.RatString()
			}
			if f, _, err := big.ParseFloat(v.V, 10, 64, big.ToNearestEven); err == nil {
				return "n" + f.Text('g', 17)
			}
		}
		return "n" + v.V
	case db.Blob:
		return "b" + v.V
	}
	return "t" + v.V
}
