package cmd

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// The test binary runs again as dbman itself, so these tests see what a person
// would: arguments in, output and an exit code out.
func TestMain(m *testing.M) {
	if os.Getenv("DBMAN_TEST_AS_CLI") != "" {
		Execute()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type cli struct {
	*testing.T
	dir  string
	home string
	env  []string // more variables
}

func newCLI(t *testing.T) *cli {
	t.Helper()
	t.Parallel()
	return &cli{T: t, dir: t.TempDir(), home: t.TempDir()}
}

func (c *cli) command(args ...string) *exec.Cmd {
	x := exec.Command(os.Args[0], args...)
	x.Dir = c.dir
	for _, e := range os.Environ() {
		if k, _, _ := strings.Cut(e, "="); k != "CI" && k != "DATABASE_URL" && !strings.HasPrefix(k, "DBMAN_") {
			x.Env = append(x.Env, e)
		}
	}
	x.Env = append(x.Env, "DBMAN_TEST_AS_CLI=1", "DBMAN_HOME="+c.home, "NO_COLOR=1", "CI=true")
	x.Env = append(x.Env, c.env...)
	return x
}

func (c *cli) try(args ...string) (stdout, stderr string, ok bool) {
	c.Helper()
	x := c.command(args...)
	var out, errs bytes.Buffer
	x.Stdout, x.Stderr = &out, &errs
	err := x.Run()
	return out.String(), errs.String(), err == nil
}

// run expects success and returns what went to stdout
func (c *cli) run(args ...string) string {
	c.Helper()
	out, errs, ok := c.try(args...)
	if !ok {
		c.Fatalf("dbman %s failed:\n%s", strings.Join(args, " "), errs)
	}
	return out
}

// fails expects an error that mentions want, and returns all output
func (c *cli) fails(want string, args ...string) string {
	c.Helper()
	out, errs, ok := c.try(args...)
	if ok || !strings.Contains(errs, want) {
		c.Errorf("dbman %s: want an error with %q, got (ok %v)\n%s", strings.Join(args, " "), want, ok, errs)
	}
	return out + errs
}

func (c *cli) write(name, content string) {
	c.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, name), []byte(content), 0o644); err != nil {
		c.Fatal(err)
	}
}

func (c *cli) read(name string) string {
	c.Helper()
	b, err := os.ReadFile(filepath.Join(c.dir, name))
	if err != nil {
		c.Fatal(err)
	}
	return string(b)
}

