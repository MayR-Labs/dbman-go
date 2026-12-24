package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/state"
	"github.com/MayR-Labs/dbman-go/internal/workspace"
)

const yaml = `version: 1
connections:
  - name: shop
    type: sqlite
    path: ./shop.sqlite
  - name: live
    type: sqlite
    path: ./live.sqlite
    production: true
  - name: fixed
    type: sqlite
    path: ./fixed.sqlite
    readOnly: true
  - name: far
    type: pgsql
    url: postgres://admin:hunter2@127.0.0.1:1/x
`

type client struct {
	*testing.T
	s  *Server
	p  *project
	ws *workspace.Workspace
}

func start(t *testing.T) *client {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "dbman.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := state.Open(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	c := &client{T: t, s: New(st, "test", nil)}
	t.Cleanup(func() { c.s.Close(); st.Close() })
	c.p = c.open(Request{Saved: Saved{Dir: dir}})
	c.ws = c.p.ws
	ws := c.ws
	for _, n := range []string{"shop", "live"} {
		if err := ws.Create(context.Background(), n); err != nil {
			t.Fatal(err)
		}
	}
	c.ok("POST", "/api/db/shop/script", map[string]any{"sql": "CREATE TABLE a (id INTEGER PRIMARY KEY, n TEXT); INSERT INTO a VALUES (1, 'one'), (2, 'two')"}, nil)
	return c
}

// open opens a project the way a command does
func (c *client) open(in Request) *project {
	c.Helper()
	var o Opened
	c.ok("POST", "/api/open", in, &o)
	p := c.s.project(o.ID)
	if p == nil {
		c.Fatalf("%s isn't open", o.ID)
	}
	return p
}

// its adds the project to the path of what belongs to one
func (c *client) its(path string) string {
	for _, own := range []string{"/p/", "/api/open", "/api/home", "/api/folders", "/api/projects/", "/api/session", "/api/settings", "/api/status", "/api/link", "/api/stop"} {
		if strings.HasPrefix(path, own) {
			return path
		}
	}
	if !strings.HasPrefix(path, "/api/") {
		return path
	}
	return strings.TrimSuffix(c.p.path(), "/") + path
}

func (c *client) request(method, path string, body any) *http.Request {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, err := json.Marshal(b)
		if err != nil {
			c.Fatal(err)
		}
		rd = bytes.NewReader(j)
	}
	r := httptest.NewRequest(method, "http://localhost:4050"+c.its(path), rd)
	r.Header.Set(TokenHeader, c.s.token)
	return r
}

func (c *client) send(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c.s.ServeHTTP(w, r)
	return w
}

func (c *client) ok(method, path string, body, into any) {
	c.Helper()
	w := c.send(c.request(method, path, body))
	if w.Code >= 300 {
		c.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	if into != nil {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			c.Fatalf("%s %s: %v in %s", method, path, err, w.Body)
		}
	}
}

func (c *client) refused(method, path string, body any, status int, code string) {
	c.Helper()
	w := c.send(c.request(method, path, body))
	var e struct{ Error, Message string }
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	if w.Code != status || e.Error != code {
		c.Errorf("%s %s: got %d %s, want %d %s", method, path, w.Code, w.Body, status, code)
	}
}

