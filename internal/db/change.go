package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/MayR-Labs/dbman-go/internal/state"
)

// How a change can be undone
const (
	UndoCopy = "copy" // the whole database is copied first
	UndoRows = "rows" // the affected rows' earlier values are kept
	UndoNone = "none"
)

// Statement to run. Masked is the same with private values hidden, for
// showing on a shared screen.
type Statement struct {
	SQL    string `json:"sql"`
	Masked string `json:"masked,omitempty"`

	rows int64 // how many rows it has to add, when that is known
}

// Plan is what a change will do, for review before it runs
type Plan struct {
	What       string      `json:"what"`
	Statements []Statement `json:"statements"`
	Hash       string      `json:"hash"` // sent back with the change, so what runs is what was reviewed
	Undo       string      `json:"undo"`
	Reason     string      `json:"reason,omitempty"` // why it can't be undone
	Warnings   []string    `json:"warnings"`
}

// Saved describes a change that was made
type Saved struct {
	ID       int64    `json:"id"` // its history entry
	What     string   `json:"what"`
	SQL      []string `json:"sql"`
	Undo     string   `json:"undo"`
	Reason   string   `json:"reason,omitempty"`
	Warnings []string `json:"warnings"`
}

// Options for making a change
type ChangeOptions struct {
	Expect  string   // the reviewed plan's hash; "" skips the check
	Private []string // columns to mask in the plan, as table.column
	What    string   // replaces the description
}

// work is a change being prepared and carried out
type work struct {
	Plan
	t         []prepared
	structure bool
	down      []string
	ops       []rowOp
	fkOff     bool     // SQLite: links are checked at the end instead of during
	fkCheck   string   // SQLite: the table whose links must hold afterwards
	record    []string // what history keeps instead of every statement
	run       func(ctx context.Context, s session, w *work) error
}

func (w *work) warn(format string, a ...any) {
	m := fmt.Sprintf(format, a...)
	if !slices.Contains(w.Warnings, m) {
		w.Warnings = append(w.Warnings, m)
	}
}

func (w *work) noUndo(reason string) {
	if w.Undo != UndoCopy && w.Undo != UndoNone {
		w.Undo, w.Reason, w.ops = UndoNone, reason, nil
	}
}

func (w *work) sql() []string {
	out := make([]string, len(w.Statements))
	for i, s := range w.Statements {
		out[i] = s.SQL
	}
	return out
}

// recorded is the SQL history keeps
func (w *work) recorded() []string {
	if w.record != nil {
		return w.record
	}
	return w.sql()
}

func (w *work) seal() {
	if w.Statements == nil {
		w.Statements = []Statement{}
	}
	if w.Warnings == nil {
		w.Warnings = []string{}
	}
	w.Hash = hash(strings.Join(w.sql(), "\x00"))
}

// undoMode decides how a change will be undoable
func (d *DB) undoMode() (mode, reason string) {
	if d.o.Store == nil {
		return UndoNone, "history is off"
	}
	if d.lite == nil {
		return UndoRows, ""
	}
	if n := d.lite.fileSize(); n > d.o.Limits.MaxBytes {
		return UndoRows, fmt.Sprintf("this database is %s, over the %s limit for copies", size(n), size(d.o.Limits.MaxBytes))
	}
	return UndoCopy, ""
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.0f KB", float64(max(n, 1024))/1024)
}

type builder func(ctx context.Context, s session, w *work) error

// plan prepares a change without making it
func (d *DB) plan(ctx context.Context, build builder) (*Plan, error) {
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	w := &work{}
	w.Undo, w.Reason = d.undoMode()
	err := d.reading(ctx, func(s session) error { return build(ctx, s, w) })
	if err != nil {
		return nil, err
	}
	w.seal()
	return &w.Plan, nil
}

