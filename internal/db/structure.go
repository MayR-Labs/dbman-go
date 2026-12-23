package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Op is one structure change
type Op struct {
	Op       string      `json:"op"` // see Ops below
	Table    string      `json:"table"`
	Name     string      `json:"name,omitempty"`   // the new name, or an index's or link's name
	Column   string      `json:"column,omitempty"` // the column to rename or drop
	Columns  []NewColumn `json:"columns,omitempty"`
	On       []string    `json:"on,omitempty"` // an index's or link's columns
	Unique   bool        `json:"unique,omitempty"`
	To       string      `json:"to,omitempty"` // the table a link points to
	ToCols   []string    `json:"toColumns,omitempty"`
	OnDelete string      `json:"onDelete,omitempty"`
}

// NewColumn to create
type NewColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	PK       bool   `json:"pk,omitempty"`
	NotNull  bool   `json:"notNull,omitempty"`
	Unique   bool   `json:"unique,omitempty"`
	Default  string `json:"default,omitempty"`
	To       string `json:"to,omitempty"` // links to this table
	ToColumn string `json:"toColumn,omitempty"`
	OnDelete string `json:"onDelete,omitempty"`
}

// Structure changes
const (
	CreateTable  = "createTable"
	RenameTable  = "renameTable"
	DropTable    = "dropTable"
	EmptyTable   = "emptyTable"
	AddColumn    = "addColumn"
	RenameColumn = "renameColumn"
	DropColumn   = "dropColumn"
	CreateIndex  = "createIndex"
	DropIndex    = "dropIndex"
	AddLink      = "addForeignKey"
	DropLink     = "dropForeignKey"
)

func (w *work) add(sql string) { w.Statements = append(w.Statements, Statement{SQL: sql + ";"}) }

// reverse records what would undo a structure change, for migration files
func (w *work) reverse(sql ...string) {
	for _, s := range sql {
		if s != "" {
			w.down = append(w.down, strings.TrimSuffix(strings.TrimSpace(s), ";")+";")
		}
	}
}

// PlanStructure prepares a structure change for review
func (d *DB) PlanStructure(ctx context.Context, op Op) (*Plan, error) {
	return d.plan(ctx, d.structure(op))
}

// Structure makes a structure change
func (d *DB) Structure(ctx context.Context, op Op, o ChangeOptions) (*Saved, error) {
	return d.change(ctx, o, op.Op == AddLink || op.Op == DropLink, d.structure(op))
}

func (d *DB) structure(op Op) builder {
	return func(ctx context.Context, s session, w *work) error {
		sc, err := d.schema(ctx, s)
		if err != nil {
			return err
		}
		if err := op.check(sc); err != nil {
			return err
		}
		if t := sc.Table(op.Table); t != nil && t.SQL == "" { // not read for whole schemas everywhere
			full, err := d.table(ctx, s, op.Table)
			if err != nil {
				return err
			}
			t.SQL = full.SQL
		}
		w.structure = op.Op != EmptyTable
		w.What = op.describe()
		if op.Op == EmptyTable {
			return d.emptyTable(ctx, s, sc, w, sc.Table(op.Table))
		}
		if d.lite != nil {
			w.noUndo("this database is too large to copy first")
		} else {
			w.noUndo("structure changes on " + productName(d.Type()) + " can't be undone from here")
		}
		if op.Op == DropTable && sc.Table(op.Table).Kind == "table" {
			if n, err := d.countUpTo(ctx, s, sc.Table(op.Table), 100000); err != nil {
				return err
			} else if n > 0 {
				w.warn("%s of %s are deleted with it.", rowsText(n), op.Table)
			}
			if err := d.dropEffects(ctx, s, sc, w, sc.Table(op.Table), "Dropping"); err != nil {
				return err
			}
		}
		return d.e.structure(w, sc, op)
	}
}

