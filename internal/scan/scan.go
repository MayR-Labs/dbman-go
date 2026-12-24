// Package scan looks through a project for databases dbman could open: SQLite
// files, and the settings in .env files.
package scan

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

// Found is a database a project seems to use
type Found struct {
	Connection config.Connection `json:"connection"`
	From       string            `json:"from"` // the file it was found in
	Size       int64             `json:"size,omitempty"`
	Env        string            `json:"-"` // the .env file that has its variables
}

const (
	maxDepth = 6
	maxFiles = 20000
)

var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true, "Pods": true,
	"venv": true, "__pycache__": true, "coverage": true, "DerivedData": true,
}

var extensions = map[string]bool{".sqlite": true, ".sqlite3": true, ".db": true, ".db3": true, ".s3db": true}

const header = "SQLite format 3\x00"

// isSQLite reads a file's first bytes. Never call it for a file this process
// has open as a database: closing any handle on a file drops every lock the
// process holds on it, which can corrupt the database.
func isSQLite(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(header))
	_, err = io.ReadFull(f, b)
	return err == nil && string(b) == header
}

// Closed runs read while a file isn't open in this process as a database, or
// returns false when it is
type Closed func(path string, read func()) bool

// Files lists the SQLite files under dir. Those that are open in this process
// already are listed without being read; a nil closed means there are none.
func Files(dir string, closed Closed) []Found {
	var out []Found
	seen := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			name := d.Name()
			if rel != "." && (skipDirs[name] || strings.HasPrefix(name, ".") || strings.Count(rel, string(filepath.Separator)) >= maxDepth) {
				return fs.SkipDir
			}
			return nil
		}
		if seen++; seen > maxFiles {
			return fs.SkipAll
		}
		if !d.Type().IsRegular() || !extensions[strings.ToLower(filepath.Ext(p))] {
			return nil
		}
		ok := true
		look := func() { ok = isSQLite(p) }
		if closed == nil {
			look()
		} else {
			closed(p, look)
		}
		if !ok {
			return nil
		}
		var size int64
		if st, err := d.Info(); err == nil {
			size = st.Size()
		}
		name := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
		out = append(out, Found{From: filepath.ToSlash(rel), Size: size, Connection: config.Connection{
			Name: CleanName(name), Type: config.SQLite, Path: "./" + filepath.ToSlash(rel)}})
		return nil
	})
	return out
}

var badChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// CleanName turns any text into a valid connection name
func CleanName(s string) string {
	s = strings.Trim(badChars.ReplaceAllString(s, "-"), "-._ ")
	if len(s) > 64 {
		s = s[:64]
	}
	if s == "" {
		return "database"
	}
	return s
}

// IsDatabaseName reports whether a file is named like a SQLite database
func IsDatabaseName(name string) bool { return extensions[strings.ToLower(filepath.Ext(name))] }

// urlVars are the variables frameworks and hosts use for a database URL
var urlVars = []string{"DATABASE_URL", "DB_URL", "POSTGRES_URL", "POSTGRESQL_URL", "PG_URL", "MYSQL_URL", "MARIADB_URL", "DIRECT_URL"}

// EnvFiles are the .env files looked at. Production ones are left alone.
var EnvFiles = []string{".env", ".env.local", ".env.development"}

// NeedsEnvFiles lists the files a config has to name for these databases to
// open, or nothing when the ones dbman reads by itself are enough
func NeedsEnvFiles(found []Found) []string {
	if !slices.ContainsFunc(found, func(f Found) bool { return f.Env != "" && !slices.Contains(config.DefaultEnvFiles, f.Env) }) {
		return nil
	}
	return []string{".env", ".env.development", ".env.local"} // the last one wins, as in most frameworks
}

// Settings finds the database settings in the project's .env files. The
// connections refer to the variables, so no password is copied.
func Settings(dir string) []Found {
	var out []Found
	taken := map[string]bool{}
	for _, name := range EnvFiles {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		env := config.NewEnv([]string{}) // only what the file says
		config.ParseDotenv(string(data), env)
		for _, v := range urlVars {
			val := env.File(v)
			if val == "" || taken[v] {
				continue
			}
			c := config.Connection{Name: urlName(val, v), Type: config.TypeOfURL(val), URL: "${" + v + "}"}
			if c.Type == "" {
				path, ok := sqlitePath(dir, val)
				if !ok {
					continue
				}
				c = config.Connection{Name: CleanName(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))), Type: config.SQLite, Path: path}
			}
			taken[v] = true
			f := Found{Connection: c, From: name + " (" + v + ")"}
			if c.Type != config.SQLite {
				f.Env = name
			}
			out = append(out, f)
		}
		if c, ok := laravel(dir, env); ok && !taken["DB_CONNECTION"] {
			taken["DB_CONNECTION"] = true
			f := Found{Connection: c, From: name + " (DB_CONNECTION)"}
			if c.Type != config.SQLite {
				f.Env = name
			}
			out = append(out, f)
		}
	}
	return out
}

