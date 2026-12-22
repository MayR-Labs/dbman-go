package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var errBadConn = driver.ErrBadConn

// These don't take part in transactions, so a failed save couldn't be taken
// back
var myNoRollback = []string{"MYISAM", "ARIA", "MEMORY", "CSV", "ARCHIVE", "MRG_MYISAM", "BLACKHOLE", "FEDERATED"}

func (e *myEngine) tables(ctx context.Context, s session, only string) ([]*Table, error) {
	where := func(column string) string {
		w := " WHERE " + column + "_SCHEMA = DATABASE()"
		if only != "" {
			lit, _ := e.literal(text(only), nil)
			if column == "EVENT_OBJECT" {
				return w + " AND EVENT_OBJECT_TABLE = " + lit
			}
			return w + " AND TABLE_NAME = " + lit
		}
		return w
	}
	rows, err := all(ctx, s, "SELECT TABLE_NAME, TABLE_TYPE, coalesce(ENGINE, ''), TABLE_ROWS FROM information_schema.TABLES"+where("TABLE")+" ORDER BY TABLE_TYPE LIKE '%VIEW', TABLE_NAME")
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var out []*Table
	at := map[string]*Table{}
	for _, r := range rows {
		if only != "" && r[0].V != only {
			continue // the server may ignore case
		}
		t := &Table{Name: r[0].V, Kind: "table", rel: r[0].V, Columns: []Column{}, FKs: []ForeignKey{}, Indexes: []Index{}, Triggers: []Trigger{}}
		switch typ := strings.ToUpper(r[1].V); {
		case strings.Contains(typ, "VIEW"):
			t.Kind = "view"
		case typ == "SEQUENCE":
			t.Kind = "sequence"
		}
		if slices.Contains(myNoRollback, strings.ToUpper(r[2].V)) && t.Kind == "table" {
			t.locked = r[2].V + " tables have no transactions, so a change to one couldn't be taken back. Convert it to InnoDB to edit it here"
		}
		if n, ok := toInt(r[3]); ok && t.Kind == "table" {
			t.Rows, t.Approx = &n, true
		}
		out, at[t.Name] = append(out, t), t
	}

	rows, err = all(ctx, s, "SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, EXTRA, COLUMN_COMMENT, coalesce(GENERATION_EXPRESSION, '') FROM information_schema.COLUMNS"+where("TABLE")+" ORDER BY TABLE_NAME, ORDINAL_POSITION")
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		t := at[r[0].V]
		if t == nil {
			continue
		}
		extra := strings.ToUpper(r[5].V)
		c := Column{Name: r[1].V, Type: r[2].V, Class: myClass(r[2].V), NotNull: r[3].V == "NO", Comment: r[6].V,
			Auto: strings.Contains(extra, "AUTO_INCREMENT"), Generated: r[7].V != ""}
		if c.Class == ClassEnum {
			c.Enum = enumValues(c.Type)
		}
		if r[4].T != Null && !(e.maria && r[4].V == "NULL") {
			d := r[4].V
			if !e.maria && !strings.Contains(extra, "DEFAULT_GENERATED") && !strings.HasPrefix(strings.ToUpper(d), "CURRENT_TIMESTAMP") &&
				!(c.Class == ClassInt || c.Class == ClassNum || c.Class == ClassBool) { // MySQL leaves the quotes out
				d, _ = e.literal(text(d), nil)
			}
			c.Default = &d
		}
		t.Columns = append(t.Columns, c)
	}

	rows, err = all(ctx, s, "SELECT TABLE_NAME, INDEX_NAME, NON_UNIQUE, COLUMN_NAME, SUB_PART, INDEX_TYPE FROM information_schema.STATISTICS"+where("TABLE")+" ORDER BY TABLE_NAME, INDEX_NAME <> 'PRIMARY', INDEX_NAME, SEQ_IN_INDEX")
	if err != nil {
		return nil, err
	}
	var parts []string // of the index being read
	expression := false
	for _, r := range rows {
		t := at[r[0].V]
		if t == nil {
			continue
		}
		if n := len(t.Indexes); n == 0 || t.Indexes[n-1].Name != r[1].V {
			t.Indexes = append(t.Indexes, Index{Name: r[1].V, Unique: r[2].V == "0", Primary: r[1].V == "PRIMARY", Auto: r[1].V == "PRIMARY", Columns: []string{}})
			parts, expression = nil, false
		}
		x := &t.Indexes[len(t.Indexes)-1]
		x.Columns = append(x.Columns, r[3].V)
		part := e.quote(r[3].V)
		if r[4].T != Null {
			part += "(" + r[4].V + ")"
			x.Partial = x.Unique // unique by its first characters only
		}
		if x.Primary {
			if c := t.Column(r[3].V); c != nil {
				c.PK = len(x.Columns)
			}
			continue
		}
		parts = append(parts, part)
		if expression = expression || r[3].T == Null; expression { // MySQL doesn't say which here
			x.SQL = ""
			continue
		}
		key := "INDEX "
		switch {
		case x.Unique:
			key = "UNIQUE INDEX "
		case r[5].V == "FULLTEXT" || r[5].V == "SPATIAL":
			key = r[5].V + " INDEX "
		}
		x.SQL = "CREATE " + key + e.quote(x.Name) + " ON " + e.quote(t.Name) + " (" + strings.Join(parts, ", ") + ")"
	}

	rows, err = all(ctx, s, `SELECT k.TABLE_NAME, k.CONSTRAINT_NAME, k.COLUMN_NAME, k.REFERENCED_TABLE_NAME, k.REFERENCED_COLUMN_NAME, r.UPDATE_RULE, r.DELETE_RULE,
		CASE WHEN k.REFERENCED_TABLE_SCHEMA = k.TABLE_SCHEMA THEN '' ELSE k.REFERENCED_TABLE_SCHEMA END
		FROM information_schema.KEY_COLUMN_USAGE k JOIN information_schema.REFERENTIAL_CONSTRAINTS r
		ON r.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND r.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND r.TABLE_NAME = k.TABLE_NAME`+
		strings.Replace(strings.Replace(where("TABLE"), "TABLE_SCHEMA", "k.TABLE_SCHEMA", 1), " TABLE_NAME", " k.TABLE_NAME", 1)+
		` AND k.REFERENCED_TABLE_NAME IS NOT NULL ORDER BY k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION`)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		t := at[r[0].V]
		if t == nil {
			continue
		}
		to := r[3].V
		if r[7].V != "" {
			to = r[7].V + "." + to
		}
		if n := len(t.FKs); n == 0 || t.FKs[n-1].Name != r[1].V {
			t.FKs = append(t.FKs, ForeignKey{Name: r[1].V, Table: to, OnUpdate: r[5].V, OnDelete: r[6].V})
		}
		f := &t.FKs[len(t.FKs)-1]
		f.Columns, f.To = append(f.Columns, r[2].V), append(f.To, r[4].V)
	}

	rows, err = all(ctx, s, "SELECT EVENT_OBJECT_TABLE, TRIGGER_NAME, ACTION_TIMING, EVENT_MANIPULATION, ACTION_STATEMENT FROM information_schema.TRIGGERS"+where("EVENT_OBJECT")+" ORDER BY TRIGGER_NAME")
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if t := at[r[0].V]; t != nil {
			t.Triggers = append(t.Triggers, Trigger{Name: r[1].V, SQL: "CREATE TRIGGER " + e.quote(r[1].V) + " " + r[2].V + " " + r[3].V + " ON " + e.quote(t.Name) + " FOR EACH ROW " + r[4].V})
		}
	}
	if only != "" && len(out) == 1 && out[0].Kind != "sequence" { // one statement a table: too slow for a whole schema
		word := "TABLE "
		if out[0].Kind == "view" {
			word = "VIEW "
		}
		v, err := one(ctx, s, "SHOW CREATE "+word+e.quote(only))
		if err == nil && len(v) > 1 {
			out[0].SQL = v[1].V
		}
	}
	return out, nil
}

