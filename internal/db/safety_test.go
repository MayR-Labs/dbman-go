package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

// byRows makes undo keep rows instead of copying the database
func byRows(o *Options) { o.Limits = config.Limits{Keep: 200, MaxBytes: 1, MaxTotal: 1 << 30} }

func rowKey(n int) *Key { return &Key{Rowid: fmt.Sprint(n)} }

func removal(table string, n int) Edit { return Edit{Table: table, Kind: "delete", Key: rowKey(n)} }

func change(table string, n int, kv ...any) Edit {
	return Edit{Table: table, Kind: "update", Key: rowKey(n), Set: set(kv...)}
}

func addition(table string, kv ...any) Edit {
	return Edit{Table: table, Kind: "insert", Set: set(kv...)}
}

// another is a connection that isn't dbman's
func another(t *testing.T, path string) *sql.DB {
	t.Helper()
	o, err := sql.Open("sqlite", state.FileURI(path, map[string][]string{"_pragma": {"busy_timeout(4000)"}}))
	if err != nil {
		t.Fatal(err)
	}
	o.SetMaxOpenConns(1)
	t.Cleanup(func() { o.Close() })
	return o
}

func exec(t *testing.T, o *sql.DB, q string) {
	t.Helper()
	if _, err := o.Exec(q); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// Someone who leaves in the middle of a save doesn't lock the database, and
// links are still checked afterwards
func TestLeavingDuringASave(t *testing.T) {
	d := open(t, shopSQL+"CREATE TABLE tasks (id INTEGER PRIMARY KEY, customer_id INTEGER);")
	link := Op{Op: AddLink, Table: "tasks", On: []string{"customer_id"}, To: "customers"}
	for i := range 160 {
		cctx, cancel := context.WithCancel(ctx)
		time.AfterFunc(time.Duration(rand.Intn(400))*time.Microsecond, cancel)
		if i%2 == 0 {
			_, _ = d.SaveEdits(cctx, []Edit{change("customers", 1, "city", fmt.Sprint(i))}, ChangeOptions{})
		} else {
			_, _ = d.Structure(cctx, link, ChangeOptions{Expect: "never"})
		}
		cancel()
		var on int
		if err := d.lite.conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil || on != 1 && !d.lite.used {
			t.Fatalf("after %d: links aren't checked any more: %v", i+1, err)
		}
		if _, err := d.SaveEdits(ctx, []Edit{change("customers", 1, "city", "x")}, ChangeOptions{}); err != nil {
			t.Fatalf("after %d: %v", i+1, err)
		}
	}
}

// A database that is deleted and made again isn't written to through the old file
func TestReplacedFile(t *testing.T) {
	for _, mode := range []string{"wal", "delete"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app.sqlite")
			make := func() *sql.DB {
				o := another(t, path)
				exec(t, o, "PRAGMA journal_mode="+mode)
				for _, st := range split(shopSQL, "sqlite") {
					exec(t, o, st.SQL)
				}
				return o
			}
			make().Close()
			s := store(t)
			d, err := Open(ctx, config.Connection{Type: config.SQLite, Path: path}, Options{Store: s})
			if err != nil {
				t.Fatal(err)
			}
			save(t, d, change("customers", 1, "name", "Before"))
			get(t, d, "SELECT 1")
			for _, x := range []string{"", "-wal", "-shm"} {
				if err := os.Remove(path + x); err != nil && !errors.Is(err, os.ErrNotExist) {
					d.Close()
					t.Skip("this system keeps open files:", err)
				}
			}
			if !d.Replaced() {
				t.Error("a deleted file wasn't noticed")
			}
			o := make()
			_, err = d.SaveEdits(ctx, []Edit{change("customers", 1, "name", "Lost")}, ChangeOptions{})
			if !errors.Is(err, errReplaced) {
				t.Errorf("saved into a file that is gone: %v", err)
			}
			if _, err := d.Rows(ctx, RowsQuery{Table: "customers"}); !errors.Is(err, errReplaced) {
				t.Errorf("read a file that is gone: %v", err)
			}
			exec(t, o, "UPDATE customers SET city = 'Jos' WHERE id = 1")
			d.Close() // must leave the new file's log alone
			if mode == "wal" {
				if _, err := os.Stat(path + "-wal"); err != nil {
					t.Error("closing took the new database's log with it")
				}
			}
			if d, err = Open(ctx, config.Connection{Type: config.SQLite, Path: path}, Options{Store: s}); err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			expect(t, d, "SELECT name, city FROM customers WHERE id = 1", `[["Adaeze","Jos"]]`)
			if p, err := d.PlanBack(ctx, d.LastChange()); err != nil || p.Others == string(othersNo) {
				t.Errorf("going back past the replacement isn't warned about: %+v, %v", p, err)
			}
		})
	}
}

