package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

var ctx = context.Background()

func project(t *testing.T, yaml string) *Workspace {
	t.Helper()
	dir := t.TempDir()
	if yaml != "" {
		write(t, filepath.Join(dir, "dbman.yaml"), yaml)
	}
	st, err := state.Open(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := Open(dir, "", st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close(); st.Close() })
	return w
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, w *Workspace, name, sql string) *db.DB {
	t.Helper()
	d, err := w.DB(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Script(ctx, sql, 0, db.ChangeOptions{}); err != nil {
		t.Fatal(err)
	}
	return d
}

func count(t *testing.T, w *Workspace, name string) string {
	t.Helper()
	d, err := w.DB(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	r, err := d.Query(ctx, "SELECT count(*) FROM a", 0)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r.Results[0].Rows)
	return string(b)
}

func TestStatusAndCreate(t *testing.T) {
	w := project(t, "version: 1\nconnections:\n  - name: shop\n    type: sqlite\n    path: ./shop.sqlite\n  - name: live\n    type: pgsql\n    url: postgres://u:hunter2@127.0.0.1:1/x\n    production: true\n")
	s := w.Status(ctx, true)
	if len(s) != 2 || !s[0].Missing || s[0].Connected || s[1].Connected || strings.Contains(s[1].Display+s[1].Error, "hunter2") {
		t.Fatalf("got %+v", s)
	}
	if err := w.Create(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	if s = w.Status(ctx, true); !s[0].Connected || s[0].Missing || s[0].Error != "" {
		t.Errorf("got %+v", s[0])
	}
	if err := w.Create(ctx, "live"); err == nil {
		t.Error("created a server")
	}
}

func TestProductionLock(t *testing.T) {
	w := project(t, "version: 1\nconnections:\n  - name: live\n    type: sqlite\n    path: ./x.sqlite\n    production: true\n  - name: ro\n    type: sqlite\n    path: ./y.sqlite\n    production: true\n    readOnly: true\n  - name: dev\n    type: sqlite\n    path: ./z.sqlite\n")
	clock := time.Now()
	w.now = func() time.Time { return clock }
	if err := w.Writable("live"); !errors.Is(err, ErrLocked) {
		t.Errorf("got %v", err)
	}
	if _, err := w.Unlock("live", "Live"); !errors.Is(err, ErrWrong) {
		t.Errorf("got %v", err)
	}
	if _, err := w.Unlock("live", " live "); err != nil {
		t.Error(err)
	}
	if err := w.Writable("live"); err != nil {
		t.Error(err)
	}
	clock = clock.Add(UnlockFor + time.Second)
	if err := w.Writable("live"); !errors.Is(err, ErrLocked) {
		t.Errorf("still unlocked: %v", err)
	}
	_, _ = w.Unlock("live", "live")
	if err := w.Lock("live"); err != nil || w.Writable("live") == nil {
		t.Error("locking again did nothing")
	}
	if _, err := w.Unlock("ro", "ro"); err == nil {
		t.Error("unlocked a read-only connection")
	}
	if err := w.Writable("ro"); !errors.Is(err, db.ErrReadOnly) {
		t.Errorf("got %v", err)
	}
	if err := w.Writable("dev"); err != nil || w.Production("dev") || !w.Production("live") {
		t.Errorf("got %v", err)
	}
}

func TestReloadAndSave(t *testing.T) {
	w := project(t, "")
	name := w.AddTemp(config.Connection{Type: config.SQLite, Path: "./my shop.sqlite"}, true)
	if name != "my shop" && name != "my-shop" {
		t.Errorf("named %q", name)
	}
	if again := w.AddTemp(config.Connection{Type: config.SQLite, Path: "my shop.sqlite"}, true); again != name || len(w.Names()) != 1 {
		t.Errorf("opened twice as %q", again)
	}
	d := run(t, w, name, "CREATE TABLE a (b)")
	if err := w.Save(config.Connection{Name: "blog", Type: config.SQLite, Path: "./blog.sqlite"}); err != nil {
		t.Fatal(err)
	}
	if w.Path() == "" || len(w.Names()) != 2 {
		t.Fatalf("got %q, %v", w.Path(), w.Names())
	}
	if d2, err := w.DB(ctx, name); err != nil || d2 != d {
		t.Errorf("the open database was replaced: %v", err)
	}
	if err := w.Save(config.Connection{Name: "Blog", Type: config.SQLite, Path: "./b.sqlite"}); err == nil {
		t.Error("saved a second blog")
	}
	b, _ := os.ReadFile(w.Path())
	write(t, w.Path(), strings.Replace(string(b), "blog.sqlite", "blog2.sqlite", 1)+"  - name: extra\n    type: sqlite\n    path: ./e.sqlite\n")
	_ = os.Chtimes(w.Path(), time.Now(), time.Now().Add(time.Second))
	if err := w.Reload(); err != nil {
		t.Fatal(err)
	}
	if c, _ := w.Connection("blog"); c.Path != "./blog2.sqlite" || len(w.Names()) != 3 {
		t.Errorf("got %+v, %v", c, w.Names())
	}
	write(t, w.Path(), "version: 1\nconnections: nonsense\n")
	_ = os.Chtimes(w.Path(), time.Now(), time.Now().Add(2*time.Second))
	if err := w.Reload(); err == nil || len(w.Names()) != 3 {
		t.Errorf("a broken file: %v, %v", err, w.Names())
	}
	if err := w.Reload(); err == nil {
		t.Error("the problem was forgotten")
	}
	if err := w.Remove("blog"); err == nil {
		t.Error("removed a saved database")
	}
	if err := w.Remove(name); err != nil {
		t.Error(err)
	}
}

func TestNames(t *testing.T) {
	for want, c := range map[string]config.Connection{
		"shop":  {Type: config.PgSQL, URL: "postgres://u:p@h/shop?x=/y"},
		"pgsql": {Type: config.PgSQL, URL: "${DATABASE_URL}"},
		"mysql": {Type: config.MySQL, URL: "mysql://u:p@h"},
		"app":   {Type: config.MySQL, Host: "h", Database: "app"},
	} {
		if got := nameOf(c); got != want {
			t.Errorf("%+v: got %q, want %q", c, got, want)
		}
	}
}

// Switching branches keeps the data and offers the other branch's, but never
// changes the database by itself
func TestFollowBranch(t *testing.T) {
	w := project(t, "version: 1\nsnapshots:\n  followBranch: true\nconnections:\n  - name: shop\n    type: sqlite\n    path: ./shop.sqlite\n")
	head := func(b string) { write(t, filepath.Join(w.Dir, ".git", "HEAD"), "ref: refs/heads/"+b+"\n") }
	head("main")
	if err := w.Create(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	d := run(t, w, "shop", "CREATE TABLE a (b); INSERT INTO a VALUES (1)")
	if s := w.CheckBranch(ctx); len(s) != 0 {
		t.Errorf("the first look: %+v", s)
	}
	head("feature")
	s := w.CheckBranch(ctx)
	if len(s) != 1 || s[0].From != "main" || s[0].To != "feature" || !s[0].Kept || s[0].Entry != 0 {
		t.Fatalf("got %+v", s)
	}
	if s := w.CheckBranch(ctx); len(s) != 0 {
		t.Errorf("told twice: %+v", s)
	}
	run(t, w, "shop", "INSERT INTO a VALUES (2), (3)")
	head("main")
	s = w.CheckBranch(ctx)
	if len(s) != 1 || s[0].Entry == 0 {
		t.Fatalf("got %+v", s)
	}
	if got := count(t, w, "shop"); got != "[[3]]" {
		t.Errorf("the switch changed the data: %s", got)
	}
	if _, err := d.Back(ctx, s[0].Entry, false); err != nil {
		t.Fatal(err)
	}
	if got := count(t, w, "shop"); got != "[[1]]" {
		t.Errorf("main's data: %s", got)
	}
	head("feature")
	if s = w.CheckBranch(ctx); len(s) != 1 || s[0].Entry == 0 {
		t.Fatalf("got %+v", s)
	}
	if _, err := d.Back(ctx, s[0].Entry, false); err != nil {
		t.Fatal(err)
	}
	if got := count(t, w, "shop"); got != "[[3]]" {
		t.Errorf("feature's data: %s", got)
	}
	head("same")
	if s = w.CheckBranch(ctx); len(s) != 1 || s[0].Same {
		t.Errorf("a new branch: %+v", s)
	}
	head("feature")
	if s = w.CheckBranch(ctx); len(s) != 1 || !s[0].Same {
		t.Errorf("nothing changed between them: %+v", s)
	}

	off := project(t, "version: 1\nconnections:\n  - name: shop\n    type: sqlite\n    path: ./shop.sqlite\n")
	write(t, filepath.Join(off.Dir, ".git", "HEAD"), "ref: refs/heads/x\n")
	if s := off.CheckBranch(ctx); s != nil {
		t.Errorf("it isn't opt-in: %+v", s)
	}
}

// Opening a database by its path or address keeps what the config says of it
func TestSameDatabase(t *testing.T) {
	const live = "version: 1\nconnections:\n  - name: live\n    type: sqlite\n    path: ./data/live.sqlite\n    production: true\n  - name: dev\n    type: sqlite\n    path: ./dev.sqlite\n" +
		"  - name: server\n    type: pgsql\n    url: postgres://me:pw@localhost:5432/shop\n    production: true\n    private: [a.b]\n"
	w := project(t, live)
	write(t, filepath.Join(w.Dir, "data", "live.sqlite"), "")
	if err := os.Symlink(filepath.Join(w.Dir, "data", "live.sqlite"), filepath.Join(w.Dir, "link.sqlite")); err != nil {
		t.Log("no links here:", err)
	} else if n := w.AddTemp(config.Connection{Type: config.SQLite, Path: "link.sqlite"}, false); n != "live" {
		t.Errorf("a link to it became %q", n)
	}
	if n := w.AddTemp(config.Connection{Type: config.SQLite, Path: filepath.Join(w.Dir, "data", "live.sqlite")}, false); n != "live" || !w.Production(n) {
		t.Errorf("got %q", n)
	}
	for url, want := range map[string]string{
		"postgres://me:pw@127.0.0.1/shop":           "server",
		"postgresql:///shop?host=localhost&user=me": "server",
	} {
		if n := w.AddTemp(config.Connection{Type: config.PgSQL, URL: url}, false); n != want {
			t.Errorf("%s became %q", url, n)
		}
	}
	n := w.AddTemp(config.Connection{Type: config.PgSQL, Host: "localhost", Database: "shop", User: "admin"}, false)
	c, err := w.Connection(n)
	if err != nil || n == "server" || !c.Production || len(c.Private) != 1 {
		t.Errorf("as another user: %q %+v", n, c)
	}
	n = w.AddTemp(config.Connection{Type: config.PgSQL, URL: "postgres://me:pw@localhost:5433/shop"}, false)
	if c, _ = w.Connection(n); n == "server" || c.Production {
		t.Errorf("another port: %q %+v", n, c)
	}

	// --read-only counts for a configured database too, also after a reload
	if n := w.AddTemp(config.Connection{Type: config.SQLite, Path: "dev.sqlite", ReadOnly: true}, false); n != "dev" || !errors.Is(w.Writable("dev"), db.ErrReadOnly) {
		t.Errorf("got %q, %v", n, w.Writable("dev"))
	}
	write(t, w.Path(), live+"# edited\n")
	_ = os.Chtimes(w.Path(), time.Now(), time.Now().Add(time.Second))
	if err := w.Reload(); err != nil || !errors.Is(w.Writable("dev"), db.ErrReadOnly) {
		t.Errorf("after a reload: %v, %v", err, w.Writable("dev"))
	}
}

// What a run was started with stays that way when the config file changes
func TestKeepAcrossReloads(t *testing.T) {
	const conf = "version: 1\nconnections:\n  - name: app\n    type: sqlite\n    path: ./app.sqlite\n  - name: ro\n    type: sqlite\n    path: ./ro.sqlite\n    production: true\n"
	edit := func(w *Workspace, s string, n int) {
		write(t, w.Path(), s)
		_ = os.Chtimes(w.Path(), time.Now(), time.Now().Add(time.Duration(n)*time.Second))
		if err := w.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	w := project(t, conf)
	if err := w.Keep([]string{"ro"}); err != nil {
		t.Fatal(err)
	}
	edit(w, conf+"# a comment\n", 1)
	if got := strings.Join(w.Names(), " "); got != "ro" {
		t.Errorf("got %s", got)
	}
	// one that isn't part of this run still counts when it is opened by path
	if n := w.AddTemp(config.Connection{Type: config.SQLite, Path: "app.sqlite"}, false); n != "app" || strings.Join(w.Names(), " ") != "ro app" {
		t.Errorf("got %q, %v", n, w.Names())
	}
	if err := w.Save(config.Connection{Name: "new", Type: config.SQLite, Path: "new.sqlite"}); err != nil || len(w.Names()) != 3 {
		t.Errorf("a database saved later: %v, %v", err, w.Names())
	}

	w = project(t, conf)
	n := w.AddTemp(config.Connection{Type: config.SQLite, Path: "scratch/app.sqlite"}, true)
	if err := w.Keep([]string{n}); err != nil || n == "app" {
		t.Fatalf("got %q, %v", n, err)
	}
	edit(w, conf+"  - name: "+n+"\n    type: sqlite\n    path: ./other.sqlite\n", 1)
	if c, _ := w.Connection(n); c.Path != "scratch/app.sqlite" || len(w.Names()) != 1 {
		t.Errorf("the open database became %+v, %v", c, w.Names())
	}
}

// Once another terminal has opened the project, nobody gets the database of
// the one before, even while that is still busy
func TestRenew(t *testing.T) {
	w := project(t, "version: 1\nconnections:\n  - {name: a, type: sqlite, path: '${T_FILE}', production: true}\n  - {name: same, type: sqlite, path: ./same.sqlite}\n  - {name: pg, type: pgsql, url: 'postgres:///shop'}\n")
	if err := w.Renew([]string{"T_FILE=one.sqlite", "PGHOST=here"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "same"} {
		if err := w.Create(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Unlock("a", "a"); err != nil {
		t.Fatal(err)
	}
	run(t, w, "a", "CREATE TABLE a (id INTEGER PRIMARY KEY); INSERT INTO a VALUES (1)")
	entry := func(name string) *entry {
		t.Helper()
		e, err := w.entry(name)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	old, same, pg := entry("a"), entry("same"), entry("pg")

	if err := w.Renew([]string{"T_FILE=one.sqlite", "PGHOST=here", "OTHER=x"}); err != nil {
		t.Fatal(err)
	}
	if entry("a") != old || entry("pg") != pg || w.Writable("a") != nil {
		t.Error("a variable that has nothing to do with them closed them")
	}

	old.mu.Lock() // busy, so it can't be closed yet
	if err := w.Renew([]string{"T_FILE=two.sqlite", "PGHOST=there"}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(w.Writable("a"), ErrLocked) {
		t.Error("unlocking one database unlocked another")
	}
	if err := w.Create(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	run(t, w, "a", "CREATE TABLE a (id INTEGER PRIMARY KEY)")
	if got := count(t, w, "a"); !strings.Contains(got, "0") {
		t.Errorf("still the first file: %s", got)
	}
	old.mu.Unlock()
	if entry("same") != same {
		t.Error("a database that is where it was is opened again")
	}
	if entry("pg") == pg {
		t.Error("PGHOST leads elsewhere, but the connection stays")
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		old.mu.Lock()
		closed := old.gone && old.open == nil
		old.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the first file is still open")
		}
	}
}
