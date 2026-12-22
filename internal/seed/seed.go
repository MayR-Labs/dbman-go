// Package seed fills tables with made-up data that looks real: names go with
// their emails, links point to rows that exist, and unique columns stay unique.
package seed

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/db"
)

// Locales that people, places and banks come from
var Locales = []string{"mixed", "ng", "world"}

// Options for Plan
type Options struct {
	Tables []string // all of them when empty
	Rows   int      // for each table
	Locale string
	Seed   uint64 // the same seed gives the same data
	Now    time.Time
}

// Result is rows ready for db.InsertAll
type Result struct {
	Inserts []db.Insert
	Notes   []string // tables left out or cut short, and why
}

// MaxRows per table in one go
const MaxRows = 10_000

const maxScan = 50_000 // existing rows looked at in one table

// skipped tables belong to migration tools, which would be confused by them
var skipped = map[string]bool{"migrations": true, "schema_migrations": true, "goose_db_version": true, "flyway_schema_history": true, "_prisma_migrations": true, "knex_migrations": true, "knex_migrations_lock": true,
	"django_migrations": true, "alembic_version": true, "ar_internal_metadata": true, "__drizzle_migrations": true, "sequelizemeta": true, "typeorm_metadata": true, "databasechangelog": true, "databasechangeloglock": true, "__efmigrationshistory": true}

