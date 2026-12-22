package seed

import (
	"context"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
)

var ctx = context.Background()

func open(t *testing.T, sql string) *db.DB {
	t.Helper()
	d, err := db.Open(ctx, config.Connection{Name: "t", Type: config.SQLite, Path: filepath.Join(t.TempDir(), "t.sqlite")}, db.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if _, err := d.Script(ctx, sql, 10, db.ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	return d
}

func rows(t *testing.T, d *db.DB, sql string) [][]any {
	t.Helper()
	r, err := d.Query(ctx, sql, 10_000)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return r.Results[0].Rows
}

func one(t *testing.T, d *db.DB, sql string) any { t.Helper(); return rows(t, d, sql)[0][0] }

const shop = `
CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL, email VARCHAR(40) NOT NULL UNIQUE, phone TEXT, bank_name TEXT, account_number TEXT, city TEXT, status TEXT NOT NULL CHECK (status IN ('new', 'it''s old')), is_active BOOLEAN NOT NULL DEFAULT 1, balance DECIMAL(6,2) NOT NULL, dob DATE, created_at DATETIME NOT NULL, updated_at DATETIME, code CHAR(4) NOT NULL);
CREATE TABLE categories (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES categories (id), name TEXT NOT NULL UNIQUE, slug TEXT);
CREATE TABLE products (sku TEXT PRIMARY KEY, category_id INTEGER NOT NULL REFERENCES categories, name TEXT NOT NULL, price INTEGER NOT NULL, notes TEXT);
CREATE TABLE orders (id INTEGER PRIMARY KEY AUTOINCREMENT, customer_id INTEGER NOT NULL REFERENCES customers (id), total INTEGER NOT NULL, placed_at DATETIME, double INTEGER GENERATED ALWAYS AS (total * 2) VIRTUAL);
CREATE TABLE order_items (order_id INTEGER NOT NULL REFERENCES orders (id), sku TEXT NOT NULL REFERENCES products (sku), quantity INTEGER NOT NULL, PRIMARY KEY (order_id, sku));
CREATE TABLE profiles (customer_id INTEGER PRIMARY KEY REFERENCES customers (id), bio TEXT);
CREATE TABLE schema_migrations (version TEXT PRIMARY KEY);
CREATE VIEW v AS SELECT * FROM orders;
INSERT INTO customers (id, name, email, status, balance, created_at, code) VALUES (100, 'Kept', 'kept@example.com', 'new', 1, '2026-01-01', 'AAAA');
`

func TestSeed(t *testing.T) {
	d := open(t, shop)
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	made, err := Plan(ctx, d, Options{Rows: 60, Seed: 5, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Plan(ctx, d, Options{Rows: 60, Seed: 5, Now: now}); err != nil || !reflect.DeepEqual(made, again) {
		t.Errorf("the same seed gave other data (%v)", err)
	}
	if len(made.Notes) != 1 || !strings.Contains(made.Notes[0], "schema_migrations") {
		t.Errorf("got %q", made.Notes)
	}
	if _, err := d.InsertAll(ctx, "seed", made.Inserts); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int64{"customers": 61, "categories": 60, "products": 60, "orders": 60, "order_items": 60, "profiles": 60, "schema_migrations": 0} {
		if got := one(t, d, "SELECT COUNT(*) FROM "+table); got != want {
			t.Errorf("%s has %v rows, not %d", table, got, want)
		}
	}
	if bad := rows(t, d, "SELECT * FROM pragma_foreign_key_check"); len(bad) != 0 {
		t.Errorf("%d links are broken: %v", len(bad), bad[0])
	}
	none := func(what, where string) {
		t.Helper()
		if n := one(t, d, "SELECT COUNT(*) FROM "+where); n != int64(0) {
			t.Errorf("%s: %v rows", what, n)
		}
	}
	none("ids after the existing one", "customers WHERE id < 100")
	none("emails", "customers WHERE email NOT LIKE '%@example.com' OR length(email) > 40")
	none("a value outside the CHECK", "customers WHERE status NOT IN ('new', 'it''s old')")
	none("balances over the column's precision", "customers WHERE balance >= 10000 OR balance < 0")
	none("times", "customers WHERE created_at > '2026-12-22 10:00:00' OR updated_at < created_at")
	none("names without their email", "customers WHERE id > 100 AND name GLOB '[A-Z]*' AND lower(substr(name, 1, 2)) <> substr(email, 1, 2) AND name NOT LIKE '%ü%'")
	none("codes", "customers WHERE length(code) <> 4")
	if roots, all := one(t, d, "SELECT COUNT(*) FROM categories WHERE parent_id IS NULL"), int64(60); roots == int64(0) || roots == all {
		t.Errorf("%v of %d categories are at the top", roots, all)
	}
	phone := regexp.MustCompile(`^(0800555\d{4}|\+1\d{3}55501\d{2})$`)
	banks := map[any]bool{}
	for _, r := range rows(t, d, "SELECT phone, bank_name, account_number FROM customers WHERE id > 100") {
		if r[0] != nil && !phone.MatchString(r[0].(string)) {
			t.Errorf("phone %v could be someone's", r[0])
		}
		banks[r[1]] = true
		if s := r[2].(string); len(s) != 10 || !strings.HasPrefix(s, "0000") {
			t.Errorf("account number %q", s)
		}
	}
	if len(banks) < 4 {
		t.Errorf("only these banks: %v", banks)
	}
}

func TestSeedEdges(t *testing.T) {
	d := open(t, `
CREATE TABLE parents (id INTEGER PRIMARY KEY, name TEXT);
CREATE TABLE children (id INTEGER PRIMARY KEY, parent_id INTEGER NOT NULL REFERENCES parents (id));
CREATE TABLE flags (code TEXT PRIMARY KEY CHECK (code IN ('a', 'b', 'c')));
CREATE TABLE raw (id INTEGER PRIMARY KEY, bytes BLOB NOT NULL);
CREATE TABLE jobs (id INTEGER PRIMARY KEY, stage TEXT);
`+strings.Repeat("INSERT INTO jobs (stage) VALUES ('cutting'), ('sewing');\n", 8))
	for _, c := range []struct {
		o    Options
		want string
	}{
		{Options{Rows: 5, Tables: []string{"children"}}, "links to parents, which is empty"},
		{Options{Rows: 5, Tables: []string{"raw"}}, "can't make up values for bytes"},
		{Options{Rows: 5, Tables: []string{"nope"}}, "no table named"},
		{Options{Rows: 0}, "from 1 to"},
		{Options{Rows: 5, Locale: "mars"}, "the locale is one of"},
	} {
		if _, err := Plan(ctx, d, c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: got %v", c.o, err)
		}
	}
	made, err := Plan(ctx, d, Options{Rows: 10, Tables: []string{"flags", "jobs"}})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(made.Inserts[0].Rows) + len(made.Inserts[1].Rows); n != 13 {
		t.Errorf("made %d rows, not 3 flags and 10 jobs", n)
	}
	if len(made.Notes) != 1 || !strings.Contains(made.Notes[0], "3 of 10") {
		t.Errorf("got %q", made.Notes)
	}
	for _, in := range made.Inserts {
		if in.Table != "jobs" {
			continue
		}
		for _, r := range in.Rows {
			if s := r[1].V; s != "cutting" && s != "sewing" {
				t.Errorf("stage %q isn't one the table has", s)
			}
		}
	}
}

func TestAllowed(t *testing.T) {
	for sql, want := range map[string][]string{
		`CREATE TABLE t (a TEXT CHECK (a IN ('x', 'y''s')))`:                                                       {"x", "y's"},
		"CREATE TABLE t (a int, CHECK (`a` in (1, 2)))":                                                            {"1", "2"},
		`CONSTRAINT c CHECK (((a)::text = ANY ((ARRAY['x'::character varying, 'y'::character varying])::text[])))`: {"x", "y"},
		`CREATE TABLE t (b TEXT CHECK (b IN ('x')))`:                                                               nil,
	} {
		if got := allowed(sql, "a"); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %q", sql, got)
		}
	}
}