// Every route but the page, its files and the two that carry their own secret
// needs the token
func TestTokenEverywhere(t *testing.T) {
	c := start(t)
	paths := map[string][]string{
		"GET":    {"/p/closed-1/api/info", "/api/home", "/api/folders", "/api/status", "/api/info", "/api/pulse", "/api/settings", "/api/config", "/api/dbs", "/api/found", "/api/queries", "/api/db/shop/schema", "/api/db/shop/table?name=a", "/api/db/shop/history", "/api/db/shop/recent", "/api/db/shop/migration", "/api/db/shop/history/1/back"},
		"POST":   {"/api/open", "/api/link", "/api/stop", "/api/dbs", "/api/dbs/test", "/api/files/find", "/api/files/upload", "/api/db/shop/create", "/api/db/live/unlock", "/api/db/live/lock", "/api/db/shop/rows", "/api/db/shop/cell", "/api/db/shop/current", "/api/db/shop/linked", "/api/db/shop/plan", "/api/db/shop/save", "/api/db/shop/structure/plan", "/api/db/shop/structure", "/api/db/shop/query", "/api/db/shop/script", "/api/db/shop/explain", "/api/db/shop/snapshot", "/api/db/shop/history/1/back", "/api/db/shop/download", "/api/db/shop/import/file", "/api/db/shop/import/plan", "/api/db/shop/import", "/api/db/shop/migration"},
		"PUT":    {"/api/settings", "/api/queries"},
		"DELETE": {"/api/projects/x", "/api/switched", "/api/queries/x.sql", "/api/db/shop", "/api/db/shop/recent", "/api/db/shop/history/1"},
	}
	for method, list := range paths {
		for _, p := range list {
			for _, token := range []string{"", "x", c.s.token[:len(c.s.token)-1], c.s.token + "0"} {
				r := c.request(method, p, map[string]any{})
				r.Header.Del(TokenHeader)
				if token != "" {
					r.Header.Set(TokenHeader, token)
				}
				if w := c.send(r); w.Code != http.StatusUnauthorized {
					t.Errorf("%s %s with token %q: %d", method, p, token, w.Code)
				}
			}
		}
	}
	// the token isn't accepted in the address, where it would end up in logs
	r := c.request("GET", "/api/info?token="+c.s.token, nil)
	r.Header.Del(TokenHeader)
	if w := c.send(r); w.Code != http.StatusUnauthorized {
		t.Errorf("a token in the query: %d", w.Code)
	}
}

func TestOtherSitesAndHosts(t *testing.T) {
	c := start(t)
	for _, tc := range []struct {
		host, origin, site string
		want               int
	}{
		{"localhost:4050", "", "", 200},
		{"127.0.0.1:4050", "http://127.0.0.1:4050", "same-origin", 200},
		{"[::1]:4050", "http://[::1]:4050", "same-origin", 200},
		{"localhost:4050", "", "none", 200},
		{"evil.example:4050", "", "", 403}, // DNS rebinding
		{"localhost.evil.example", "", "", 403},
		{"192.168.1.4:4050", "", "", 403},
		{"", "", "", 403},
		{"localhost:4050", "https://evil.example", "", 403},
		{"localhost:4050", "http://localhost:3000", "", 403}, // another local app
		{"localhost:4050", "https://localhost:4050", "", 403},
		{"localhost:4050", "null", "", 403},
		{"localhost:4050", "", "cross-site", 403},
		{"localhost:4050", "", "same-site", 403},
	} {
		r := c.request("GET", "/api/info", nil)
		r.Host = tc.host
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.site != "" {
			r.Header.Set("Sec-Fetch-Site", tc.site)
		}
		if w := c.send(r); w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		} else if w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%+v: sent a CORS header", tc)
		}
	}
}

func TestPage(t *testing.T) {
	c := start(t)
	r := httptest.NewRequest("GET", "http://localhost:4050/", nil)
	w := c.send(r)
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self';", "frame-ancestors 'none'", "form-action 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("no %q in %q", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe") {
		t.Errorf("the policy allows unsafe things: %s", csp)
	}
	if b := w.Body.String(); w.Code != 200 || strings.Contains(b, c.s.token) || strings.Contains(b, "__NONCE__") || !strings.Contains(b, `data-accent="cobalt"`) {
		t.Errorf("got %d\n%s", w.Code, b)
	}
	if second := c.send(r).Header().Get("Content-Security-Policy"); second == csp {
		t.Error("the nonce is the same twice")
	}
	c.ok("PUT", "/api/settings", map[string]any{"theme": "dark", "accent": `x" onload="alert(1)`}, nil)
	if b := c.send(r).Body.String(); !strings.Contains(b, `data-theme="dark"`) || strings.Contains(b, "onload") {
		t.Errorf("got %s", b)
	}
	c.ok("PUT", "/api/settings", map[string]any{"accent": "plum"}, nil)
	if b := c.send(r).Body.String(); !strings.Contains(b, `data-theme="dark" data-accent="plum"`) {
		t.Errorf("settings weren't merged: %s", b)
	}
	if w := c.send(httptest.NewRequest("GET", "http://localhost:4050/../../etc/passwd", nil)); w.Code == 200 {
		t.Error("served a file from outside")
	}
}