// What another program commits around a restore is either in the database or
// in the copy of what the restore left
func TestRestoreLosesNothing(t *testing.T) {
	for _, mode := range []string{"wal", "delete"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "r.sqlite")
			o := another(t, path)
			exec(t, o, "PRAGMA journal_mode="+mode)
			exec(t, o, "CREATE TABLE t (n INTEGER PRIMARY KEY)")
			exec(t, o, "CREATE TABLE u (id INTEGER PRIMARY KEY, v TEXT)")
			exec(t, o, "INSERT INTO u VALUES (1, 'a')")
			d := openAt(t, path, "", func(o *Options) { o.Limits = config.Limits{Keep: 1000, MaxBytes: 1 << 30, MaxTotal: 1 << 30} })
			var last atomic.Int64
			stop := make(chan bool)
			var wg sync.WaitGroup
			wg.Go(func() {
				for n := int64(1); ; n++ {
					select {
					case <-stop:
						return
					case <-time.After(time.Duration(5+n%7) * time.Millisecond):
					}
					if _, err := o.Exec(fmt.Sprintf("INSERT INTO t VALUES (%d)", n)); err == nil {
						last.Store(n)
					}
				}
			})
			backs := 0
			for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); {
				s := save(t, d, change("u", 1, "v", "b"))
				from := last.Load() + 1
				b, err := d.Back(ctx, s.ID, true)
				if err != nil {
					if !errors.Is(err, errMoved) {
						t.Error(err)
					}
					continue
				}
				backs++
				to := last.Load()
				e, err := d.o.Store.Entry(d.id, b.ID)
				if err != nil {
					t.Fatal(err)
				}
				c := another(t, e.File)
				for n := from; n <= to; n++ {
					var here, there int
					_ = d.lite.reader.QueryRow("SELECT count(*) FROM t WHERE n = ?", n).Scan(&here)
					_ = c.QueryRow("SELECT count(*) FROM t WHERE n = ?", n).Scan(&there)
					if here+there == 0 {
						t.Errorf("row %d is in neither", n)
					}
				}
				c.Close()
			}
			close(stop)
			wg.Wait()
			if backs == 0 {
				t.Error("nothing was ever restored")
			}
			t.Logf("%d restores while another program wrote %d rows", backs, last.Load())
		})
	}
}