// change prepares a change and makes it: in one transaction, after taking what
// is needed to undo it
func (d *DB) change(ctx context.Context, o ChangeOptions, fkOff bool, build builder) (*Saved, error) {
	if d.o.ReadOnly {
		return nil, ErrReadOnly
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.changeLocked(ctx, o, fkOff, build)
}

func (d *DB) changeLocked(ctx context.Context, o ChangeOptions, fkOff bool, build builder) (*Saved, error) {
	if d.lite != nil && fkOff {
		// This setting can't change inside a transaction, and has to be put
		// back whatever happens. So does the one a table's rebuild may use.
		if d.lite.conn == nil {
			return nil, ErrReadOnly
		}
		if d.lite.used { // or write would do it, after the settings are made
			if err := d.lite.renew(ctx); err != nil {
				return nil, d.fail(ctx, err)
			}
		}
		defer func() {
			for _, q := range []string{"PRAGMA foreign_keys = 1", "PRAGMA legacy_alter_table = 0"} {
				if _, err := d.lite.conn.ExecContext(context.Background(), q); err != nil {
					d.lite.used = true // a new connection has the right settings
				}
			}
		}()
		if _, err := d.lite.conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = 0"); err != nil {
			return nil, d.fail(ctx, err)
		}
	}
	s, err := d.e.write(ctx)
	if err != nil {
		return nil, d.fail(ctx, err)
	}
	defer s.rollback()
	if d.lite != nil && fkOff {
		// Dropping the old table of a rebuild would delete the rows that point
		// to it, so this is asked rather than assumed.
		if v, err := one(ctx, s, "PRAGMA foreign_keys"); err != nil {
			return nil, d.fail(ctx, err)
		} else if len(v) != 1 || v[0].V != "0" {
			return nil, errors.New("SQLite kept checking links, so nothing was changed. Close dbman and try again")
		}
	}
	d.notice(ctx)
	w := &work{}
	w.Undo, w.Reason = d.undoMode()
	if err := build(ctx, s, w); err != nil {
		return nil, d.fail(ctx, err)
	}
	w.seal()
	if o.What != "" {
		w.What = o.What
	}
	if o.Expect != "" && o.Expect != w.Hash {
		return nil, ErrReview
	}
	entry := &state.Entry{DB: d.id, What: w.What, Kind: state.Change, SQL: w.recorded(), Structure: w.structure, Down: w.down, Branch: d.branch()}
	if w.Undo == UndoCopy {
		// The write lock is held, so nothing can change between this copy and
		// the change itself.
		if entry.File, entry.Size, err = d.copyNow(ctx); err != nil {
			return nil, fmt.Errorf("couldn't copy the database first, so nothing was changed: %w", d.fail(ctx, err))
		}
	}
	kept := false
	defer func() {
		if !kept && entry.File != "" {
			os.Remove(entry.File)
		}
	}()
	if w.run != nil {
		err = w.run(ctx, s, w)
	} else {
		for _, st := range w.Statements {
			if err = runStatement(ctx, s, st); err != nil {
				break
			}
		}
	}
	if err == nil && w.fkCheck != "" && d.lite != nil {
		err = d.checkLinks(ctx, s, w.fkCheck)
	}
	if err != nil {
		return nil, d.fail(ctx, err)
	}
	if d.o.Store != nil {
		if w.Undo == UndoRows {
			if entry.Log, err = json.Marshal(rowLog{Ops: w.ops}); err != nil {
				return nil, err
			}
		}
		if w.Undo == UndoNone {
			entry.Reason = w.Reason
		}
		if err := d.o.Store.Add(entry, d.Conn.Display()); err != nil {
			return nil, fmt.Errorf("couldn't record the change for undo, so nothing was changed: %w", err)
		}
	}
	// from here the change either happens in full or not at all, whatever
	// becomes of the caller
	if err := s.commit(context.WithoutCancel(ctx)); err != nil {
		s.rollback()
		if d.o.Store != nil {
			d.o.Store.Cancel(entry)
			kept = true
		}
		return nil, d.fail(ctx, err)
	}
	kept = true
	if d.o.Store != nil {
		if err := d.o.Store.Prune(d.id, d.o.Limits.Keep, d.o.Limits.MaxTotal); err != nil {
			w.warn("couldn't clean up old snapshots: %v", err)
		}
	}
	return &Saved{ID: entry.ID, What: w.What, SQL: w.recorded(), Undo: w.Undo, Reason: w.Reason, Warnings: w.Warnings}, nil
}