func TestOneTimeCode(t *testing.T) {
	c := start(t)
	link := c.s.link("/")
	if strings.Contains(link, c.s.token) {
		t.Fatal("the link for other programs holds the token")
	}
	_, code, _ := strings.Cut(link, "#code=")
	try := func(code string) int {
		r := c.request("POST", "/api/session", map[string]string{"code": code})
		r.Header.Del(TokenHeader)
		w := c.send(r)
		if w.Code == 200 && !strings.Contains(w.Body.String(), c.s.token) {
			t.Error("no token in the answer")
		}
		return w.Code
	}
	if got := try("wrong"); got != 401 {
		t.Errorf("a wrong code: %d", got)
	}
	if got := try(code); got != 200 {
		t.Errorf("the right code: %d", got)
	}
	if got := try(code); got != 401 {
		t.Errorf("the code worked twice: %d", got)
	}
	if got := try(""); got != 401 {
		t.Errorf("an empty code: %d", got)
	}
	_, code, _ = strings.Cut(c.s.link("/"), "#code=")
	c.s.codes[code] = time.Now().Add(-time.Second)
	if got := try(code); got != 401 {
		t.Errorf("an old code: %d", got)
	}
}

func TestPortFallback(t *testing.T) {
	c := start(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	if port > 65000 {
		t.Skip("too close to the last port")
	}
	if err := c.s.Listen(port); err != nil {
		t.Fatal(err)
	}
	if c.s.Port <= port || c.s.Port > port+100 || c.s.Wanted != port || !strings.Contains(c.s.link("/"), ":"+strconv.Itoa(c.s.Port)+"/#code=") {
		t.Errorf("wanted %d, got %d, %s", port, c.s.Port, c.s.link("/"))
	}
	// a second dbman gets yet another one
	two := New(c.s.store, "test", nil)
	if err := two.Listen(port); err != nil {
		t.Fatal(err)
	}
	if two.Port == c.s.Port {
		t.Error("two on one port")
	}
	for _, ln := range two.lns {
		if ip := ln.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
			t.Errorf("listening on %s", ip)
		}
		ln.Close()
	}
	// something only on IPv6 makes the port busy too: localhost may mean either
	if six, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		defer six.Close()
		p := six.Addr().(*net.TCPAddr).Port
		three := New(c.s.store, "test", nil)
		if err := three.Listen(p); err != nil {
			t.Fatal(err)
		}
		if three.Port == p {
			t.Error("shared a port with another program")
		}
		for _, ln := range three.lns {
			ln.Close()
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.s.Serve(ctx) }()
	res, err := http.Get(c.s.Address() + "/api/home")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("got %d", res.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(8 * time.Second):
		t.Error("it didn't stop")
	}
}

type row struct {
	Key   json.RawMessage   `json:"key"`
	Cells []json.RawMessage `json:"cells"`
}

func (c *client) rows(db string) []row {
	c.Helper()
	var p struct{ Rows []row }
	c.ok("POST", "/api/db/"+db+"/rows", map[string]any{"table": "a", "sort": "id"}, &p)
	return p.Rows
}

func TestEditReviewUndo(t *testing.T) {
	c := start(t)
	rows := c.rows("shop")
	edit := map[string]any{"table": "a", "kind": "update", "key": rows[0].Key, "set": map[string]any{"n": "uno"}, "was": map[string]any{"id": 1, "n": "one"}}
	var plan struct {
		Hash, Undo string
		Statements []struct{ SQL string }
	}
	c.ok("POST", "/api/db/shop/plan", map[string]any{"edits": []any{edit}}, &plan)
	if plan.Hash == "" || plan.Undo != "copy" || len(plan.Statements) != 1 {
		t.Fatalf("got %+v", plan)
	}
	c.refused("POST", "/api/db/shop/save", map[string]any{"edits": []any{edit}, "expect": "something else"}, 409, "review")
	var saved struct{ ID int64 }
	c.ok("POST", "/api/db/shop/save", map[string]any{"edits": []any{edit}, "expect": plan.Hash}, &saved)
	if got := string(c.rows("shop")[0].Cells[1]); got != `"uno"` {
		t.Errorf("got %s", got)
	}
	c.refused("POST", "/api/db/shop/save", map[string]any{"edits": []any{edit}}, 409, "conflict")
	id := strconv.FormatInt(saved.ID, 10)
	c.ok("GET", "/api/db/shop/history/"+id+"/back", nil, nil)
	c.ok("POST", "/api/db/shop/history/"+id+"/back", map[string]any{}, nil)
	if got := string(c.rows("shop")[0].Cells[1]); got != `"one"` {
		t.Errorf("after undo: %s", got)
	}
	c.refused("POST", "/api/db/shop/history/999/back", map[string]any{}, 404, "not_found")
	c.refused("POST", "/api/db/shop/save", map[string]any{"edit": 1}, 400, "bad_request")
	c.refused("GET", "/api/db/nope/schema", nil, 404, "not_found")
}

