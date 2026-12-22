package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStarterIsValid(t *testing.T) {
	conns := []Connection{
		{Name: "shop", Type: SQLite, Path: "./data/shop.sqlite"},
		{Name: "live", Type: PgSQL, URL: "${DATABASE_URL}", Production: true, Private: []string{"customers.email"}},
	}
	for _, asJSON := range []bool{false, true} {
		for _, c := range [][]Connection{nil, conns} {
			data, err := Starter(4055, asJSON, c)
			if err != nil {
				t.Fatal(err)
			}
			f, err := Decode(data)
			if err != nil {
				t.Fatalf("json %v: %v\n%s", asJSON, err, data)
			}
			if f.Port() != 4055 || len(f.Connections) != len(c) || (len(c) > 0 && !reflect.DeepEqual(f.Connections, c)) {
				t.Errorf("json %v: got %+v", asJSON, f)
			}
		}
	}
}

// Everything already in the file stays byte for byte; only lines are added
func TestAddKeepsTheFile(t *testing.T) {
	add := Connection{Name: "new", Type: MySQL, Host: "db", Database: "app", Password: "${PW}"}
	cases := map[string]string{
		"block list": `# top
version: 1   # one

connections:
  # the shop
  - name: shop    # main
    type: sqlite

    path: ./shop.sqlite   # here

# after
server:
  port: 4051
`,
		"no indent": "version: 1\nconnections:\n- name: a\n  type: sqlite\n  path: a.db\n# end\n",
		"empty":     "version: 1\n\n# examples\nconnections: [] # none yet\n",
		"null":      "version: 1\nconnections:\n\nserver:\n  port: 1\n",
		"missing":   "version: 1\nserver: {port: 1}\n\n",
		"no eol":    "version: 1\nconnections:\n  - {name: a, type: sqlite, path: a.db}",
		"crlf":      "version: 1\r\nconnections:\r\n  - name: a\r\n    type: sqlite\r\n    path: a.db\r\n",
		"last":      "version: 1\nconnections:\n  - name: a\n    type: pgsql\n    url: ${X}\n    private:\n      - a.b\n      - c\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			p := write(t, "dbman.yaml", content)
			before, err := Load(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := Add(p, add); err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(p)
			after, err := Decode(data)
			if err != nil {
				t.Fatalf("%v\n%s", err, data)
			}
			if !reflect.DeepEqual(after.Connections, append(before.Connections, add)) || after.Server != before.Server {
				t.Errorf("got %+v\n%s", after, data)
			}
			got := string(data)
			for _, l := range strings.Split(content, "\n") {
				if strings.HasPrefix(l, "connections: []") {
					l = "connections: # none yet"
				}
				i := strings.Index(got, strings.TrimRight(l, "\r"))
				if i < 0 {
					t.Errorf("lost the line %q in\n%s", l, data)
					continue
				}
				got = got[i+len(strings.TrimRight(l, "\r")):]
			}
			if st, _ := os.Stat(p); st.Mode().Perm() != 0o640 {
				t.Errorf("mode changed to %v", st.Mode())
			}
			if err := Add(p, Connection{Name: "NEW", Type: SQLite, Path: "x"}); err == nil {
				t.Error("added the same name twice")
			}
		})
	}
	// a flow list is rewritten by the YAML library, comments kept
	p := write(t, "dbman.yaml", "version: 1 # v\nconnections: [{name: a, type: sqlite, path: a.db}]\n")
	if err := Add(p, add); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p); !strings.Contains(string(data), "# v") {
		t.Errorf("lost the comment:\n%s", data)
	}
}

