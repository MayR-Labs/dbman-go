package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lite(path string) Added {
	return Added{Connection: config.Connection{Type: config.SQLite, Path: path}, Create: true}
}

func TestSeveralProjects(t *testing.T) {
	c := start(t)
	dir := c.ws.Dir
	one := c.p

	// the same folder is the same project, however it is written
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err == nil {
		if p := c.open(Request{Saved: Saved{Dir: link}}); p != one {
			t.Error("a link to the folder is another project")
		}
	}
	if p := c.open(Request{Saved: Saved{Dir: dir + "/../" + filepath.Base(dir), Config: filepath.Join(dir, "dbman.yaml")}}); p != one {
		t.Error("naming its own config file makes another project")
	}

	// some of its databases, and a file, are open beside it
	some := c.open(Request{Saved: Saved{Dir: dir, Names: []string{"shop"}}})
	if names := some.ws.Names(); some == one || len(names) != 1 || names[0] != "shop" || len(one.ws.Names()) != 4 {
		t.Errorf("got %v and %v", names, one.ws.Names())
	}
	// an elsewhere of the same shape: names repeat, data doesn't
	other := t.TempDir()
	write(t, filepath.Join(other, "dbman.yaml"), "version: 1\nconnections:\n  - {name: shop, type: sqlite, path: ./shop.sqlite}\n")
	two := c.open(Request{Saved: Saved{Dir: other}})
	if err := two.ws.Create(context.Background(), "shop"); err != nil {
		t.Fatal(err)
	}
	c.p = two
	c.ok("POST", "/api/db/shop/script", map[string]any{"sql": "CREATE TABLE only_here (id INTEGER PRIMARY KEY)"}, nil)
	var sc struct{ Tables []struct{ Name string } }
	c.p = one
	c.ok("GET", "/api/db/shop/schema", nil, &sc)
	if len(sc.Tables) != 1 || sc.Tables[0].Name != "a" {
		t.Errorf("one project sees another's tables: %+v", sc)
	}
	// both on one file: what one changes, the other reads
	c.p = some
	c.ok("POST", "/api/db/shop/script", map[string]any{"sql": "INSERT INTO a VALUES (3, 'three')"}, nil)
	c.p = one
	if n := len(c.rows("shop")); n != 3 {
		t.Errorf("got %d rows", n)
	}

	// what one was given stays there
	var up struct{ URL string }
	c.ok("POST", "/api/db/shop/download", map[string]any{"format": "csv", "sql": "SELECT 1"}, &up)
	if !strings.HasPrefix(up.URL, one.path()+"download/") {
		t.Errorf("got %s", up.URL)
	}
	elsewhere := two.path() + "download/" + filepath.Base(up.URL)
	if w := c.send(httptest.NewRequest("GET", "http://localhost:4050"+elsewhere, nil)); w.Code != 410 {
		t.Errorf("another project's ticket: %d", w.Code)
	}
	if _, err := one.ws.Unlock("live", "live"); err != nil {
		t.Fatal(err)
	}
	p := c.open(Request{Saved: Saved{Dir: dir, Names: []string{"live"}}})
	if p.ws.Writable("live") == nil {
		t.Error("unlocking in one window unlocked another")
	}
}

func TestProjectVariables(t *testing.T) {
	c := start(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "dbman.yaml"), "version: 1\nconnections:\n  - {name: a, type: sqlite, path: '${DBMAN_T_FILE}'}\n")
	c.p = c.open(Request{Saved: Saved{Dir: dir}, Env: []string{"DBMAN_T_FILE=one.sqlite"}})
	c.ok("POST", "/api/db/a/create", nil, nil)
	c.ok("POST", "/api/db/a/script", map[string]any{"sql": "CREATE TABLE a (id INTEGER PRIMARY KEY, n TEXT); INSERT INTO a VALUES (1, 'one')"}, nil)
	if _, err := os.Stat(filepath.Join(dir, "one.sqlite")); err != nil {
		t.Fatal(err)
	}
	// opened from the home screen, it keeps what the terminal gave it
	if p := c.open(Request{ID: c.p.id}); p != c.p || len(c.rows("a")) != 1 {
		t.Error("its variables are gone")
	}
	// from another terminal, it has that one's
	c.open(Request{Saved: Saved{Dir: dir}, Env: []string{"DBMAN_T_FILE=two.sqlite", "DBMAN_T_KEY=hunter2"}})
	c.ok("POST", "/api/db/a/create", nil, nil)
	c.ok("POST", "/api/db/a/script", map[string]any{"sql": "CREATE TABLE a (id INTEGER PRIMARY KEY, n TEXT)"}, nil)
	if n := len(c.rows("a")); n != 0 {
		t.Errorf("still the first file, with %d rows", n)
	}
	// the variables are nowhere on disk
	files, _ := filepath.Glob(filepath.Join(c.s.store.Dir(), "state.sqlite*"))
	for _, f := range files {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), "hunter2") {
			t.Errorf("a variable is kept in %s", f)
		}
	}
}

