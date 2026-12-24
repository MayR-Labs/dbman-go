package scan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProject(t *testing.T) {
	dir := t.TempDir()
	db := header + strings.Repeat("\x00", 100)
	put(t, dir, "data/shop.sqlite", db)
	put(t, dir, "other/shop.db", db)
	put(t, dir, "prisma/dev.db", db)
	put(t, dir, "node_modules/x/test.db", db)
	put(t, dir, ".cache/x.db", db)
	put(t, dir, "notes.db", "not a database at all")
	put(t, dir, ".env", `
DATABASE_URL="file:./dev.db"
POSTGRES_URL=postgres://me:s3cret@localhost:5432/blog?sslmode=disable
DB_CONNECTION=mysql
DB_DATABASE=laravel app
DB_PASSWORD=hunter2
`)
	got := map[string]config.Connection{}
	for _, f := range Project(dir, nil) {
		if err := f.Connection.Check(); err != nil {
			t.Errorf("%+v: %v", f, err)
		}
		got[f.Connection.Name] = f.Connection
		if s := f.Connection.URL + f.Connection.Password; strings.Contains(s, "s3cret") || strings.Contains(s, "hunter2") {
			t.Errorf("copied a password: %+v", f)
		}
	}
	if len(got) != 5 {
		t.Fatalf("found %d: %+v", len(got), got)
	}
	if got["dev"].Path != "./prisma/dev.db" || got["blog"].URL != "${POSTGRES_URL}" || got["blog"].Type != config.PgSQL {
		t.Errorf("got %+v", got)
	}
	if c := got["laravel-app"]; c.Type != config.MySQL || c.Password != "${DB_PASSWORD:-}" {
		t.Errorf("got %+v", c)
	}
	if got["shop"].Path == got["shop-2"].Path {
		t.Errorf("got %+v", got)
	}
}

func TestOpenFilesAreNotRead(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.db", "unreadable as SQLite, but open")
	if n := len(Files(dir, func(p string, read func()) bool {
		if true {
			return false
		}
		read()
		return true
	})); n != 1 {
		t.Errorf("listed %d", n)
	}
}

// What is found only opens when the config reads the file its variable is in
func TestNeedsEnvFiles(t *testing.T) {
	for _, c := range []struct {
		file string
		want string
	}{{".env", ""}, {".env.local", ""}, {".env.development", ".env,.env.development,.env.local"}} {
		dir := t.TempDir()
		put(t, dir, c.file, "DATABASE_URL=postgres://me@localhost:5432/blog\n")
		found := Project(dir, nil)
		if len(found) != 1 {
			t.Fatalf("%s: found %+v", c.file, found)
		}
		names := NeedsEnvFiles(found)
		if strings.Join(names, ",") != c.want {
			t.Errorf("%s: %v", c.file, names)
		}
		data, err := config.Starter(4050, false, names, []config.Connection{found[0].Connection})
		if err != nil {
			t.Fatal(err)
		}
		f, err := config.Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		env, err := f.LoadEnv(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if r, err := f.Connections[0].Resolve(dir, env); err != nil || r.URL != "postgres://me@localhost:5432/blog" {
			t.Errorf("%s: %+v, %v", c.file, r, err)
		}
	}
}
