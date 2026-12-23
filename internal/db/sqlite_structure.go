package db

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

func (e *sqliteEngine) structure(w *work, sc *Schema, op Op) error {
	t := sc.Table(op.Table)
	q := e.quote
	alter := "ALTER TABLE " + q(op.Table) + " "
	switch op.Op {
	case CreateTable:
		w.add(createTable(e, sc, op, q(op.Table), func(c NewColumn) string {
			if strings.EqualFold(c.Type, "INTEGER") {
				return q(c.Name) + " INTEGER PRIMARY KEY" // numbered by SQLite
			}
			return ""
		}))
		w.reverse("DROP TABLE " + q(op.Table))
	case RenameTable:
		if t.Kind != "table" {
			return errors.New("SQLite can only rename tables: create the view again under its new name")
		}
		w.add(alter + "RENAME TO " + q(op.Name))
		w.reverse("ALTER TABLE " + q(op.Name) + " RENAME TO " + q(op.Table))
	case DropTable:
		if t.Kind == "view" {
			w.add("DROP VIEW " + q(op.Table))
		} else {
			w.add("DROP TABLE " + q(op.Table))
		}
		w.reverse(t.SQL)
		for _, x := range t.Indexes {
			w.reverse(x.SQL)
		}
		for _, x := range t.Triggers {
			w.reverse(x.SQL)
		}
	case AddColumn:
		c := op.Columns[0]
		if c.PK {
			return errors.New("SQLite can't add a primary key to a table that exists")
		}
		if c.Unique {
			return errors.New("SQLite can't add a unique column: add the column, then a unique index on it")
		}
		if c.NotNull && (c.Default == "" || strings.EqualFold(c.Default, "NULL")) {
			return errors.New("a required column needs a default, for the rows already there")
		}
		s := alter + "ADD COLUMN " + q(c.Name) + " " + c.Type
		if c.NotNull {
			s += " NOT NULL"
		}
		s += defaultSQL(e, c.Default)
		if c.To != "" {
			s += " " + reference(e, sc, c.To, []string{c.ToColumn}, c.OnDelete)
		}
		w.add(s)
		w.reverse(alter + "DROP COLUMN " + q(c.Name))
	case RenameColumn:
		w.add(alter + "RENAME COLUMN " + q(op.Column) + " TO " + q(op.Name))
		w.reverse(alter + "RENAME COLUMN " + q(op.Name) + " TO " + q(op.Column))
	case DropColumn:
		c := t.Column(op.Column)
		switch {
		case c.PK > 0:
			return fmt.Errorf("%s is the primary key, so SQLite can't drop it", c.Name)
		case c.Unique && slices.ContainsFunc(t.Indexes, func(x Index) bool { return x.Auto && slices.Equal(x.Columns, []string{c.Name}) }):
			return fmt.Errorf("%s is declared UNIQUE, so SQLite can't drop it", c.Name)
		case slices.ContainsFunc(t.FKs, func(f ForeignKey) bool { return slices.Contains(f.Columns, c.Name) }):
			return fmt.Errorf("%s links to another table: remove the link first", c.Name)
		}
		for _, x := range t.Indexes {
			if slices.Contains(x.Columns, c.Name) && !x.Auto {
				w.add("DROP INDEX " + q(x.Name))
			}
		}
		w.add(alter + "DROP COLUMN " + q(c.Name))
		if !c.NotNull || c.Default != nil {
			def := alter + "ADD COLUMN " + q(c.Name) + " " + c.Type
			if c.NotNull {
				def += " NOT NULL"
			}
			if c.Default != nil {
				def += " DEFAULT " + *c.Default
			}
			w.reverse(def)
			for _, x := range t.Indexes {
				if slices.Contains(x.Columns, c.Name) {
					w.reverse(x.SQL)
				}
			}
		}
	case CreateIndex:
		s := "CREATE INDEX "
		if op.Unique {
			s = "CREATE UNIQUE INDEX "
		}
		w.add(s + q(op.Name) + " ON " + q(op.Table) + " (" + names(e, op.On) + ")")
		w.reverse("DROP INDEX " + q(op.Name))
	case DropIndex:
		w.add("DROP INDEX " + q(op.Name))
		for _, x := range t.Indexes {
			if x.Name == op.Name {
				w.reverse(x.SQL)
			}
		}
	case AddLink:
		line := "FOREIGN KEY (" + names(e, op.On) + ") " + reference(e, sc, op.To, op.ToCols, op.OnDelete)
		def, err := addTableLine(t.SQL, line)
		if err != nil {
			return err
		}
		w.fkCheck = t.Name
		return e.rebuild(w, sc, t, def)
	case DropLink:
		def, err := removeLink(t.SQL, op.On)
		if err != nil {
			return err
		}
		return e.rebuild(w, sc, t, def)
	default:
		return fmt.Errorf("unknown change %q", op.Op)
	}
	return nil
}