func TestHome(t *testing.T) {
	c := start(t)
	type item struct {
		shown
	}
	list := func() (out []item) {
		c.Helper()
		var h struct{ Projects []item }
		c.ok("GET", "/api/home", nil, &h)
		return h.Projects
	}
	got := list()
	if len(got) != 1 || !got[0].Open || got[0].Only || len(got[0].DBs) != 4 || !got[0].DBs[1].Production || got[0].Config != "dbman.yaml" {
		t.Fatalf("got %+v", got)
	}
	file := filepath.Join(t.TempDir(), "notes.db")
	c.open(Request{Saved: Saved{Dir: c.ws.Dir, Add: []Added{lite(file)}}})
	if got = list(); len(got) != 2 || got[0].Name != "notes.db" || !got[0].Only {
		t.Errorf("the newest isn't first: %+v", got)
	}

	// a password that is only in the address is never written down
	c.refused("POST", "/api/open", Request{Saved: Saved{Dir: c.ws.Dir, Add: []Added{{Connection: config.Connection{Type: config.PgSQL, URL: "postgres://me:hunter2@127.0.0.1:1/x"}}}}}, 422, "failed")
	secret := Saved{Dir: c.ws.Dir, Add: []Added{{Connection: config.Connection{Type: config.PgSQL, URL: "postgres://me:hunter2@h/x"}}}}
	c.s.remember(&project{id: "secret-1", saved: secret})
	if got = list(); len(got) != 2 {
		t.Errorf("it is remembered: %+v", got)
	}

	// another dbman, later: the list is there, and a project opens by its page
	c.s.Close()
	was := c.p
	c.s = New(c.s.store, "test", nil)
	if got = list(); len(got) != 2 || got[0].Open || got[1].ID != was.id {
		t.Fatalf("got %+v", got)
	}
	c.refused("GET", "/api/info", nil, 404, "closed")
	if w := c.send(httptest.NewRequest("GET", "http://localhost:4050"+was.path(), nil)); w.Code != 200 {
		t.Errorf("its page: %d", w.Code)
	}
	c.p = c.open(Request{ID: was.id})
	if n := len(c.rows("shop")); n != 2 {
		t.Errorf("got %d rows", n)
	}
	// a file that is gone isn't made again
	_ = os.Remove(file)
	c.refused("POST", "/api/open", Request{ID: got[0].ID}, 422, "failed")
	if _, err := os.Stat(file); err == nil {
		t.Error("opening it again made the file")
	}

	c.ok("DELETE", "/api/projects/"+got[0].ID, nil, nil)
	c.ok("DELETE", "/api/projects/"+was.id, nil, nil)
	if got = list(); len(got) != 0 {
		t.Errorf("got %+v", got)
	}
	c.refused("POST", "/api/open", Request{ID: was.id}, 404, "closed")
	for _, v := range []Saved{{}, {Dir: "relative"}, {Dir: filepath.Join(t.TempDir(), "gone")}, {Dir: t.TempDir(), Add: []Added{{Connection: config.Connection{Type: config.SQLite, Path: "x.db"}}}}} {
		c.refused("POST", "/api/open", Request{Saved: v}, 400, "bad_request")
	}
}

func TestRest(t *testing.T) {
	c := start(t)
	leave := c.p.enter()
	c.s.rest(0)
	if c.p.resting {
		t.Error("closed in the middle of a request")
	}
	leave()
	c.s.rest(time.Hour)
	if c.p.resting {
		t.Error("closed too early")
	}
	d, err := c.ws.DB(context.Background(), "shop")
	if err != nil {
		t.Fatal(err)
	}
	c.s.rest(0)
	if again, err := c.ws.DB(context.Background(), "shop"); err != nil || again == d {
		t.Errorf("it was left open (%v)", err)
	}
	if n := len(c.rows("shop")); n != 2 {
		t.Errorf("got %d rows", n)
	}
}

func TestFolders(t *testing.T) {
	c := start(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "api", "dbman.yaml"), "version: 1\n")
	write(t, filepath.Join(dir, "web", "x.txt"), "")
	write(t, filepath.Join(dir, ".git", "x"), "")
	write(t, filepath.Join(dir, "a.sqlite"), "")
	write(t, filepath.Join(dir, "b.txt"), "")
	var got struct {
		Path, Up, File string
		Folders, Files []folder
	}
	c.ok("GET", "/api/folders?path="+dir, nil, &got)
	if got.Path != dir || got.Up != filepath.Dir(dir) || len(got.Folders) != 2 || !got.Folders[0].Project || got.Folders[1].Project || len(got.Files) != 1 || got.Files[0].Name != "a.sqlite" {
		t.Errorf("got %+v", got)
	}
	c.ok("GET", "/api/folders?path="+filepath.Join(dir, "a.sqlite"), nil, &got)
	if got.File != filepath.Join(dir, "a.sqlite") {
		t.Errorf("got %+v", got)
	}
	c.refused("GET", "/api/folders?path=web", nil, 400, "bad_request")
	c.refused("GET", "/api/folders?path="+filepath.Join(dir, "nope"), nil, 400, "bad_request")
}

func TestLink(t *testing.T) {
	c := start(t)
	page := func(path string) string {
		var l Linked
		c.ok("POST", "/api/link", map[string]string{"path": path}, &l)
		if !strings.Contains(l.Link, l.Path+"#code=") || strings.Contains(l.Link, c.s.token) {
			t.Errorf("got %+v", l)
		}
		return l.Path
	}
	if got := page(""); got != "/" {
		t.Errorf("got %s", got)
	}
	c.open(Request{Saved: Saved{Dir: c.ws.Dir}, Env: []string{"A=1"}}) // from a terminal
	if got := page(""); got != c.p.path() {
		t.Errorf("the app shows %s", got)
	}
	if got := page(""); got != "/" {
		t.Errorf("the app shows it twice: %s", got)
	}
	for _, path := range []string{"//evil.example/", "/p/../x/", "/p/a#token=/", "https://evil.example/"} {
		c.refused("POST", "/api/link", map[string]string{"path": path}, 400, "bad_request")
	}
}
