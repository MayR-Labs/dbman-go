package db

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

func alter(t *testing.T, d *DB, op Op) *Saved {
	t.Helper()
	p, err := d.PlanStructure(ctx, op)
	if err != nil {
		t.Fatalf("%+v: %v", op, err)
	}
	s, err := d.Structure(ctx, op, ChangeOptions{Expect: p.Hash})
	if err != nil {
		t.Fatalf("%+v: %v", op, err)
	}
	return s
}

func TestStructure(t *testing.T) {
	d := open(t, shopSQL+`CREATE TRIGGER stamp AFTER INSERT ON orders BEGIN UPDATE orders SET total = 1 WHERE id = NEW.id; END;`)
	dump := func() string {
		return get(t, d, "SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY name") + get(t, d, "SELECT rowid, * FROM orders")
	}
	ops := []struct {
		op  Op
		sql []string
	}{
		{Op{Op: CreateTable, Table: "tags", Columns: []NewColumn{
			{Name: "id", Type: "INTEGER", PK: true}, {Name: "name", Type: "TEXT", NotNull: true, Unique: true, Default: "it's"},
			{Name: "order_id", Type: "INTEGER", To: "orders", OnDelete: "CASCADE"}, {Name: "at", Type: "DATETIME", Default: "CURRENT_TIMESTAMP"},
		}}, []string{"CREATE TABLE \"tags\" (\n  \"id\" INTEGER PRIMARY KEY,\n  \"name\" TEXT NOT NULL UNIQUE DEFAULT 'it''s',\n  \"order_id\" INTEGER,\n  \"at\" DATETIME DEFAULT CURRENT_TIMESTAMP,\n  FOREIGN KEY (\"order_id\") REFERENCES \"orders\" (\"id\") ON DELETE CASCADE\n);"}},
		{Op{Op: AddColumn, Table: "orders", Columns: []NewColumn{{Name: "note", Type: "TEXT", NotNull: true, Default: "none"}}}, []string{`ALTER TABLE "orders" ADD COLUMN "note" TEXT NOT NULL DEFAULT 'none';`}},
		{Op{Op: RenameColumn, Table: "orders", Column: "note", Name: "remark"}, []string{`ALTER TABLE "orders" RENAME COLUMN "note" TO "remark";`}},
		{Op{Op: CreateIndex, Table: "orders", Name: "by_status", On: []string{"status", "total"}}, []string{`CREATE INDEX "by_status" ON "orders" ("status", "total");`}},
		{Op{Op: DropIndex, Table: "orders", Name: "by_status"}, []string{`DROP INDEX "by_status";`}},
		{Op{Op: DropColumn, Table: "orders", Column: "remark"}, []string{`ALTER TABLE "orders" DROP COLUMN "remark";`}},
		{Op{Op: AddLink, Table: "orders", On: []string{"status"}, To: "customers", ToCols: []string{"email"}}, nil},
		{Op{Op: RenameTable, Table: "tags", Name: "labels"}, []string{`ALTER TABLE "tags" RENAME TO "labels";`}},
		{Op{Op: DropTable, Table: "labels"}, []string{`DROP TABLE "labels";`}},
	}
	must(t, d, "INSERT INTO customers (id, name, email) VALUES (50, 'p', 'pending'), (51, 'q', 'paid')")
	states := []string{dump()}
	for _, o := range ops {
		s := alter(t, d, o.op)
		if o.sql != nil && !reflect.DeepEqual(s.SQL, o.sql) {
			t.Errorf("%s:\n got %q\nwant %q", o.op.Op, s.SQL, o.sql)
		}
		if s.Undo != UndoCopy {
			t.Errorf("%s: undo is %s", o.op.Op, s.Undo)
		}
		states = append(states, dump())
	}
	sc, _ := d.Schema(ctx, true)
	o := sc.Table("orders")
	if len(o.FKs) != 2 || len(o.Triggers) != 1 || *o.Rows != 2 {
		t.Errorf("after the rebuild: %+v", o)
	}
	expect(t, d, "SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'orders'", `[["orders_customer"]]`)
	// and the links work
	if _, err := d.Structure(ctx, Op{Op: DropLink, Table: "orders", On: []string{"status"}, To: "customers"}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	sc, _ = d.Schema(ctx, false)
	if fk := sc.Table("orders").FKs; len(fk) != 1 || fk[0].Columns[0] != "customer_id" {
		t.Errorf("got %+v", fk)
	}
	undo(t, d)
	for i := len(states) - 2; i >= 0; i-- {
		undo(t, d)
		if got := dump(); got != states[i] {
			t.Fatalf("undoing %s:\n got %s\nwant %s", ops[i].op.Op, got, states[i])
		}
	}
}

func TestDropAndEmptyWarn(t *testing.T) {
	d := open(t, shopSQL)
	p, err := d.PlanStructure(ctx, Op{Op: DropTable, Table: "notes"})
	if err != nil || len(p.Warnings) == 0 || !strings.Contains(p.Warnings[0], "3 rows") {
		t.Errorf("got %+v, %v", p, err)
	}
	p, err = d.PlanStructure(ctx, Op{Op: DropTable, Table: "customers"})
	if err != nil || len(p.Warnings) != 3 || !strings.Contains(strings.Join(p.Warnings, "\n"), "2 rows of orders point to this table") {
		t.Errorf("got %+v, %v", p, err)
	}
	if _, err := d.Structure(ctx, Op{Op: DropTable, Table: "customers"}, ChangeOptions{}); err == nil {
		t.Error("dropped a table others need")
	}
	before := get(t, d, "SELECT * FROM notes")
	s := alter(t, d, Op{Op: EmptyTable, Table: "notes"})
	if s.SQL[0] != `DELETE FROM "notes";` {
		t.Errorf("got %q", s.SQL)
	}
	expect(t, d, "SELECT count(*) FROM notes", `[[0]]`)
	undo(t, d)
	if get(t, d, "SELECT * FROM notes") != before {
		t.Error("undo didn't bring the rows back")
	}
}

func TestStructureChecks(t *testing.T) {
	d := open(t, shopSQL)
	for _, op := range []Op{
		{Op: "nope", Table: "notes"},
		{Op: DropTable, Table: "none"},
		{Op: CreateTable, Table: "notes", Columns: []NewColumn{{Name: "a", Type: "TEXT"}}},
		{Op: CreateTable, Table: "", Columns: []NewColumn{{Name: "a", Type: "TEXT"}}},
		{Op: CreateTable, Table: "sqlite_x", Columns: []NewColumn{{Name: "a", Type: "TEXT"}}},
		{Op: CreateTable, Table: "x"},
		{Op: CreateTable, Table: "x", Columns: []NewColumn{{Name: "a", Type: "TEXT); DROP TABLE notes; --"}}},
		{Op: AddColumn, Table: "notes", Columns: []NewColumn{{Name: "body", Type: "TEXT"}}},
		{Op: RenameColumn, Table: "notes", Column: "body", Name: "id"},
		{Op: DropColumn, Table: "notes", Column: "none"},
		{Op: AddLink, Table: "notes", On: []string{"body"}, To: "none"},
		{Op: DropLink, Table: "notes", On: []string{"body"}, To: "customers"},
		{Op: CreateIndex, Table: "notes", Name: "orders_customer", On: []string{"body"}},
	} {
		if p, err := d.PlanStructure(ctx, op); err == nil {
			t.Errorf("%+v was accepted: %+v", op, p.Statements)
		}
	}
}

func TestSplit(t *testing.T) {
	for _, c := range []struct {
		kind, sql string
		want      []string
	}{
		{"sqlite", "a; b ;; c", []string{"a", "b", "c"}},
		{"sqlite", "-- x;\nselect ';' ; /* ; */", []string{"select ';'"}},
		{"sqlite", `select "a;b", [c;d], ` + "`e;f`; x", []string{`select "a;b", [c;d], ` + "`e;f`", "x"}},
		{"sqlite", "create trigger t after insert on a begin select case when 1 then 2 end; end; x", []string{"create trigger t after insert on a begin select case when 1 then 2 end; end", "x"}},
		{"pgsql", "create function f() as $$ a; b $$; select $x$;$x$; select 'it''s;', E'\\';'; y", []string{"create function f() as $$ a; b $$", "select $x$;$x$", "select 'it''s;', E'\\';'", "y"}},
		{"pgsql", "select $1; /* a /* ; */ ; */ select 2", []string{"select $1", "select 2"}},
		{"mysql", "select 'a\\';b'; # c;\nselect 2 -- d;\n; select 5--1", []string{"select 'a\\';b'", "select 2", "select 5--1"}},
		{"mysql", "/*!40101 SET NAMES utf8 */; /*!50003 CREATE TRIGGER a BEFORE INSERT ON b FOR EACH ROW BEGIN SET NEW.x = 1; END */; select 1", []string{"/*!40101 SET NAMES utf8 */", "/*!50003 CREATE TRIGGER a BEFORE INSERT ON b FOR EACH ROW BEGIN SET NEW.x = 1; END */", "select 1"}},
		{"mysql", "CREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 1; END IF; WHILE 0 DO SELECT 2; END WHILE; END; select 1", []string{"CREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 1; END IF; WHILE 0 DO SELECT 2; END WHILE; END", "select 1"}},
		{"sqlite", "CREATE TABLE event (begin TEXT, trigger TEXT); select 1", []string{"CREATE TABLE event (begin TEXT, trigger TEXT)", "select 1"}},
		{"sqlite", "CREATE TABLE a (trigger TEXT, begin TEXT); select 1", []string{"CREATE TABLE a (trigger TEXT, begin TEXT)", "select 1"}},
	} {
		var got []string
		for _, s := range split(c.sql, c.kind) {
			got = append(got, s.SQL)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s\n got %q\nwant %q", c.sql, got, c.want)
		}
	}
}

func TestExportAndImport(t *testing.T) {
	d := open(t, `CREATE TABLE e (id INTEGER PRIMARY KEY, name TEXT, n REAL, b BLOB, big INTEGER);
		INSERT INTO e VALUES (1, 'a "quoted", one', 1.5, X'00ff', 9007199254740993), (2, NULL, 2, NULL, NULL), (3, 'line
break', NULL, NULL, 0)`)
	out := func(format string) string {
		var b bytes.Buffer
		if n, err := d.Export(ctx, &b, RowsQuery{Table: "e"}, format); err != nil || n != 3 {
			t.Fatalf("%s: %d, %v", format, n, err)
		}
		return b.String()
	}
	csv := out("csv")
	if want := "id,name,n,b,big\n1,\"a \"\"quoted\"\", one\",1.5,"; !strings.HasPrefix(csv, want) {
		t.Errorf("got %q", csv)
	}
	js := out("json")
	if !strings.Contains(js, `"big": 9007199254740993`) || !json.Valid([]byte(js)) {
		t.Errorf("got %s", js)
	}
	before := get(t, d, "SELECT * FROM e")

	// the SQL rebuilds the table elsewhere
	d2 := open(t, out("sql"))
	if got := get(t, d2, "SELECT * FROM e"); got != before {
		t.Errorf("sql: got %s, want %s", got, before)
	}
	for _, format := range []string{"json"} {
		must(t, d, "DELETE FROM e")
		data, err := ReadData(strings.NewReader(out2(t, d2, format)), "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Import(ctx, Import{Table: "e", Source: "e." + format}, data, ChangeOptions{}); err != nil {
			t.Fatal(err)
		}
		if got := get(t, d, "SELECT * FROM e"); got != before {
			t.Errorf("%s: got %s, want %s", format, got, before)
		}
		undo(t, d)
		expect(t, d, "SELECT count(*) FROM e", "[[0]]")
	}
}

func out2(t *testing.T, d *DB, format string) string {
	t.Helper()
	var b bytes.Buffer
	if _, err := d.Export(ctx, &b, RowsQuery{Table: "e"}, format); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestImportCSV(t *testing.T) {
	for _, rowsMode := range []bool{false, true} {
		d := open(t, shopSQL, func(o *Options) {
			if rowsMode {
				o.Limits = config.Limits{Keep: 20, MaxBytes: 1, MaxTotal: 1 << 30}
			}
		})
		data, err := ReadData(strings.NewReader("\xef\xbb\xbfName;E-mail;Balance;Extra\nIfeoma;i@example.com;;x\nSeyi;s@example.com;40;y\n"), "")
		if err != nil {
			t.Fatal(err)
		}
		plan, err := d.PlanImport(ctx, Import{Table: "customers"}, data)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Map["Name"] != "name" || plan.Map["E-mail"] != "email" || plan.Map["Extra"] != "" || len(plan.Problems) != 0 || plan.Rows != 2 {
			t.Fatalf("got %+v", plan)
		}
		s, err := d.Import(ctx, Import{Table: "customers", Source: "people.csv"}, data, ChangeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if s.What != "Imported 2 rows into customers from people.csv" {
			t.Errorf("got %q", s.What)
		}
		expect(t, d, "SELECT name, balance FROM customers WHERE id > 3", `[["Ifeoma",0],["Seyi",40]]`)
		undo(t, d)
		expect(t, d, "SELECT count(*) FROM customers", `[[3]]`)

		bad, _ := ReadData(strings.NewReader("name,balance\nx,lots\n"), "csv")
		plan, err = d.PlanImport(ctx, Import{Table: "customers"}, bad)
		if err != nil || len(plan.Problems) != 2 {
			t.Errorf("got %+v, %v", plan, err)
		}
		if _, err := d.Import(ctx, Import{Table: "customers"}, bad, ChangeOptions{}); err == nil {
			t.Error("imported a bad file")
		}
	}
}

func TestImportNewTable(t *testing.T) {
	d := open(t, "")
	data, err := ReadData(strings.NewReader("Full Name,Phone,Age,Joined,Active,Score\nAda,08001234567,30,2026-01-02,true,1.5\nTunde,08007654321,,2026-02-03,false,2\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := d.Import(ctx, Import{Table: "people", Create: true}, data, ChangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := "CREATE TABLE \"people\" (\n  \"id\" INTEGER PRIMARY KEY,\n  \"full_name\" TEXT NOT NULL,\n  \"phone\" TEXT NOT NULL,\n  \"age\" INTEGER,\n  \"joined\" DATE NOT NULL,\n  \"active\" BOOLEAN NOT NULL,\n  \"score\" REAL NOT NULL\n);"
	if s.SQL[0] != want {
		t.Errorf("got %s", s.SQL[0])
	}
	expect(t, d, "SELECT * FROM people", `[[1,"Ada","08001234567",30,"2026-01-02",1,{"t":"real","v":"1.5"}],[2,"Tunde","08007654321",null,"2026-02-03",0,{"t":"real","v":"2.0"}]]`)
	undo(t, d)
	expect(t, d, "SELECT count(*) FROM sqlite_master", `[[0]]`)
}

func TestImportManyRows(t *testing.T) {
	d := open(t, "")
	var b strings.Builder
	for i := range 12000 {
		fmt.Fprintf(&b, "{\"id\": %d, \"v\": \"row %d\", \"nested\": {\"a\": [1, 2]}}\n", i+1, i)
	}
	data, err := ReadData(strings.NewReader(b.String()), "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := d.Import(ctx, Import{Table: "big", Create: true}, data, ChangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.SQL) > 10 {
		t.Errorf("the history keeps %d statements", len(s.SQL))
	}
	expect(t, d, "SELECT count(*), max(id), min(nested) FROM big", `[[12000,12000,"{\"a\":[1,2]}"]]`)
	undo(t, d)
}

func TestReadDataErrors(t *testing.T) {
	for in, want := range map[string]string{
		"":                 "empty",
		"a,a\n1,2":         "two columns",
		"a,b\n1,2,3":       "line 2 has 3 values",
		"a\n\xff":          "UTF-8",
		`[1, 2]`:           "list of objects",
		`[{"a": 1}, {"a"`:  "can't be read",
		`{"a": 1} garbage`: "can't be read",
	} {
		if _, err := ReadData(strings.NewReader(in), ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestTooLargeToCopy(t *testing.T) {
	d := open(t, shopSQL, func(o *Options) { o.Limits = config.Limits{Keep: 20, MaxBytes: 1, MaxTotal: 1 << 30} })
	p, err := d.PlanStructure(ctx, Op{Op: DropTable, Table: "notes"})
	if err != nil || p.Undo != UndoNone || p.Reason == "" {
		t.Errorf("got %+v, %v", p, err)
	}

	run, err := d.Script(ctx, "UPDATE notes SET body = 'x'", 0, ChangeOptions{})
	if err != nil || run.Saved.Undo != UndoNone {
		t.Errorf("got %+v, %v", run, err)
	}
	files, _ := filepath.Glob(filepath.Join(d.o.Store.Dir(), "copies", "*", "*"))
	if len(files) != 0 {
		t.Errorf("copies: %v", files)
	}
}
