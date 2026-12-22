package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

// Every kind of value has to come back exactly as it went in, after a trip
// through JSON and through literal SQL
func TestValuesAreExact(t *testing.T) {
	d := open(t, `CREATE TABLE v (id INTEGER PRIMARY KEY, x, d DATETIME, r REAL)`)
	raws := []any{
		int64(math.MaxInt64), int64(math.MinInt64), int64(1<<53 + 1), int64(-(1<<53 + 1)), int64(0),
		0.1, 1.0, 1e300, 5e-324, math.Inf(1), math.Inf(-1), -0.0, 100000000000000000000.0,
		"plain", "it's; -- \"quoted\" \\ `x`", "", "null", "123", "nul\x00inside", "\xff\xfe bad utf8", "émoji 🎉", strings.Repeat("long 🎉", 1000),
		[]byte{}, []byte{0, 1, 255}, bytes.Repeat([]byte{7, 0}, 5000), nil,
	}
	for range 400 {
		if f := math.Float64frombits(rand.Uint64()); !math.IsNaN(f) {
			raws = append(raws, f)
		}
	}
	w := d.lite.conn
	for i, v := range raws {
		if _, err := w.ExecContext(ctx, "INSERT INTO v (id, x) VALUES (?, ?)", i+1, v); err != nil {
			t.Fatal(err)
		}
	}
	// copy each value to a new row through the API's own forms
	tbl, _ := d.Table(ctx, "v")
	for i := range raws {
		key := &Key{Rowid: fmt.Sprint(i + 1)}
		full, err := d.Cell(ctx, "v", "x", key)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(full)
		if err != nil {
			t.Fatal(err)
		}
		// a plain string means "as typed": in a column without a type it stays text
		v, err := tbl.Column("x").input(wire, nil)
		if err != nil {
			t.Fatalf("%s: %v", wire, err)
		}
		lit, err := d.e.literal(v, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.ExecContext(ctx, fmt.Sprintf("INSERT INTO v (id, x) VALUES (%d, %s)", 100000+i, lit)); err != nil {
			t.Fatalf("%.200s: %v", lit, err)
		}
	}
	var bad int
	if err := w.QueryRowContext(ctx, `SELECT count(*) FROM v a JOIN v b ON b.id = a.id + 99999
		WHERE a.id < 100000 AND NOT (a.x IS b.x AND typeof(a.x) = typeof(b.x))`).Scan(&bad); err != nil {
		t.Fatal(err)
	}
	if bad != 0 {
		rows, _ := w.QueryContext(ctx, `SELECT a.id, typeof(a.x), typeof(b.x), quote(a.x), quote(b.x) FROM v a JOIN v b ON b.id = a.id + 99999
			WHERE a.id < 100000 AND NOT (a.x IS b.x AND typeof(a.x) = typeof(b.x)) LIMIT 5`)
		defer rows.Close()
		for rows.Next() {
			var id int
			var a, b, c, e string
			_ = rows.Scan(&id, &a, &b, &c, &e)
			t.Logf("%d %s %s %.80s %.80s", id, a, b, c, e)
		}
		t.Fatalf("%d of %d values changed", bad, len(raws))
	}
}

// The driver turns date text into a time; the stored text has to survive
func TestDatesStayAsWritten(t *testing.T) {
	d := open(t, `CREATE TABLE v (id INTEGER PRIMARY KEY, d DATETIME, e DATE, f TIMESTAMP);
		INSERT INTO v VALUES (3, '2026-03-02 01:15:00', '2026-03-02', '2026-03-02T01:15:00.120Z'), (1, 'not a date', 1700000000, '2026-1-2'), (2, '2026-03-02 01:15:00+01:00', '', NULL)`)
	want := `[[3,"2026-03-02 01:15:00","2026-03-02","2026-03-02T01:15:00.120Z"],[2,"2026-03-02 01:15:00+01:00","",null],[1,"not a date",1700000000,"2026-1-2"]]`
	expect(t, d, "SELECT * FROM v ORDER BY id DESC", want)
	expect(t, d, "-- c\nSELECT id, d AS x, e x, f FROM v ORDER BY id DESC LIMIT 5; -- end", want)
	expect(t, d, "WITH q AS (SELECT * FROM v) SELECT * FROM q ORDER BY id DESC", want)
	_, rows := page(t, d, RowsQuery{Table: "v"})
	if string(rows[2]["d"]) != `"2026-03-02 01:15:00"` || string(rows[1]["e"]) != `""` {
		t.Errorf("got %s", rows)
	}
}

func TestEditsAreReviewedSavedAndUndone(t *testing.T) {
	d := open(t, shopSQL)
	p, rows := page(t, d, RowsQuery{Table: "customers"})
	edits := []Edit{
		{Table: "customers", Kind: "update", Key: p.Rows[1].Key, Set: set("city", "Ikeja", "balance", "25"), Was: rows[1]},
		{Table: "customers", Kind: "insert", Set: set("name", "O'Neil", "email", "d@example.com")},
		{Table: "orders", Kind: "insert", Set: set("customer_id", 1)},
		{Table: "orders", Kind: "delete", Key: &Key{Rowid: "11"}},
	}
	before := get(t, d, "SELECT * FROM customers")
	plan, err := d.PlanEdits(ctx, edits, []string{"customers.email"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`DELETE FROM "orders" WHERE "id" = 11;`,
		`UPDATE "customers" SET "city" = 'Ikeja', "balance" = 25 WHERE "id" = 2;`,
		`INSERT INTO "customers" ("name", "email") VALUES ('O''Neil', 'd@example.com');`,
		`INSERT INTO "orders" ("customer_id") VALUES (1);`,
	}
	var got []string
	for _, s := range plan.Statements {
		got = append(got, s.SQL)
	}
	if !reflect.DeepEqual(got, want) || plan.Undo != UndoCopy {
		t.Fatalf("got %s %q", plan.Undo, got)
	}
	if m := plan.Statements[2].Masked; strings.Contains(m, "d@example") || !strings.Contains(m, "O''Neil") {
		t.Errorf("masked: %s", m)
	}
	if get(t, d, "SELECT * FROM customers") != before {
		t.Fatal("planning changed the database")
	}
	if _, err := d.SaveEdits(ctx, edits, ChangeOptions{Expect: "other"}); !errors.Is(err, ErrReview) {
		t.Errorf("got %v", err)
	}
	saved, err := d.SaveEdits(ctx, edits, ChangeOptions{Expect: plan.Hash})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.SQL, want) || saved.What != "Updated 1 row, added 2 rows, deleted 1 row in customers, orders" {
		t.Errorf("got %+v", saved)
	}
	expect(t, d, "SELECT city, balance, typeof(balance) FROM customers WHERE id = 2", `[["Ikeja",25,"integer"]]`)
	expect(t, d, "SELECT status FROM orders WHERE id <> 10", `[["pending"]]`)
	undo(t, d)
	if get(t, d, "SELECT * FROM customers") != before {
		t.Error("undo didn't restore the rows")
	}
	expect(t, d, "SELECT id FROM orders", `[[10],[11]]`)
}

func TestConflicts(t *testing.T) {
	d := open(t, shopSQL)
	p, rows := page(t, d, RowsQuery{Table: "customers"})
	other, err := sql.Open("sqlite", state.FileURI(d.Conn.Path, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Exec("UPDATE customers SET balance = 99 WHERE id = 1; DELETE FROM customers WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	upd := func(i int) []Edit {
		return []Edit{{Table: "customers", Kind: "update", Key: p.Rows[i].Key, Set: set("city", "Z"), Was: rows[i]}}
	}
	for i := range 2 {
		if _, err := d.PlanEdits(ctx, upd(i), nil); !errors.Is(err, ErrConflict) {
			t.Errorf("plan %d: %v", i, err)
		}
		if _, err := d.SaveEdits(ctx, upd(i), ChangeOptions{}); !errors.Is(err, ErrConflict) {
			t.Errorf("save %d: %v", i, err)
		}
	}
	if _, err := d.SaveEdits(ctx, []Edit{{Table: "customers", Kind: "delete", Key: p.Rows[0].Key, Was: rows[0]}}, ChangeOptions{}); !errors.Is(err, ErrConflict) {
		t.Errorf("delete: %v", err)
	}
	// one bad edit and nothing is saved
	good := Edit{Table: "customers", Kind: "update", Key: p.Rows[2].Key, Set: set("city", "Kano"), Was: rows[2]}
	dup := Edit{Table: "customers", Kind: "insert", Set: set("name", "x", "email", "c@example.com")}
	_, err = d.SaveEdits(ctx, []Edit{good, dup}, ChangeOptions{})
	if err == nil || err.Error() != "UNIQUE constraint failed: customers.email" {
		t.Errorf("got %v", err)
	}
	expect(t, d, "SELECT city FROM customers WHERE id = 3", `[[null]]`)
	if items, _ := d.History(); len(items) != 0 {
		t.Errorf("failed changes left %d entries", len(items))
	}
	files, _ := filepath.Glob(filepath.Join(d.o.Store.Dir(), "copies", "*", "*"))
	if len(files) != 0 {
		t.Errorf("failed changes left copies: %v", files)
	}
}

// Undo is a chain: several steps back, and back again
func TestUndoChain(t *testing.T) {
	for _, mode := range []string{UndoCopy, UndoRows} {
		t.Run(mode, func(t *testing.T) {
			d := open(t, shopSQL, func(o *Options) {
				if mode == UndoRows {
					o.Limits = config.Limits{Keep: 20, MaxBytes: 1, MaxTotal: 1 << 30}
				}
			})
			state := func() string {
				return get(t, d, "SELECT (SELECT json_group_array(json_array(id, name, city, balance, created_at)) FROM customers), (SELECT json_group_array(json_array(id, customer_id, body)) FROM notes)")
			}
			states := []string{state()}
			step := func(e ...Edit) {
				if s := save(t, d, e...); s.Undo != mode {
					t.Fatalf("undo is %s: %s", s.Undo, s.Reason)
				}
				states = append(states, state())
			}
			step(Edit{Table: "customers", Kind: "update", Key: &Key{Rowid: "1"}, Set: set("city", "Aba", "created_at", nil)})
			step(Edit{Table: "notes", Kind: "insert", Set: set("customer_id", 1, "body", "new")}, Edit{Table: "customers", Kind: "update", Key: &Key{Rowid: "2"}, Set: set("id", 20)}, Edit{Table: "orders", Kind: "delete", Key: &Key{Rowid: "11"}})
			step(Edit{Table: "customers", Kind: "delete", Key: &Key{Rowid: "3"}}) // two notes go with it
			step(Edit{Table: "customers", Kind: "update", Key: &Key{Rowid: "1"}, Set: set("city", "Jos")})
			var backs []int64
			for i := len(states) - 2; i >= 0; i-- {
				p, err := d.PlanBack(ctx, d.LastChange())
				if err != nil {
					t.Fatal(err)
				}
				if p.Copy != (mode == UndoCopy) || len(p.Undoes) != 1 || p.Others != "no" {
					t.Errorf("got %+v", p)
				}
				backs = append(backs, undo(t, d).ID)
				if got := state(); got != states[i] {
					t.Fatalf("after undoing to %d:\n got %s\nwant %s", i, got, states[i])
				}
			}
			if d.LastChange() != 0 {
				t.Errorf("head is %d", d.LastChange())
			}
			// reverse each undo
			for i := len(backs) - 1; i >= 0; i-- {
				if _, err := d.Back(ctx, backs[i], false); err != nil {
					t.Fatalf("reversing %d: %v", i, err)
				}
				if got := state(); got != states[len(states)-1-i] {
					t.Fatalf("after reversing %d:\n got %s\nwant %s", i, got, states[len(states)-1-i])
				}
			}
			// jump back to the start in one go
			items, _ := d.History()
			first := items[len(items)-1]
			if _, err := d.Back(ctx, first.ID, false); err != nil {
				t.Fatal(err)
			}
			if got := state(); got != states[0] {
				t.Errorf("got %s", got)
			}
		})
	}
}

func TestLinkedRowsAreMentioned(t *testing.T) {
	d := open(t, shopSQL)
	p, err := d.PlanEdits(ctx, []Edit{{Table: "customers", Kind: "delete", Key: &Key{Rowid: "3"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "2 rows of notes") {
		t.Errorf("got %q", p.Warnings)
	}
	if _, err := d.SaveEdits(ctx, []Edit{{Table: "customers", Kind: "delete", Key: &Key{Rowid: "2"}}}, ChangeOptions{}); err == nil || !strings.Contains(err.Error(), "link between tables") {
		t.Errorf("got %v", err)
	}
	gone := Edit{Table: "customers", Kind: "delete", Key: &Key{Rowid: "2"}}
	if p, err = d.PlanEdits(ctx, []Edit{gone}, nil); err != nil || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "1 row of orders still points") {
		t.Errorf("a row that stays: got %+v, %v", p, err)
	}
	both := []Edit{gone, {Table: "orders", Kind: "delete", Key: &Key{Rowid: "11"}}}
	if p, err = d.PlanEdits(ctx, both, nil); err != nil || len(p.Warnings) != 0 {
		t.Errorf("a row deleted with it: got %+v, %v", p, err)
	}
	save(t, d, both...)
	undo(t, d)
	links, err := d.Linked(ctx, "customers", &Key{Rowid: "3"})
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 || links[0].Table != "notes" || links[0].Count != 2 || links[1].Count != 0 {
		t.Errorf("got %+v", links)
	}
	if pg, _ := page(t, d, RowsQuery{Table: "notes", Filters: links[0].Filters}); len(pg.Rows) != 2 {
		t.Errorf("the link's filter gives %d rows", len(pg.Rows))
	}
}

// Going back must not silently drop what other programs wrote
func TestOtherProgramsWrites(t *testing.T) {
	for _, journal := range []string{"delete", "wal"} {
		t.Run(journal, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.sqlite")
			other, err := sql.Open("sqlite", state.FileURI(path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			if _, err := other.Exec("PRAGMA journal_mode=" + journal + ";" + shopSQL); err != nil {
				t.Fatal(err)
			}
			d := openAt(t, path, "")
			first := save(t, d, Edit{Table: "customers", Kind: "update", Key: &Key{Rowid: "1"}, Set: set("city", "Aba")})
			if _, err := other.Exec("INSERT INTO customers (name, email) VALUES ('app', 'app@example.com')"); err != nil {
				t.Fatal(err)
			}
			second := save(t, d, Edit{Table: "customers", Kind: "update", Key: &Key{Rowid: "1"}, Set: set("city", "Jos")})
			p, err := d.PlanBack(ctx, second.ID)
			if err != nil || p.Others != "no" {
				t.Errorf("second: %+v, %v", p, err)
			}
			p, err = d.PlanBack(ctx, first.ID)
			if err != nil || p.Others != "yes" || p.OthersAt == nil {
				t.Errorf("first: %+v, %v", p, err)
			}
			if _, err := d.Back(ctx, first.ID, false); !errors.Is(err, ErrOthersWrote) {
				t.Errorf("got %v", err)
			}
			b, err := d.Back(ctx, first.ID, true)
			if err != nil {
				t.Fatal(err)
			}
			expect(t, d, "SELECT count(*) FROM customers", `[[3]]`)
			// and the other program sees it too
			var n int
			if err := other.QueryRow("SELECT count(*) FROM customers").Scan(&n); err != nil || n != 3 {
				t.Errorf("the other program sees %d, %v", n, err)
			}
			if _, err := d.Back(ctx, b.ID, false); err != nil {
				t.Fatal(err)
			}
			expect(t, d, "SELECT count(*) FROM customers", `[[4]]`)
			var ok string
			if err := other.QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
				t.Errorf("integrity: %s %v", ok, err)
			}
		})
	}
}

// Between runs, dbman knows whether anyone else touched the file
func TestWatchedAcrossRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sqlite")
	st := store(t)
	run := func(f func(d *DB)) {
		d, err := Open(ctx, config.Connection{Type: config.SQLite, Path: path}, Options{Create: true, Store: st})
		if err != nil {
			t.Fatal(err)
		}
		f(d)
		d.Close()
	}
	var id int64
	run(func(d *DB) {
		must(t, d, shopSQL)
		id = save(t, d, Edit{Table: "customers", Kind: "update", Key: &Key{Rowid: "1"}, Set: set("city", "Aba")}).ID
	})
	run(func(d *DB) {
		if p, err := d.PlanBack(ctx, id); err != nil || p.Others != "no" {
			t.Errorf("untouched: %+v, %v", p, err)
		}
	})
	other, _ := sql.Open("sqlite", state.FileURI(path, nil))
	if _, err := other.Exec("INSERT INTO customers (name, email) VALUES ('app', 'app@example.com')"); err != nil {
		t.Fatal(err)
	}
	other.Close()
	run(func(d *DB) {
		if p, err := d.PlanBack(ctx, id); err != nil || p.Others != "unknown" {
			t.Errorf("touched: %+v, %v", p, err)
		}
	})
}

func TestSnapshotsAndLimits(t *testing.T) {
	d := open(t, shopSQL, func(o *Options) { o.Limits = config.Limits{Keep: 3, MaxBytes: 1 << 30, MaxTotal: 1 << 30} })
	mine, err := d.Snapshot(ctx, "before the experiment")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(mine.File); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("the copy is %v, %v", st.Mode(), err)
		}
	}
	for i := range 6 {
		save(t, d, Edit{Table: "customers", Kind: "update", Key: &Key{Rowid: "1"}, Set: set("balance", i)})
	}
	items, _ := d.History()
	if len(items) != 4 || items[3].ID != mine.ID || !items[3].Can {
		t.Fatalf("kept %d", len(items))
	}
	if _, err := d.Back(ctx, mine.ID, false); err != nil {
		t.Fatal(err)
	}
	expect(t, d, "SELECT balance FROM customers WHERE id = 1", `[[10]]`)
	if err := d.DeleteEntry(mine.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mine.File); !os.IsNotExist(err) {
		t.Error("the copy is still there")
	}
	if _, err := d.Snapshot(ctx, ""); err != nil {
		t.Fatal(err)
	}
	d.o.Limits.MaxTotal = d.o.Store.Kept() + 1
	if _, err := d.Snapshot(ctx, ""); err == nil || !strings.Contains(err.Error(), "delete one first") {
		t.Errorf("got %v", err)
	}
	d.o.Limits.MaxTotal = 1
	if _, err := d.Snapshot(ctx, ""); err == nil {
		t.Error("a snapshot over the total limit was taken")
	}
}

func TestReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sqlite")
	d := openAt(t, path, shopSQL)
	d.Close()
	d = openAt(t, path, "", func(o *Options) { o.ReadOnly = true })
	if _, err := d.SaveEdits(ctx, []Edit{{Table: "notes", Kind: "delete", Key: &Key{Rowid: "1"}}}, ChangeOptions{}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("got %v", err)
	}
	if _, err := d.Script(ctx, "DELETE FROM notes", 0, ChangeOptions{}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("got %v", err)
	}
	expect(t, d, "SELECT count(*) FROM notes", `[[3]]`)
}

// However it is written, SQL that changes something never runs as a query
func TestQueriesCantWrite(t *testing.T) {
	d := open(t, shopSQL)
	for _, q := range []string{
		"DELETE FROM notes", "/* SELECT */ DELETE FROM notes", "WITH x AS (SELECT 1) DELETE FROM notes",
		"SELECT 1; DELETE FROM notes", "PRAGMA user_version = 5", "PRAGMA user_version(5)", "VACUUM", "CREATE TABLE z (a)",
		"INSERT INTO notes (body) VALUES ('x') RETURNING id",
	} {
		if _, err := d.Query(ctx, q, 0); !errors.Is(err, ErrNeedsWrite) {
			t.Errorf("%s: %v", q, err)
		}
	}
	for _, q := range []string{"BEGIN", "COMMIT; DELETE FROM notes", "ATTACH 'x' AS y", "PRAGMA query_only = 0", "", "-- nothing"} {
		if _, err := d.Query(ctx, q, 0); err == nil || errors.Is(err, ErrNeedsWrite) {
			t.Errorf("%s: %v", q, err)
		}
		if _, err := d.Script(ctx, q, 0, ChangeOptions{}); err == nil {
			t.Errorf("script ran %q", q)
		}
	}
	// even if the check above missed one, the connection can't write
	s, err := d.e.console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.rollback()
	_, _ = s.exec(ctx, "PRAGMA query_only = 0")
	if _, err := s.exec(ctx, "DELETE FROM notes"); err == nil {
		t.Error("the console connection can write")
	}
	expect(t, d, "SELECT count(*) FROM notes", `[[3]]`)
	expect(t, d, "PRAGMA user_version", `[[0]]`)
}

func TestScripts(t *testing.T) {
	d := open(t, shopSQL)
	sql := `CREATE TRIGGER tr AFTER INSERT ON notes BEGIN
		UPDATE customers SET balance = CASE WHEN balance > 0 THEN balance + 1 ELSE 0 END WHERE id = NEW.customer_id;
		SELECT 'a;b';
	END;
	INSERT INTO notes (customer_id, body) VALUES (1, 'semi;colon');
	SELECT balance FROM customers WHERE id = 1;`
	run, err := d.Script(ctx, sql, 10, ChangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Results) != 3 || *run.Results[1].Affected != 1 || fmt.Sprint(run.Results[2].Rows) != "[[11]]" || run.Saved.Undo != UndoCopy {
		t.Errorf("got %+v", run)
	}
	_, err = d.Script(ctx, "DELETE FROM notes; SELECT nope", 10, ChangeOptions{})
	var se *ScriptError
	if !errors.As(err, &se) || se.N != 2 || se.Error() != "statement 2: no such column: nope" {
		t.Errorf("got %v", err)
	}
	expect(t, d, "SELECT count(*) FROM notes", `[[4]]`)
	undo(t, d)
	expect(t, d, "SELECT count(*) FROM notes", `[[3]]`)
	expect(t, d, "SELECT count(*) FROM sqlite_master WHERE type = 'trigger'", `[[0]]`)
	r, err := d.Query(ctx, "SELECT id FROM notes", 2)
	if err != nil || len(r.Results[0].Rows) != 2 || !r.Results[0].More {
		t.Errorf("got %+v, %v", r, err)
	}
	plan, err := d.Explain(ctx, "SELECT * FROM orders WHERE customer_id = 1")
	if err != nil || !strings.Contains(plan, "orders_customer") {
		t.Errorf("got %q, %v", plan, err)
	}
}

func TestFiltersSearchAndPaging(t *testing.T) {
	d := open(t, `CREATE TABLE f (id INTEGER PRIMARY KEY, n INTEGER, s TEXT, b BLOB, a)`)
	must(t, d, `INSERT INTO f VALUES (1, 5, '50% off', X'00', 1), (2, 10, 'x_y', NULL, '1'), (3, NULL, 'O''Brien', X'41', NULL), (4, -3, 'xay', NULL, 2.5)`)
	for _, c := range []struct {
		q    RowsQuery
		want string
	}{
		{RowsQuery{Search: "%"}, "[1]"},
		{RowsQuery{Search: "_"}, "[2]"},
		{RowsQuery{Search: "o'b"}, "[3]"},
		{RowsQuery{Search: "A"}, "[4]"},
		{RowsQuery{Filters: []Filter{{Column: "n", Op: ">", Value: "9"}}}, "[2]"},
		{RowsQuery{Filters: []Filter{{Column: "n", Op: "null"}}}, "[3]"},
		{RowsQuery{Filters: []Filter{{Column: "n", Op: "notnull"}, {Column: "s", Op: "starts", Value: "x"}}, Sort: "n", Desc: true}, "[2 4]"},
		{RowsQuery{Filters: []Filter{{Column: "s", Op: "=", Value: "O'Brien"}}}, "[3]"},
		{RowsQuery{Filters: []Filter{{Column: "a", Op: "=", Value: "1"}}}, "[1]"},
		{RowsQuery{Sort: "n"}, "[3 4 1 2]"},
		{RowsQuery{Limit: 2, Offset: 2}, "[3 4]"},
	} {
		c.q.Table = "f"
		p, err := d.Rows(ctx, c.q)
		if err != nil {
			t.Errorf("%+v: %v", c.q, err)
			continue
		}
		var ids []any
		for _, r := range p.Rows {
			ids = append(ids, r.Cells[0])
		}
		if fmt.Sprint(ids) != c.want {
			t.Errorf("%+v: got %v, want %s", c.q, ids, c.want)
		}
	}
	if p, _ := page(t, d, RowsQuery{Table: "f", Limit: 2}); p.Total == nil || *p.Total != 4 {
		t.Errorf("total %v", p.Total)
	}
	if _, err := d.Rows(ctx, RowsQuery{Table: "f", Filters: []Filter{{Column: `n" OR 1=1 --`, Op: "null"}}}); err == nil {
		t.Error("an unknown column was accepted")
	}
	if _, err := d.Rows(ctx, RowsQuery{Table: "f", Filters: []Filter{{Column: "n", Op: ">", Value: "abc"}}}); err == nil {
		t.Error("compared a number with text")
	}
}

func TestOddTables(t *testing.T) {
	d := open(t, `
		CREATE TABLE "we""ird ta'ble" ("col ""x""" TEXT, "select" INTEGER);
		CREATE TABLE nokey (a TEXT);
		CREATE TABLE wr (a TEXT, b INTEGER, v TEXT, PRIMARY KEY (a, b)) WITHOUT ROWID;
		CREATE TABLE gen (id INTEGER PRIMARY KEY, a INTEGER, b INTEGER GENERATED ALWAYS AS (a * 2) VIRTUAL);
		CREATE VIEW vw AS SELECT * FROM nokey;
		CREATE TABLE textpk (id TEXT PRIMARY KEY, rowid TEXT);
		INSERT INTO "we""ird ta'ble" VALUES ('v', 1);
		INSERT INTO nokey VALUES ('a'), ('a');
		INSERT INTO wr VALUES ('k', 9007199254740993, 'v');
		INSERT INTO gen (a) VALUES (4);
		INSERT INTO textpk VALUES (NULL, 'x'), ('k', 'y')`)
	for _, c := range []struct {
		table, col string
		row        int
		sql        string
	}{
		{`we"ird ta'ble`, `col "x"`, 0, `UPDATE "we""ird ta'ble" SET "col ""x""" = 'new' WHERE rowid = 1;`},
		{"nokey", "a", 1, `UPDATE "nokey" SET "a" = 'new' WHERE rowid = 2;`},
		{"wr", "v", 0, `UPDATE "wr" SET "v" = 'new' WHERE "a" = 'k' AND "b" = 9007199254740993;`},
		{"textpk", "rowid", 0, `UPDATE "textpk" SET "rowid" = 'new' WHERE _rowid_ = 1;`},
	} {
		p, rows := page(t, d, RowsQuery{Table: c.table})
		s := save(t, d, Edit{Table: c.table, Kind: "update", Key: p.Rows[c.row].Key, Set: set(c.col, "new"), Was: rows[c.row]})
		if s.SQL[0] != c.sql {
			t.Errorf("got  %s\nwant %s", s.SQL[0], c.sql)
		}
	}
	expect(t, d, "SELECT a FROM nokey", `[["a"],["new"]]`)
	if _, err := d.SaveEdits(ctx, []Edit{{Table: "gen", Kind: "update", Key: &Key{Rowid: "1"}, Set: set("b", 1)}}, ChangeOptions{}); err == nil {
		t.Error("wrote a generated column")
	}
	if _, err := d.SaveEdits(ctx, []Edit{{Table: "vw", Kind: "insert", Set: set("a", 1)}}, ChangeOptions{}); err == nil || !strings.Contains(err.Error(), "view") {
		t.Errorf("got %v", err)
	}
	sc, err := d.Schema(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if v := sc.Table("vw"); v.Editable || v.Rows != nil {
		t.Errorf("got %+v", v)
	}
	if g := sc.Table("gen").Column("b"); g == nil || !g.Generated {
		t.Errorf("got %+v", g)
	}
	if n := sc.Table("nokey"); *n.Rows != 2 || !n.Editable {
		t.Errorf("got %+v", n)
	}
}

func TestOpenRefuses(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.sqlite")
	_ = os.WriteFile(bad, []byte(strings.Repeat("this is not a database ", 50)), 0o644)
	for path, want := range map[string]string{
		bad:                                 "not a SQLite database",
		dir:                                 "is a folder",
		filepath.Join(dir, "none.sqlite"):   "doesn't exist",
		filepath.Join(dir, "no", "x.sqlit"): "doesn't exist",
	} {
		_, err := Open(ctx, config.Connection{Type: config.SQLite, Path: path}, Options{})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", path, err)
		}
	}
	if len(openFiles.n) != 0 {
		t.Errorf("still marked open: %v", openFiles.n)
	}
}
