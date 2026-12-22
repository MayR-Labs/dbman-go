// Package config reads and writes dbman.yaml (or dbman.json): the databases a
// project uses, with environment variables filled in when dbman runs.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/MayR-Labs/dbman-go/internal/utils"
)

// DefaultPort is tried first; dbman moves to the next free one when it is busy
const DefaultPort = 4050

// Defaults for the snapshots dbman takes before each change
const (
	DefaultKeep       = 20
	DefaultMaxSizeMB  = 256
	DefaultMaxTotalMB = 2048
)

// DefaultMigrationsDir is where structure changes are written as files
const DefaultMigrationsDir = "migrations"

// SchemaURL is the config's JSON Schema, for editors
const SchemaURL = "https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/schema/dbman.schema.json"

// DefaultNames are looked for, in order
var DefaultNames = []string{"dbman.yaml", "dbman.yml", "dbman.json"}

// ErrNotFound means there is no config file in the folder
var ErrNotFound = errors.New("no dbman.yaml or dbman.json here (run `dbman init`)")

// Database types
const (
	SQLite = "sqlite"
	PgSQL  = "pgsql"
	MySQL  = "mysql"
)

// Migration file styles
var MigrationStyles = []string{"sql", "goose", "golang-migrate", "laravel"}

// File is a config file's content
type File struct {
	Schema      string       `yaml:"$schema,omitempty" json:"$schema,omitempty"`
	Version     int          `yaml:"version" json:"version"`
	Server      Server       `yaml:"server,omitempty" json:"server,omitzero"`
	EnvFiles    []string     `yaml:"envFiles,omitempty" json:"envFiles,omitempty"`
	Snapshots   Snapshots    `yaml:"snapshots,omitempty" json:"snapshots,omitzero"`
	Migrations  Migrations   `yaml:"migrations,omitempty" json:"migrations,omitzero"`
	Connections []Connection `yaml:"connections" json:"connections"`
}

// Server settings for `dbman run`
type Server struct {
	Port int `yaml:"port,omitempty" json:"port,omitempty"`
}

// Snapshots settings: how many automatic ones to keep, the largest database
// that gets one before each change, and the most disk space they may use
type Snapshots struct {
	Keep         int  `yaml:"keep,omitempty" json:"keep,omitempty"`
	MaxSizeMB    int  `yaml:"maxSizeMB,omitempty" json:"maxSizeMB,omitempty"`
	MaxTotalMB   int  `yaml:"maxTotalMB,omitempty" json:"maxTotalMB,omitempty"`
	FollowBranch bool `yaml:"followBranch,omitempty" json:"followBranch,omitempty"`
}

// Migrations settings: where structure changes are saved, and in what style
type Migrations struct {
	Dir   string `yaml:"dir,omitempty" json:"dir,omitempty"`
	Style string `yaml:"style,omitempty" json:"style,omitempty"`
}

// Connection is one configured database. SQLite uses Path; servers use URL or
// the separate fields. Any text value may contain ${VAR} or ${VAR:-default}.
type Connection struct {
	Name       string   `yaml:"name" json:"name"`
	Type       string   `yaml:"type" json:"type"`
	Path       string   `yaml:"path,omitempty" json:"path,omitempty"`
	URL        string   `yaml:"url,omitempty" json:"url,omitempty"`
	Host       string   `yaml:"host,omitempty" json:"host,omitempty"`
	Port       string   `yaml:"port,omitempty" json:"port,omitempty"`
	Database   string   `yaml:"database,omitempty" json:"database,omitempty"`
	User       string   `yaml:"user,omitempty" json:"user,omitempty"`
	Password   string   `yaml:"password,omitempty" json:"password,omitempty"`
	ReadOnly   bool     `yaml:"readOnly,omitempty" json:"readOnly,omitempty"`
	Production bool     `yaml:"production,omitempty" json:"production,omitempty"`
	Private    []string `yaml:"private,omitempty" json:"private,omitempty"`
}

// Find returns the config file in dir
func Find(dir string) (string, error) {
	for _, n := range DefaultNames {
		p := filepath.Join(dir, n)
		if utils.FileExists(p) {
			return p, nil
		}
	}
	return "", ErrNotFound
}

// Load reads and checks a config file. Variables are left as written: Resolve
// fills them in, so one missing variable affects only its own connection.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return f, nil
}

// Decode parses YAML or JSON (JSON is valid YAML) and rejects unknown fields
func Decode(data []byte) (*File, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var f File
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the file is empty")
		}
		return nil, err
	}
	if err := f.check(); err != nil {
		return nil, err
	}
	return &f, nil
}

