package db

import (
	"context"
	"fmt"
	"regexp"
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

// cause is the link through which a delete reached another row
type cause struct {
	edit   int
	action string
	cols   []string
}

// shares reports whether two links have a column in common, so that clearing
// one of them breaks the other
func (c *cause) shares(f *ForeignKey) bool {
	for _, a := range c.cols {
		for _, b := range f.Columns {
			if strings.EqualFold(a, b) {
				return true
			}
		}
	}
	return false
}

// pointedAt reports whether links of any table point to one of these columns
func (s *Schema) pointedAt(t *Table, cols []string) bool {
	for _, in := range s.incoming(t) {
		if (&cause{cols: cols}).shares(&ForeignKey{Columns: in.fk.To}) {
			return true
		}
	}
	return false
}

// effects follows the links of rows about to be deleted. What a database does
// to linked rows by itself is easy to miss, so it is said in the review, and
// undo needs those rows as well.
func (d *DB) effects(ctx context.Context, s session, sc *Schema, w *work) error {
	gone := map[string]bool{}     // rows that are deleted by now
	chosen := map[string]int{}    // the edit that deletes a row by itself
	state := map[string][]Value{} // rows as they are by now, when a link was cleared
	by := map[string]*cause{}     // what deleted or cleared a row
	deleted, cleared := map[string]int{}, map[string]int{}
	total := 0
	type link struct{ table, id string }
	kept := map[link]bool{} // rows that point here and stay, so the database refuses
	id := func(t *Table, k *Key) string { return t.Name + "\x00" + string(raw(k)) }
	for i := range w.t {
		if w.t[i].Kind == "delete" {
			chosen[id(w.t[i].table, w.t[i].Key)] = i
		}
	}
	var follow func(edit int, t *Table, row []Value, depth int) error
	follow = func(edit int, t *Table, row []Value, depth int) error {
		target := t.valueIn(row[t.skip():])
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
				row, own := r[in.from.skip():], -1
				if k != nil {
					was := by[id(in.from, k)]
					// one statement may reach a row in two ways, and which comes
					// first is up to the database
					torn := was != nil && was.edit == edit && was.shares(&in.fk)
					if gone[id(in.from, k)] {
						if torn && action != "CASCADE" && was.action == "CASCADE" {
							w.noUndo("rows of " + in.from.Name + " are both deleted and unlinked by it")
						}
						continue
					}
					if now := state[id(in.from, k)]; now != nil {
						if in.from.parent(&in.fk, now) == "" { // no longer points here
							if torn {
								w.noUndo("rows of " + in.from.Name + " are linked in two ways to what is deleted")
							}
							continue
						}
						row = now
					}
					by[id(in.from, k)] = &cause{edit, action, in.fk.Columns}
					if n, ok := chosen[id(in.from, k)]; ok {
						own = n
					}
				}
				if total++; total > maxCascadeRows {
					w.noUndo("too many linked rows change with it")
					return nil
				}
				if action != "CASCADE" {
					if own < 0 {
						cleared[in.from.Name]++
					}
					if action == "SET DEFAULT" {
						w.noUndo("linked rows of " + in.from.Name + " are set to their default")
						continue
					}
					if sc.pointedAt(in.from, in.fk.Columns) {
						w.noUndo("the link it clears in " + in.from.Name + " is part of a key that other rows point to")
					}
					op := rowOp{Table: in.from.Name, Kind: "update", Key: k, Cols: in.from.names(), Before: row, edit: edit}
					op.After = append([]Value{}, op.Before...)
					for j, name := range op.Cols {
						for _, c := range in.fk.Columns {
							if name == c {
								op.After[j] = null()
							}
						}
					}
					if k != nil {
						state[id(in.from, k)] = op.After
					}
					w.addOp(op)
					continue
				}
				if in.from.parent(&in.fk, row) != pointer(t.Name, in.fk.To, target, exactly) {
					w.noUndo(spelled(in.from))
				}
				if k != nil {
					gone[id(in.from, k)] = true
				}
				if own >= 0 {
					w.t[own].gone = true
				} else {
					deleted[in.from.Name]++
				}
				if depth < 50 {
					if err := follow(edit, in.from, r, depth+1); err != nil {
						return err
					}
				}
				w.addOp(rowOp{Table: in.from.Name, Kind: "delete", Key: k, Cols: in.from.names(), Before: row, edit: edit})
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
			if replaces(p.table) {
				w.noUndo("a new row of " + p.table.Name + " may take the place of another one (ON CONFLICT REPLACE)")
			}
			if p.table.rowid == "" && d.Type() != "pgsql" { // PostgreSQL says what key it gave
				for _, k := range p.table.key {
					if v := p.value(k); (v == nil || v.T == Null) && !p.table.Column(k).Auto {
						w.noUndo("the database makes up " + k + " for new rows of " + p.table.Name + ", and doesn't say what it is")
					}
				}
			}
		case "delete":
			if p.gone {
				continue
			}
			gone[id(p.table, p.Key)] = true
			if err := follow(i, p.table, p.before, 0); err != nil {
				return err
			}
		case "update":
			if replaces(p.table) {
				w.noUndo("a change to " + p.table.Name + " may remove another row (ON CONFLICT REPLACE)")
			}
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
		if !gone[l.id] {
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
	if w.Undo == UndoRows && len(deleted)+len(chosen) > 0 {
		// the order runEdits will keep them in
		var ops []rowOp
		next := 0
		for i := range w.t {
			for ; next < len(w.ops) && w.ops[next].edit == i; next++ {
				ops = append(ops, w.ops[next])
			}
			if p := &w.t[i]; p.Kind == "delete" && !p.gone {
				row := state[id(p.table, p.Key)]
				if row == nil {
					row = p.before[p.table.skip():]
				}
				ops = append(ops, rowOp{Table: p.table.Name, Kind: "delete", Before: row})
			}
		}
		if why := sc.restorable(ops); why != "" {
			w.noUndo(why)
		}
	}
	if len(w.t)+len(w.ops) > maxLogRows {
		w.noUndo(fmt.Sprintf("it changes more than %d rows", maxLogRows))
	}
	return nil
}

// replaces reports a SQLite table where writing one row can remove another
func replaces(t *Table) bool {
	return t.rel == "" && t.schema == "" && conflictReplace.MatchString(t.SQL)
}

var conflictReplace = regexp.MustCompile(`(?i)\bON\s+CONFLICT\s+REPLACE\b`)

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
