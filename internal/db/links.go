package db

import (
	"math/big"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// pointer names the row that some columns of a table hold a value for, or
// returns "" when one of them is NULL. as says how a value is written.
func pointer(table string, cols []string, value func(col string) *Value, as func(*Value) string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(table))
	for _, c := range cols {
		v := value(c)
		if v == nil || v.T == Null || v.T == "" {
			return ""
		}
		b.WriteString("\x00" + strings.ToLower(c) + "\x00" + as(v))
	}
	return b.String()
}

// exactly writes a value so that equal ones are the same: 5 and 5.0 are
func exactly(v *Value) string {
	if v.T == Int || v.T == Num || v.T == Real {
		return plainNumber(v.V)
	}
	return v.V
}

// loosely also makes text the same that some databases take for equal, such as
// abc and ABC, or cafe and café. It goes further than any one of them does.
func loosely(v *Value) string {
	s := plainNumber(strings.TrimSpace(v.V))
	return strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFKD.String(s)))
}

func plainNumber(s string) string {
	if !number.MatchString(s) {
		return s
	}
	r := new(big.Rat)
	if strings.ContainsAny(s, "eE") {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || r.SetFloat64(f) == nil {
			return s
		}
	} else if _, ok := r.SetString(s); !ok {
		return s
	}
	return r.RatString()
}

// rowsAt finds rows by what points to them. exact is false when only a value
// written differently matches, and whether that counts is up to the database.
type rowsAt struct{ same, like map[string]int }

func (at *rowsAt) add(table string, cols []string, value func(string) *Value, n int) {
	if at.same == nil {
		at.same, at.like = map[string]int{}, map[string]int{}
	}
	if p := pointer(table, cols, value, exactly); p != "" {
		at.same[p] = n
		at.like[pointer(table, cols, value, loosely)] = n
	}
}

func (at *rowsAt) find(from *Table, f *ForeignKey, row []Value) (n int, found, exact bool) {
	if n, found = at.same[from.parentAs(f, row, exactly)]; found {
		return n, true, true
	}
	n, found = at.like[from.parentAs(f, row, loosely)]
	return n, found, false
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
func (t *Table) parent(f *ForeignKey, row []Value) string { return t.parentAs(f, row, exactly) }

func (t *Table) parentAs(f *ForeignKey, row []Value, as func(*Value) string) string {
	if len(f.To) != len(f.Columns) {
		return ""
	}
	get := t.valueIn(row)
	return pointer(f.Table, f.To, func(col string) *Value {
		for i := range f.To {
			if f.To[i] == col {
				return get(f.Columns[i])
			}
		}
		return nil
	}, as)
}

// childrenFirst orders rows of one table so that each comes before the rows it
// points to. ok is false when that can't be done: some point to each other in a
// circle, or it isn't certain which row is meant.
func (t *Table) childrenFirst(rows [][]Value) (order []int, ok bool) {
	ok = true
	order = make([]int, 0, len(rows))
	parents := make([][]int, len(rows))
	for i := range t.FKs {
		f := &t.FKs[i]
		if !strings.EqualFold(f.Table, t.Name) {
			continue
		}
		var at rowsAt
		for n, r := range rows {
			at.add(t.Name, f.To, t.valueIn(r), n)
		}
		for n, r := range rows {
			if p, found, exact := at.find(t, f, r); found && p != n {
				parents[n] = append(parents[n], p)
				ok = ok && exact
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

func spelled(t *Table) string {
	return "rows of " + t.Name + " spell the key they point to in another way, such as in other capitals"
}

// restorable says why undo can't put deleted rows back one by one, or "". It
// starts at the last of ops, and each row needs the ones it points to.
func (sc *Schema) restorable(ops []rowOp) string {
	var at rowsAt
	for n, op := range ops {
		t := sc.Table(op.Table)
		if op.Kind != "delete" || t == nil {
			continue
		}
		for _, in := range sc.incoming(t) {
			at.add(t.Name, in.fk.To, t.valueIn(op.Before), n)
		}
	}
	for n, op := range ops {
		t := sc.Table(op.Table)
		if op.Kind != "delete" || t == nil {
			continue
		}
		for i := range t.FKs {
			switch p, found, exact := at.find(t, &t.FKs[i], op.Before); {
			case !found || p == n:
			case !exact:
				return spelled(t)
			case p < n:
				return "the rows it deletes point to each other in a circle"
			}
		}
	}
	return ""
}