// The server, not the page, decides what may be written
func TestGuards(t *testing.T) {
	c := start(t)
	create := map[string]any{"sql": "CREATE TABLE a (id INTEGER PRIMARY KEY, n TEXT)"}
	writes := map[string]any{
		"script": create, "save": map[string]any{}, "plan": map[string]any{}, "structure": map[string]any{}, "structure/plan": map[string]any{},
		"import": map[string]any{}, "import/plan": map[string]any{}, "import/file?name=x.csv": "a\n1\n", "history/1/back": map[string]any{},
	}
	for path, body := range writes {
		c.refused("POST", "/api/db/live/"+path, body, 403, "locked")
	}
	c.refused("POST", "/api/db/live/query", create, 403, "locked")
	c.refused("POST", "/api/db/live/unlock", map[string]string{"name": "LIVE"}, 403, "wrong_name")
	c.ok("POST", "/api/db/live/unlock", map[string]string{"name": "live"}, nil)

	// unlocked, it still has to be reviewed: auto-sync can't write to it
	c.refused("POST", "/api/db/live/script", create, 409, "review")
	var run struct {
		NeedsWrite bool
		Plan       struct{ Hash string }
	}
	c.ok("POST", "/api/db/live/query", create, &run)
	if !run.NeedsWrite || run.Plan.Hash == "" {
		t.Fatalf("got %+v", run)
	}
	create["expect"] = run.Plan.Hash
	c.ok("POST", "/api/db/live/script", create, nil)
	insert := map[string]any{"table": "a", "kind": "insert", "set": map[string]any{"n": "x"}}
	c.refused("POST", "/api/db/live/save", map[string]any{"edits": []any{insert}}, 409, "review")
	c.refused("POST", "/api/db/live/structure", map[string]any{"op": map[string]any{"op": "dropTable", "table": "a"}}, 409, "review")
	c.ok("POST", "/api/db/live/lock", nil, nil)
	c.refused("POST", "/api/db/live/save", map[string]any{"edits": []any{insert}}, 403, "locked")

	c.refused("POST", "/api/db/fixed/unlock", map[string]string{"name": "fixed"}, 422, "failed")
	if err := os.WriteFile(filepath.Join(c.ws.Dir, "fixed.sqlite"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c.refused("POST", "/api/db/fixed/script", map[string]any{"sql": "CREATE TABLE b (c)"}, 403, "read_only")
	c.refused("POST", "/api/db/fixed/query", map[string]any{"sql": "CREATE TABLE b (c)"}, 403, "read_only")
	// a read that hides a write doesn't get through either
	w := c.send(c.request("POST", "/api/db/shop/query", map[string]any{"sql": "PRAGMA user_version = 7"}))
	if !strings.Contains(w.Body.String(), `"needsWrite":true`) {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}

func TestPasswordsStayHidden(t *testing.T) {
	c := start(t)
	for _, p := range []string{"/api/info", "/api/dbs", "/api/config", "/api/found", "/api/pulse?db=far", "/api/db/far/schema"} {
		w := c.send(c.request("GET", p, nil))
		if strings.Contains(w.Body.String(), "hunter2") {
			t.Errorf("%s shows the password: %s", p, w.Body)
		}
	}
	w := c.send(c.request("GET", "/api/config", nil))
	if !strings.Contains(w.Body.String(), "admin@127.0.0.1:1") {
		t.Errorf("got %s", w.Body)
	}
	w = c.send(c.request("POST", "/api/dbs/test", map[string]any{"type": "mysql", "url": "mysql://root:hunter2@127.0.0.1:1/x"}))
	if w.Code < 400 || strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}

func TestDownloads(t *testing.T) {
	c := start(t)
	link := func(body map[string]any) string {
		var out struct{ URL string }
		c.ok("POST", "/api/db/shop/download", body, &out)
		return out.URL
	}
	get := func(path string) *httptest.ResponseRecorder {
		return c.send(httptest.NewRequest("GET", "http://localhost:4050"+path, nil))
	}
	u := link(map[string]any{"format": "csv", "rows": map[string]any{"table": "a", "filters": []any{map[string]any{"column": "n", "op": "=", "value": "two"}}}})
	if w := get(u); w.Code != 200 || w.Body.String() != "id,n\n2,two\n" || w.Header().Get("Content-Disposition") != `attachment; filename="a.csv"` {
		t.Errorf("got %d %q %v", w.Code, w.Body, w.Header())
	}
	if w := get(u); w.Code != http.StatusGone {
		t.Errorf("the link worked twice: %d", w.Code)
	}
	if w := get(link(map[string]any{"format": "json", "sql": "SELECT n FROM a ORDER BY id", "name": "../x\"y"})); w.Code != 200 || strings.ContainsAny(strings.TrimPrefix(w.Header().Get("Content-Disposition"), "attachment; filename="), "/\\") || strings.Join(strings.Fields(w.Body.String()), "") != `[{"n":"one"},{"n":"two"}]` {
		t.Errorf("got %d %s %v", w.Code, w.Body, w.Header())
	}
	if w := get(link(map[string]any{"format": "csv", "sql": "DELETE FROM a"})); w.Code == 200 || len(c.rows("shop")) != 2 {
		t.Errorf("an export changed the data: %d", w.Code)
	}
	c.refused("POST", "/api/db/shop/download", map[string]any{"format": "exe", "sql": "SELECT 1"}, 400, "bad_request")
}

func TestImport(t *testing.T) {
	c := start(t)
	var file struct {
		ID   string
		Rows int
	}
	c.ok("POST", "/api/db/shop/import/file?name=..%2Fmore.csv", "id,n\n3,three\n4,\n", &file)
	if file.Rows != 2 {
		t.Fatalf("got %+v", file)
	}
	in := map[string]any{"id": file.ID, "table": "a"}
	var plan struct{ Hash string }
	c.ok("POST", "/api/db/shop/import/plan", in, &plan)
	in["expect"] = "x"
	c.refused("POST", "/api/db/shop/import", in, 409, "review")
	in["expect"] = plan.Hash
	c.ok("POST", "/api/db/shop/import", in, nil)
	if n := len(c.rows("shop")); n != 4 {
		t.Errorf("%d rows", n)
	}
	c.refused("POST", "/api/db/shop/import", map[string]any{"id": "zzz", "table": "a"}, 400, "bad_request")
}

func TestQueriesAndMigration(t *testing.T) {
	c := start(t)
	var q struct{ File string }
	c.ok("PUT", "/api/queries", map[string]string{"name": "All rows", "sql": "SELECT * FROM a"}, &q)
	c.refused("PUT", "/api/queries", map[string]string{"name": "All rows", "sql": "SELECT 1"}, 409, "exists")
	c.ok("DELETE", "/api/queries/"+q.File, nil, nil)
	if w := c.send(c.request("DELETE", "/api/queries/..%2F..%2Fdbman.yaml", nil)); w.Code < 400 {
		t.Error("deleted the config")
	}
	c.ok("POST", "/api/db/shop/structure", map[string]any{"op": map[string]any{"op": "addColumn", "table": "a", "columns": []any{map[string]any{"name": "note", "type": "TEXT"}}}}, nil)
	var m struct {
		Changes []struct {
			ID   int64
			Done bool
		}
	}
	c.ok("GET", "/api/db/shop/migration", nil, &m)
	if len(m.Changes) == 0 {
		t.Fatal("no structure changes")
	}
	last := m.Changes[len(m.Changes)-1].ID
	var out struct {
		Files []struct{ Name, Content string }
	}
	c.ok("POST", "/api/db/shop/migration", map[string]any{"ids": []int64{last}, "name": "Add note", "style": "goose"}, &out)
	if _, err := os.Stat(filepath.Join(c.ws.Dir, "migrations")); err == nil {
		t.Error("a preview wrote files")
	}
	c.ok("POST", "/api/db/shop/migration", map[string]any{"ids": []int64{last}, "name": "Add note", "style": "goose", "write": true}, &out)
	b, err := os.ReadFile(filepath.Join(c.ws.Dir, "migrations", out.Files[0].Name))
	if err != nil || !strings.Contains(string(b), "ADD COLUMN") || !strings.Contains(string(b), "+goose Down") {
		t.Errorf("got %s, %v", b, err)
	}
	c.ok("GET", "/api/db/shop/migration", nil, &m)
	if !m.Changes[len(m.Changes)-1].Done {
		t.Error("it isn't marked as written")
	}
}

func TestAddAndUpload(t *testing.T) {
	c := start(t)
	w := c.send(c.request("POST", "/api/files/upload?name=..%2F..%2Fevil.sqlite", "not a database at all"))
	if w.Code < 400 {
		t.Error("took a file that isn't a database")
	}
	b, err := os.ReadFile(filepath.Join(c.ws.Dir, "live.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 { // an empty database has no header yet
		b, _ = os.ReadFile(filepath.Join(c.ws.Dir, "shop.sqlite"))
	}
	var up struct{ Path string }
	c.ok("POST", "/api/files/upload?name=..%2F..%2Fshop.sqlite", string(b), &up)
	if up.Path == "./shop.sqlite" || !strings.HasPrefix(up.Path, "./shop") {
		t.Errorf("saved as %s", up.Path)
	}
	var added struct{ Name string }
	c.ok("POST", "/api/dbs", map[string]any{"name": "copy", "type": "sqlite", "path": up.Path, "save": true}, &added)
	text, _ := os.ReadFile(filepath.Join(c.ws.Dir, "dbman.yaml"))
	if !strings.Contains(string(text), up.Path) {
		t.Errorf("not in the config:\n%s", text)
	}
	c.ok("POST", "/api/dbs", map[string]any{"name": "temp", "type": "sqlite", "path": "./t.sqlite", "create": true}, &added)
	c.ok("GET", "/api/db/temp/schema", nil, nil)
	c.ok("DELETE", "/api/db/temp", nil, nil)
	c.refused("DELETE", "/api/db/copy", nil, 422, "failed")
}

// A Git branch change is told until it is answered, one database at a time
func TestBranchNotices(t *testing.T) {
	c := start(t)
	dir := c.ws.Dir
	head := func(b string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/"+b+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	type notice struct {
		DB    string
		Entry int64
	}
	pulse := func() []notice {
		t.Helper()
		var p struct{ Switched []notice }
		c.ok("GET", "/api/pulse", nil, &p)
		return p.Switched
	}
	insert := func(name, sql string) {
		t.Helper()
		if name == "live" {
			c.ok("POST", "/api/db/live/unlock", map[string]any{"name": "live"}, nil)
		}
		d, err := c.ws.DB(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Script(context.Background(), sql, 1, db.ChangeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "dbman.yaml"), []byte(strings.Replace(yaml, "version: 1\n", "version: 1\nsnapshots:\n  followBranch: true\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	insert("live", "CREATE TABLE b (n); INSERT INTO b VALUES (1)")
	head("main")
	if got := pulse(); len(got) != 0 {
		t.Errorf("the first look: %+v", got)
	}
	head("feature")
	if got := pulse(); len(got) != 2 || got[0].Entry != 0 {
		t.Fatalf("got %+v", got)
	}
	c.ok("DELETE", "/api/switched?db=shop", nil, nil)
	if got := pulse(); len(got) != 1 || got[0].DB != "live" {
		t.Errorf("one was answered: %+v", got)
	}
	insert("shop", "INSERT INTO a VALUES (3, 'three')") // live stays the same
	head("main")
	got := pulse()
	if len(got) != 1 || got[0].DB != "shop" || got[0].Entry == 0 {
		t.Fatalf("got %+v", got)
	}
	if n := len(c.rows("shop")); n != 3 {
		t.Errorf("the data changed by itself: %d rows", n)
	}
	c.ok("POST", fmt.Sprintf("/api/db/shop/history/%d/back", got[0].Entry), map[string]any{}, nil)
	if n := len(c.rows("shop")); n != 2 {
		t.Errorf("main had 2 rows, not %d", n)
	}
	if got := pulse(); len(got) != 0 {
		t.Errorf("still told after using it: %+v", got)
	}
}
