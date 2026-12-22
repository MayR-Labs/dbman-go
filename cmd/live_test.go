package cmd

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

const livePgSQL = `CREATE TABLE cli_authors (id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, full_name VARCHAR(80) NOT NULL, email VARCHAR(120) UNIQUE NOT NULL, phone TEXT, is_active BOOLEAN NOT NULL DEFAULT true, joined TIMESTAMPTZ NOT NULL DEFAULT now());
CREATE TABLE cli_posts (id UUID PRIMARY KEY, author_id BIGINT NOT NULL REFERENCES cli_authors (id), title TEXT NOT NULL, body TEXT, status TEXT NOT NULL CHECK (status IN ('draft', 'live')), price NUMERIC(8,2), tags TEXT[], meta JSONB, published_at DATE);`

const liveMySQL = `CREATE TABLE cli_authors (id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, full_name VARCHAR(80) NOT NULL, email VARCHAR(120) NOT NULL UNIQUE, phone TEXT, is_active TINYINT(1) NOT NULL DEFAULT 1, joined DATETIME NOT NULL);
CREATE TABLE cli_posts (id INT AUTO_INCREMENT PRIMARY KEY, author_id BIGINT UNSIGNED NOT NULL, title VARCHAR(100) NOT NULL, body TEXT, status ENUM('draft','live') NOT NULL, price DECIMAL(8,2), meta JSON, published_at DATE, FOREIGN KEY (author_id) REFERENCES cli_authors (id));`

// TestLiveDatabases runs the commands against real servers; see the test of the
// same name in internal/db. It only touches databases that have no tables.
func TestLiveDatabases(t *testing.T) {
	ran := false
	for _, env := range []string{"DBMAN_TEST_POSTGRES", "DBMAN_TEST_MYSQL", "DBMAN_TEST_MARIADB"} {
		if url := os.Getenv(env); url != "" {
			ran = true
			t.Run(strings.ToLower(strings.TrimPrefix(env, "DBMAN_TEST_")), func(t *testing.T) { liveCommands(t, url) })
		}
	}
	if !ran {
		t.Skip("no live database is set")
	}
}

func liveCommands(t *testing.T, url string) {
	c := newCLI(t)
	db := func(args ...string) []string { return append(args, "--db", url) }
	var list []struct{ Tables int }
	c.write("dbman.yaml", "version: 1\nconnections:\n  - {name: live, type: "+config.TypeOfURL(url)+", url: '${LIVE}'}\n")
	c.write(".env", "LIVE='"+url+"'\n")
	if err := json.Unmarshal([]byte(c.run("list", "--json", "--check")), &list); err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	if list[0].Tables > 0 {
		t.Fatal("the test database already has tables, so this test won't touch it")
	}
	create := livePgSQL
	if config.TypeOfURL(url) == config.MySQL {
		create = liveMySQL
	}
	c.run(db("query", "--write", create)...)
	defer c.run(db("query", "--write", "DROP TABLE cli_posts; DROP TABLE cli_authors;")...)

	counts := func() string {
		t.Helper()
		return c.run(db("query", "SELECT (SELECT COUNT(*) FROM cli_authors) AS a, (SELECT COUNT(*) FROM cli_posts) AS p", "-f", "csv")...)
	}
	c.run(db("seed", "--rows", "40", "--seed", "6")...)
	if got := counts(); got != "a,p\n40,40\n" {
		t.Errorf("got %s", got)
	}
	c.run(db("export", "cli_authors", "-o", "authors.json")...)
	c.run("diff", url, "live", "--exit-code")
	c.sqlite("copy.sqlite", "CREATE TABLE x (y)")
	c.run("import", "authors.json", "-d", "copy.sqlite", "-t", "cli_authors", "--create")
	if out := c.run("diff", "live", "copy.sqlite", "-t", "cli_authors", "--json"); strings.Contains(out, `"kind": "removed"`) || strings.Contains(out, `"kind": "added"`) {
		t.Errorf("the copy has other rows: %s", out)
	}
	c.run(db("undo")...)
	if got := counts(); got != "a,p\n0,0\n" {
		t.Errorf("undo left %s", got)
	}
	c.run(db("import", "authors.json", "-t", "cli_authors")...)
	if got := counts(); got != "a,p\n40,0\n" {
		t.Errorf("got %s", got)
	}
	for _, lang := range []string{"ts", "dart", "go"} {
		if s := c.run(db("types", lang)...); !strings.Contains(s, "CliAuthor") {
			t.Errorf("got %s", s)
		}
	}
	if out := c.run(db("history")...); !strings.Contains(out, "Seeded") {
		t.Errorf("got %s", out)
	}
}