// What someone's own SQL leaves on a connection doesn't reach the grid
func TestScriptsLeaveNothingBehind(t *testing.T) {
	d := open(t, shopSQL+"CREATE TABLE n (v INTEGER CHECK (v > 0));")
	for _, q := range []string{"CREATE TEMP TABLE customers AS SELECT * FROM customers", "PRAGMA ignore_check_constraints = 1"} {
		if _, err := d.Script(ctx, q, 0, ChangeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	save(t, d, change("customers", 1, "name", "Edited"))
	expect(t, d, "SELECT name FROM customers WHERE id = 1", `[["Edited"]]`)
	if _, err := d.SaveEdits(ctx, []Edit{addition("n", "v", -5)}, ChangeOptions{}); err == nil {
		t.Error("a check was skipped")
	}
	if d.othersSince(time.Now().Add(-time.Hour)) == othersYes {
		t.Error("a new connection of dbman's looks like another program")
	}
	// and what others write meanwhile is still noticed
	if _, err := d.Script(ctx, "SELECT 1; UPDATE customers SET city = 'x' WHERE id = 2", 0, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	exec(t, another(t, d.Conn.Path), "UPDATE customers SET city = 'y' WHERE id = 2")
	d.mu.Lock()
	d.notice(ctx)
	d.mu.Unlock()
	if d.othersSince(before.Add(-time.Second)) != othersYes {
		t.Error("another program's change went unseen")
	}
}

func TestZeroByteInSQL(t *testing.T) {
	d := open(t, shopSQL)
	const q = "DELETE FROM notes\x00 WHERE id = 1"
	if _, err := d.PlanScript(ctx, q); err == nil {
		t.Error("planned")
	}
	if _, err := d.Script(ctx, q, 0, ChangeOptions{}); err == nil {
		t.Error("ran")
	}
	if _, err := d.Query(ctx, "SELECT 1\x00", 0); err == nil {
		t.Error("read")
	}
	if _, err := d.Structure(ctx, Op{Op: RenameTable, Table: "notes", To: "a\x00b"}, ChangeOptions{}); err == nil {
		t.Error("renamed")
	}
	expect(t, d, "SELECT count(*) FROM notes", `[[3]]`)
}

// Tables may turn a new row away, or put it in the place of another
func TestConflictRules(t *testing.T) {
	const tags = "CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT UNIQUE ON CONFLICT %s, note TEXT); INSERT INTO tags VALUES (7, 'x', 'precious')"
	d := open(t, fmt.Sprintf(tags, "IGNORE"), byRows)
	save(t, d, addition("tags", "name", "kept"))
	if _, err := d.SaveEdits(ctx, []Edit{addition("tags", "name", "x")}, ChangeOptions{}); err == nil {
		t.Error("said that a row was added")
	}
	data := &Data{Columns: []string{"name"}, CSV: true}
	for _, n := range []string{"new", "x"} {
		data.Rows = append(data.Rows, []json.RawMessage{raw(n)})
	}
	if _, err := d.Import(ctx, Import{Table: "tags"}, data, ChangeOptions{}); err == nil {
		t.Error("said that every row was imported")
	}
	undo(t, d)
	expect(t, d, "SELECT id FROM tags", `[[7]]`)

	d = open(t, fmt.Sprintf(tags, "REPLACE"), byRows)
	p, err := d.PlanEdits(ctx, []Edit{addition("tags", "name", "x")}, nil)
	if err != nil || p.Undo != UndoNone {
		t.Errorf("undo is offered although a row is lost: %+v, %v", p, err)
	}
	if p, err := d.PlanImport(ctx, Import{Table: "tags"}, data); err != nil || p.Undo != UndoNone {
		t.Errorf("import: %+v, %v", p, err)
	}
}

const tree = "CREATE TABLE cat (id INTEGER PRIMARY KEY, parent INTEGER REFERENCES cat (id)%s, name TEXT); INSERT INTO cat VALUES (1, NULL, 'a'), (2, 1, 'b'), (3, 2, 'c'), (4, 1, 'd')"

// Rows of one table that point to each other are deleted, and put back, in an
// order that works
func TestLinksWithinOneTable(t *testing.T) {
	for _, action := range []string{"", " ON DELETE CASCADE", " ON DELETE SET NULL"} {
		for _, how := range []func(*Options){func(*Options) {}, byRows} {
			d := open(t, fmt.Sprintf(tree, action), how)
			before := get(t, d, "SELECT * FROM cat ORDER BY id")
			save(t, d, removal("cat", 1), removal("cat", 2), removal("cat", 3), removal("cat", 4))
			expect(t, d, "SELECT count(*) FROM cat", `[[0]]`)
			undo(t, d)
			expect(t, d, "SELECT * FROM cat ORDER BY id", before)
			if _, err := d.Structure(ctx, Op{Op: EmptyTable, Table: "cat"}, ChangeOptions{}); err != nil {
				t.Fatal(err)
			}
			undo(t, d)
			expect(t, d, "SELECT * FROM cat ORDER BY id", before)
		}
	}
	d := open(t, fmt.Sprintf(tree, " ON DELETE CASCADE"), byRows)
	before := get(t, d, "SELECT * FROM cat ORDER BY id")
	save(t, d, removal("cat", 1)) // takes the others with it
	undo(t, d)
	expect(t, d, "SELECT * FROM cat ORDER BY id", before)

	// in a circle, there is no such order
	d = open(t, fmt.Sprintf(tree, " ON DELETE CASCADE")+"; UPDATE cat SET parent = 3 WHERE id = 1", byRows)
	if p, err := d.PlanEdits(ctx, []Edit{removal("cat", 1)}, nil); err != nil || p.Undo != UndoNone {
		t.Errorf("a circle: %+v, %v", p, err)
	}
	if p, err := d.PlanStructure(ctx, Op{Op: EmptyTable, Table: "cat"}); err != nil || p.Undo != UndoNone {
		t.Errorf("emptying a circle: %+v, %v", p, err)
	}
	must(t, d, "UPDATE cat SET parent = 1 WHERE id = 1") // a row that points to itself is fine
	before = get(t, d, "SELECT * FROM cat ORDER BY id")
	save(t, d, removal("cat", 1))
	undo(t, d)
	expect(t, d, "SELECT * FROM cat ORDER BY id", before)
}

// One row can lose a link and then be deleted, by two deletes of one save
func TestTwoParentsDeleted(t *testing.T) {
	const users = `CREATE TABLE users (id INTEGER PRIMARY KEY, best INTEGER REFERENCES posts (id) ON DELETE SET NULL);
	CREATE TABLE posts (id INTEGER PRIMARY KEY, author INTEGER REFERENCES users (id) ON DELETE CASCADE, editor INTEGER REFERENCES users (id) ON DELETE SET NULL);
	INSERT INTO users VALUES (1, NULL), (2, NULL), (3, NULL); INSERT INTO posts VALUES (1, 2, 1), (2, 1, 2), (3, 3, 1);`
	for _, edits := range [][]Edit{
		{removal("users", 1), removal("users", 2)},
		{removal("users", 2), removal("users", 1)},
		{removal("users", 1), removal("posts", 1), removal("posts", 3)},
		{removal("posts", 2), removal("users", 1), removal("users", 2), removal("users", 3)},
	} {
		d := open(t, users, byRows)
		const all = "SELECT 'u', id, best, NULL FROM users UNION ALL SELECT 'p', id, author, editor FROM posts ORDER BY 1, 2"
		before := get(t, d, all)
		if s := save(t, d, edits...); s.Undo != UndoRows {
			t.Errorf("no undo: %s", s.Reason)
			continue
		}
		undo(t, d)
		expect(t, d, all, before)
	}
	// a user's best post is their own: neither can come back first
	d := open(t, users+"UPDATE users SET best = 2 WHERE id = 1", byRows)
	if p, err := d.PlanEdits(ctx, []Edit{removal("users", 1)}, nil); err != nil || p.Undo != UndoNone {
		t.Errorf("a circle of two tables: %+v, %v", p, err)
	}
}

// Two dbmans at once: a change that applies is never shown as undone
func TestHistoryOfTwoProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.sqlite")
	home := filepath.Join(t.TempDir(), "home")
	exec(t, another(t, path), "CREATE TABLE u (id INTEGER PRIMARY KEY, v TEXT)")
	exec(t, another(t, path), "INSERT INTO u VALUES (1, 'a'), (2, 'a')")
	var two [2]*DB
	for i := range two {
		s, err := state.Open(home)
		if err != nil {
			t.Fatal(err)
		}
		o := Options{Store: s}
		byRows(&o)
		if two[i], err = Open(ctx, config.Connection{Type: config.SQLite, Path: path}, o); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { two[i].Close(); s.Close() })
	}
	for i := range 25 {
		s := save(t, two[0], change("u", 1, "v", fmt.Sprint("a", i)))
		var wg sync.WaitGroup
		var other *Saved
		var undone, saved error
		wg.Go(func() {
			time.Sleep(time.Duration(i%10) * 150 * time.Microsecond)
			_, undone = two[0].Back(ctx, s.ID, false)
		})
		wg.Go(func() {
			other, saved = two[1].SaveEdits(ctx, []Edit{change("u", 2, "v", fmt.Sprint("b", i))}, ChangeOptions{})
		})
		wg.Wait()
		if undone != nil || saved != nil {
			t.Fatalf("%v, %v", undone, saved)
		}
		items, err := two[0].History()
		if err != nil {
			t.Fatal(err)
		}
		applies := get(t, two[0], "SELECT v FROM u WHERE id = 2") == fmt.Sprintf(`[["b%d"]]`, i)
		for _, it := range items {
			if it.ID == other.ID && it.Active != applies {
				t.Fatalf("round %d: it applies %v, but history says %v", i, applies, it.Active)
			}
		}
	}
}

// Deleting an entry in the middle keeps the older ones undoable
func TestDeleteMiddleEntry(t *testing.T) {
	for _, how := range []func(*Options){func(*Options) {}, byRows} {
		d := open(t, shopSQL, how)
		var ids []int64
		for i, c := range []string{"A", "B", "C"} {
			ids = append(ids, save(t, d, change("customers", i+1, "city", c)).ID)
		}
		if err := d.DeleteEntry(ids[1]); err != nil {
			t.Fatal(err)
		}
		undo(t, d)
		expect(t, d, "SELECT city FROM customers", `[["A"],["B"],[null]]`)
		if d.LastChange() != ids[0] {
			t.Errorf("the last change is %d, not %d", d.LastChange(), ids[0])
		}
		undo(t, d)
		if got := get(t, d, "SELECT city FROM customers WHERE id = 1"); got != `[["Enugu"]]` {
			t.Errorf("got %s", got)
		}
	}
}

// Adding a link makes the table again, without losing its place in the count
// or minding who reads it
func TestRebuildWithReaders(t *testing.T) {
	const tasks = "CREATE TABLE tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, customer_id INTEGER, t TEXT); INSERT INTO tasks VALUES (100, 1, 'a'), (200, 2, 'b'); DELETE FROM tasks WHERE id = 200;"
	link := Op{Op: AddLink, Table: "tasks", On: []string{"customer_id"}, To: "customers"}
	for _, more := range []string{"", "CREATE VIEW v AS SELECT t FROM tasks;",
		"CREATE TRIGGER tr AFTER DELETE ON customers BEGIN DELETE FROM tasks WHERE customer_id = old.id; END;"} {
		d := open(t, shopSQL+tasks+more)
		if _, err := d.Structure(ctx, link, ChangeOptions{}); err != nil {
			t.Fatalf("%s: %v", more, err)
		}
		save(t, d, addition("tasks", "t", "new"))
		expect(t, d, "SELECT max(id) FROM tasks", `[[201]]`)
		if strings.Contains(more, "VIEW") {
			expect(t, d, "SELECT * FROM v", `[["a"],["new"]]`)
		}
		var on int
		if err := d.lite.conn.QueryRowContext(ctx, "PRAGMA legacy_alter_table").Scan(&on); err != nil || on != 0 {
			t.Errorf("the old way of renaming stayed on: %v", err)
		}
		if _, err := d.Structure(ctx, Op{Op: DropLink, Table: "tasks", On: []string{"customer_id"}}, ChangeOptions{}); err != nil {
			t.Errorf("removing it again: %v", err)
		}
		expect(t, d, "SELECT count(*) FROM pragma_foreign_key_list('tasks')", `[[0]]`)
	}
}

// A CSV file brings back exactly what was exported
func TestCSVRoundTrip(t *testing.T) {
	d := open(t, "CREATE TABLE n (body TEXT); INSERT INTO n VALUES ('a' || char(13, 10) || 'b'), (NULL), ('\"q\", c'), (char(13)), ('x' || char(13))")
	before := get(t, d, "SELECT hex(body) FROM n")
	var b bytes.Buffer
	if _, err := d.Export(ctx, &b, RowsQuery{Table: "n"}, "csv"); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string]string{"as written": b.String(), "with Windows line ends": "body\r\n1\r\n\"2\"\r\n"} {
		data, err := ReadData(strings.NewReader(file), "csv")
		if err != nil {
			t.Fatal(err)
		}
		must(t, d, "DELETE FROM n")
		if _, err := d.Import(ctx, Import{Table: "n"}, data, ChangeOptions{}); err != nil {
			t.Fatal(err)
		}
		want := before
		if name != "as written" {
			want = `[["31"],["32"]]`
		}
		expect(t, d, "SELECT hex(body) FROM n", want)
	}
	if _, err := ReadData(strings.NewReader("a\n\"\xff\"\n"), "csv"); err == nil {
		t.Error("took text that isn't UTF-8")
	}
}