func runStatement(ctx context.Context, s session, st Statement) error {
	r, err := s.exec(ctx, st.SQL)
	if err == nil && st.rows > 0 && r.affected != st.rows {
		return fmt.Errorf("the database added %d of %s: a rule of the table or a trigger turned the others away", r.affected, rowsText(st.rows))
	}
	return err
}

// copyNow copies the database for an entry
func (d *DB) copyNow(ctx context.Context) (string, int64, error) {
	file, err := d.o.Store.NewCopy(d.id)
	if err != nil {
		return "", 0, err
	}
	if err := d.lite.copyTo(ctx, file); err != nil {
		os.Remove(file)
		return "", 0, err
	}
	st, err := os.Stat(file)
	if err != nil {
		return "", 0, err
	}
	return file, st.Size(), nil
}

// notice remembers when another program was seen to change the database. Call
// it with mu held.
func (d *DB) notice(ctx context.Context) {
	if d.lite != nil && d.lite.othersWrote(ctx) {
		d.external = now()
		d.quiet = d.external
	}
}

func (d *DB) branch() string {
	if d.o.Branch == nil {
		return ""
	}
	return d.o.Branch()
}

// checkLinks refuses rows that point to nothing
func (d *DB) checkLinks(ctx context.Context, s session, table string) error {
	rows, err := all(ctx, s, `SELECT DISTINCT parent FROM pragma_foreign_key_check(`+quoteText(table)+`)`)
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		return fmt.Errorf("some rows of %s point to rows of %s that don't exist: fix them first", table, rows[0][0].V)
	}
	return nil
}

// ---------- row edits ----------

// Edit is one row's change
type Edit struct {
	Table string                     `json:"table"`
	Kind  string                     `json:"kind"` // update, insert or delete
	Key   *Key                       `json:"key,omitempty"`
	Set   map[string]json.RawMessage `json:"set,omitempty"`
	Was   map[string]json.RawMessage `json:"was,omitempty"` // the row as it was loaded
}

type prepared struct {
	Edit
	table  *Table
	before []Value // the row now, with its rowid first when it has one
	set    []setColumn
	gone   bool // an earlier delete of the same save takes this row with it
}

type setColumn struct {
	col *Column
	v   Value
}

// PlanEdits prepares row edits for review
func (d *DB) PlanEdits(ctx context.Context, edits []Edit, private []string) (*Plan, error) {
	return d.plan(ctx, d.edits(edits, private))
}

// SaveEdits makes row edits, all or none of them
func (d *DB) SaveEdits(ctx context.Context, edits []Edit, o ChangeOptions) (*Saved, error) {
	return d.change(ctx, o, false, d.edits(edits, o.Private))
}

const maxEdits = 10_000

