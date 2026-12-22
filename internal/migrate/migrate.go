// Package migrate turns structure changes made in dbman into a migration file
// for the tool a project already uses
package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/utils"
)

// Change is one structure change. Without Down it can't be reversed.
type Change struct {
	What string
	Up   []string
	Down []string
}

// File to write
type File struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

const noWayBack = "can't be reversed automatically"

func slug(name string) string {
	s := strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)))
	}), "_")
	if len(s) > 100 {
		s = strings.TrimRight(s[:100], "_")
	}
	return s
}

func comment(prefix, s string) string {
	return prefix + strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }), " ")
}

// rebuilds reports SQL that puts a new table in an old one's place, which is
// how SQLite changes links. With foreign keys on, dropping the old table would
// delete the rows that point to it.
func rebuilds(changes []Change) bool {
	return slices.ContainsFunc(changes, func(c Change) bool {
		return slices.ContainsFunc(append(slices.Clone(c.Up), c.Down...), func(s string) bool { return strings.Contains(s, "dbman_new_") })
	})
}

const (
	keysOff = "PRAGMA foreign_keys = OFF;"
	keysOn  = "PRAGMA foreign_keys = ON;"
)

// Files writes the migration in a style
func Files(style, name string, at time.Time, changes []Change) ([]File, error) {
	if len(changes) == 0 {
		return nil, errors.New("choose at least one change")
	}
	name = slug(name)
	if name == "" {
		return nil, errors.New("give the migration a name")
	}
	up := func(line func(string) string) string {
		var b strings.Builder
		for _, c := range changes {
			b.WriteString(comment("-- ", c.What) + "\n")
			for _, s := range c.Up {
				b.WriteString(line(s) + "\n")
			}
		}
		return b.String()
	}
	down := func(line func(string) string) string {
		var b strings.Builder
		for _, c := range slices.Backward(changes) {
			if len(c.Down) == 0 {
				b.WriteString(comment("-- ", c.What+": "+noWayBack) + "\n")
				continue
			}
			for _, s := range c.Down {
				b.WriteString(line(s) + "\n")
			}
		}
		return b.String()
	}
	plain := func(s string) string { return s }
	note := ""
	if rebuilds(changes) {
		upSQL, downSQL := up, down
		up = func(f func(string) string) string { return f(keysOff) + "\n" + upSQL(f) + f(keysOn) + "\n" }
		down = func(f func(string) string) string { return f(keysOff) + "\n" + downSQL(f) + f(keysOn) + "\n" }
		note = "-- Don't run this inside a transaction: SQLite ignores the PRAGMA there, and\n-- dropping the old table would then delete the rows that link to it.\n"
	}
	stamp := at.Format("20060102150405")
	switch style {
	case "sql", "":
		commented := func(s string) string { return "-- " + strings.ReplaceAll(s, "\n", "\n-- ") }
		return []File{{stamp + "_" + name + ".sql", note + up(plain) + "\n-- To undo:\n" + down(commented)}}, nil
	case "golang-migrate":
		return []File{{stamp + "_" + name + ".up.sql", note + up(plain)}, {stamp + "_" + name + ".down.sql", note + down(plain)}}, nil
	case "goose":
		// goose splits files at semicolons unless told not to
		block := func(s string) string {
			if strings.Count(s, ";") > 1 {
				return "-- +goose StatementBegin\n" + s + "\n-- +goose StatementEnd"
			}
			return s
		}
		first := ""
		if note != "" {
			first = "-- +goose NO TRANSACTION\n"
		}
		return []File{{stamp + "_" + name + ".sql", first + "-- +goose Up\n" + up(block) + "\n-- +goose Down\n" + down(block)}}, nil
	case "laravel":
		return []File{{at.Format("2006_01_02_150405") + "_" + name + ".php", laravel(changes)}}, nil
	}
	return nil, fmt.Errorf("unknown migration style %q (use %s)", style, strings.Join(config.MigrationStyles, ", "))
}

func laravel(changes []Change) string {
	var b strings.Builder
	statement := func(s string) {
		s = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSuffix(s, ";"), `\`, `\\`), "'", `\'`)
		b.WriteString("        DB::statement('" + s + "');\n")
	}
	b.WriteString("<?php\n\nuse Illuminate\\Database\\Migrations\\Migration;\nuse Illuminate\\Support\\Facades\\DB;\n\nreturn new class extends Migration\n{\n")
	off := rebuilds(changes)
	if off {
		b.WriteString("    // SQLite can't turn foreign keys off inside a transaction\n    public $withinTransaction = false;\n\n")
	}
	b.WriteString("    public function up(): void\n    {\n")
	if off {
		statement(keysOff)
	}
	for _, c := range changes {
		b.WriteString(comment("        // ", c.What) + "\n")
		for _, s := range c.Up {
			statement(s)
		}
	}
	if off {
		statement(keysOn)
	}
	b.WriteString("    }\n\n    public function down(): void\n    {\n")
	if off {
		statement(keysOff)
	}
	for _, c := range slices.Backward(changes) {
		if len(c.Down) == 0 {
			b.WriteString(comment("        // ", c.What+": "+noWayBack) + "\n")
		}
		for _, s := range c.Down {
			statement(s)
		}
	}
	if off {
		statement(keysOn)
	}
	b.WriteString("    }\n};\n")
	return b.String()
}

// Write saves the files in dir, never over an existing one
func Write(dir string, files []File) error {
	for _, f := range files {
		if utils.FileExists(filepath.Join(dir, f.Name)) {
			return fmt.Errorf("%s exists already", f.Name)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		if err := utils.WriteFileAtomic(filepath.Join(dir, f.Name), []byte(f.Content), 0o644); err != nil {
			return err
		}
	}
	return nil
}