// Making a table again drops the old one. The rows that point to it must not
// notice, also when someone's own SQL ran before.
func TestRebuildKeepsLinkedRows(t *testing.T) {
	const family = `CREATE TABLE city (id INTEGER PRIMARY KEY); INSERT INTO city VALUES (1);
	CREATE TABLE parent (id INTEGER PRIMARY KEY, city_id INTEGER, name TEXT);
	CREATE TABLE child (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parent (id) %s);
	INSERT INTO parent VALUES (1, 1, 'a'), (2, 1, 'b'); INSERT INTO child VALUES (10, 1), (11, 2), (12, 2);`
	for _, action := range []string{"", "ON DELETE CASCADE", "ON DELETE SET NULL"} {
		for _, how := range []func(*Options){func(*Options) {}, byRows} {
			d := open(t, fmt.Sprintf(family, action), how)
			before := get(t, d, "SELECT * FROM child")
			for range 2 {
				if _, err := d.Script(ctx, "UPDATE city SET id = 1", 0, ChangeOptions{}); err != nil {
					t.Fatal(err)
				}
				for _, op := range []Op{{Op: AddLink, Table: "parent", On: []string{"city_id"}, To: "city"}, {Op: DropLink, Table: "parent", On: []string{"city_id"}}} {
					if _, err := d.Structure(ctx, op, ChangeOptions{}); err != nil {
						t.Fatalf("%q: %v", action, err)
					}
					expect(t, d, "SELECT * FROM child", before)
				}
			}
			if _, err := d.SaveEdits(ctx, []Edit{addition("child", "parent_id", 99)}, ChangeOptions{}); err == nil {
				t.Error("links aren't checked any more")
			}
		}
	}
}