func TestDecodeRefuses(t *testing.T) {
	for name, s := range map[string]string{
		"empty":             "",
		"version":           "version: 2\nconnections: []",
		"unknown field":     "version: 1\nconections: []",
		"no path":           "version: 1\nconnections: [{name: a, type: sqlite}]",
		"bad type":          "version: 1\nconnections: [{name: a, type: oracle, url: x}]",
		"url and host":      "version: 1\nconnections: [{name: a, type: pgsql, url: x, host: y, database: z}]",
		"no database":       "version: 1\nconnections: [{name: a, type: mysql, host: y}]",
		"twice":             "version: 1\nconnections: [{name: a, type: sqlite, path: x}, {name: A, type: sqlite, path: y}]",
		"name":              "version: 1\nconnections: [{name: a/b, type: sqlite, path: x}]",
		"migrations style":  "version: 1\nmigrations: {style: rails}\nconnections: []",
		"migrations escape": "version: 1\nmigrations: {dir: ../up}\nconnections: []",
	} {
		if _, err := Decode([]byte(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEnv(t *testing.T) {
	env := Env{}
	ParseDotenv(`
# a comment
export A=one
B = "two # not a comment" # comment
C='three ${A}'
D=four # comment
E="a\nb\"c"
F=${A}-${B}
G="${NOPE:-dflt}"
H=#
not a line
`, env)
	want := Env{"A": "one", "B": "two # not a comment", "C": "three ${A}", "D": "four", "E": "a\nb\"c", "F": "one-two # not a comment", "G": "dflt", "H": ""}
	if !reflect.DeepEqual(env, want) {
		t.Errorf("got %#v", env)
	}
	t.Setenv("DBMAN_T_SHELL", "shell")
	env["DBMAN_T_SHELL"] = "file"
	got, err := Expand("${DBMAN_T_SHELL} ${H:-empty} ${H} $$5 ${A}", env)
	if err != nil || got != "shell empty  $5 one" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := Expand("${DBMAN_NOPE}", env); err == nil || !strings.Contains(err.Error(), "DBMAN_NOPE") {
		t.Errorf("got %v", err)
	}
}

func TestResolve(t *testing.T) {
	dir := t.TempDir()
	c, err := Connection{Name: "a", Type: SQLite, Path: "${P:-./x/../y.db}"}.Resolve(dir, Env{})
	if err != nil || c.Path != filepath.Join(dir, "y.db") {
		t.Errorf("got %q, %v", c.Path, err)
	}
	if _, err := (Connection{Name: "a", Type: PgSQL, URL: "${DBMAN_NOPE}"}).Resolve(dir, Env{}); err == nil {
		t.Error("a missing variable was accepted")
	}
}

func TestPasswordsAreNotShown(t *testing.T) {
	for _, u := range []string{
		"postgres://me:s3cret@db.example.com:5432/app?sslmode=disable&password=s3cret",
		"mysql://me:s3cret#%zz@db.example.com/app?x=s3cret",
		"postgres://me:s3cret@@db.example.com/app",
		"host=db password=s3cret",
		"postgres://s3cret",
	} {
		c := Connection{Name: "a", Type: PgSQL, URL: u}
		if d := c.Display(); strings.Contains(d, "s3cret") && u != "postgres://s3cret" {
			t.Errorf("%s shows the password: %s", u, d)
		}
	}
	for u, want := range map[string]bool{"postgres://a:b@h/d": true, "postgres://a:${PW}@h/d": false, "postgres://a@h/d": false, "${U}": false, "postgres://h/d": false} {
		if got := (Connection{URL: u}).HasPlainSecret(); got != want {
			t.Errorf("HasPlainSecret(%s) = %v", u, got)
		}
	}
}

func TestMovePassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	want := Env{}
	for i, pw := range []string{"simple", "with space", `it's "q" $HOME ${X} \ end`, "tab\tand\nline", "a#b", "'", ""} {
		c := Connection{Name: "a", Type: PgSQL, Host: "h", Database: "d", Password: pw}
		name := "PW" + string(rune('A'+i))
		if got := c.TakePassword("${" + name + "}"); pw != "" && (got != pw || c.Password != "${"+name+"}") {
			t.Errorf("took %q, left %q", got, c.Password)
		}
		if err := AddEnv(path, name, pw); err != nil {
			t.Fatal(err)
		}
		want[name] = pw
	}
	if err := os.WriteFile(path+"2", []byte("A=1"), 0o644); err != nil { // no newline at the end
		t.Fatal(err)
	}
	if err := AddEnv(path+"2", "B", "2"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	got := Env{}
	ParseDotenv(string(b), got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q\nfrom %s", got, want, b)
	}
	if b, _ := os.ReadFile(path + "2"); string(b) != "A=1\nB=2\n" {
		t.Errorf("got %q", b)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Errorf("a new .env can be read by others: %v", st.Mode())
	}
	c := Connection{Name: "a", Type: PgSQL, URL: "postgres://me:p@ss:w@h:1/d?x=1"}
	if pw := c.TakePassword("${PW}"); pw != "p@ss:w" || c.URL != "postgres://me:${PW}@h:1/d?x=1" || c.HasPlainSecret() {
		t.Errorf("took %q, left %s", pw, c.URL)
	}
}