// Plan makes the rows. It only reads from the database.
func Plan(ctx context.Context, d *db.DB, o Options) (*Result, error) {
	if o.Rows < 1 || o.Rows > MaxRows {
		return nil, fmt.Errorf("rows is from 1 to %d", MaxRows)
	}
	if o.Locale == "" {
		o.Locale = "mixed"
	}
	if !slices.Contains(Locales, o.Locale) {
		return nil, fmt.Errorf("the locale is one of %s, not %q", strings.Join(Locales, ", "), o.Locale)
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	sc, err := d.Schema(ctx, false)
	if err != nil {
		return nil, err
	}
	p := &planner{d: d, sc: sc, o: o, r: rand.New(rand.NewPCG(o.Seed, 0xdb)), seen: map[string]*table{}, out: &Result{}}
	want := map[string]bool{}
	for _, name := range o.Tables {
		t := sc.Table(name)
		if t == nil {
			return nil, fmt.Errorf("there is no table named %q", name)
		}
		if t.Kind != "table" || !t.Editable {
			return nil, fmt.Errorf("rows can't be added to %s", name)
		}
		want[t.Name] = true
	}
	for _, t := range sc.ParentsFirst() {
		if !t.Editable || t.Kind != "table" {
			continue
		}
		if len(o.Tables) == 0 && skipped[strings.ToLower(t.Name)] {
			p.note("%s is left alone: it belongs to a migration tool", t.Name)
			continue
		}
		if len(o.Tables) > 0 && !want[t.Name] {
			continue
		}
		if err := p.fill(ctx, t); err != nil {
			return nil, err
		}
	}
	if len(p.out.Inserts) == 0 {
		if len(p.out.Notes) > 0 {
			return nil, errors.New(strings.Join(p.out.Notes, "\n"))
		}
		return nil, errors.New("there are no tables to fill")
	}
	return p.out, nil
}

type planner struct {
	d    *db.DB
	sc   *db.Schema
	o    Options
	r    *rand.Rand
	seen map[string]*table
	out  *Result
}

func (p *planner) note(format string, a ...any) {
	p.out.Notes = append(p.out.Notes, fmt.Sprintf(format, a...))
}

// table is what is known about a table's rows: those in it and those made
type table struct {
	*db.Table
	cols   map[string]int
	rows   [][]db.Value // a sample of the existing ones, then the new ones
	unique []*uniqueSet
	next   map[string]int64           // the next number for a numbered column
	kinds  map[string]map[string]bool // the few different values a text column has
}

type uniqueSet struct {
	cols []string
	used map[string]bool
}

var errEnough = errors.New("enough rows")

// load reads what a table holds, for links to it and to keep it unique
func (p *planner) load(ctx context.Context, name string) (*table, error) {
	if t := p.seen[name]; t != nil {
		return t, nil
	}
	def := p.sc.Table(name)
	if def == nil {
		return nil, nil
	}
	t := &table{Table: def, cols: map[string]int{}, next: map[string]int64{}, kinds: map[string]map[string]bool{}}
	for i := range def.Columns {
		c := &def.Columns[i]
		t.cols[c.Name] = i
		if c.Class == db.ClassInt && (c.Auto || c.PK > 0) {
			t.next[c.Name] = 1
		}
		if c.Class == db.ClassText && c.PK == 0 && !c.Unique {
			t.kinds[c.Name] = map[string]bool{}
		}
	}
	add := func(cols []string) {
		for _, u := range t.unique {
			if slices.Equal(u.cols, cols) {
				return
			}
		}
		for _, c := range cols {
			if _, ok := t.cols[c]; !ok {
				return // an index on an expression
			}
		}
		if len(cols) > 0 {
			t.unique = append(t.unique, &uniqueSet{cols: cols, used: map[string]bool{}})
		}
	}
	add(def.PrimaryKey())
	for _, x := range def.Indexes {
		if x.Unique {
			add(x.Columns)
		}
	}
	for _, c := range def.Columns {
		if c.Unique {
			add([]string{c.Name})
		}
	}
	// the highest numbers come first, so new ones never clash
	q := db.RowsQuery{Table: name, Limit: maxScan}
	if key := def.PrimaryKey(); len(key) == 1 {
		q.Sort, q.Desc = key[0], true
	}
	n := 0
	err := p.d.Scan(ctx, q, func(*db.Table) error { return nil }, func(row []db.Value) error {
		if n++; n > maxScan {
			return errEnough
		}
		t.took(row)
		if len(t.rows) < max(1000, p.o.Rows) {
			t.rows = append(t.rows, slices.Clone(row))
		}
		for name, set := range t.kinds {
			if v := row[t.cols[name]]; v.T == db.Text && len(set) <= maxKinds {
				set[v.V] = true
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errEnough) {
		return nil, err
	}
	for name, set := range t.kinds { // few different values among many rows: a status, not a name
		if len(set) == 0 || len(set) > maxKinds || n < 3*len(set) || n < 8 {
			delete(t.kinds, name)
		}
	}
	p.seen[name] = t
	return t, nil
}

const maxKinds = 8

// took notes a row's numbers and unique values
func (t *table) took(row []db.Value) {
	for name, next := range t.next {
		if v := row[t.cols[name]]; v.T == db.Int {
			if n, err := strconv.ParseInt(v.V, 10, 64); err == nil && n >= next && n < 1<<62 {
				t.next[name] = n + 1
			}
		}
	}
	for _, u := range t.unique {
		if k, ok := t.keyOf(u, row); ok {
			u.used[k] = true
		}
	}
}

// keyOf is a row's value for a unique set. NULL never clashes.
func (t *table) keyOf(u *uniqueSet, row []db.Value) (string, bool) {
	var b strings.Builder
	for _, c := range u.cols {
		v := row[t.cols[c]]
		if v.T == db.Null || v.T == "" {
			return "", false
		}
		b.WriteString(strings.ToLower(strings.TrimRight(v.V, " "))) // MySQL compares text this way
		b.WriteByte(0)
	}
	return b.String(), true
}

func (t *table) clashes(row []db.Value) *uniqueSet {
	for _, u := range t.unique {
		if k, ok := t.keyOf(u, row); ok && u.used[k] {
			return u
		}
	}
	return nil
}

// fill makes rows for one table
func (p *planner) fill(ctx context.Context, def *db.Table) error {
	t, err := p.load(ctx, def.Name)
	if err != nil {
		return err
	}
	var links []*link
	linked := map[string]bool{}
	for _, fk := range def.FKs {
		parent := t
		if fk.Table != def.Name {
			if parent, err = p.load(ctx, fk.Table); err != nil {
				return err
			}
		}
		must := false
		for _, c := range fk.Columns {
			must = must || def.Column(c) == nil || required(def.Column(c))
		}
		if parent == nil || (len(parent.rows) == 0 && must && fk.Table != def.Name) {
			p.note("%s is left out: it links to %s, which is empty", def.Name, fk.Table)
			return nil
		}
		if len(fk.To) == 0 {
			fk.To = parent.PrimaryKey()
		}
		if len(fk.To) != len(fk.Columns) {
			p.note("%s is left out: its link to %s can't be followed", def.Name, fk.Table)
			return nil
		}
		for _, c := range fk.Columns {
			linked[c] = true
		}
		l := &link{fk: fk, parent: parent, self: fk.Table == def.Name}
		if u := t.within(fk.Columns); u != nil && !l.self {
			l.free = []int{}
			for i, from := range parent.rows {
				row := make([]db.Value, len(def.Columns))
				l.point(t, from, row)
				if k, ok := t.keyOf(u, row); !ok || !u.used[k] {
					l.free = append(l.free, i)
				}
			}
			p.r.Shuffle(len(l.free), func(i, j int) { l.free[i], l.free[j] = l.free[j], l.free[i] })
		}
		links = append(links, l)
	}

	// the columns that get a value; the database fills in the rest
	var makers []maker
	for i := range def.Columns {
		c := &def.Columns[i]
		if c.Generated || linked[c.Name] {
			continue
		}
		if _, numbered := t.next[c.Name]; numbered {
			continue
		}
		m, known := p.maker(t, c)
		if m == nil {
			if required(c) && c.Default == nil {
				p.note("%s is left out: dbman can't make up values for %s (%s)", def.Name, c.Name, c.Type)
				return nil
			}
			continue
		}
		if !known && c.Default != nil {
			continue // the default says more than a guess would
		}
		makers = append(makers, maker{c, m})
	}

	const tries = 60
	made := 0
	var all [][]db.Value
	for made < p.o.Rows {
		var row []db.Value
		ok := false
		var clash *uniqueSet
		for try := 0; try < tries && !ok; try++ {
			row = make([]db.Value, len(def.Columns))
			for name, n := range t.next {
				if !linked[name] {
					row[t.cols[name]] = db.Value{T: db.Int, V: strconv.FormatInt(n, 10)}
				}
			}
			it := p.newItem(t, try)
			for _, l := range links {
				p.follow(t, l, row, made)
			}
			for _, m := range makers {
				s, null := m.make(it)
				if null && !required(m.c) {
					row[t.cols[m.c.Name]] = db.Value{T: db.Null}
					continue
				}
				v, err := m.c.FromText(s, nil)
				if err != nil {
					p.note("%s is left out: %v", def.Name, err)
					return nil
				}
				row[t.cols[m.c.Name]] = v
			}
			clash = t.clashes(row)
			ok = clash == nil
		}
		if !ok {
			if made == 0 {
				p.note("%s is left out: every %s is used already", def.Name, strings.Join(clash.cols, " and "))
				return nil
			}
			p.note("%s gets %d of %d rows: there are no more different values for %s", def.Name, made, p.o.Rows, strings.Join(clash.cols, " and "))
			break
		}
		t.took(row)
		t.rows = append(t.rows, row)
		all = append(all, row)
		made++
	}

	ins := db.Insert{Table: def.Name}
	var at []int
	for i, c := range def.Columns {
		if all[0][i].T != "" {
			ins.Cols, at = append(ins.Cols, c.Name), append(at, i)
		}
	}
	for _, row := range all {
		vals := make([]db.Value, len(at))
		for i, x := range at {
			vals[i] = row[x]
			if vals[i].T == "" {
				vals[i].T = db.Null
			}
		}
		ins.Rows = append(ins.Rows, vals)
	}
	p.out.Inserts = append(p.out.Inserts, ins)
	return nil
}

// required reports columns that need a value. SQLite doesn't say NOT NULL for an
// INTEGER PRIMARY KEY.
func required(c *db.Column) bool { return c.NotNull || c.PK > 0 }

type maker struct {
	c    *db.Column
	make makes
}

type link struct {
	fk     db.ForeignKey
	parent *table
	self   bool
	free   []int // for one-to-one links: the parents nothing points to yet
}

// within finds a unique set made of only these columns
func (t *table) within(cols []string) *uniqueSet {
	for _, u := range t.unique {
		if !slices.ContainsFunc(u.cols, func(c string) bool { return !slices.Contains(cols, c) }) {
			return u
		}
	}
	return nil
}

func (l *link) point(t *table, from, row []db.Value) {
	for i, c := range l.fk.Columns {
		row[t.cols[c]] = from[l.parent.cols[l.fk.To[i]]]
	}
}

// follow points row number n at a parent row
func (p *planner) follow(t *table, l *link, row []db.Value, n int) {
	null := func() bool {
		for _, c := range l.fk.Columns {
			if required(t.Column(c)) {
				return false
			}
		}
		for _, c := range l.fk.Columns {
			row[t.cols[c]] = db.Value{T: db.Null}
		}
		return true
	}
	from := l.parent.rows
	switch {
	case l.self && (len(from) == 0 || n < max(1, p.o.Rows/4) || p.r.IntN(4) == 0):
		if null() {
			return // the top of a tree
		}
		if len(from) == 0 {
			l.point(t, row, row) // the first row can only point to itself
			return
		}
	case !l.self && (len(from) == 0 || p.r.IntN(12) == 0):
		if null() {
			return
		}
	}
	if l.free != nil {
		if n < len(l.free) {
			l.point(t, from[l.free[n]], row)
			return
		}
		if null() {
			return
		}
	}
	l.point(t, from[p.r.IntN(len(from))], row)
}