// backAndForth makes a change, and checks an undo that is offered
func backAndForth(t *testing.T, d *DB, all string, edits ...Edit) *Saved {
	t.Helper()
	before := get(t, d, all)
	s := save(t, d, edits...)
	if s.Undo == UndoNone {
		return s
	}
	after := get(t, d, all)
	b, err := d.Back(ctx, s.ID, false)
	if err != nil {
		t.Errorf("undo: %v", err)
		return s
	}
	expect(t, d, all, before)
	if _, err := d.Back(ctx, b.ID, false); err != nil {
		t.Errorf("reversing it: %v", err)
	}
	expect(t, d, all, after)
	return s
}

// Two links that share a column: clearing one breaks the other
func TestLinksThatShareAColumn(t *testing.T) {
	const teams = `CREATE TABLE users (tenant INTEGER, id INTEGER, PRIMARY KEY (tenant, id));
	CREATE TABLE teams (tenant INTEGER, id INTEGER, PRIMARY KEY (tenant, id));
	CREATE TABLE tasks (id INTEGER PRIMARY KEY, tenant INTEGER, user_id INTEGER, team_id INTEGER,
		FOREIGN KEY (tenant, user_id) REFERENCES users (tenant, id) ON DELETE SET NULL,
		FOREIGN KEY (tenant, team_id) REFERENCES %s (tenant, id) ON DELETE CASCADE);
	INSERT INTO users VALUES (1, 5); INSERT INTO teams VALUES (1, 7); INSERT INTO tasks VALUES (1, 1, 5, %d);`
	for _, edits := range [][]Edit{{removal("users", 1), removal("teams", 1)}, {removal("teams", 1), removal("users", 1)}} {
		if s := backAndForth(t, open(t, fmt.Sprintf(teams, "teams", 7), byRows), "SELECT * FROM tasks", edits...); s.Undo != UndoRows {
			t.Errorf("no undo: %s", s.Reason)
		}
	}
	// both to the same row: which comes first is up to the database
	if s := backAndForth(t, open(t, fmt.Sprintf(teams, "users", 5), byRows), "SELECT * FROM tasks", removal("users", 1)); s.Undo != UndoNone {
		t.Error("undo is offered, although nobody can say what happens to the task")
	}
}

