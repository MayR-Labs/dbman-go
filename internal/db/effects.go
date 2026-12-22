package db

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// rowOp is one row's change as undo needs it: every column before and after
type rowOp struct {
	Table  string   `json:"t"`
	Kind   string   `json:"k"`
	Key    *Key     `json:"key"` // finds the row after the change
	Cols   []string `json:"c"`
	Before []Value  `json:"b,omitempty"`
	After  []Value  `json:"a,omitempty"`

	edit int // the edit that caused it
}

const (
	maxLogRows     = 5000   // rows undo keeps the earlier values of
	maxCascadeRows = 20_000 // rows followed through links before giving up
	maxKept        = 1000   // rows counted that keep a delete from working
)

// effects follows the links of rows about to be deleted. What a database does
// to linked rows by itself is easy to miss, so it is said in the review, and
// undo needs those rows as well.
func (d *DB) effects(ctx context.Context, s session, sc *Schema, w *work) error {
	seen := map[string]bool{}
	deleted, cleared := map[string]int{}, map[string]int{}
	total := 0
	type link struct{ table, id string }
	kept := map[link]bool{} // rows that point here and stay, so the database refuses
	id := func(t *Table, k *Key) string { return t.Name + "\x00" + string(raw(k)) }
	for i := range w.t {
		if w.t[i].Kind == "delete" {
			seen[id(w.t[i].table, w.t[i].Key)] = true
		}
	}
	var follow func(edit int, t *Table, row []Value, depth int) error
	follow = func(edit int, t *Table, row []Value, depth int) error {
		for _, in := range sc.incoming(t) {
			action := strings.ToUpper(in.fk.OnDelete)
			where, _, ok, err := d.linkWhere(in.from, in.fk, t, row)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if action != "CASCADE" && action != "SET NULL" && action != "SET DEFAULT" {
				if len(kept) >= maxKept {
					continue
				}
				rows, err := all(ctx, s, fmt.Sprintf("SELECT %s FROM %s WHERE %s LIMIT %d", d.columns(in.from, true), d.e.rel(in.from), where, maxKept))
				if err != nil {
					return err
				}
				for _, r := range rows {
					if k := in.from.rowKey(r); k != nil {
						kept[link{in.from.Name, id(in.from, k)}] = true
					}
				}
				continue
			}
			rows, err := all(ctx, s, fmt.Sprintf("SELECT %s FROM %s WHERE %s LIMIT %d", d.columns(in.from, true), d.e.rel(in.from), where, maxCascadeRows)+d.lockIn(s))
			if err != nil {
				return err
			}
			for _, r := range rows {
				k := in.from.rowKey(r)
				if k == nil {
					w.noUndo("rows of " + in.from.Name + " change too, and that table has no primary key")
				}
				if k != nil && seen[id(in.from, k)] {
					continue
				}
				if total++; total > maxCascadeRows {
					w.noUndo("too many linked rows change with it")
					return nil
				}
				if action != "CASCADE" {
					cleared[in.from.Name]++
					if action == "SET DEFAULT" {
						w.noUndo("linked rows of " + in.from.Name + " are set to their default")
						continue
					}
					op := rowOp{Table: in.from.Name, Kind: "update", Key: k, Cols: in.from.names(), Before: r[in.from.skip():], edit: edit}
					op.After = append([]Value{}, op.Before...)
					for j, name := range op.Cols {
						for _, c := range in.fk.Columns {
							if name == c {
								op.After[j] = null()
							}
						}
					}
					w.addOp(op)
					continue
				}
				if k != nil {
					seen[id(in.from, k)] = true
				}
				deleted[in.from.Name]++
				if depth < 50 {
					if err := follow(edit, in.from, r, depth+1); err != nil {
						return err
					}
				}
				w.addOp(rowOp{Table: in.from.Name, Kind: "delete", Key: k, Cols: in.from.names(), Before: r[in.from.skip():], edit: edit})
			}
		}
		return nil
	}
	for i := range w.t {
		p := &w.t[i]
		if len(p.table.Triggers) > 0 && w.Undo == UndoRows {
			w.warn("%s has triggers. Undo puts its rows back, but not what the triggers changed.", p.table.Name)
		}
		switch p.Kind {
		case "insert":
			if p.table.rowid == "" && d.Type() != "pgsql" { // PostgreSQL says what key it gave
				for _, k := range p.table.key {
					if v := p.value(k); (v == nil || v.T == Null) && !p.table.Column(k).Auto {
						w.noUndo("the database makes up " + k + " for new rows of " + p.table.Name + ", and doesn't say what it is")
					}
				}
			}
		case "delete":
			if err := follow(i, p.table, p.before, 0); err != nil {
				return err
			}
		case "update":
			for _, in := range sc.incoming(p.table) {
				a := strings.ToUpper(in.fk.OnUpdate)
				if a != "SET NULL" && a != "SET DEFAULT" {
					continue
				}
				for _, set := range p.set {
					for _, to := range in.fk.To {
						if strings.EqualFold(to, set.col.Name) {
							w.noUndo("changing " + set.col.Name + " also clears the links in " + in.from.Name)
						}
					}
				}
			}
		}
	}
	for _, name := range sorted(deleted) {
		w.warn("This also deletes %s of %s that point to what you are deleting.", rowsText(int64(deleted[name])), name)
	}
	still := map[string]int{}
	for l := range kept {
		if !seen[l.id] {
			still[l.table]++
		}
	}
	for _, name := range sorted(still) {
		n, point := rowsText(int64(still[name])), "point"
		if still[name] == 1 {
			point = "points"
		} else if len(kept) >= maxKept {
			n = "Many rows"
		}
		w.warn("%s of %s still %s to what you are deleting, so the database may refuse.", n, name, point)
	}
	for _, name := range sorted(cleared) {
		w.warn("This also clears the link in %s of %s.", rowsText(int64(cleared[name])), name)
	}
	if len(w.t)+len(w.ops) > maxLogRows {
		w.noUndo(fmt.Sprintf("it changes more than %d rows", maxLogRows))
	}
	return nil
}

func (w *work) addOp(op rowOp) {
	if w.Undo == UndoRows {
		w.ops = append(w.ops, op)
	}
}

func sorted(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