// rebuild gives a table a new definition the way SQLite's documentation says
// to: make the new table, copy the rows, and put it in the old one's place.
// It runs with foreign_keys off, and links are checked before it is saved.
func (e *sqliteEngine) rebuild(w *work, sc *Schema, t *Table, def string) error {
	if t.SQL == "" {
		return errors.New("this table's definition can't be read")
	}
	// While the table is away, SQLite would refuse to rename the new one because
	// of a view or trigger that reads it. The older way of renaming doesn't look.
	readElsewhere := slices.ContainsFunc(sc.Tables, func(o *Table) bool { return o.Kind == "view" || o != t && len(o.Triggers) > 0 })
	numbered := slices.ContainsFunc(tokens(t.SQL), func(t token) bool { return t.kind == 'w' && strings.EqualFold(t.text, "AUTOINCREMENT") })
	steps := func(from, to string) ([]string, error) {
		tmp := "dbman_new_" + t.Name
		made, err := renameInCreate(to, e.quote(tmp))
		if err != nil {
			return nil, err
		}
		var cols []string
		if t.rowid != "" && t.rowidAlias() == "" {
			cols = append(cols, t.rowid)
		}
		for _, c := range t.Columns {
			if !c.Generated {
				cols = append(cols, e.quote(c.Name))
			}
		}
		list := strings.Join(cols, ", ")
		out := []string{
			made,
			"INSERT INTO " + e.quote(tmp) + " (" + list + ") SELECT " + list + " FROM " + e.quote(t.Name),
		}
		if numbered { // go on counting where it was, so no number is used twice
			out = append(out,
				"DELETE FROM sqlite_sequence WHERE name = "+quoteText(tmp),
				"INSERT INTO sqlite_sequence (name, seq) SELECT "+quoteText(tmp)+", seq FROM sqlite_sequence WHERE name = "+quoteText(t.Name))
		}
		if readElsewhere {
			out = append(out, "PRAGMA legacy_alter_table = 1")
		}
		out = append(out,
			"DROP TABLE "+e.quote(t.Name),
			"ALTER TABLE "+e.quote(tmp)+" RENAME TO "+e.quote(t.Name))
		if readElsewhere {
			out = append(out, "PRAGMA legacy_alter_table = 0")
		}
		for _, x := range t.Indexes {
			if x.SQL != "" {
				out = append(out, x.SQL)
			}
		}
		for _, x := range t.Triggers {
			out = append(out, x.SQL)
		}
		return out, nil
	}
	up, err := steps(t.SQL, def)
	if err != nil {
		return err
	}
	for _, s := range up {
		w.add(s)
	}
	down, err := steps(def, t.SQL)
	if err != nil {
		return err
	}
	w.reverse(down...)
	w.warn("SQLite changes links by making the table again: its rows are copied to a new table that takes its place.")
	return nil
}

var errDefinition = errors.New("this table's definition is written in a way dbman can't change safely: use the SQL editor")

// parts of a CREATE TABLE: what is before the list of columns, each line of
// the list, and what is after it
func createParts(sql string) (before string, lines []string, after string, err error) {
	z := &scanner{s: sql, kind: "sqlite"}
	depth, start := 0, -1
	for {
		t, ok := z.next()
		if !ok {
			return "", nil, "", errDefinition
		}
		if start < 0 && t.kind == 'w' && strings.EqualFold(t.text, "AS") {
			return "", nil, "", errDefinition
		}
		if t.kind != 'p' {
			continue
		}
		switch t.text {
		case "(":
			if depth++; depth == 1 {
				before, start = sql[:t.start], t.end
			}
		case ")":
			if depth--; depth == 0 {
				return before, append(lines, sql[start:t.start]), sql[t.end:], nil
			}
		case ",":
			if depth == 1 {
				lines, start = append(lines, sql[start:t.start]), t.end
			}
		}
	}
}

