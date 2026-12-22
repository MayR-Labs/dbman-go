package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 12, 22, 9, 5, 7, 0, time.UTC)

var changes = []Change{
	{What: "Created table tags", Up: []string{"CREATE TABLE \"tags\" (\n  \"id\" INTEGER,\n  \"n\" TEXT DEFAULT 'it''s \\ ok'\n);"}, Down: []string{`DROP TABLE "tags";`}},
	{What: "Dropped column x\nfrom y", Up: []string{`ALTER TABLE "y" DROP COLUMN "x";`}},
	{What: "Made a trigger", Up: []string{"CREATE TRIGGER t AFTER INSERT ON y BEGIN SELECT 1; END;"}, Down: []string{"DROP TRIGGER t;"}},
}

func TestStyles(t *testing.T) {
	for style, want := range map[string][]string{
		"sql":            {"20261222090507_add_tags.sql", "CREATE TABLE \"tags\" (\n", "-- Dropped column x from y\n", "-- To undo:\n-- DROP TRIGGER t;\n-- Dropped column x from y: can't be reversed automatically\n-- DROP TABLE \"tags\";\n"},
		"goose":          {"20261222090507_add_tags.sql", "-- +goose Up\n", "-- +goose StatementBegin\nCREATE TRIGGER", "-- +goose Down\nDROP TRIGGER t;\n"},
		"golang-migrate": {"20261222090507_add_tags.up.sql", "20261222090507_add_tags.down.sql", "DROP TABLE \"tags\";\n"},
		"laravel":        {"2026_12_22_090507_add_tags.php", `DEFAULT \'it\'\'s \\ ok\'`, "// Dropped column x from y: can't be reversed", `DB::statement('DROP TABLE "tags"');`},
	} {
		files, err := Files(style, "Add tags!", at, changes)
		if err != nil {
			t.Fatal(err)
		}
		all := ""
		for _, f := range files {
			all += f.Name + "\n" + f.Content
		}
		for _, w := range want {
			if !strings.Contains(all, w) {
				t.Errorf("%s: no %q in\n%s", style, w, all)
			}
		}
		if strings.Index(all, "DROP TRIGGER") > strings.LastIndex(all, `DROP TABLE "tags"`) {
			t.Errorf("%s: undoes in the wrong order", style)
		}
	}
	for _, bad := range [][2]string{{"rails", "x"}, {"sql", "!!"}} {
		if _, err := Files(bad[0], bad[1], at, changes); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestWriteNeverReplaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db", "migrations")
	files, _ := Files("golang-migrate", "x", at, changes)
	if err := Write(dir, files); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, files); err == nil {
		t.Error("wrote over a migration")
	}
	if l, _ := os.ReadDir(dir); len(l) != 2 {
		t.Errorf("got %d files", len(l))
	}
}

// Rebuilding a table with foreign keys on would delete the rows that link to it
func TestRebuildsTurnForeignKeysOff(t *testing.T) {
	c := []Change{{What: "Linked a to b", Up: []string{`CREATE TABLE "dbman_new_a" (x);`, `DROP TABLE "a";`}, Down: []string{`DROP TABLE "a";`}}}
	for style, also := range map[string]string{"sql": "Don't run this inside a transaction", "goose": "-- +goose NO TRANSACTION\n-- +goose Up", "golang-migrate": "Don't run", "laravel": "$withinTransaction = false"} {
		files, err := Files(style, "x", at, c)
		if err != nil {
			t.Fatal(err)
		}
		all := files[0].Content + files[len(files)-1].Content
		off, drop, on := strings.Index(all, "foreign_keys = OFF"), strings.Index(all, "DROP TABLE"), strings.Index(all, "foreign_keys = ON")
		if off < 0 || off > drop || drop > on || !strings.Contains(all, also) {
			t.Errorf("%s:\n%s", style, all)
		}
	}
}