// sqlitePath reads the ways frameworks write a SQLite file in a URL
func sqlitePath(dir, val string) (string, bool) {
	p := val
	for _, prefix := range []string{"sqlite:///", "sqlite://", "sqlite:", "file:"} {
		if rest, ok := strings.CutPrefix(val, prefix); ok {
			p = rest
			break
		}
	}
	if p == val && !extensions[strings.ToLower(filepath.Ext(p))] {
		return "", false
	}
	p, _, _ = strings.Cut(p, "?")
	if p == "" || p == ":memory:" {
		return "", false
	}
	if !filepath.IsAbs(p) {
		// Prisma's file: paths start from the prisma folder
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			if _, err := os.Stat(filepath.Join(dir, "prisma", p)); err == nil {
				p = filepath.Join("prisma", p)
			}
		}
		p = "./" + filepath.ToSlash(filepath.Clean(p))
	}
	return p, true
}

func urlName(val, variable string) string {
	if i := strings.LastIndexByte(val, '/'); i >= 0 {
		name, _, _ := strings.Cut(val[i+1:], "?")
		if name != "" && !strings.ContainsAny(name, "@:$") {
			return CleanName(name)
		}
	}
	return CleanName(strings.ToLower(strings.TrimSuffix(variable, "_URL")))
}

func laravel(dir string, env config.Env) (config.Connection, bool) {
	db := env.File("DB_DATABASE")
	switch env.File("DB_CONNECTION") {
	case "sqlite":
		if db == "" {
			db = "database/database.sqlite"
		}
		path := db
		if !filepath.IsAbs(path) {
			path = "./" + filepath.ToSlash(filepath.Clean(path))
		}
		if st, err := os.Stat(join(dir, db)); err != nil || st.IsDir() {
			return config.Connection{}, false
		}
		return config.Connection{Name: CleanName(strings.TrimSuffix(filepath.Base(db), filepath.Ext(db))), Type: config.SQLite, Path: path}, true
	case "pgsql", "mysql", "mariadb":
		if db == "" {
			return config.Connection{}, false
		}
		c := config.Connection{Name: CleanName(db), Type: config.MySQL, Host: "${DB_HOST:-127.0.0.1}", Port: "${DB_PORT:-3306}",
			Database: "${DB_DATABASE}", User: "${DB_USERNAME:-root}", Password: "${DB_PASSWORD:-}"}
		if env.File("DB_CONNECTION") == "pgsql" {
			c.Type, c.Port, c.User = config.PgSQL, "${DB_PORT:-5432}", "${DB_USERNAME:-postgres}"
		}
		return c, true
	}
	return config.Connection{}, false
}

func join(dir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

// Project finds everything, without listing the same SQLite file twice, and
// gives each connection its own name
func Project(dir string, closed Closed) []Found {
	settings := Settings(dir)
	have := map[string]bool{}
	for _, f := range settings {
		if f.Connection.Type == config.SQLite {
			have[filepath.Clean(join(dir, f.Connection.Path))] = true
		}
	}
	files := Files(dir, closed)
	sort.Slice(files, func(i, j int) bool { return files[i].From < files[j].From })
	out := settings
	for _, f := range files {
		if !have[filepath.Clean(join(dir, f.Connection.Path))] {
			out = append(out, f)
		}
	}
	names := map[string]bool{}
	for i := range out {
		out[i].Connection.Name = Unique(out[i].Connection.Name, func(n string) bool { return names[strings.ToLower(n)] })
		names[strings.ToLower(out[i].Connection.Name)] = true
	}
	return out
}

// Unique returns name, or name-2, name-3… when it is taken
func Unique(name string, taken func(string) bool) string {
	if !taken(name) {
		return name
	}
	for i := 2; ; i++ {
		n := name + "-" + strconv.Itoa(i)
		if !taken(n) {
			return n
		}
	}
}
