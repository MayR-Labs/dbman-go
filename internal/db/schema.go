package db

import (
	"slices"
	"strings"
)

// Column of a table or view
type Column struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Class     string   `json:"class"`
	NotNull   bool     `json:"notNull"`
	Default   *string  `json:"default"` // as SQL
	PK        int      `json:"pk"`      // position in the primary key, from 1
	Unique    bool     `json:"unique,omitempty"`
	Auto      bool     `json:"auto,omitempty"`      // the database numbers it
	Generated bool     `json:"generated,omitempty"` // computed, so it can't be written
	Enum      []string `json:"enum,omitempty"`
	Comment   string   `json:"comment,omitempty"`

	raw string // the type's own name, for the engine
}

// ForeignKey links columns to another table
type ForeignKey struct {
	Name     string   `json:"name,omitempty"`
	Columns  []string `json:"columns"`
	Table    string   `json:"table"`
	To       []string `json:"to"`
	OnUpdate string   `json:"onUpdate"`
	OnDelete string   `json:"onDelete"`
}

// Index on a table
type Index struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique"`
	Primary bool     `json:"primary,omitempty"`
	Partial bool     `json:"partial,omitempty"`
	Auto    bool     `json:"auto,omitempty"` // made by a constraint, so it can't be dropped alone
	SQL     string   `json:"sql,omitempty"`
}

// Trigger on a table
type Trigger struct {
	Name string `json:"name"`
	SQL  string `json:"sql"`
}

// Table is a table or view with everything known about it
type Table struct {
	Name     string       `json:"name"` // with its schema when that isn't the default one
	Kind     string       `json:"kind"` // table, view or virtual
	Rows     *int64       `json:"rows"` // nil when counting would take too long
	Approx   bool         `json:"approx,omitempty"`
	Columns  []Column     `json:"columns"`
	FKs      []ForeignKey `json:"foreignKeys"`
	Indexes  []Index      `json:"indexes"`
	Triggers []Trigger    `json:"triggers"`
	SQL      string       `json:"sql"`
	Editable bool         `json:"editable"`
	Why      string       `json:"why,omitempty"` // why it isn't editable

	rowid  string // SQLite: the name that reads the rowid
	schema string // PostgreSQL: the schema it is in
	rel    string // its name within the schema
	raw    string // PostgreSQL: the kind of relation
	locked string // why its rows can't be edited, whatever its key
	strict bool   // SQLite: a STRICT table
	oid    uint32
	key    []string // columns that tell its rows apart
}

// Schema of a database
type Schema struct {
	Type    string   `json:"type"`
	Version string   `json:"version"`
	Size    int64    `json:"size,omitempty"`
	Tables  []*Table `json:"tables"`
	Types   []string `json:"types"` // offered when adding columns
}

// Column returns a column by name
func (t *Table) Column(name string) *Column {
	for i := range t.Columns {
		if t.Columns[i].Name == name {
			return &t.Columns[i]
		}
	}
	return nil
}

// Table returns a table by name
func (s *Schema) Table(name string) *Table {
	for _, t := range s.Tables {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// PrimaryKey lists the primary key's columns in order
func (t *Table) PrimaryKey() []string {
	var cols []*Column
	for i := range t.Columns {
		if t.Columns[i].PK > 0 {
			cols = append(cols, &t.Columns[i])
		}
	}
	slices.SortFunc(cols, func(a, b *Column) int { return a.PK - b.PK })
	var out []string
	for _, c := range cols {
		out = append(out, c.Name)
	}
	return out
}

// finish fills in what follows from the columns and indexes: single-column
// uniqueness, and which columns tell the rows apart
func (t *Table) finish() {
	t.key = t.PrimaryKey()
	for _, x := range t.Indexes {
		if !x.Unique || x.Partial || slices.Contains(x.Columns, "") {
			continue
		}
		if len(x.Columns) == 1 && !x.Primary {
			if c := t.Column(x.Columns[0]); c != nil {
				c.Unique = true
			}
		}
		if len(t.key) == 0 && !slices.ContainsFunc(x.Columns, func(n string) bool { c := t.Column(n); return c == nil || !c.NotNull }) {
			t.key = x.Columns
		}
	}
	switch {
	case t.Kind == "view":
		t.Why = "This is a view: change the tables it reads from"
	case t.Kind != "table":
		t.Why = "dbman doesn't edit " + t.Kind + " tables"
	case t.locked != "":
		t.Why = t.locked
	case t.rowid == "" && len(t.key) == 0:
		t.Why = "This table has no primary key, so its rows can't be told apart"
	default:
		t.Editable = true
	}
}

// links reports whether t has a foreign key to other
func (t *Table) links(other string) bool {
	return slices.ContainsFunc(t.FKs, func(f ForeignKey) bool { return f.Table == other })
}

// parentsFirst orders tables so that each comes after the ones it links to.
// Tables that link to each other keep their given order.
func (s *Schema) parentsFirst() map[string]int {
	order := map[string]int{}
	busy := map[string]bool{}
	var visit func(t *Table)
	visit = func(t *Table) {
		if _, done := order[t.Name]; done || busy[t.Name] {
			return
		}
		busy[t.Name] = true
		for _, f := range t.FKs {
			if p := s.Table(f.Table); p != nil && p != t {
				visit(p)
			}
		}
		order[t.Name] = len(order)
	}
	for _, t := range s.Tables {
		visit(t)
	}
	return order
}

// ParentsFirst lists the tables (not views) so that each comes after the ones
// it links to
func (s *Schema) ParentsFirst() []*Table {
	order := s.parentsFirst()
	var out []*Table
	for _, t := range s.Tables {
		if t.Kind == "table" {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b *Table) int { return order[a.Name] - order[b.Name] })
	return out
}

// classOf groups a type name. It covers the names SQLite projects use as well
// as PostgreSQL's and MySQL's own.
func classOf(decl string) string {
	t := strings.ToUpper(strings.TrimSpace(decl))
	base, _, _ := strings.Cut(t, "(")
	base = strings.TrimSpace(base)
	switch {
	case t == "":
		return ClassAny
	case strings.HasSuffix(t, "[]"), strings.HasPrefix(base, "INTERVAL"):
		return ClassOther
	case strings.HasPrefix(base, "BOOL"), t == "TINYINT(1)":
		return ClassBool
	case strings.HasPrefix(base, "TIMESTAMP"), base == "DATETIME":
		return ClassDatetime
	case base == "DATE":
		return ClassDate
	case strings.HasPrefix(base, "TIME"):
		return ClassTime
	case strings.HasPrefix(base, "JSON"):
		return ClassJSON
	case base == "POINT", base == "GEOMETRY", strings.HasSuffix(base, "RANGE"):
		return ClassOther
	case strings.Contains(base, "INT"), strings.Contains(base, "SERIAL"), base == "YEAR", base == "BIT":
		return ClassInt
	case strings.Contains(base, "CHAR"), strings.Contains(base, "CLOB"), strings.Contains(base, "TEXT"), base == "UUID":
		return ClassText
	case strings.Contains(base, "BLOB"), strings.Contains(base, "BINARY"), base == "BYTEA":
		return ClassBlob
	case strings.Contains(base, "REAL"), strings.Contains(base, "FLOA"), strings.Contains(base, "DOUB"), strings.Contains(base, "DEC"), strings.Contains(base, "NUM"), base == "MONEY":
		if base == "MONEY" {
			return ClassOther
		}
		return ClassNum
	}
	return ClassOther
}