func productName(kind string) string {
	switch kind {
	case "pgsql":
		return "PostgreSQL"
	case "mysql":
		return "MySQL"
	}
	return "SQLite"
}

func (op Op) describe() string {
	switch op.Op {
	case CreateTable:
		return "Created table " + op.Table
	case RenameTable:
		return "Renamed table " + op.Table + " to " + op.Name
	case DropTable:
		return "Dropped table " + op.Table
	case EmptyTable:
		return "Emptied table " + op.Table
	case AddColumn:
		return "Added column " + op.Columns[0].Name + " to " + op.Table
	case RenameColumn:
		return "Renamed column " + op.Column + " to " + op.Name + " in " + op.Table
	case DropColumn:
		return "Dropped column " + op.Column + " from " + op.Table
	case CreateIndex:
		return "Added index " + op.Name + " to " + op.Table
	case DropIndex:
		return "Dropped index " + op.Name + " from " + op.Table
	case AddLink:
		return "Linked " + op.Table + "." + strings.Join(op.On, ", ") + " to " + op.To
	case DropLink:
		return "Removed the link from " + op.Table + "." + strings.Join(op.On, ", ") + " to " + op.To
	}
	return op.Op
}

func checkIdent(what, name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return fmt.Errorf("give the %s a name", what)
	case name != strings.TrimSpace(name):
		return fmt.Errorf("the %s's name starts or ends with a space", what)
	case strings.ContainsRune(name, 0) || !utf8.ValidString(name) || len(name) > 128:
		return fmt.Errorf("that %s name can't be used", what)
	}
	return nil
}

func reserved(sc *Schema, table string) error {
	if sc.Type == "sqlite" && strings.HasPrefix(strings.ToLower(table), "sqlite_") {
		return errors.New("SQLite keeps names that start with sqlite_ for itself")
	}
	return nil
}

var actions = []string{"", "NO ACTION", "RESTRICT", "CASCADE", "SET NULL"}

func (c *NewColumn) check() error {
	if err := checkIdent("column", c.Name); err != nil {
		return err
	}
	// a type is written into the SQL as it is: allow only what types look like
	if strings.TrimSpace(c.Type) == "" {
		return fmt.Errorf("%s needs a type", c.Name)
	}
	quoted := false
	for _, r := range c.Type {
		if r == '\'' {
			quoted = !quoted
			continue
		}
		if !quoted && !isWord(r) && !strings.ContainsRune(" (),[].", r) || r == '\\' || r == ';' {
			return fmt.Errorf("%q isn't a column type", c.Type)
		}
	}
	if quoted {
		return fmt.Errorf("%q isn't a column type", c.Type)
	}
	if !slices.Contains(actions, c.OnDelete) {
		return fmt.Errorf("unknown action %q", c.OnDelete)
	}
	return nil
}

