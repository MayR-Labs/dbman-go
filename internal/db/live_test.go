package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

// TestLiveDatabases runs against the servers named by DBMAN_TEST_POSTGRES,
// DBMAN_TEST_MYSQL and DBMAN_TEST_MARIADB, each a URL of an empty database made
// for this. It refuses to touch one that has tables.
func TestLiveDatabases(t *testing.T) {
	ran := false
	for _, env := range []string{"DBMAN_TEST_POSTGRES", "DBMAN_TEST_MYSQL", "DBMAN_TEST_MARIADB"} {
		url := os.Getenv(env)
		if url == "" {
			continue
		}
		ran = true
		t.Run(strings.ToLower(strings.TrimPrefix(env, "DBMAN_TEST_")), func(t *testing.T) { live(t, url) })
	}
	if !ran {
		t.Skip("no live database is set")
	}
}

type liveDB struct {
	*testing.T
	d    *DB
	pg   bool
	conn config.Connection
}

func live(t *testing.T, url string) {
	conn := config.Connection{Name: "live", Type: config.TypeOfURL(url), URL: url}
	d, err := Open(ctx, conn, Options{Store: store(t), Limits: config.Limits{Keep: 500, MaxBytes: 1 << 30, MaxTotal: 1 << 30}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	sc, err := d.Schema(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Tables) > 0 {
		t.Fatalf("the test database already has tables (%s), so this test won't touch it", sc.Tables[0].Name)
	}
	if sc.Version == "" {
		t.Error("no version")
	}
	t.Logf("testing on %s", sc.Version)
	for _, c := range []struct {
		name string
		run  func(l *liveDB)
	}{
		{"structure", liveStructure}, {"values", liveValues}, {"edits", liveEdits}, {"undo", liveUndo}, {"odd", liveOdd},
		{"queries", liveQueries}, {"import", liveImport}, {"filters", liveFilters}, {"safety", liveSafety},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer wipe(t, d)
			c.run(&liveDB{t, d, d.Type() == "pgsql", conn})
		})
	}
}

