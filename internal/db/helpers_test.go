package db

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

var ctx = context.Background()

const shopSQL = `
CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL, email TEXT NOT NULL UNIQUE, city TEXT, balance INTEGER NOT NULL DEFAULT 0, created_at DATETIME);
CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers (id), status TEXT NOT NULL DEFAULT 'pending', total REAL);
CREATE TABLE notes (id INTEGER PRIMARY KEY, customer_id INTEGER REFERENCES customers (id) ON DELETE CASCADE, body TEXT);
CREATE INDEX orders_customer ON orders (customer_id);
INSERT INTO customers VALUES (1, 'Adaeze', 'a@example.com', 'Enugu', 10, '2026-03-02 01:15:00'), (2, 'Tunde', 'b@example.com', 'Lagos', 20, NULL), (3, 'Zainab', 'c@example.com', NULL, 30, '2026-05-01');
INSERT INTO orders VALUES (10, 1, 'paid', 5.5), (11, 2, 'pending', 7);
INSERT INTO notes VALUES (1, 3, 'x'), (2, 3, 'y'), (3, 1, 'z');
`

func store(t *testing.T) *state.Store {
	t.Helper()
	s, err := state.Open(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// open makes a new SQLite database with setup already run
func open(t *testing.T, setup string, change ...func(*Options)) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "it's a #1 test%20.sqlite")
	return openAt(t, path, setup, change...)
}

func openAt(t *testing.T, path, setup string, change ...func(*Options)) *DB {
	t.Helper()
	o := Options{Create: true, Store: store(t)}
	for _, f := range change {
		f(&o)
	}
	d, err := Open(ctx, config.Connection{Name: "t", Type: config.SQLite, Path: path}, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if setup != "" {
		must(t, d, setup)
	}
	return d
}

// must runs SQL outside dbman's history
func must(t *testing.T, d *DB, sql string) {
	t.Helper()
	for _, st := range split(sql, d.Type()) {
		s, err := d.e.write(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.exec(ctx, st.SQL); err != nil {
			s.rollback()
			t.Fatalf("%s: %v", st.SQL, err)
		}
		if err := s.commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// get runs a query and returns its rows as JSON
func get(t *testing.T, d *DB, sql string) string {
	t.Helper()
	r, err := d.Query(ctx, sql, 0)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	b, _ := json.Marshal(r.Results[0].Rows)
	return string(b)
}

func expect(t *testing.T, d *DB, sql, want string) {
	t.Helper()
	if got := get(t, d, sql); !jsonEqual([]byte(got), []byte(want)) {
		t.Errorf("%s\n got %s\nwant %s", sql, got, want)
	}
}

// page loads rows as the UI would: through JSON
func page(t *testing.T, d *DB, q RowsQuery) (Page, []map[string]json.RawMessage) {
	t.Helper()
	p, err := d.Rows(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Rows []struct {
			Key   *Key              `json:"key"`
			Cells []json.RawMessage `json:"cells"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	out := *p
	rows := make([]map[string]json.RawMessage, len(wire.Rows))
	for i, r := range wire.Rows {
		out.Rows[i].Key = r.Key
		rows[i] = map[string]json.RawMessage{}
		for j, c := range r.Cells {
			rows[i][p.Columns[j]] = c
		}
	}
	return out, rows
}

func set(kv ...any) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = raw(kv[i+1])
	}
	return m
}

func save(t *testing.T, d *DB, edits ...Edit) *Saved {
	t.Helper()
	s, err := d.SaveEdits(ctx, edits, ChangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func undo(t *testing.T, d *DB) *Saved {
	t.Helper()
	s, err := d.Back(ctx, d.LastChange(), false)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
