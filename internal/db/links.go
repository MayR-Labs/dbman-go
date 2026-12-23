package db

import "strings"

// pointer names the row that some columns of a table hold a value for, or
// returns "" when one of them is NULL
func pointer(table string, cols []string, value func(col string) *Value) string {
	var b strings.Builder
	b.WriteString(table)
	for _, c := range cols {
		v := value(c)
		if v == nil || v.T == Null || v.T == "" {
			return ""
		}
		b.WriteString("\x00" + strings.ToLower(c) + "\x00" + v.V)
	}
	return b.String()
}

// valueIn reads a row's column by name, whatever the case it is written in
func (t *Table) valueIn(row []Value) func(string) *Value {
	return func(col string) *Value {
		for i := range t.Columns {
			if strings.EqualFold(t.Columns[i].Name, col) {
				return &row[i]
			}
		}
		return nil
	}
}

// parent names the row that a row's foreign key points to, as pointer does
func (t *Table) parent(f *ForeignKey, row []Value) string {
	if len(f.To) != len(f.Columns) {
		return ""
	}
	get := t.valueIn(row)
	return pointer(strings.ToLower(f.Table), f.To, func(col string) *Value {
		for i := range f.To {
			if f.To[i] == col {
				return get(f.Columns[i])
			}
		}
		return nil
	})
}

// childrenFirst orders rows of one table so that each comes before the rows it
// points to. ok is false when some point to each other in a circle.
func (t *Table) childrenFirst(rows [][]Value) (order []int, ok bool) {
	ok = true
	order = make([]int, 0, len(rows))
	parents := make([][]int, len(rows))
	for i := range t.FKs {
		f := &t.FKs[i]
		if !strings.EqualFold(f.Table, t.Name) {
			continue
		}
		at := map[string]int{}
		for n, r := range rows {
			if p := pointer(strings.ToLower(t.Name), f.To, t.valueIn(r)); p != "" {
				at[p] = n
			}
		}
		for n, r := range rows {
			if p, found := at[t.parent(f, r)]; found && p != n {
				parents[n] = append(parents[n], p)
			}
		}
	}
	const busy, done = 1, 2
	state := make([]int, len(rows))
	var visit func(n int)
	visit = func(n int) {
		if state[n] != 0 {
			ok = ok && state[n] == done
			return
		}
		state[n] = busy
		for _, p := range parents[n] {
			visit(p)
		}
		state[n] = done
		order = append(order, n)
	}
	for n := len(rows) - 1; n >= 0; n-- { // from the end, to keep the given order
		visit(n)
	}
	for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
		order[i], order[j] = order[j], order[i]
	}
	return order, ok
}

// restorable reports whether undo can put deleted rows back one by one. It
// starts at the last of ops, and each row needs the ones it points to.
func (sc *Schema) restorable(ops []rowOp) bool {
	at := map[string]int{}
	for n, op := range ops {
		t := sc.Table(op.Table)
		if op.Kind != "delete" || t == nil {
			continue
		}
		for _, in := range sc.incoming(t) {
			if p := pointer(strings.ToLower(t.Name), in.fk.To, t.valueIn(op.Before)); p != "" {
				at[p] = n
			}
		}
	}
	for n, op := range ops {
		t := sc.Table(op.Table)
		if op.Kind != "delete" || t == nil {
			continue
		}
		for i := range t.FKs {
			if p, found := at[t.parent(&t.FKs[i], op.Before)]; found && p < n {
				return false
			}
		}
	}
	return true
}