// sqlite changes a file the way another program would
func (c *cli) sqlite(name, statements string) {
	c.Helper()
	d, err := sql.Open("sqlite", filepath.Join(c.dir, name))
	if err != nil {
		c.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(statements); err != nil {
		c.Fatal(err)
	}
}

const people = `CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL, email TEXT UNIQUE, big INTEGER, photo BLOB, joined DATETIME);
INSERT INTO people VALUES (1, 'Ada', 'ada@example.com', 9007199254740993, x'00ff10', '2026-01-02 03:04:05'), (2, 'Tunde "T" O''Neil, Jr', NULL, NULL, NULL, NULL), (3, 'Line
two', 'z@example.com', -1, x'', '2026-02-02 00:00:00');`

func TestInitFindsDatabases(t *testing.T) {
	c := newCLI(t)
	c.sqlite("shop.sqlite", people)
	c.write("notes.sqlite", "this is not a database")
	c.write(".env", "DATABASE_URL=postgres://me:hunter2@127.0.0.1:1/live\n")
	c.run("init")
	y := c.read("dbman.yaml")
	for _, want := range []string{"url: ${DATABASE_URL}", "path: ./shop.sqlite", "# "} {
		if !strings.Contains(y, want) {
			t.Errorf("%q is missing from\n%s", want, y)
		}
	}
	if strings.Contains(y, "hunter2") || strings.Contains(y, "notes") {
		t.Errorf("the config holds what it shouldn't:\n%s", y)
	}
	c.fails("already exists", "init")

	var list []struct {
		Name      string
		Connected bool
		Tables    int
		Error     string
	}
	out := c.run("list", "--json")
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Connected || list[0].Error == "" || !list[1].Connected || list[1].Tables != 1 {
		t.Errorf("got %+v", list)
	}
	if table := c.run("list"); strings.Contains(table+out, "hunter2") {
		t.Error("list shows a password")
	}
	c.fails("not every database connects", "list", "--check")

	j := newJSON(c)
	if !strings.Contains(j, `"connections": [`) || !strings.Contains(j, `"path": "./shop.sqlite"`) {
		t.Errorf("got %s", j)
	}
}

func newJSON(c *cli) string {
	c.Helper()
	if err := os.Remove(filepath.Join(c.dir, "dbman.yaml")); err != nil {
		c.Fatal(err)
	}
	c.run("init", "--json")
	return c.read("dbman.json")
}

func TestAdd(t *testing.T) {
	c := newCLI(t)
	c.write("dbman.yaml", "version: 1 # keep me\nconnections:\n  # and me\n  - {name: a, type: sqlite, path: a.sqlite}\n")
	c.run("add", "b", "--url", "mysql://me:${PW}@127.0.0.1:1/b", "--production")
	c.run("add", "--path", "data/c.sqlite", "--read-only", "--private", "users.email")
	y := c.read("dbman.yaml")
	for _, want := range []string{"# keep me", "# and me", "name: b", "type: mysql", "${PW}", "production: true", "name: c", "readOnly: true", "users.email"} {
		if !strings.Contains(y, want) {
			t.Errorf("%q is missing from\n%s", want, y)
		}
	}
	c.fails("already a database named", "add", "b", "--path", "x.sqlite")
	c.fails("--path, --url or --host", "add", "d")
	if out := c.fails("${D_PASSWORD}", "add", "d", "--url", "postgres://me:hunter2@127.0.0.1:1/d"); strings.Contains(out, "hunter2") {
		t.Errorf("the password is shown:\n%s", out)
	}
	c.fails("${D_PASSWORD}", "add", "d", "--type", "mysql", "--host", "h", "--database", "d", "--password", "hunter2")
	c.fails("${D_PASSWORD}", "add", "d", "--url", "postgres://me@127.0.0.1:1/d?password=hunter2")
	c.fails("after :-", "add", "d", "--url", "postgres://me:${PW:-hunter2}@127.0.0.1:1/d")
	if strings.Contains(c.read("dbman.yaml"), "hunter2") {
		t.Error("a refused password was written")
	}
	if _, errs, ok := c.try("add", "d", "--url", "postgres://me:hunter2@127.0.0.1:1/d", "--plain-password"); !ok || strings.Contains(errs, "hunter2") {
		t.Errorf("ok %v\n%s", ok, errs)
	}
}

// reverse finds the number that undo says takes it back
func (c *cli) reverse(said string) string {
	c.Helper()
	m := regexp.MustCompile("`dbman undo (\\d+)` reverses").FindStringSubmatch(said)
	if m == nil {
		c.Fatalf("undo doesn't say how to reverse it:\n%s", said)
	}
	return m[1]
}

func TestQueryAndUndo(t *testing.T) {
	c := newCLI(t)
	c.sqlite("a.sqlite", people)
	db := func(args ...string) []string { return append(args, "--db", "a.sqlite") }
	if got := c.run(db("query", "SELECT id, name, big, photo, email FROM people ORDER BY id")...); !strings.Contains(got, "9007199254740993") || !strings.Contains(got, "0x00ff10") || !strings.Contains(got, "Line⏎two") || !strings.Contains(got, "NULL") {
		t.Errorf("got\n%s", got)
	}
	if got := c.run(db("query", "SELECT id, big FROM people WHERE id = 1", "--format", "json")...); !strings.Contains(got, `"big": 9007199254740993`) {
		t.Errorf("got\n%s", got)
	}
	names := func() string {
		t.Helper()
		return c.run(db("query", "SELECT name FROM people WHERE id = 1", "-f", "csv")...)
	}

	c.fails("add --write", db("query", "UPDATE people SET name = 'x'")...)
	c.fails("add --write", db("query", "WITH x AS (SELECT 1) DELETE FROM people", "--format", "csv")...)
	c.fails("nothing to undo", db("undo")...)
	if names() != "name\nAda\n" {
		t.Fatal("a refused query changed something")
	}
	c.run(db("query", "--write", "UPDATE people SET name = 'x'")...)
	if names() != "name\nx\n" {
		t.Error("--write didn't write")
	}
	_, said, _ := c.try(db("undo")...)
	if names() != "name\nAda\n" {
		t.Error("undo didn't bring the name back")
	}
	c.fails("nothing to undo", db("undo")...)
	c.run(db("undo", c.reverse(said))...)
	if names() != "name\nx\n" {
		t.Error("the second undo didn't reverse the first")
	}
	c.fails("no such table", db("query", "--write", "DELETE FROM people; DELETE FROM nope")...)
	if names() != "name\nx\n" {
		t.Error("half a script was kept")
	}
	// a terminal must not obey what a database holds
	if got := c.run(db("query", "SELECT 'a' || char(27) || '[2J' AS s")...); strings.Contains(got, "\x1b") {
		t.Errorf("an escape code reached the terminal: %q", got)
	}
}

func TestUndoAfterOthersWrote(t *testing.T) {
	c := newCLI(t)
	c.sqlite("a.sqlite", people)
	c.run("snapshot", "--db", "a.sqlite", "--note", "safe place")
	c.run("query", "--db", "a.sqlite", "--write", "DELETE FROM people WHERE id = 1")
	c.sqlite("a.sqlite", "INSERT INTO people (id, name) VALUES (50, 'from another program')")
	c.fails("--force", "undo", "--db", "a.sqlite")
	if got := c.run("query", "--db", "a.sqlite", "SELECT COUNT(*) FROM people", "-f", "csv"); got != "COUNT(*)\n3\n" {
		t.Errorf("a refused undo changed something: %s", got)
	}
	_, said, _ := c.try("undo", "--db", "a.sqlite", "--force")
	c.run("diff", "a.sqlite@1", "a.sqlite", "--exit-code")
	c.run("undo", c.reverse(said), "--db", "a.sqlite") // back to what the other program wrote
	if got := c.run("query", "--db", "a.sqlite", "SELECT name FROM people WHERE id = 50", "-f", "csv"); got != "name\nfrom another program\n" {
		t.Errorf("the other program's row is lost: %s", got)
	}
	out := c.run("history", "--db", "a.sqlite")
	if !strings.Contains(out, "safe place") {
		t.Errorf("got\n%s", out)
	}
	c.run("history", "delete", "1", "--db", "a.sqlite")
	if out = c.run("history", "--db", "a.sqlite"); strings.Contains(out, "safe place") {
		t.Errorf("still there:\n%s", out)
	}
	c.fails("not a number", "undo", "abc", "--db", "a.sqlite")

	// copies hold real data
	if runtime.GOOS != "windows" {
		_ = filepath.WalkDir(c.home, func(p string, e os.DirEntry, err error) error {
			if err == nil {
				if st, err := e.Info(); err == nil && p != c.home && st.Mode().Perm()&0o077 != 0 {
					t.Errorf("%s can be read by others: %v", p, st.Mode())
				}
			}
			return nil
		})
	}
}

func TestProductionNeedsItsName(t *testing.T) {
	c := newCLI(t)
	c.sqlite("a.sqlite", people)
	c.write("people.csv", "name\nNew\n")
	c.write("dbman.yaml", "version: 1\nconnections:\n  - {name: live, type: sqlite, path: a.sqlite, production: true}\n  - {name: fixed, type: sqlite, path: a.sqlite, readOnly: true}\n")
	c.run("query", "-d", "live", "SELECT 1")
	for _, args := range [][]string{{"query", "--write", "DELETE FROM people"}, {"seed"}, {"import", "people.csv"}} {
		c.fails("--unlock live", append(args, "-d", "live")...)
		c.fails("stays locked", append(args, "-d", "live", "--unlock", "yes")...)
		c.fails("read-only", append(args, "-d", "fixed", "--unlock", "fixed")...)
	}
	if got := c.run("query", "-d", "live", "SELECT COUNT(*) FROM people", "-f", "csv"); got != "COUNT(*)\n3\n" {
		t.Errorf("a locked database was changed: %s", got)
	}
	c.run("query", "-d", "live", "--unlock", "live", "--write", "DELETE FROM people")
	c.fails("--unlock live", "undo", "-d", "live")
	c.run("undo", "-d", "live", "--unlock", "live")
	c.fails("which database", "query", "SELECT 1")
	c.fails("there is no database or file named nope", "query", "SELECT 1", "-d", "nope")
}

func TestExportImportRoundTrip(t *testing.T) {
	c := newCLI(t)
	c.sqlite("a.sqlite", people)
	for _, format := range []string{"csv", "json"} {
		file, to := "people."+format, format+".sqlite"
		c.run("export", "people", "-d", "a.sqlite", "-o", file)
		c.fails("already exists", "export", "people", "-d", "a.sqlite", "-o", file)
		c.sqlite(to, strings.SplitN(people, "\n", 2)[0])
		c.run("import", file, "-d", to)
		if out, _, ok := c.try("diff", "a.sqlite", to, "--exit-code"); !ok && (format == "json" || !strings.Contains(out, "2 rows changed")) {
			t.Errorf("%s changed the data:\n%s", format, out)
		}
	}
	sqlFile := c.run("export", "people", "-d", "a.sqlite", "--format", "sql")
	c.write("people.sql", sqlFile)
	c.sqlite("sql.sqlite", "CREATE TABLE x (y); DROP TABLE x;")
	c.run("query", "--write", "--file", "people.sql", "-d", "sql.sqlite")
	c.run("diff", "a.sqlite", "sql.sqlite", "--exit-code")

	c.write("more.csv", "full name,mail,extra\nEfe,efe@example.com,1\n")
	c.run("import", "more.csv", "-d", "a.sqlite", "-t", "people", "--map", "full name=name", "--map", "mail=email")
	if got := c.run("query", "SELECT name, email FROM people WHERE id = 4", "-d", "a.sqlite", "-f", "csv"); got != "name,email\nEfe,efe@example.com\n" {
		t.Errorf("got %s", got)
	}
	c.fails("nothing was imported", "import", "more.csv", "-d", "a.sqlite", "-t", "people", "--map", "full name=name", "--map", "mail=email") // the email is taken
	c.fails(`no column "nope"`, "import", "more.csv", "-d", "a.sqlite", "-t", "people", "--map", "nope=name")
	c.run("import", "more.csv", "-d", "a.sqlite", "--create")
	c.run("import", "more.csv", "-d", "a.sqlite", "-t", "other", "--create", "--dry-run")
	if got := c.run("query", "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY 1", "-d", "a.sqlite", "-f", "csv"); got != "name\nmore\npeople\n" {
		t.Errorf("got %s", got)
	}
}

func TestDiffHidesPasswords(t *testing.T) {
	c := newCLI(t)
	c.sqlite("a.sqlite", people)
	c.sqlite("b.sqlite", people+"DELETE FROM people WHERE id = 1; ALTER TABLE people ADD COLUMN city TEXT;")
	out := c.fails("", "diff", "a.sqlite", "b.sqlite", "--exit-code")
	if !strings.Contains(out, "+ column city") || !strings.Contains(out, "1 row removed") || strings.Contains(out, "❌") {
		t.Errorf("got\n%s", out)
	}
	for _, u := range []string{"postgres://me:hunter2@127.0.0.1:1/x", "mysql://me:hunter2@127.0.0.1:1/x", "oracle://me:hunter2@127.0.0.1:1/x"} {
		for _, args := range [][]string{{"diff", u, "a.sqlite"}, {"diff", "a.sqlite", u}, {"query", "SELECT 1", "-d", u}} {
			if out := c.fails("", args...); strings.Contains(out, "hunter2") {
				t.Errorf("%v shows the password:\n%s", args, out)
			}
		}
	}
	if s := shown("postgres://me:hunter2@h/x?sslmode=disable"); s != "postgres://me@h/x" {
		t.Error(s)
	}
}

func TestSeedAndTypes(t *testing.T) {
	c := newCLI(t)
	c.sqlite("a.sqlite", people+"CREATE TABLE notes (id INTEGER PRIMARY KEY, person_id INTEGER NOT NULL REFERENCES people (id), body TEXT);")
	c.run("seed", "-d", "a.sqlite", "--rows", "15", "--seed", "3")
	if got := c.run("query", "SELECT (SELECT COUNT(*) FROM people), (SELECT COUNT(*) FROM notes), (SELECT COUNT(*) FROM pragma_foreign_key_check)", "-d", "a.sqlite", "-f", "csv"); !strings.HasSuffix(got, "\n18,15,0\n") {
		t.Errorf("got %s", got)
	}
	c.run("undo", "-d", "a.sqlite")
	c.run("types", "ts", "-d", "a.sqlite", "-o", "db.ts")
	c.run("types", "typescript", "people", "-d", "a.sqlite", "-o", "db.ts") // its own file is replaced
	if s := c.read("db.ts"); !strings.Contains(s, "export interface Person {") || strings.Contains(s, "Note") {
		t.Errorf("got %s", s)
	}
	c.write("mine.ts", "export const x = 1\n")
	c.fails("already exists", "types", "ts", "-d", "a.sqlite", "-o", "mine.ts")
	c.fails("the language is", "types", "rust", "-d", "a.sqlite")
}

var openLink = regexp.MustCompile(`Open:\s+(http://localhost:(\d+)(/\S*)#code=(\w+))`)

// page is a project that a command opened
type page struct{ port, path, token string }

// open runs a command that opens a page, and signs in with its link
func (c *cli) open(args ...string) (p page, said string) {
	c.Helper()
	_, said, ok := c.try(args...)
	m := openLink.FindStringSubmatch(said)
	if !ok || m == nil {
		c.Fatalf("dbman %s printed no link:\n%s", strings.Join(args, " "), said)
	}
	p = page{port: m[2], path: m[3]}
	r, err := http.Post("http://localhost:"+p.port+"/api/session", "application/json", strings.NewReader(`{"code":"`+m[4]+`"}`))
	if err != nil {
		c.Fatal(err)
	}
	defer r.Body.Close()
	var got struct{ Token string }
	if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Token == "" {
		c.Fatalf("the link doesn't work: %s %v", r.Status, err)
	}
	p.token = got.Token
	return p, said
}

func (p page) get(t *testing.T, path string) (int, string) {
	t.Helper()
	r, err := http.NewRequest("GET", "http://localhost:"+p.port+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("X-Dbman-Token", p.token)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestRunSeveral(t *testing.T) {
	c := newCLI(t)
	defer c.try("stop")
	c.sqlite("a.sqlite", people)
	c.sqlite("b.sqlite", people)
	c.write("dbman.yaml", "version: 1\nconnections:\n  - {name: a, type: sqlite, path: a.sqlite}\n  - {name: b, type: sqlite, path: b.sqlite}\n")
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := strconv.Itoa(busy.Addr().(*net.TCPAddr).Port)
	if out := c.run("status", "--json"); out != "{\"running\":false}\n" {
		t.Errorf("got %s", out)
	}
	var pages []page
	for i, args := range [][]string{{"--port", port}, {"run", "a"}, {"sqlite", "b.sqlite"}} {
		p, text := c.open(args...)
		if strings.Contains(text, "is busy") != (i == 0) {
			t.Errorf("%v about the busy port:\n%s", args, text)
		}
		if strings.Contains(text, "b.sqlite") == (i == 1) {
			t.Errorf("%v opened the wrong databases:\n%s", args, text)
		}
		for _, o := range pages {
			if o.port != p.port || o.token != p.token || o.path == p.path {
				t.Errorf("%v: got %+v after %+v", args, p, o)
			}
		}
		pages = append(pages, p)
		if code, b := p.get(t, p.path); code != 200 || !strings.Contains(b, "<title>dbman") {
			t.Errorf("%s: %d", p.path, code)
		}
	}
	if again, _ := c.open(); again != pages[0] {
		t.Errorf("the same folder got %+v, then %+v", pages[0], again)
	}
	if out := c.run("status", "--json"); !strings.Contains(out, `"running":true`) || !strings.Contains(out, pages[0].port) {
		t.Errorf("got %s", out)
	}
	c.fails("doesn't exist", "sqlite", "missing.sqlite")
	c.fails("a folder", "sqlite", ".")
	c.fails("isn't a PostgreSQL address", "pgsql", "mysql://h/x")
	c.fails("DATABASE_URL is not set", "mysql")
	c.fails("no database with that name", "run", "nope")
	c.fails("nope.yaml doesn't exist", "--config", "nope.yaml")

	// stopped, a new one has another key. The database is let go of.
	c.run("stop")
	if out := c.run("status", "--json"); out != "{\"running\":false}\n" {
		t.Errorf("got %s", out)
	}
	next, _ := c.open()
	if next.token == pages[0].token {
		t.Error("stopping kept the key")
	}

	// one that is killed leaves its key to the next, for the pages it had open
	var is struct{ Status struct{ PID int } }
	if err := json.Unmarshal([]byte(c.run("status", "--json")), &is); err != nil || is.Status.PID == 0 {
		t.Fatal(err)
	}
	if p, err := os.FindProcess(is.Status.PID); err != nil || p.Kill() != nil {
		t.Fatalf("can't kill %d", is.Status.PID)
	}
	for end := time.Now().Add(5 * time.Second); c.run("status", "--json") != "{\"running\":false}\n"; {
		if time.Now().After(end) {
			t.Fatal("it is still there")
		}
	}
	if after, _ := c.open(); after.token != next.token || after.port != next.port {
		t.Errorf("after a crash the pages are lost: %+v, then %+v", next, after)
	}
}

// Each project has the variables of the terminal it was opened from
func TestTerminalVariables(t *testing.T) {
	c := newCLI(t)
	defer c.try("stop")
	c.sqlite("one.sqlite", people)
	c.write("dbman.yaml", "version: 1\nconnections:\n  - {name: a, type: sqlite, path: '${THE_FILE}'}\n")
	if _, said := c.open(); !strings.Contains(said, "THE_FILE is not set") {
		t.Errorf("got %s", said)
	}
	c.env = []string{"THE_FILE=one.sqlite"}
	p, said := c.open()
	if strings.Contains(said, "not set") {
		t.Errorf("got %s", said)
	}
	if code, b := p.get(t, p.path+"api/db/a/schema"); code != 200 || !strings.Contains(b, `"people"`) {
		t.Errorf("got %d %s", code, b)
	}
}

func TestHomeFolder(t *testing.T) {
	c := newCLI(t)
	defer c.try("stop")
	c.env = []string{"HOME=" + c.dir, "USERPROFILE=" + c.dir}
	if p, said := c.open(); p.path != "/" || !strings.Contains(said, "your projects") {
		t.Errorf("got %+v\n%s", p, said)
	}
	c.write("dbman.yaml", "version: 1\nconnections: []\n")
	if p, _ := c.open(); p.path == "/" {
		t.Error("a config file there isn't used")
	}
}

func TestChoice(t *testing.T) {
	for in, want := range map[string][]int{"all": {0, 1, 2}, "none": nil, "3,1": {2, 0}, "2 2": {1}} {
		if got, err := choice(in, 3); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"4", "0,1", "x"} {
		if _, err := choice(in, 3); err == nil {
			t.Errorf("%s was accepted", in)
		}
	}
}

func TestNumbersAndText(t *testing.T) {
	for in, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -1234: "-1,234", -123: "-123"} {
		if got := grouped(in); got != want {
			t.Errorf("%d: %s", in, got)
		}
	}
	if s := printable(strings.Repeat("é", 80)); len([]rune(s)) != 60 || !strings.HasSuffix(s, "…") {
		t.Errorf("%d %s", len([]rune(s)), s)
	}
}