func addTableLine(sql, line string) (string, error) {
	before, lines, after, err := createParts(sql)
	if err != nil {
		return "", err
	}
	last := strings.TrimRight(lines[len(lines)-1], " \t\r\n")
	if strings.Contains(lines[len(lines)-1], "--") {
		last += "\n" // don't write into a comment
	}
	lines[len(lines)-1] = last
	return before + "(" + strings.Join(lines, ",") + ",\n  " + line + "\n)" + after, nil
}

// renameInCreate replaces the table's name in its CREATE TABLE
func renameInCreate(sql, quoted string) (string, error) {
	z := &scanner{s: sql, kind: "sqlite"}
	seen := false
	for {
		t, ok := z.next()
		if !ok || t.text == "(" {
			return "", errDefinition
		}
		if !seen {
			seen = strings.EqualFold(t.text, "TABLE")
			continue
		}
		if t.kind == 'w' && (strings.EqualFold(t.text, "IF") || strings.EqualFold(t.text, "NOT") || strings.EqualFold(t.text, "EXISTS")) {
			continue
		}
		return sql[:t.start] + quoted + sql[t.end:], nil
	}
}

func tokens(s string) []token {
	z := &scanner{s: s, kind: "sqlite"}
	var out []token
	for {
		t, ok := z.next()
		if !ok {
			return out
		}
		out = append(out, t)
	}
}

func unquoteName(s string) string {
	if len(s) > 1 {
		switch s[0] {
		case '"', '`', '\'':
			q := s[:1]
			return strings.ReplaceAll(s[1:len(s)-1], q+q, q)
		case '[':
			return s[1 : len(s)-1]
		}
	}
	return s
}

// removeLink takes the foreign key on these columns out of a CREATE TABLE,
// whether it is written on the column or on a line of its own
func removeLink(sql string, on []string) (string, error) {
	before, lines, after, err := createParts(sql)
	if err != nil {
		return "", err
	}
	is := func(t token, word string) bool { return t.kind == 'w' && strings.EqualFold(t.text, word) }
	for i, line := range lines {
		ts := tokens(line)
		at := slices.IndexFunc(ts, func(t token) bool { return is(t, "FOREIGN") })
		if len(ts) > 0 && at >= 0 && (at == 0 || at == 2 && is(ts[0], "CONSTRAINT")) {
			var cols []string
			for _, t := range ts[at+2:] {
				if t.text == ")" {
					break
				}
				if t.kind != 'p' {
					cols = append(cols, unquoteName(t.text))
				}
			}
			if slices.EqualFunc(cols, on, strings.EqualFold) {
				lines = slices.Delete(lines, i, i+1)
				return before + "(" + strings.Join(lines, ",") + ")" + after, nil
			}
			continue
		}
		if len(on) != 1 || len(ts) == 0 || !strings.EqualFold(unquoteName(ts[0].text), on[0]) {
			continue
		}
		from := slices.IndexFunc(ts, func(t token) bool { return is(t, "REFERENCES") })
		if from < 0 {
			continue
		}
		end := from + 2 // REFERENCES and the table
		if end < len(ts) && ts[end].text == "(" {
			for end < len(ts) && ts[end].text != ")" {
				end++
			}
			end++
		}
		for end < len(ts) {
			switch {
			case is(ts[end], "ON") && end+2 < len(ts):
				if is(ts[end+2], "SET") || is(ts[end+2], "NO") {
					end += 4
				} else {
					end += 3
				}
				continue
			case is(ts[end], "MATCH"):
				end += 2
				continue
			case is(ts[end], "NOT") && end+1 < len(ts) && is(ts[end+1], "DEFERRABLE"):
				end += 2
				continue
			case is(ts[end], "DEFERRABLE"):
				end++
				continue
			case is(ts[end], "INITIALLY"):
				end += 2
				continue
			}
			break
		}
		if from >= 2 && is(ts[from-2], "CONSTRAINT") {
			from -= 2
		}
		rest := ""
		if end < len(ts) {
			rest = " " + line[ts[end].start:]
		} else {
			rest = line[ts[len(ts)-1].end:]
		}
		lines[i] = strings.TrimRight(line[:ts[from].start], " \t") + rest
		return before + "(" + strings.Join(lines, ",") + ")" + after, nil
	}
	return "", errDefinition
}
