package diff

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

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

const base = `
CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL, big INTEGER, photo BLOB);
INSERT INTO people VALUES (1, 'Ada', 9007199254740993, x'00'), (2, 'Tunde', NULL, x'01'), (3, 'Zainab', 5, NULL);
CREATE TABLE log (line TEXT, n REAL);
INSERT INTO log VALUES ('a', 1), ('a', 1), ('b', 2);
CREATE INDEX by_name ON people (name);
CREATE VIEW names AS SELECT name FROM people;
`

func TestSame(t *testing.T) {
	a, b := open(t, base), open(t, base)
	r, err := Compare(ctx, a, b, Options{Examples: 5})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Same || len(r.Tables) != 0 {
		t.Errorf("got %+v", r)
	}
}

func text(r *Result) string {
	var b strings.Builder
	for _, t := range r.Tables {
		fmt.Fprintf(&b, "%s only=%q +%d -%d ~%d %s\n", t.Name, t.Only, t.Added, t.Removed, t.Changed, t.Note)
		if t.Rows != nil {
			fmt.Fprintf(&b, "  %d rows\n", *t.Rows)
		}
		for _, c := range t.Schema {
			fmt.Fprintf(&b, "  %s %s: %q %q\n", c.What, c.Name, c.A, c.B)
		}
		for _, e := range t.Examples {
			fmt.Fprintf(&b, "  %s %s %v\n", e.Kind, e.Key, e.Values)
		}
	}
	return b.String()
}

func TestCompare(t *testing.T) {
	a := open(t, base+"CREATE TABLE old (x); INSERT INTO old VALUES (1), (2);")
	b := open(t, base+`
UPDATE people SET big = 9007199254740992 WHERE id = 1;
DELETE FROM people WHERE id = 2;
INSERT INTO people VALUES (4, 'Efe', 1, NULL);
ALTER TABLE people ADD COLUMN city TEXT DEFAULT 'Lagos';
DELETE FROM log WHERE rowid = 1;
INSERT INTO log VALUES ('c', 3);
DROP INDEX by_name;
CREATE UNIQUE INDEX by_name ON people (name);
DROP VIEW names;
CREATE VIEW names AS SELECT upper(name) AS name FROM people;`)
	r, err := Compare(ctx, a, b, Options{Examples: 5})
	if err != nil {
		t.Fatal(err)
	}
	want := `log only="" +1 -1 ~0 
  removed line a, n 1.0 []
  added line c, n 3.0 []
names only="" +0 -0 ~0 
  definition names: "CREATE VIEW names AS SELECT name FROM people" "CREATE VIEW names AS SELECT upper(name) AS name FROM people"
old only="a" +0 -0 ~0 
  2 rows
people only="" +1 -1 ~1 
  column city: "" "TEXT default 'Lagos'"
  index by_name: "on name" "unique on name"
  changed id 1 [{big 9007199254740993 9007199254740992}]
  removed id 2 []
  added id 4 []
`
	if got := text(r); got != want || r.Same {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	if r, err = Compare(ctx, a, b, Options{SchemaOnly: true, Tables: []string{"log"}}); err != nil || !r.Same {
		t.Errorf("log's schema is the same: %+v %v", r, err)
	}
	if r, err = Compare(ctx, a, b, Options{MaxRows: 2, Tables: []string{"people"}}); err != nil || !strings.Contains(r.Tables[0].Note, "more than 2") {
		t.Errorf("got %+v %v", r, err)
	}
	if _, err = Compare(ctx, a, b, Options{Tables: []string{"nope"}}); err == nil {
		t.Error("an unknown table was accepted")
	}
}