func (d *DB) edits(edits []Edit, private []string) builder {
	return func(ctx context.Context, s session, w *work) error {
		if len(edits) == 0 {
			return errors.New("there is nothing to save")
		}
		if len(edits) > maxEdits {
			return fmt.Errorf("that is more than %d changes at once: save some first", maxEdits)
		}
		sc, err := d.schema(ctx, s)
		if err != nil {
			return err
		}
		for _, e := range edits {
			p, err := d.prepare(ctx, s, sc, e)
			if err != nil {
				return err
			}
			w.t = append(w.t, p)
		}
		// deletes from the tables that link to others first, then updates,
		// then inserts into the tables others link to first
		order := sc.parentsFirst()
		rank := map[string]int{"delete": 0, "update": 1, "insert": 2}
		slices.SortStableFunc(w.t, func(a, b prepared) int {
			if n := rank[a.Kind] - rank[b.Kind]; n != 0 {
				return n
			}
			n := order[a.Table] - order[b.Table]
			if a.Kind == "delete" {
				return -n
			}
			if a.Kind == "insert" {
				return n
			}
			return 0
		})
		for i := 0; i < len(w.t) && w.t[i].Kind == "delete"; { // each table's rows
			j := i
			var rows [][]Value
			for ; j < len(w.t) && w.t[j].Kind == "delete" && w.t[j].table == w.t[i].table; j++ {
				rows = append(rows, w.t[j].before[w.t[i].table.skip():])
			}
			if at, ok := w.t[i].table.childrenFirst(rows); ok {
				old := slices.Clone(w.t[i:j])
				for n, from := range at {
					w.t[i+n] = old[from]
				}
			}
			i = j
		}
		for i := range w.t {
			st, err := d.editSQL(&w.t[i], private)
			if err != nil {
				return err
			}
			w.Statements = append(w.Statements, st)
		}
		w.What = describe(edits)
		if err := d.effects(ctx, s, sc, w); err != nil {
			return err
		}
		w.run = d.runEdits
		return nil
	}
}

// describe says what edits do: "Updated 2 rows and added 1 row in products"
func describe(edits []Edit) string {
	verbs := []struct{ kind, done string }{{"update", "updated"}, {"insert", "added"}, {"delete", "deleted"}}
	var tables, parts []string
	n := map[string]int{}
	for _, e := range edits {
		n[e.Kind]++
		if !slices.Contains(tables, e.Table) {
			tables = append(tables, e.Table)
		}
	}
	for _, v := range verbs {
		if n[v.kind] > 0 {
			parts = append(parts, fmt.Sprintf("%s %s", v.done, rowsText(int64(n[v.kind]))))
		}
	}
	in := "in"
	if len(parts) == 1 && n["insert"] > 0 {
		in = "to"
	} else if len(parts) == 1 && n["delete"] > 0 {
		in = "from"
	}
	s := strings.Join(parts, ", ") + " " + in + " " + strings.Join(tables, ", ")
	return strings.ToUpper(s[:1]) + s[1:]
}

func rowsText(n int64) string {
	if n == 1 {
		return "1 row"
	}
	return grouped(n) + " rows"
}

