package db

import (
	"context"
	"strings"
)

func (e *sqliteEngine) tables(ctx context.Context, s session, only string) ([]*Table, error) {
	where := ""
	if only != "" {
		where = " AND name = " + quoteText(only)
	}
	rows, err := all(ctx, s, `SELECT name, type, wr, strict FROM pragma_table_list
		WHERE schema = 'main' AND type IN ('table', 'view', 'virtual') AND name NOT LIKE 'sqlite|_%' ESCAPE '|'`+where+`
		ORDER BY type = 'view', name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	var out []*Table
	for _, r := range rows {
		t := &Table{Name: r[0].V, Kind: r[1].V, strict: r[3].V == "1", Columns: []Column{}, FKs: []ForeignKey{}, Indexes: []Index{}, Triggers: []Trigger{}}
		if err := e.table(ctx, s, t, r[2].V == "1"); err != nil {
			if only == "" && t.Kind == "view" {
				// a view over something that no longer exists still belongs in the list
				t.Columns = []Column{}
				out = append(out, t)
				continue
			}
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (e *sqliteEngine) table(ctx context.Context, s session, t *Table, withoutRowid bool) error {
	name := quoteText(t.Name)
	def, err := all(ctx, s, "SELECT type, name, coalesce(sql, '') FROM sqlite_master WHERE tbl_name = "+name+" COLLATE NOCASE ORDER BY name")
	if err != nil {
		return err
	}
	indexSQL := map[string]string{}
	for _, r := range def {
		switch r[0].V {
		case "table", "view":
			if r[1].V == t.Name {
				t.SQL = r[2].V
			}
		case "index":
			indexSQL[r[1].V] = r[2].V
		case "trigger":
			t.Triggers = append(t.Triggers, Trigger{Name: r[1].V, SQL: r[2].V})
		}
	}
	cols, err := all(ctx, s, `SELECT name, type, "notnull", dflt_value, pk, hidden FROM pragma_table_xinfo(`+name+`)`)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for _, r := range cols {
		if r[5].V == "1" { // a virtual table's internal column
			continue
		}
		c := Column{Name: r[0].V, Type: r[1].V, Class: classOf(r[1].V), NotNull: r[2].V == "1", Generated: r[5].V != "0"}
		if r[3].T != Null {
			d := r[3].V
			c.Default = &d
		}
		n, _ := toInt(r[4])
		c.PK = int(n)
		taken[strings.ToLower(c.Name)] = true
		t.Columns = append(t.Columns, c)
	}
	idx, err := all(ctx, s, `SELECT l.name, l."unique", l.origin, l.partial,
		(SELECT json_group_array(coalesce(i.name, '')) FROM pragma_index_info(l.name) i)
		FROM pragma_index_list(`+name+`) l ORDER BY l.seq DESC`)
	if err != nil {
		return err
	}
	pkIndex := false
	for _, r := range idx {
		x := Index{Name: r[0].V, Unique: r[1].V == "1", Primary: r[2].V == "pk", Auto: r[2].V != "c", Partial: r[3].V == "1", SQL: indexSQL[r[0].V]}
		x.Columns = jsonStrings(r[4].V)
		pkIndex = pkIndex || x.Primary
		t.Indexes = append(t.Indexes, x)
	}
	if t.Kind == "table" && !withoutRowid {
		for _, n := range []string{"rowid", "_rowid_", "oid"} {
			if !taken[n] {
				t.rowid = n
				break
			}
		}
		// An INTEGER PRIMARY KEY is the rowid itself, and has no index
		if pk := t.PrimaryKey(); len(pk) == 1 && !pkIndex {
			if c := t.Column(pk[0]); strings.EqualFold(c.Type, "INTEGER") {
				c.Auto = true
			}
		}
	}
	return e.foreignKeys(ctx, s, t)
}

func (e *sqliteEngine) foreignKeys(ctx context.Context, s session, t *Table) error {
	rows, err := all(ctx, s, `SELECT id, "table", "from", "to", on_update, on_delete FROM pragma_foreign_key_list(`+quoteText(t.Name)+`) ORDER BY id, seq`)
	if err != nil {
		return err
	}
	last := ""
	for _, r := range rows {
		if r[0].V != last || len(t.FKs) == 0 {
			t.FKs = append(t.FKs, ForeignKey{Table: r[1].V, OnUpdate: r[4].V, OnDelete: r[5].V, To: []string{}})
			last = r[0].V
		}
		f := &t.FKs[len(t.FKs)-1]
		f.Columns = append(f.Columns, r[2].V)
		if r[3].T != Null { // absent when it means the other table's primary key
			f.To = append(f.To, r[3].V)
		}
	}
	for i := range t.FKs {
		f := &t.FKs[i]
		// use the other table's name as it is written there
		if v, err := one(ctx, s, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = "+quoteText(f.Table)+" COLLATE NOCASE"); err == nil && v != nil {
			f.Table = v[0].V
		}
		if len(f.To) > 0 {
			continue
		}
		pk, err := all(ctx, s, "SELECT name FROM pragma_table_info("+quoteText(f.Table)+") WHERE pk > 0 ORDER BY pk")
		if err != nil {
			return err
		}
		for _, r := range pk {
			f.To = append(f.To, r[0].V)
		}
	}
	return nil
}