func (op *Op) check(sc *Schema) error {
	t := sc.Table(op.Table)
	taken := func(name string) bool {
		return slices.ContainsFunc(sc.Tables, func(o *Table) bool { return strings.EqualFold(o.Name, name) && !(o == t && op.Op == RenameTable) })
	}
	if op.Op == CreateTable {
		if err := checkIdent("table", op.Table); err != nil {
			return err
		}
		if err := reserved(sc, op.Table); err != nil {
			return err
		}
		if t != nil || taken(op.Table) {
			return fmt.Errorf("there is already a table named %s", op.Table)
		}
		if len(op.Columns) == 0 {
			return errors.New("a table needs at least one column")
		}
	} else {
		if t == nil {
			return fmt.Errorf("there is no table named %q", op.Table)
		}
		if t.Kind != "table" && op.Op != DropTable && op.Op != RenameTable {
			return fmt.Errorf("%s is a %s", t.Name, t.Kind)
		}
	}
	column := func(names ...string) error {
		if len(names) == 0 {
			return errors.New("choose at least one column")
		}
		for _, n := range names {
			if t.Column(n) == nil {
				return fmt.Errorf("%s has no column %q", t.Name, n)
			}
		}
		return nil
	}
	free := func(name string) error {
		if err := checkIdent("column", name); err != nil {
			return err
		}
		for _, c := range t.Columns {
			if strings.EqualFold(c.Name, name) && !strings.EqualFold(c.Name, op.Column) {
				return fmt.Errorf("%s already has a column named %s", t.Name, c.Name)
			}
		}
		return nil
	}
	seen := map[string]bool{}
	for i := range op.Columns {
		c := &op.Columns[i]
		if err := c.check(); err != nil {
			return err
		}
		if seen[strings.ToLower(c.Name)] {
			return fmt.Errorf("two columns are named %s", c.Name)
		}
		seen[strings.ToLower(c.Name)] = true
		if c.To == "" {
			continue
		}
		if c.To == op.Table && op.Op == CreateTable {
			if c.ToColumn == "" {
				for _, o := range op.Columns {
					if o.PK {
						c.ToColumn = o.Name
					}
				}
			}
			if c.ToColumn == "" {
				return fmt.Errorf("%s has no primary key to link to", op.Table)
			}
			continue
		}
		cols, err := sc.target(c.To, nonEmpty(c.ToColumn), 1)
		if err != nil {
			return err
		}
		c.ToColumn = cols[0]
	}
	switch op.Op {
	case CreateTable, DropTable, EmptyTable:
		return nil
	case RenameTable:
		if err := checkIdent("table", op.Name); err != nil {
			return err
		}
		if err := reserved(sc, op.Name); err != nil {
			return err
		}
		if taken(op.Name) || op.Name == op.Table {
			return fmt.Errorf("there is already a table named %s", op.Name)
		}
		return nil
	case AddColumn:
		if len(op.Columns) != 1 {
			return errors.New("add one column at a time")
		}
		return free(op.Columns[0].Name)
	case RenameColumn:
		if err := column(op.Column); err != nil {
			return err
		}
		if op.Name == op.Column {
			return errors.New("that is its name already")
		}
		return free(op.Name)
	case DropColumn:
		if len(t.Columns) == 1 {
			return errors.New("a table needs at least one column: drop the table instead")
		}
		return column(op.Column)
	case CreateIndex:
		if op.Name == "" {
			op.Name = strings.Join(append([]string{t.rel0()}, op.On...), "_") + map[bool]string{true: "_unique", false: "_idx"}[op.Unique]
		}
		if err := checkIdent("index", op.Name); err != nil {
			return err
		}
		for _, o := range sc.Tables {
			if sc.Type == "mysql" && o != t || sc.Type == "pgsql" && o.schema != t.schema {
				continue // names only have to differ within a table, or a schema
			}
			for _, x := range o.Indexes {
				if strings.EqualFold(x.Name, op.Name) {
					return fmt.Errorf("%s already has an index named %s", o.Name, x.Name)
				}
			}
		}
		return column(op.On...)
	case DropIndex:
		for _, x := range t.Indexes {
			if x.Name == op.Name {
				if x.Auto || x.Primary {
					return fmt.Errorf("%s belongs to the table's own rules, so it can't be dropped alone", x.Name)
				}
				return nil
			}
		}
		return fmt.Errorf("%s has no index named %q", t.Name, op.Name)
	case AddLink:
		if err := column(op.On...); err != nil {
			return err
		}
		if !slices.Contains(actions, op.OnDelete) {
			return fmt.Errorf("unknown action %q", op.OnDelete)
		}
		cols, err := sc.target(op.To, op.ToCols, len(op.On))
		if err != nil {
			return err
		}
		op.ToCols = cols
		for _, f := range t.FKs {
			if slices.Equal(f.Columns, op.On) && f.Table == op.To {
				return errors.New("that link exists already")
			}
		}
		return nil
	case DropLink:
		if t.link(*op) == nil {
			return errors.New("there is no such link")
		}
		return nil
	}
	return fmt.Errorf("unknown change %q", op.Op)
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// rel0 is the table's name without its schema
func (t *Table) rel0() string {
	if t.rel != "" {
		return t.rel
	}
	return t.Name
}

// link finds the foreign key an operation names
func (t *Table) link(op Op) *ForeignKey {
	for i := range t.FKs {
		if slices.Equal(t.FKs[i].Columns, op.On) && (op.To == "" || t.FKs[i].Table == op.To) {
			return &t.FKs[i]
		}
	}
	return nil
}

// target checks the columns a link points to; without any it is the primary key
func (s *Schema) target(table string, cols []string, n int) ([]string, error) {
	t := s.Table(table)
	if t == nil || t.Kind != "table" {
		return nil, fmt.Errorf("there is no table named %q to link to", table)
	}
	if len(cols) == 0 {
		cols = t.PrimaryKey()
	}
	if len(cols) != n {
		return nil, fmt.Errorf("choose which column of %s to link to", table)
	}
	for _, c := range cols {
		if t.Column(c) == nil {
			return nil, fmt.Errorf("%s has no column %q", table, c)
		}
	}
	unique := slices.Equal(cols, t.PrimaryKey())
	for _, x := range t.Indexes {
		unique = unique || x.Unique && !x.Partial && slices.Equal(cols, x.Columns)
	}
	if !unique {
		return nil, fmt.Errorf("%s.%s must be unique before other tables can link to it", table, strings.Join(cols, ", "))
	}
	return cols, nil
}

// countUpTo counts a table's rows, giving up past most
func (d *DB) countUpTo(ctx context.Context, s session, t *Table, most int) (int64, error) {
	v, err := one(ctx, s, fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM %s LIMIT %d) q", d.e.rel(t), most+1))
	if err != nil {
		return 0, err
	}
	n, _ := toInt(v[0])
	return n, nil
}

// dropEffects warns about rows of other tables
func (d *DB) dropEffects(ctx context.Context, s session, sc *Schema, w *work, t *Table, verb string) error {
	for _, in := range sc.incoming(t) {
		if in.from == t {
			continue
		}
		var conds []string
		for _, c := range in.fk.Columns {
			conds = append(conds, d.e.quote(c)+" IS NOT NULL")
		}
		v, err := one(ctx, s, "SELECT count(*) FROM "+d.e.rel(in.from)+" WHERE "+strings.Join(conds, " AND "))
		if err != nil {
			return err
		}
		n, _ := toInt(v[0])
		if n == 0 {
			continue
		}
		switch a := strings.ToUpper(in.fk.OnDelete); {
		case d.Type() != "sqlite" && verb == "Dropping":
			w.warn("%s of %s point to this table, so %s will refuse. Remove that link first.", rowsText(n), in.from.Name, productName(d.Type()))
		case a == "CASCADE":
			w.warn("%s it also deletes %s of %s.", verb, rowsText(n), in.from.Name)
		case a == "SET NULL":
			w.warn("%s it also clears the link in %s of %s.", verb, rowsText(n), in.from.Name)
		default:
			w.warn("%s of %s point to this table, so the database will refuse.", rowsText(n), in.from.Name)
		}
	}
	return nil
}

func (d *DB) emptyTable(ctx context.Context, s session, sc *Schema, w *work, t *Table) error {
	if err := d.dropEffects(ctx, s, sc, w, t, "Emptying"); err != nil {
		return err
	}
	w.add("DELETE FROM " + d.e.rel(t))
	if w.Undo != UndoRows {
		return nil
	}
	if len(w.Warnings) > 0 && len(sc.incoming(t)) > 0 {
		w.noUndo("rows of other tables change with it")
		return nil
	}
	if t.skip() == 0 && len(t.key) == 0 {
		w.noUndo(t.Name + " has no primary key")
		return nil
	}
	rows, err := all(ctx, s, fmt.Sprintf("SELECT %s FROM %s LIMIT %d", d.columns(t, true), d.e.rel(t), maxLogRows+1)+d.lockIn(s))
	if err != nil {
		return err
	}
	if len(rows) > maxLogRows {
		w.noUndo(fmt.Sprintf("it has more than %d rows", maxLogRows))
		return nil
	}
	if len(t.Triggers) > 0 {
		w.warn("%s has triggers. Undo puts its rows back, but not what the triggers changed.", t.Name)
	}
	cells := make([][]Value, len(rows))
	for i, r := range rows {
		cells[i] = r[t.skip():]
	}
	order, ok := t.childrenFirst(cells) // undo starts at the end, with the rows others point to
	if !ok {
		w.noUndo("rows of " + t.Name + " point to each other in a circle, or spell the key they point to in another way")
		return nil
	}
	for _, i := range order {
		w.ops = append(w.ops, rowOp{Table: t.Name, Kind: "delete", Key: t.rowKey(rows[i]), Cols: t.names(), Before: cells[i]})
	}
	n := int64(len(rows))
	w.run = func(ctx context.Context, s session, w *work) error {
		r, err := s.exec(ctx, w.Statements[0].SQL)
		// a table whose rows delete each other counts only some of them
		if err == nil && (r.affected > n || r.affected < n && !t.links(t.Name)) {
			err = fmt.Errorf("%w: %s has more rows now", ErrConflict, t.Name)
		}
		return err
	}
	return nil
}

// ---------- shared SQL ----------

func names(e engine, cols []string) string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = e.quote(c)
	}
	return strings.Join(out, ", ")
}