func TestRowsThatPointToThemselves(t *testing.T) {
	const cats = "CREATE TABLE cat (id INTEGER PRIMARY KEY, parent INTEGER REFERENCES cat (id)); INSERT INTO cat VALUES (1, 1)"
	for _, e := range []Edit{addition("cat", "id", 9, "parent", 9), removal("cat", 1)} {
		if s := backAndForth(t, open(t, cats, byRows), "SELECT * FROM cat", e); s.Undo != UndoRows {
			t.Errorf("no undo: %s", s.Reason)
		}
	}
}

// Keys that a database takes for equal, though they are written differently
func TestKeysWrittenDifferently(t *testing.T) {
	const codes = `CREATE TABLE code (c TEXT PRIMARY KEY COLLATE NOCASE, up TEXT %s REFERENCES code (c) ON DELETE CASCADE);
	INSERT INTO code VALUES ('ABC', NULL), ('B', 'abc'), ('D', 'b')`
	for _, collate := range []string{"", "COLLATE NOCASE"} {
		d := open(t, fmt.Sprintf(codes, collate), byRows)
		p, err := d.PlanEdits(ctx, []Edit{removal("code", 1)}, nil)
		if err != nil || p.Undo != UndoNone || !strings.Contains(strings.Join(p.Warnings, " "), "2 rows") {
			t.Errorf("%q: %+v, %v", collate, p, err)
		}
		if p, err := d.PlanStructure(ctx, Op{Op: EmptyTable, Table: "code"}); err != nil || p.Undo != UndoNone {
			t.Errorf("%q, emptying: %+v, %v", collate, p, err)
		}
		links, err := d.Linked(ctx, "code", rowKey(1))
		if err != nil || len(links) != 1 || links[0].Count != 1 {
			t.Errorf("%q: linked rows: %+v, %v", collate, links, err)
		}
	}
	// 1 and 1.0 are the same number
	d := open(t, "CREATE TABLE cat (id INTEGER PRIMARY KEY, up REAL REFERENCES cat (id)); INSERT INTO cat VALUES (1, NULL), (2, 1), (3, 2)", byRows)
	before := get(t, d, "SELECT * FROM cat")
	if s := backAndForth(t, d, "SELECT * FROM cat", removal("cat", 1), removal("cat", 2), removal("cat", 3)); s.Undo != UndoRows {
		t.Errorf("no undo: %s", s.Reason)
	}
	d = open(t, "CREATE TABLE cat (id INTEGER PRIMARY KEY, up REAL REFERENCES cat (id)); INSERT INTO cat VALUES (1, NULL), (2, 1), (3, 2)", byRows)
	if _, err := d.Structure(ctx, Op{Op: EmptyTable, Table: "cat"}, ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	undo(t, d)
	expect(t, d, "SELECT * FROM cat", before)
}

func TestCSVHeaderOverTwoLines(t *testing.T) {
	data, err := ReadData(strings.NewReader("\"first\r\nname\",b\r\n1,2\r\n"), "csv")
	if err != nil || data.Columns[0] != "first\r\nname" || data.Columns[1] != "b" {
		t.Errorf("%q, %v", data.Columns, err)
	}
}