// wipe drops what a test made, children first
func wipe(t *testing.T, d *DB) {
	t.Helper()
	sc, err := d.Schema(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	ts := sc.ParentsFirst()
	slices.Reverse(ts)
	for _, tb := range sc.Tables {
		if tb.Kind == "view" {
			ts = append([]*Table{tb}, ts...)
		}
	}
	for _, tb := range ts {
		if _, err := d.Structure(ctx, Op{Op: DropTable, Table: tb.Name}, ChangeOptions{}); err != nil {
			t.Errorf("dropping %s: %v", tb.Name, err)
		}
	}
}

// sql writes `name` in the database's own quotes
func (l *liveDB) sql(s string) string {
	if l.pg {
		return strings.ReplaceAll(s, "`", `"`)
	}
	return s
}

func (l *liveDB) must(sql string) {
	l.Helper()
	if _, err := l.d.Script(ctx, l.sql(sql), 0, ChangeOptions{}); err != nil {
		l.Fatalf("%s: %v", sql, err)
	}
}

func (l *liveDB) expect(sql, want string) {
	l.Helper()
	expect(l.T, l.d, l.sql(sql), want)
}

func (l *liveDB) op(op Op) *Saved { l.Helper(); return alter(l.T, l.d, op) }

func (l *liveDB) shop() {
	l.Helper()
	l.op(Op{Op: CreateTable, Table: "customers", Columns: []NewColumn{
		{Name: "id", Type: "BIGINT", PK: true}, {Name: "name", Type: "VARCHAR(100)", NotNull: true}, {Name: "email", Type: "VARCHAR(100)", NotNull: true, Unique: true},
		{Name: "city", Type: "VARCHAR(100)", Default: `Lagos \ 'VI'`}, {Name: "balance", Type: "DECIMAL(12,2)", NotNull: true, Default: "0"}, {Name: "active", Type: "BOOLEAN", NotNull: true, Default: "true"},
	}})
	l.op(Op{Op: CreateTable, Table: "orders", Columns: []NewColumn{
		{Name: "id", Type: "BIGINT", PK: true}, {Name: "customer_id", Type: "BIGINT", NotNull: true, To: "customers"}, {Name: "status", Type: "VARCHAR(20)", NotNull: true, Default: "pending"},
	}})
	l.op(Op{Op: CreateTable, Table: "notes", Columns: []NewColumn{
		{Name: "id", Type: "BIGINT", PK: true}, {Name: "customer_id", Type: "BIGINT", To: "customers", OnDelete: "CASCADE"}, {Name: "order_id", Type: "BIGINT", To: "orders", OnDelete: "SET NULL"}, {Name: "body", Type: "TEXT"},
	}})
	l.must("INSERT INTO customers (id, name, email, city, balance) VALUES (1, 'Adaeze', 'a@example.com', 'Enugu', 10), (2, 'Tunde', 'b@example.com', NULL, 20.5), (3, 'Zainab', 'c@example.com', 'Kano', 30)")
	l.must("INSERT INTO orders (id, customer_id, status) VALUES (10, 1, 'paid'), (11, 2, 'pending')")
	l.must("INSERT INTO notes (id, customer_id, order_id, body) VALUES (1, 3, NULL, 'x'), (2, 3, 11, 'y'), (3, 1, 11, 'z')")
	for _, name := range []string{"customers", "orders", "notes"} {
		t, err := l.d.Table(ctx, name)
		if err != nil {
			l.Fatal(err)
		}
		if q := l.d.e.recount(t, t.Column("id")); q != "" {
			l.must(q)
		}
	}
}

func (l *liveDB) keyOf(table string, id int) *Key { return &Key{Cols: []Value{intv(int64(id))}} }

func liveStructure(l *liveDB) {
	l.shop()
	sc, err := l.d.Schema(ctx, true)
	if err != nil {
		l.Fatal(err)
	}
	c, o := sc.Table("customers"), sc.Table("orders")
	if id := c.Column("id"); id.PK != 1 || !id.Auto || id.Class != ClassInt {
		l.Errorf("id: %+v", id)
	}
	if e := c.Column("email"); !e.Unique || !e.NotNull || e.Class != ClassText {
		l.Errorf("email: %+v", e)
	}
	if b := c.Column("active"); b.Class != ClassBool || b.Default == nil {
		l.Errorf("active: %+v", b)
	}
	if b := c.Column("balance"); b.Class != ClassNum {
		l.Errorf("balance: %+v", b)
	}
	if len(o.FKs) != 1 || o.FKs[0].Table != "customers" || o.FKs[0].To[0] != "id" || !c.Editable || *c.Rows != 3 {
		l.Errorf("orders: %+v, customers: %+v", o, c)
	}
	full, err := l.d.Table(ctx, "orders")
	if err != nil || !strings.Contains(full.SQL, "CREATE TABLE") || !strings.Contains(full.SQL, "FOREIGN KEY") {
		l.Errorf("definition: %v, %v", full, err)
	}
	for _, op := range []Op{
		{Op: AddColumn, Table: "orders", Columns: []NewColumn{{Name: "note", Type: "VARCHAR(50)", NotNull: true, Default: "it's"}}},
		{Op: RenameColumn, Table: "orders", Column: "note", Name: "remark"},
		{Op: CreateIndex, Table: "orders", Name: "by_status", On: []string{"status", "remark"}},
		{Op: DropIndex, Table: "orders", Name: "by_status"},
		{Op: DropColumn, Table: "orders", Column: "remark"},
		{Op: DropLink, Table: "orders", On: []string{"customer_id"}, To: "customers"},
		{Op: AddLink, Table: "orders", On: []string{"customer_id"}, To: "customers", OnDelete: "CASCADE"},
		{Op: RenameTable, Table: "notes", Name: "remarks"},
	} {
		p, err := l.d.PlanStructure(ctx, op)
		if err != nil || p.Undo != UndoNone || p.Reason == "" {
			l.Errorf("%s: %+v, %v", op.Op, p, err)
		}
		l.op(op)
		if op.Op == AddColumn {
			l.expect("SELECT DISTINCT note FROM orders", `[["it's"]]`)
		}
	}
	sc, _ = l.d.Schema(ctx, false)
	o = sc.Table("orders")
	if len(o.FKs) != 1 || o.FKs[0].OnDelete != "CASCADE" || o.Column("remark") != nil || sc.Table("remarks") == nil || sc.Table("notes") != nil {
		l.Errorf("orders: %+v", o)
	}
	// what history keeps for a migration's way back really is the way back
	items, err := l.d.History()
	if err != nil {
		l.Fatal(err)
	}
	for _, it := range items[:3] {
		full, err := l.d.o.Store.Entry(l.d.id, it.ID)
		if err != nil || len(full.Down) == 0 {
			l.Fatalf("%s has no way back: %v", it.What, err)
		}
		l.must(strings.Join(full.Down, "\n"))
	}
	sc, _ = l.d.Schema(ctx, false)
	if o = sc.Table("orders"); len(o.FKs) != 1 || o.FKs[0].OnDelete == "CASCADE" || sc.Table("notes") == nil {
		l.Errorf("after going back: %+v", o)
	}
}

// Every kind of value has to arrive exactly and survive being written again
func liveValues(l *liveDB) {
	types := map[string][]any{
		"BIGINT":           {int64(math.MaxInt64), int64(math.MinInt64), 1<<53 + 1, 0},
		"DOUBLE PRECISION": {"0.1", "1", "1e300", "5e-324", "123456789.123456789", "-2.5e-10", "100000000000000000000"},
		"DECIMAL(40,10)":   {"123456789012345678901234567890.0123456789", "-0.5", "1.10"},
		"TEXT":             {"it's; -- \"q\" \\ \\' `x` %", "", "null", "émoji 🎉\n\ttab", strings.Repeat("long 🎉", 800), "\\"},
		"DATE":             {"2026-02-28"},
		"TIMESTAMP":        {"2026-03-02 01:15:00"},
		"TIME":             {"23:59:58"},
		"BOOLEAN":          {true, false},
	}
	blobType, realType := "BLOB", "FLOAT"
	if l.pg {
		blobType, realType = "BYTEA", "REAL"
		types["JSONB"] = []any{`{"a": [1, "é", null], "b": 12345678901234567890}`}
		types["UUID"] = []any{"6f0c4bfa-6d7a-4e8b-9f1c-0d3b0c7f2a10"}
		types["TEXT[]"] = []any{`{a,"b c",NULL}`}
		types["TIMESTAMPTZ"] = []any{"2026-03-02 01:15:00.123456+00"}
		types["DOUBLE PRECISION"] = append(types["DOUBLE PRECISION"], Value{T: Real, V: "NaN"}, Value{T: Real, V: "-Infinity"}, Value{T: Real, V: "-0"})
		types["INTERVAL"] = []any{"1 day 02:03:04"}
	} else {
		types["JSON"] = []any{`{"a": [1, "é", null]}`}
		types["BIGINT UNSIGNED"] = []any{Value{T: Int, V: "18446744073709551615"}}
		types["ENUM('a','it''s')"] = []any{"it's"}
	}
	types[blobType] = []any{Value{T: Blob, V: "\x00\x01\xff'\\"}, Value{T: Blob, V: strings.Repeat("\x07\x00", 5000)}}
	types[realType] = []any{"1.1", "3.4e38", "0.333333343"}
	n := 0
	for _, typ := range sortedKeys(types) {
		n++
		name := fmt.Sprintf("v%d", n)
		l.op(Op{Op: CreateTable, Table: name, Columns: []NewColumn{{Name: "id", Type: "BIGINT", PK: true}, {Name: "x", Type: typ}}})
		for _, v := range types[typ] {
			save(l.T, l.d, Edit{Table: name, Kind: "insert", Set: set("x", v)})
		}
		save(l.T, l.d, Edit{Table: name, Kind: "insert", Set: set("x", nil)})
		read := func() string {
			var b strings.Builder
			if err := l.d.Scan(ctx, RowsQuery{Table: name}, func(*Table) error { return nil }, func(v []Value) error {
				fmt.Fprintf(&b, "%s %q\n", v[1].T, v[1].V)
				return nil
			}); err != nil {
				l.Fatal(err)
			}
			return b.String()
		}
		before := read()
		for _, v := range types[typ] {
			want := ""
			switch v := v.(type) {
			case string:
				want = v
			case Value:
				want = v.V
			}
			if (typ == "TEXT" || typ == blobType || typ == "BIGINT UNSIGNED" || typ == "UUID" || typ == "DECIMAL(40,10)" && len(want) > 30) && !strings.Contains(before, fmt.Sprintf("%q\n", want)) {
				l.Errorf("%s: %.60q isn't in %.300s", typ, want, before)
			}
		}
		// the API's own form of each value, written back over it, changes nothing
		p, rows := page(l.T, l.d, RowsQuery{Table: name})
		for i := range p.Rows {
			full, err := l.d.Cell(ctx, name, "x", p.Rows[i].Key)
			if err != nil {
				l.Fatal(err)
			}
			save(l.T, l.d, Edit{Table: name, Kind: "update", Key: p.Rows[i].Key, Set: set("x", full), Was: rows[i]})
		}
		if typ != realType { // a FLOAT is shown shortened, which the undo below must not be
			if got := read(); got != before {
				l.Errorf("%s changed:\n%.600s\n%.600s", typ, before, got)
			}
		}
		for i := range p.Rows {
			save(l.T, l.d, Edit{Table: name, Kind: "delete", Key: p.Rows[i].Key})
		}
		before2 := before
		if typ == realType {
			before2 = "" // read after the rewrite instead
		}
		for i := range p.Rows {
			undo(l.T, l.d)
			_ = i
		}
		if got := read(); before2 != "" && got != before2 {
			l.Errorf("%s changed by delete and undo:\n%.600s\n%.600s", typ, before2, got)
		}
	}
}

func sortedKeys(m map[string][]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func liveEdits(l *liveDB) {
	l.shop()
	d := l.d
	p, rows := page(l.T, d, RowsQuery{Table: "customers"})
	edits := []Edit{
		{Table: "customers", Kind: "update", Key: p.Rows[1].Key, Set: set("city", `Ikeja \ 'GRA'`, "balance", "25.10", "active", false), Was: rows[1]},
		{Table: "customers", Kind: "insert", Set: set("name", "O'Neil", "email", "d@example.com")},
		{Table: "notes", Kind: "delete", Key: l.keyOf("notes", 1)},
	}
	plan, err := d.PlanEdits(ctx, edits, nil)
	if err != nil {
		l.Fatal(err)
	}
	if plan.Undo != UndoRows {
		l.Errorf("undo: %s %s", plan.Undo, plan.Reason)
	}
	saved, err := d.SaveEdits(ctx, edits, ChangeOptions{Expect: plan.Hash})
	if err != nil {
		l.Fatal(err)
	}
	for i, st := range plan.Statements {
		if saved.SQL[i] != st.SQL {
			l.Errorf("reviewed %s, ran %s", st.SQL, saved.SQL[i])
		}
	}
	want := `[["Ikeja \\ 'GRA'",{"t":"num","v":"25.10"},false]]`
	if !l.pg {
		want = strings.Replace(want, "false", "0", 1)
	}
	l.expect("SELECT city, balance, active FROM customers WHERE id = 2", want)
	l.expect("SELECT city FROM customers WHERE email = 'd@example.com'", `[["Lagos \\ 'VI'"]]`)

	// someone else changes a row, or removes it
	other, err := Open(ctx, l.conn, Options{})
	if err != nil {
		l.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Script(ctx, "UPDATE customers SET balance = 99 WHERE id = 1", 0, ChangeOptions{}); err != nil {
		l.Fatal(err)
	}
	stale := []Edit{{Table: "customers", Kind: "update", Key: p.Rows[0].Key, Set: set("city", "Z"), Was: rows[0]}}
	if _, err := d.SaveEdits(ctx, stale, ChangeOptions{}); !errors.Is(err, ErrConflict) {
		l.Errorf("got %v", err)
	}
	good := Edit{Table: "customers", Kind: "update", Key: p.Rows[2].Key, Set: set("city", "Jos"), Was: rows[2]}
	dup := Edit{Table: "customers", Kind: "insert", Set: set("name", "x", "email", "c@example.com")}
	if _, err := d.SaveEdits(ctx, []Edit{good, dup}, ChangeOptions{}); err == nil {
		l.Error("saved a duplicate")
	} else {
		l.Logf("duplicate: %v", err)
	}
	l.expect("SELECT city FROM customers WHERE id = 3", `[["Kano"]]`)
	if _, err := d.SaveEdits(ctx, []Edit{{Table: "customers", Kind: "delete", Key: l.keyOf("customers", 2)}}, ChangeOptions{}); err == nil {
		l.Error("deleted a row others point to")
	} else {
		l.Logf("linked: %v", err)
	}
	links, err := d.Linked(ctx, "customers", l.keyOf("customers", 3))
	if err != nil || len(links) != 2 || links[0].Table != "notes" || links[0].Count != 1 {
		l.Errorf("links: %+v, %v", links, err)
	}
	ro, err := Open(ctx, l.conn, Options{ReadOnly: true})
	if err != nil {
		l.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.SaveEdits(ctx, []Edit{good}, ChangeOptions{}); !errors.Is(err, ErrReadOnly) {
		l.Errorf("got %v", err)
	}
	if _, err := ro.e.write(ctx); !errors.Is(err, ErrReadOnly) {
		l.Errorf("got %v", err)
	}
}

func liveUndo(l *liveDB) {
	l.shop()
	d := l.d
	state := func() string {
		return get(l.T, d, "SELECT * FROM customers ORDER BY id") + get(l.T, d, "SELECT * FROM orders ORDER BY id") + get(l.T, d, "SELECT * FROM notes ORDER BY id")
	}
	base := d.LastChange()
	states := []string{state()}
	step := func(e ...Edit) {
		l.Helper()
		if s := save(l.T, d, e...); s.Undo != UndoRows {
			l.Fatalf("undo is %s: %s", s.Undo, s.Reason)
		}
		states = append(states, state())
	}
	step(Edit{Table: "customers", Kind: "update", Key: l.keyOf("", 1), Set: set("city", nil, "balance", "1.23")})
	step(Edit{Table: "notes", Kind: "insert", Set: set("customer_id", 1, "body", "new")}, Edit{Table: "customers", Kind: "insert", Set: set("name", "n", "email", "n@example.com")})
	step(Edit{Table: "orders", Kind: "delete", Key: l.keyOf("", 11)})   // clears links in two notes
	step(Edit{Table: "customers", Kind: "delete", Key: l.keyOf("", 3)}) // two notes go with it
	step(Edit{Table: "notes", Kind: "update", Key: l.keyOf("", 3), Set: set("id", 33)})
	var backs []int64
	for i := len(states) - 2; i >= 0; i-- {
		p, err := d.PlanBack(ctx, d.LastChange())
		if err != nil {
			l.Fatal(err)
		}
		if p.Copy || len(p.SQL) == 0 {
			l.Errorf("got %+v", p)
		}
		backs = append(backs, undo(l.T, d).ID)
		if got := state(); got != states[i] {
			l.Fatalf("after undoing to %d:\n got %s\nwant %s", i, got, states[i])
		}
	}
	if d.LastChange() != base {
		l.Errorf("head is %d, not %d", d.LastChange(), base)
	}
	for i := len(backs) - 1; i >= 0; i-- {
		if _, err := d.Back(ctx, backs[i], false); err != nil {
			l.Fatalf("reversing %d: %v", i, err)
		}
		if got := state(); got != states[len(states)-1-i] {
			l.Fatalf("after reversing %d:\n got %s\nwant %s", i, got, states[len(states)-1-i])
		}
	}
	// a row changed since can't be undone over
	last := save(l.T, d, Edit{Table: "customers", Kind: "update", Key: l.keyOf("", 1), Set: set("city", "Aba")})
	other, err := Open(ctx, l.conn, Options{})
	if err != nil {
		l.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Script(ctx, "UPDATE customers SET city = 'Uyo' WHERE id = 1", 0, ChangeOptions{}); err != nil {
		l.Fatal(err)
	}
	if _, err := d.Back(ctx, last.ID, true); !errors.Is(err, ErrConflict) {
		l.Errorf("got %v", err)
	}
	l.expect("SELECT city FROM customers WHERE id = 1", `[["Uyo"]]`)
	// one it doesn't touch is left alone
	if _, err := other.Script(ctx, "UPDATE customers SET city = 'Aba', name = 'Ada' WHERE id = 1", 0, ChangeOptions{}); err != nil {
		l.Fatal(err)
	}
	if _, err := d.Back(ctx, last.ID, true); err != nil {
		l.Error(err)
	}
	l.expect("SELECT name, city FROM customers WHERE id = 1", `[["Ada",null]]`)
}

func liveOdd(l *liveDB) {
	l.must("CREATE TABLE `we ird``s` (`select` VARCHAR(20) NOT NULL, `order` INT NOT NULL, v INT, PRIMARY KEY (`select`, `order`))")
	l.must("INSERT INTO `we ird``s` VALUES ('k''\\\\', 1, 5)")
	l.must("CREATE TABLE nokey (a INT)")
	l.must("INSERT INTO nokey VALUES (1), (1)")
	l.must("CREATE VIEW vw AS SELECT a FROM nokey")
	l.must("CREATE TABLE gen (id INT PRIMARY KEY, a INT, b INT GENERATED ALWAYS AS (a * 2) STORED)")
	l.must("INSERT INTO gen (id, a) VALUES (1, 4)")
	sc, err := l.d.Schema(ctx, true)
	if err != nil {
		l.Fatal(err)
	}
	odd := "we ird`s"
	if l.pg {
		odd = `we ird"s`
	}
	t := sc.Table(odd)
	if t == nil || !t.Editable || len(t.PrimaryKey()) != 2 {
		l.Fatalf("got %+v", t)
	}
	p, rows := page(l.T, l.d, RowsQuery{Table: odd})
	save(l.T, l.d, Edit{Table: odd, Kind: "update", Key: p.Rows[0].Key, Set: set("v", 6), Was: rows[0]})
	undo(l.T, l.d)
	if n := sc.Table("nokey"); n.Editable || n.Why == "" || *n.Rows != 2 {
		l.Errorf("nokey: %+v", n)
	}
	if v := sc.Table("vw"); v == nil || v.Kind != "view" || v.Editable {
		l.Errorf("view: %+v", v)
	}
	if v, err := l.d.Table(ctx, "vw"); err != nil || !strings.Contains(strings.ToUpper(v.SQL), "VIEW") {
		l.Errorf("view: %+v, %v", v, err)
	}
	if b := sc.Table("gen").Column("b"); !b.Generated {
		l.Errorf("gen: %+v", b)
	}
	save(l.T, l.d, Edit{Table: "gen", Kind: "update", Key: l.keyOf("", 1), Set: set("a", 5)})
	undo(l.T, l.d)
	l.expect("SELECT b FROM gen", "[[8]]")
	if !l.pg {
		return
	}
	l.must("CREATE SCHEMA app; CREATE TYPE mood AS ENUM ('ok', 'it''s'); CREATE TABLE app.users (id INT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, m mood, tags TEXT[])")
	defer l.must("DROP SCHEMA app CASCADE; DROP TYPE mood")
	save(l.T, l.d, Edit{Table: "app.users", Kind: "insert", Set: set("m", "it's", "tags", "{a}")})
	save(l.T, l.d, Edit{Table: "app.users", Kind: "delete", Key: l.keyOf("", 1)})
	undo(l.T, l.d) // needs OVERRIDING SYSTEM VALUE
	l.expect("SELECT id, m FROM app.users", `[[1,"it's"]]`)
	u, err := l.d.Table(ctx, "app.users")
	if err != nil || u.Column("m").Class != ClassEnum || !slices.Equal(u.Column("m").Enum, []string{"ok", "it's"}) || !u.Editable {
		l.Errorf("got %+v, %v", u, err)
	}
	l.op(Op{Op: RenameTable, Table: "app.users", Name: "app.people"})
	l.op(Op{Op: CreateIndex, Table: "app.people", Name: "people_m", On: []string{"m"}})
	l.op(Op{Op: DropIndex, Table: "app.people", Name: "people_m"})
	l.op(Op{Op: DropTable, Table: "app.people"})
}

func liveQueries(l *liveDB) {
	l.shop()
	for _, q := range []string{"DELETE FROM notes", "WITH x AS (SELECT 1) SELECT 1; DELETE FROM notes", "DROP TABLE notes", "SET @x = 1"} {
		if l.pg && strings.HasPrefix(q, "SET") {
			q = "SET search_path = 'x'"
		}
		if _, err := l.d.Query(ctx, q, 0); !errors.Is(err, ErrNeedsWrite) {
			l.Errorf("%s: %v", q, err)
		}
	}
	// past dbman's own check, the database refuses as well
	s, err := l.d.e.console(ctx)
	if err != nil {
		l.Fatal(err)
	}
	if _, err := s.exec(ctx, "DELETE FROM notes"); err == nil {
		l.Error("the console connection can write")
	}
	s.rollback()
	l.expect("SELECT count(*) FROM notes", "[[3]]")
	r, err := l.d.Query(ctx, "SELECT id AS n, name FROM customers ORDER BY id; SELECT 1 AS one", 2)
	if err != nil || len(r.Results) != 2 || !r.Results[0].More || len(r.Results[0].Rows) != 2 || r.Results[0].Columns[0].Name != "n" || r.Results[0].Columns[0].Class != ClassInt {
		l.Errorf("got %+v, %v", r, err)
	}
	// more rows than are read, in the middle of a script that writes
	run, err := l.d.Script(ctx, "UPDATE notes SET body = 'r' WHERE id = 1; SELECT * FROM notes a CROSS JOIN notes b CROSS JOIN notes c; UPDATE notes SET body = 's' WHERE id = 2", 5, ChangeOptions{})
	if err != nil || len(run.Results) != 3 || len(run.Results[1].Rows) != 5 || !run.Results[1].More {
		l.Errorf("got %+v, %v", run, err)
	}
	l.expect("SELECT body FROM notes WHERE id < 3 ORDER BY id", `[["r"],["s"]]`)
	if _, err := l.d.Script(ctx, "UPDATE notes SET body = 'q'; SELECT nope FROM notes", 0, ChangeOptions{}); err == nil {
		l.Error("no error")
	} else {
		l.Logf("script: %v", err)
	}
	l.expect("SELECT count(*) FROM notes WHERE body = 'q'", "[[0]]")
	run, err = l.d.Script(ctx, "UPDATE notes SET body = 'q'", 0, ChangeOptions{})
	if err != nil || *run.Results[0].Affected != 3 || run.Saved.Undo != UndoNone {
		l.Errorf("got %+v, %v", run, err)
	}
	if out, err := l.d.Explain(ctx, "SELECT * FROM notes WHERE id = 1"); (err != nil || out == "") && os.Getenv("DBMAN_TEST_STANDIN") == "" {
		l.Errorf("explain: %q, %v", out, err)
	} else {
		l.Logf("explain:\n%s", out)
	}
	if _, err := l.d.Explain(ctx, "DELETE FROM notes"); err != nil {
		l.Logf("explain delete: %v", err)
	}
	l.expect("SELECT count(*) FROM notes", "[[3]]")
}

func liveImport(l *liveDB) {
	l.shop()
	data, err := ReadData(strings.NewReader(`[{"id": 50, "name": "Ifeoma", "email": "i@example.com"}, {"id": 51, "name": "Seyi", "email": "s@example.com"}]`), "")
	if err != nil {
		l.Fatal(err)
	}
	s, err := l.d.Import(ctx, Import{Table: "customers", Source: "a.json"}, data, ChangeOptions{})
	if err != nil || s.Undo != UndoRows {
		l.Fatalf("%+v, %v", s, err)
	}
	// the database's own numbers carry on after the imported ones
	save(l.T, l.d, Edit{Table: "customers", Kind: "insert", Set: set("name", "next", "email", "next@example.com")})
	r := get(l.T, l.d, "SELECT id > 51 FROM customers WHERE name = 'next'")
	if r != "[[true]]" && r != "[[1]]" {
		l.Errorf("the next id: %s", r)
	}
	undo(l.T, l.d)
	undo(l.T, l.d)
	l.expect("SELECT count(*) FROM customers", "[[3]]")

	csv := "Full Name,Phone,Age,Joined,Active\nAda,08005550001,30,2026-01-02,true\nTunde,08005550002,,2026-02-03,false\n"
	data, _ = ReadData(strings.NewReader(csv), "")
	if _, err := l.d.Import(ctx, Import{Table: "people", Create: true}, data, ChangeOptions{}); err != nil {
		l.Fatal(err)
	}
	l.expect("SELECT full_name, phone, age FROM people ORDER BY id", `[["Ada","08005550001",30],["Tunde","08005550002",null]]`)

	var b strings.Builder
	if n, err := l.d.Export(ctx, &b, RowsQuery{Table: "people"}, "sql"); err != nil || n != 2 {
		l.Fatal(n, err)
	}
	before := get(l.T, l.d, "SELECT * FROM people ORDER BY id")
	l.op(Op{Op: DropTable, Table: "people"})
	l.must(b.String())
	l.expect("SELECT * FROM people ORDER BY id", before)
	save(l.T, l.d, Edit{Table: "people", Kind: "insert", Set: set("full_name", "x", "phone", "y", "joined", "2026-01-01", "active", "true")})

	// a table that fails to fill isn't left behind
	bad, _ := ReadData(strings.NewReader("id,name\n1,a\n1,b\n"), "")
	in := Import{Table: "bad", Create: true}
	bad.Rows = append(bad.Rows, []json.RawMessage{raw("9"), raw(strings.Repeat("x", 300))})
	if _, err := l.d.Import(ctx, in, bad, ChangeOptions{}); err != nil {
		sc, _ := l.d.Schema(ctx, false)
		if sc.Table("bad") != nil {
			l.Error("a failed import left its table")
		}
	}
	e := l.op(Op{Op: EmptyTable, Table: "people"})
	if e.Undo != UndoRows {
		l.Errorf("emptying: %+v", e)
	}
	undo(l.T, l.d)
	l.expect("SELECT count(*) FROM people", "[[3]]")
}

func liveFilters(l *liveDB) {
	jsonType := "JSON"
	if l.pg {
		jsonType = "JSONB"
	}
	l.op(Op{Op: CreateTable, Table: "f", Columns: []NewColumn{{Name: "id", Type: "INT", PK: true}, {Name: "n", Type: "INT"}, {Name: "s", Type: "VARCHAR(50)"}, {Name: "j", Type: jsonType}, {Name: "d", Type: "DATE"}}})
	l.must(`INSERT INTO f (id, n, s, j, d) VALUES (1, 5, '50% off', '{"a": 1}', '2026-01-01'), (2, 10, 'x_y', NULL, '2026-02-01'), (3, NULL, 'O''Brien', '[]', NULL), (4, -3, 'xay', NULL, NULL)`)
	for _, c := range []struct {
		q    RowsQuery
		want string
	}{
		{RowsQuery{Search: "%"}, "[1]"},
		{RowsQuery{Search: "_"}, "[2]"},
		{RowsQuery{Search: "o'b"}, "[3]"},
		{RowsQuery{Search: `"a"`}, "[1]"},
		{RowsQuery{Search: "2026-02"}, "[2]"},
		{RowsQuery{Filters: []Filter{{Column: "n", Op: ">", Value: "9"}}}, "[2]"},
		{RowsQuery{Filters: []Filter{{Column: "n", Op: "null"}}}, "[3]"},
		{RowsQuery{Filters: []Filter{{Column: "d", Op: ">=", Value: "2026-01-15"}}}, "[2]"},
		{RowsQuery{Filters: []Filter{{Column: "n", Op: "notnull"}, {Column: "s", Op: "starts", Value: "X"}}, Sort: "n", Desc: true}, "[2 4]"},
		{RowsQuery{Filters: []Filter{{Column: "s", Op: "=", Value: "O'Brien"}}}, "[3]"},
		{RowsQuery{Filters: []Filter{{Column: "j", Op: "=", Value: "[]"}}}, "[3]"},
		{RowsQuery{Limit: 2, Offset: 2}, "[3 4]"},
	} {
		c.q.Table = "f"
		p, err := l.d.Rows(ctx, c.q)
		if err != nil {
			l.Errorf("%+v: %v", c.q, err)
			continue
		}
		var ids []any
		for _, r := range p.Rows {
			ids = append(ids, r.Cells[0])
		}
		if fmt.Sprint(ids) != c.want {
			l.Errorf("%+v: got %v, want %s", c.q, ids, c.want)
		}
	}
	if _, err := l.d.Rows(ctx, RowsQuery{Table: "f", Sort: "j"}); err != nil {
		l.Errorf("sorting by JSON: %v", err)
	}
}

// liveSafety is what safety_test.go checks on SQLite, where servers differ
func liveSafety(l *liveDB) {
	// the lightweight servers used while developing can't do all of this
	standin := os.Getenv("DBMAN_TEST_STANDIN") != ""
	l.must("CREATE TABLE cat (id INT PRIMARY KEY, parent INT, name VARCHAR(20), FOREIGN KEY (parent) REFERENCES cat (id) ON DELETE CASCADE)")
	l.must("INSERT INTO cat VALUES (1, NULL, 'a'), (2, 1, 'b'), (3, 2, 'c'), (4, 1, 'd')")
	const cats = "SELECT id, parent, name FROM cat ORDER BY id"
	before := get(l.T, l.d, cats)
	del := func(n int) Edit { return Edit{Table: "cat", Kind: "delete", Key: l.keyOf("cat", n)} }
	for _, edits := range [][]Edit{{del(4), del(1), del(3), del(2)}, {del(1), del(2)}, {del(1)}} {
		if standin && !l.pg && len(edits) < 4 {
			continue
		}
		if s := save(l.T, l.d, edits...); s.Undo != UndoRows {
			l.Errorf("no undo: %s", s.Reason)
			continue
		}
		l.expect("SELECT count(*) FROM cat", `[[0]]`)
		undo(l.T, l.d)
		l.expect(cats, before)
	}
	l.op(Op{Op: EmptyTable, Table: "cat"})
	undo(l.T, l.d)
	l.expect(cats, before)

	if !standin || l.pg {
		l.links()
	}

	// a temporary table of someone's own SQL never stands in for the real one
	for range 6 { // more than the pool holds
		if standin {
			break
		}
		if _, err := l.d.Script(ctx, "CREATE TEMPORARY TABLE cat AS SELECT 1 AS id, 'temporary' AS name", 0, ChangeOptions{}); err != nil {
			l.Fatal(err)
		}
	}
	for range 6 {
		save(l.T, l.d, Edit{Table: "cat", Kind: "update", Key: l.keyOf("cat", 2), Set: set("name", "edited")})
		l.expect("SELECT name FROM cat WHERE id = 2", `[["edited"]]`)
		undo(l.T, l.d)
	}

	if !standin || l.pg {
		l.everyRow()
	}
	if !standin || !l.pg {
		l.leavesNothing()
	}
	if !l.pg {
		l.zeroDates(standin)
	}
}

// links that share a column, rows that point to themselves, and keys that the
// database takes for equal
func (l *liveDB) links() {
	key := func(cols ...any) *Key {
		k := &Key{}
		for _, c := range cols {
			if n, ok := c.(int); ok {
				k.Cols = append(k.Cols, intv(int64(n)))
			} else {
				k.Cols = append(k.Cols, text(c.(string)))
			}
		}
		return k
	}
	gone := func(table string, cols ...any) Edit { return Edit{Table: table, Kind: "delete", Key: key(cols...)} }

	l.must("CREATE TABLE people (tenant INT, id INT, PRIMARY KEY (tenant, id))")
	l.must("CREATE TABLE teams (tenant INT, id INT, PRIMARY KEY (tenant, id))")
	l.must(`CREATE TABLE tasks (id INT PRIMARY KEY, tenant INT, person INT, team INT,
		FOREIGN KEY (tenant, person) REFERENCES people (tenant, id) ON DELETE SET NULL,
		FOREIGN KEY (tenant, team) REFERENCES teams (tenant, id) ON DELETE CASCADE)`)
	l.must("INSERT INTO people VALUES (1, 5); INSERT INTO teams VALUES (1, 7); INSERT INTO tasks VALUES (1, 1, 5, 7)")
	for _, edits := range [][]Edit{{gone("people", 1, 5), gone("teams", 1, 7)}, {gone("teams", 1, 7), gone("people", 1, 5)}} {
		if s := backAndForth(l.T, l.d, "SELECT * FROM tasks", edits...); s.Undo != UndoRows {
			l.Errorf("links that share a column: no undo: %s", s.Reason)
		}
		undo(l.T, l.d)
		l.expect("SELECT * FROM tasks", `[[1,1,5,7]]`)
	}

	for _, e := range []Edit{{Table: "cat", Kind: "insert", Set: set("id", 9, "parent", 9, "name", "own")}, gone("cat", 8)} {
		if e.Kind == "delete" {
			l.must("INSERT INTO cat VALUES (8, 8, 'itself')")
		}
		if s := backAndForth(l.T, l.d, "SELECT * FROM cat ORDER BY id", e); s.Undo != UndoRows {
			l.Errorf("a row that points to itself: no undo: %s", s.Reason)
		}
	}
	l.must("DELETE FROM cat WHERE id > 4")

	if l.pg {
		return
	}
	// what MySQL and MariaDB take for equal depends on the collation
	for _, up := range []string{"abc", "ABC ", "ÁBC"} {
		l.must("CREATE TABLE code (c VARCHAR(20) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci PRIMARY KEY, up VARCHAR(20) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci, FOREIGN KEY (up) REFERENCES code (c) ON DELETE CASCADE)")
		l.must("INSERT INTO code VALUES ('ABC', NULL); INSERT INTO code VALUES ('B', '" + up + "')")
		p, err := l.d.PlanEdits(ctx, []Edit{gone("code", "ABC")}, nil)
		if err != nil || p.Undo != UndoNone || !strings.Contains(strings.Join(p.Warnings, " "), "1 row") {
			l.Errorf("%q for ABC: %+v, %v", up, p, err)
		}
		if p, err := l.d.PlanStructure(ctx, Op{Op: EmptyTable, Table: "code"}); err != nil || p.Undo != UndoNone {
			l.Errorf("%q for ABC, emptying: %+v, %v", up, p, err)
		}
		l.must("DROP TABLE code")
	}
}

// SQL that may write runs for every row, however few are shown
func (l *liveDB) everyRow() {
	l.must("CREATE TABLE done (id INT)")
	call := "SELECT note(id) FROM cat ORDER BY id"
	if l.pg {
		l.must("CREATE FUNCTION note(n int) RETURNS int LANGUAGE plpgsql AS $$ BEGIN INSERT INTO done VALUES (n); RETURN n; END $$")
	} else {
		l.must("CREATE FUNCTION note(n INT) RETURNS INT DETERMINISTIC MODIFIES SQL DATA BEGIN INSERT INTO done VALUES (n); RETURN n; END")
	}
	r, err := l.d.Script(ctx, call, 2, ChangeOptions{})
	if err != nil {
		l.Fatal(err)
	}
	if n := len(r.Results[0].Rows); n != 2 || !r.Results[0].More {
		l.Errorf("%d rows, more %v", n, r.Results[0].More)
	}
	l.expect("SELECT count(*) FROM done", `[[4]]`)
	l.must("DROP FUNCTION note")
}

// leaving during an import into a new table leaves nothing behind
func (l *liveDB) leavesNothing() {
	data := &Data{Columns: []string{"id", "body"}, CSV: true}
	for i := range 20_000 {
		data.Rows = append(data.Rows, []json.RawMessage{raw(fmt.Sprint(i + 1)), raw(strings.Repeat("x", 200))})
	}
	for _, wait := range []time.Duration{20 * time.Millisecond, 120 * time.Millisecond, 300 * time.Millisecond} {
		cctx, cancel := context.WithTimeout(ctx, wait)
		_, err := l.d.Import(cctx, Import{Table: "big", Create: true}, data, ChangeOptions{})
		cancel()
		sc, serr := l.d.Schema(ctx, false)
		if serr != nil {
			l.Fatal(serr)
		}
		switch left := sc.Table("big") != nil; {
		case err != nil && left:
			l.Errorf("after %v: %v, and the table is still there", wait, err)
		case err == nil && !left:
			l.Errorf("after %v: it says it worked", wait)
		case err == nil:
			l.expect("SELECT count(*) FROM big", `[[20000]]`)
			l.must("DROP TABLE big")
		}
		l.Logf("left after %v: %v", wait, err)
	}

}

// a date that the server's own settings would refuse still comes back
func (l *liveDB) zeroDates(standin bool) {
	op, _ := l.d.infer("logs", &Data{Columns: []string{"at"}, Rows: [][]json.RawMessage{{raw("2026-01-01 10:00:00.123456")}}, CSV: true})
	if got := op.Columns[len(op.Columns)-1].Type; got != "DATETIME(6)" {
		l.Errorf("a time with a fraction is stored as %s", got)
	}
	if standin {
		return
	}
	l.must("CREATE TABLE old (id INT PRIMARY KEY, d DATE, at DATETIME(6))")
	if _, err := l.d.Script(ctx, "SET SESSION sql_mode = ''; INSERT INTO old VALUES (1, '0000-00-00', '2026-01-00 10:00:00.123456')", 0, ChangeOptions{}); err != nil {
		l.Fatal(err)
	}
	before := get(l.T, l.d, "SELECT * FROM old")
	save(l.T, l.d, Edit{Table: "old", Kind: "delete", Key: l.keyOf("old", 1)})
	undo(l.T, l.d)
	l.expect("SELECT * FROM old", before)
}

// Passwords never show in what goes wrong
func TestConnectErrorsHideThePassword(t *testing.T) {
	for _, c := range []config.Connection{
		{Type: config.PgSQL, URL: "postgres://u:s3cr%25t!@127.0.0.1:1/x"},
		{Type: config.PgSQL, URL: "postgres://u:s3cr#t@/@127.0.0.1:1/x"},
		{Type: config.PgSQL, Host: "127.0.0.1", Port: "1", User: "u", Password: "s3cr#t@/", Database: "x"},
		{Type: config.PgSQL, URL: "postgres://u:s3crt@127.0.0.1:1/x?sslmode=nonsense"},
		{Type: config.PgSQL, URL: "postgres://127.0.0.1:1/x?user=u&password=s3cret"},
		{Type: config.PgSQL, URL: "postgres://u:1/s3cret@127.0.0.1:1/x"},
		{Type: config.MySQL, URL: "mysql://u:1/s3cret@127.0.0.1:1/x"},
		{Type: config.MySQL, URL: "mysql://127.0.0.1:1/x?user=u&password=s3cret"},
		{Type: config.MySQL, URL: "mysql://u:s3cr%25t!@127.0.0.1:1/x"},
		{Type: config.MySQL, Host: "127.0.0.1", Port: "1", User: "u", Password: "s3cr#t@/", Database: "x"},
		{Type: config.MySQL, URL: "mysql://u:s3crt@127.0.0.1:1/"},
	} {
		_, err := Open(ctx, c, Options{})
		if err == nil {
			t.Fatal("connected")
		}
		if strings.Contains(err.Error(), "s3cr") {
			t.Errorf("the password shows: %v", err)
		}
		t.Log(err)
	}
}