func defaultSQL(e engine, s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if isRawDefault(s) {
		return " DEFAULT " + s
	}
	lit, err := e.literal(text(s), nil)
	if err != nil {
		lit = quoteText(s)
	}
	return " DEFAULT " + lit
}

func onDelete(a string) string {
	if a == "" || a == "NO ACTION" {
		return ""
	}
	return " ON DELETE " + a
}

func reference(e engine, sc *Schema, to string, cols []string, del string) string {
	rel := e.quote(to)
	if t := sc.Table(to); t != nil {
		rel = e.rel(t)
	}
	return "REFERENCES " + rel + " (" + names(e, cols) + ")" + onDelete(del)
}

// createTable writes a CREATE TABLE. pkDef writes a single numbered primary
// key column in the database's own way, or returns "".
func createTable(e engine, sc *Schema, op Op, rel string, pkDef func(NewColumn) string) string {
	var pk []string
	for _, c := range op.Columns {
		if c.PK {
			pk = append(pk, c.Name)
		}
	}
	var lines, links []string
	inline := false
	for _, c := range op.Columns {
		if c.PK && len(pk) == 1 {
			if def := pkDef(c); def != "" {
				lines, inline = append(lines, def), true
				continue
			}
		}
		l := e.quote(c.Name) + " " + c.Type
		if c.NotNull || c.PK {
			l += " NOT NULL"
		}
		if c.Unique && !c.PK {
			l += " UNIQUE"
		}
		l += defaultSQL(e, c.Default)
		lines = append(lines, l)
		if c.To != "" {
			ref := reference(e, sc, c.To, []string{c.ToColumn}, c.OnDelete)
			if c.To == op.Table {
				ref = "REFERENCES " + rel + " (" + e.quote(c.ToColumn) + ")" + onDelete(c.OnDelete)
			}
			links = append(links, "FOREIGN KEY ("+e.quote(c.Name)+") "+ref)
		}
	}
	if len(pk) > 0 && !inline {
		lines = append(lines, "PRIMARY KEY ("+names(e, pk)+")")
	}
	lines = append(lines, links...)
	return "CREATE TABLE " + rel + " (\n  " + strings.Join(lines, ",\n  ") + "\n)"
}