// enumValues reads the values out of enum('a','b”c')
func enumValues(typ string) []string {
	out := []string{}
	z := &scanner{s: typ, kind: "mysql"}
	for {
		t, ok := z.next()
		if !ok {
			return out
		}
		if t.kind == 's' {
			out = append(out, strings.ReplaceAll(t.text[1:len(t.text)-1], "''", "'"))
		}
	}
}

func (e *myEngine) place(_ *Schema, name string) *Table { return &Table{Name: name, rel: name} }

func (e *myEngine) recount(*Table, *Column) string { return "" } // it counts by itself

func (e *myEngine) structure(w *work, sc *Schema, op Op) error {
	q := e.quote
	t := sc.Table(op.Table)
	alter := "ALTER TABLE " + q(op.Table) + " "
	for i := range op.Columns { // a link's columns must have exactly the same type
		c := &op.Columns[i]
		if p := sc.Table(c.To); c.To != "" && p != nil {
			if to := p.Column(c.ToColumn); to != nil && to.Class == ClassInt && myClass(strings.ToLower(c.Type)) == ClassInt {
				c.Type = to.Type
			}
		}
	}
	switch op.Op {
	case CreateTable:
		w.add(createTable(e, sc, op, q(op.Table), func(c NewColumn) string {
			if myClass(strings.ToLower(c.Type)) == ClassInt && c.Default == "" && c.To == "" {
				return q(c.Name) + " " + c.Type + " NOT NULL AUTO_INCREMENT PRIMARY KEY"
			}
			return ""
		}))
		w.reverse("DROP TABLE " + q(op.Table))
	case RenameTable:
		w.add("RENAME TABLE " + q(op.Table) + " TO " + q(op.Name))
		w.reverse("RENAME TABLE " + q(op.Name) + " TO " + q(op.Table))
	case DropTable:
		if t.Kind == "view" {
			w.add("DROP VIEW " + q(op.Table))
		} else {
			w.add("DROP TABLE " + q(op.Table))
		}
		w.reverse(t.SQL)
	case AddColumn:
		c := op.Columns[0]
		if c.PK {
			return errors.New("dbman can't change the primary key of a table that exists")
		}
		s := alter + "ADD COLUMN " + q(c.Name) + " " + c.Type
		if c.NotNull {
			s += " NOT NULL"
		}
		s += defaultSQL(e, c.Default)
		if c.Unique {
			s += " UNIQUE"
		}
		down := alter + "DROP COLUMN " + q(c.Name)
		if c.To != "" {
			name := myName(op.Table, c.Name, "foreign")
			s += ", ADD CONSTRAINT " + q(name) + " FOREIGN KEY (" + q(c.Name) + ") " + reference(e, sc, c.To, []string{c.ToColumn}, c.OnDelete)
			down = alter + "DROP FOREIGN KEY " + q(name) + ", DROP COLUMN " + q(c.Name)
		}
		w.add(s)
		w.reverse(down)
	case RenameColumn:
		w.add(alter + "RENAME COLUMN " + q(op.Column) + " TO " + q(op.Name))
		w.reverse(alter + "RENAME COLUMN " + q(op.Name) + " TO " + q(op.Column))
	case DropColumn:
		c := t.Column(op.Column)
		for _, f := range t.FKs {
			if slices.Contains(f.Columns, c.Name) {
				return fmt.Errorf("%s links to another table: remove the link first", c.Name)
			}
		}
		w.dropsWith(t, c.Name)
		w.add(alter + "DROP COLUMN " + q(c.Name))
		if !c.Generated && c.PK == 0 && (!c.NotNull || c.Default != nil) {
			def := alter + "ADD COLUMN " + q(c.Name) + " " + c.Type
			if c.NotNull {
				def += " NOT NULL"
			}
			if c.Default != nil {
				def += " DEFAULT " + *c.Default
			}
			w.reverse(def)
		}
	case CreateIndex:
		s := "CREATE INDEX "
		if op.Unique {
			s = "CREATE UNIQUE INDEX "
		}
		cols := make([]string, len(op.On))
		for i, n := range op.On {
			cols[i] = q(n)
			if typ := strings.ToLower(t.Column(n).Type); !op.Unique && (strings.HasSuffix(typ, "text") || strings.HasSuffix(typ, "blob")) {
				cols[i] += "(191)" // MySQL needs to know how much of a long text to index
			}
		}
		w.add(s + q(op.Name) + " ON " + q(op.Table) + " (" + strings.Join(cols, ", ") + ")")
		w.reverse("DROP INDEX " + q(op.Name) + " ON " + q(op.Table))
	case DropIndex:
		w.add("DROP INDEX " + q(op.Name) + " ON " + q(op.Table))
		for _, x := range t.Indexes {
			if x.Name == op.Name {
				w.reverse(x.SQL)
			}
		}
	case AddLink:
		name := myName(append(append([]string{op.Table}, op.On...), "foreign")...)
		w.add(alter + "ADD CONSTRAINT " + q(name) + " FOREIGN KEY (" + names(e, op.On) + ") " + reference(e, sc, op.To, op.ToCols, op.OnDelete))
		w.reverse(alter + "DROP FOREIGN KEY " + q(name))
	case DropLink:
		f := t.link(op)
		w.add(alter + "DROP FOREIGN KEY " + q(f.Name))
		w.reverse(alter + "ADD CONSTRAINT " + q(f.Name) + " FOREIGN KEY (" + names(e, f.Columns) + ") " + reference(e, sc, f.Table, f.To, f.OnDelete))
	default:
		return fmt.Errorf("unknown change %q", op.Op)
	}
	return nil
}

func myName(parts ...string) string {
	r := []rune(strings.Join(parts, "_"))
	return string(r[:min(len(r), 64)])
}