// grouped writes 12345 as 12,345
func grouped(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// prepare checks one edit against the row as it is now
func (d *DB) prepare(ctx context.Context, s session, sc *Schema, e Edit) (prepared, error) {
	p := prepared{Edit: e, table: sc.Table(e.Table)}
	t := p.table
	if t == nil {
		return p, fmt.Errorf("there is no table named %q", e.Table)
	}
	if !t.Editable {
		return p, fmt.Errorf("%s can't be edited: %s", t.Name, t.Why)
	}
	for name := range e.Set {
		if t.Column(name) == nil {
			return p, fmt.Errorf("%s has no column %q", t.Name, name)
		}
	}
	switch e.Kind {
	case "insert":
	case "update", "delete":
		where, err := d.keyWhere(t, e.Key)
		if err != nil {
			return p, err
		}
		if p.before, err = one(ctx, s, "SELECT "+d.columns(t, false)+" FROM "+d.e.rel(t)+" WHERE "+where+d.lockIn(s)); err != nil {
			return p, err
		}
		if p.before == nil {
			return p, fmt.Errorf("%w: a row of %s is gone", ErrConflict, t.Name)
		}
		var changed []string
		for i := range t.Columns {
			if was, ok := e.Was[t.Columns[i].Name]; ok && !p.before[i+t.skip()].sameAsSent(was) {
				changed = append(changed, t.Columns[i].Name)
			}
		}
		if len(changed) > 0 {
			return p, fmt.Errorf("%w: %s in %s", ErrConflict, strings.Join(changed, ", "), t.Name)
		}
	default:
		return p, fmt.Errorf("unknown edit %q", e.Kind)
	}
	if e.Kind == "delete" {
		return p, nil
	}
	for i := range t.Columns {
		c := &t.Columns[i]
		in, ok := e.Set[c.Name]
		if !ok {
			continue
		}
		if c.Generated {
			return p, fmt.Errorf("%s is computed by the database", c.Name)
		}
		var was *Value
		if p.before != nil {
			was = &p.before[i+t.skip()]
		}
		v, err := c.input(in, was)
		if err != nil {
			return p, err
		}
		p.set = append(p.set, setColumn{c, v})
	}
	if e.Kind == "update" && len(p.set) == 0 {
		return p, errors.New("an update needs at least one column")
	}
	return p, nil
}

// lockIn locks the rows a change is based on. Read-only transactions, as used
// for plans, can't.
func (d *DB) lockIn(s session) string {
	if l, ok := s.(interface{ writes() bool }); ok && l.writes() {
		return d.e.lock()
	}
	return ""
}

const hiddenLiteral = "'••••'"

// editSQL writes a prepared edit as SQL
func (d *DB) editSQL(p *prepared, private []string) (Statement, error) {
	t := p.table
	var where string
	var err error
	if p.Kind != "insert" {
		if where, err = d.keyWhere(t, p.Key); err != nil {
			return Statement{}, err
		}
	}
	write := func(mask bool) (string, error) {
		var names, lits []string
		for _, sc := range p.set {
			lit, err := d.e.literal(sc.v, sc.col)
			if err != nil {
				return "", fmt.Errorf("%s: %w", sc.col.Name, err)
			}
			if mask && sc.v.T != Null && slices.Contains(private, t.Name+"."+sc.col.Name) {
				lit = hiddenLiteral
			}
			names, lits = append(names, d.e.quote(sc.col.Name)), append(lits, lit)
		}
		w := where
		if mask {
			for _, k := range t.key {
				if t.rowid == "" && slices.Contains(private, t.Name+"."+k) {
					w = "(the row's key)"
				}
			}
		}
		switch p.Kind {
		case "delete":
			return "DELETE FROM " + d.e.rel(t) + " WHERE " + w + ";", nil
		case "update":
			sets := make([]string, len(names))
			for i := range names {
				sets[i] = names[i] + " = " + lits[i]
			}
			return "UPDATE " + d.e.rel(t) + " SET " + strings.Join(sets, ", ") + " WHERE " + w + ";", nil
		}
		return d.insertSQL(t, p.set, names, lits, true), nil
	}
	st := Statement{}
	if st.SQL, err = write(false); err != nil {
		return st, err
	}
	if len(private) > 0 {
		st.Masked, err = write(true)
		if st.Masked == st.SQL {
			st.Masked = ""
		}
	}
	return st, err
}

// insertSQL writes an INSERT. returning asks PostgreSQL for the new row's key.
func (d *DB) insertSQL(t *Table, set []setColumn, names, lits []string, returning bool) string {
	s := "INSERT INTO " + d.e.rel(t)
	switch {
	case len(names) > 0:
		s += " (" + strings.Join(names, ", ") + ")"
		if slices.ContainsFunc(set, func(c setColumn) bool { return c.col.raw == identityAlways }) {
			s += " OVERRIDING SYSTEM VALUE"
		}
		s += " VALUES (" + strings.Join(lits, ", ") + ")"
	case d.Type() == "mysql":
		s += " () VALUES ()"
	default:
		s += " DEFAULT VALUES"
	}
	if returning && d.Type() == "pgsql" && len(t.key) > 0 {
		keys := make([]string, len(t.key))
		for i, k := range t.key {
			keys[i] = d.e.quote(k)
		}
		s += " RETURNING " + strings.Join(keys, ", ") // to know the row for undo
	}
	return s + ";"
}

// runEdits runs the prepared edits and records what undo needs
func (d *DB) runEdits(ctx context.Context, s session, w *work) error {
	extra := w.ops // rows changed through links, recorded before anything runs
	var ops []rowOp
	byEdit := map[int][]rowOp{}
	for _, op := range extra {
		byEdit[op.edit] = append(byEdit[op.edit], op)
	}
	for i := range w.t {
		p := &w.t[i]
		t, sql := p.table, w.Statements[i].SQL
		log := w.Undo == UndoRows
		var before []Value
		if p.gone {
			if _, err := s.exec(ctx, sql); err != nil {
				return err
			}
			ops = append(ops, byEdit[i]...)
			continue
		}
		if log && p.Kind != "insert" {
			var err error
			if before, err = d.row(ctx, s, t, p.Key, true); err != nil {
				return err
			}
			if before == nil {
				return fmt.Errorf("%w: a row of %s is gone", ErrConflict, t.Name)
			}
		}
		var key *Key
		if p.Kind == "insert" && d.Type() == "pgsql" && len(t.key) > 0 {
			got, err := one(ctx, s, strings.TrimSuffix(sql, ";"))
			if err != nil {
				return err
			}
			if got == nil {
				return notAdded(t)
			}
			key = &Key{Cols: got}
		} else {
			r, err := s.exec(ctx, sql)
			if err != nil {
				return err
			}
			if r.affected != 1 && p.Kind == "insert" {
				return notAdded(t)
			}
			if r.affected != 1 {
				return fmt.Errorf("%w: expected to change 1 row of %s, not %d", ErrConflict, t.Name, r.affected)
			}
			key = p.newKey(r)
		}
		if !log {
			continue
		}
		op := rowOp{Table: t.Name, Kind: p.Kind, Key: key, Cols: t.names()}
		if before != nil {
			op.Before = before[t.skip():]
		}
		ops = append(ops, byEdit[i]...)
		if p.Kind != "delete" {
			if key == nil {
				w.noUndo("the database gave a new row of " + t.Name + " a key that dbman can't learn")
				continue
			}
			after, err := d.row(ctx, s, t, key, true)
			if err != nil {
				return err
			}
			if after == nil {
				w.noUndo("a trigger moved or removed a row of " + t.Name)
				continue
			}
			op.After = after[t.skip():]
		} else {
			op.Key = p.Key
		}
		ops = append(ops, op)
	}
	if w.Undo == UndoRows {
		w.ops = ops
	}
	for _, st := range w.Statements[len(w.t):] { // counting on from imported numbers
		if _, err := s.exec(ctx, st.SQL); err != nil {
			return err
		}
	}
	return nil
}

// notAdded is for a new row that the database left out without an error, as a
// trigger or a column with ON CONFLICT IGNORE can make it do
func notAdded(t *Table) error {
	return fmt.Errorf("the database didn't add a row to %s: a rule of the table or a trigger turned it away", t.Name)
}

func (t *Table) names() []string {
	out := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		out[i] = c.Name
	}
	return out
}

// value is what the edit writes into a column, or nil
func (p *prepared) value(name string) *Value {
	for i := range p.set {
		if p.set[i].col.Name == name {
			return &p.set[i].v
		}
	}
	return nil
}

// newKey is the row's key once the edit has run, or nil when it isn't known
func (p *prepared) newKey(r result) *Key {
	t, value := p.table, p.value
	if t.rowid != "" {
		if p.Kind == "insert" {
			return &Key{Rowid: intv(r.lastID).V}
		}
		if a := t.rowidAlias(); a != "" {
			if v := value(a); v != nil && v.T == Int {
				return &Key{Rowid: v.V}
			}
		}
		return p.Key
	}
	k := &Key{}
	for i, name := range t.key {
		v := value(name)
		switch {
		case v != nil && !(p.Kind == "insert" && v.T == Null):
			k.Cols = append(k.Cols, *v)
		case p.Kind != "insert":
			k.Cols = append(k.Cols, p.Key.Cols[i])
		case t.Column(name).Auto && r.lastID != 0:
			k.Cols = append(k.Cols, intv(r.lastID))
		default:
			return nil
		}
	}
	return k
}