func (f *File) check() error {
	if f.Version != 1 {
		return fmt.Errorf("version must be 1, not %d", f.Version)
	}
	if f.Server.Port < 0 || f.Server.Port > 65535 {
		return errors.New("server.port must be from 1 to 65535")
	}
	if f.Snapshots.Keep < 0 || f.Snapshots.MaxSizeMB < 0 || f.Snapshots.MaxTotalMB < 0 {
		return errors.New("the snapshots limits can't be negative")
	}
	if s := f.Migrations.Style; s != "" {
		ok := false
		for _, have := range MigrationStyles {
			ok = ok || s == have
		}
		if !ok {
			return fmt.Errorf("migrations.style is one of %s, not %q", strings.Join(MigrationStyles, ", "), s)
		}
	}
	if d := f.Migrations.Dir; d != "" && !filepath.IsLocal(filepath.FromSlash(d)) {
		return errors.New("migrations.dir must be a folder inside the project")
	}
	seen := map[string]bool{}
	for i, c := range f.Connections {
		if err := c.Check(); err != nil {
			return fmt.Errorf("connection %d: %w", i+1, err)
		}
		if seen[strings.ToLower(c.Name)] {
			return fmt.Errorf("two connections are named %q", c.Name)
		}
		seen[strings.ToLower(c.Name)] = true
	}
	return nil
}

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)

// CheckName reports why a connection name is refused
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return errors.New("names are 1-64 letters, digits, spaces, . _ or -, starting with a letter or digit")
	}
	return nil
}

// Check reports what is wrong with a connection's own fields
func (c Connection) Check() error {
	if err := CheckName(c.Name); err != nil {
		return err
	}
	switch c.Type {
	case SQLite:
		if c.Path == "" {
			return fmt.Errorf("%s needs a path", c.Name)
		}
		if c.URL != "" || c.Host != "" || c.Database != "" || c.User != "" || c.Password != "" || c.Port != "" {
			return fmt.Errorf("%s: sqlite only uses path", c.Name)
		}
	case PgSQL, MySQL:
		if c.Path != "" {
			return fmt.Errorf("%s: path is only for sqlite", c.Name)
		}
		if c.URL == "" && c.Host == "" {
			return fmt.Errorf("%s needs a url, or a host and database", c.Name)
		}
		if c.URL != "" && (c.Host != "" || c.Port != "" || c.Database != "" || c.User != "" || c.Password != "") {
			return fmt.Errorf("%s: use either url or the separate fields (host, database, user…), not both", c.Name)
		}
		if c.Host != "" && c.Database == "" {
			return fmt.Errorf("%s needs a database name", c.Name)
		}
	case "":
		return fmt.Errorf("%s needs a type: sqlite, pgsql or mysql", c.Name)
	default:
		return fmt.Errorf("%s: unknown type %q (use sqlite, pgsql or mysql)", c.Name, c.Type)
	}
	return nil
}

// Port returns the configured port or the default
func (f *File) Port() int {
	if f != nil && f.Server.Port != 0 {
		return f.Server.Port
	}
	return DefaultPort
}

// Limits on snapshots, with the defaults applied
type Limits struct {
	Keep     int
	MaxBytes int64 // largest database that is copied before each change
	MaxTotal int64 // most disk space for every database's copies together
}

// Limits returns the snapshot settings with defaults applied
func (f *File) Limits() Limits {
	keep, size, total := DefaultKeep, DefaultMaxSizeMB, DefaultMaxTotalMB
	if f != nil {
		if f.Snapshots.Keep > 0 {
			keep = f.Snapshots.Keep
		}
		if f.Snapshots.MaxSizeMB > 0 {
			size = f.Snapshots.MaxSizeMB
		}
		if f.Snapshots.MaxTotalMB > 0 {
			total = f.Snapshots.MaxTotalMB
		}
	}
	return Limits{Keep: keep, MaxBytes: int64(size) << 20, MaxTotal: int64(total) << 20}
}

// MigrationsDir returns the migrations folder, with the default applied
func (f *File) MigrationsDir() string {
	if f != nil && f.Migrations.Dir != "" {
		return f.Migrations.Dir
	}
	return DefaultMigrationsDir
}

// MigrationStyle returns the migration style, with the default applied
func (f *File) MigrationStyle() string {
	if f != nil && f.Migrations.Style != "" {
		return f.Migrations.Style
	}
	return MigrationStyles[0]
}
