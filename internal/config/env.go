package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/MayR-Labs/dbman-go/internal/utils"
)

// Env looks variables up in the terminal's first, then in the .env files
type Env struct {
	terminal map[string]string
	files    map[string]string
}

// NewEnv makes an Env on top of the variables of a terminal, as os.Environ
// lists them. dbman runs in the background for several projects, and each was
// opened from a terminal of its own. nil means this process's own.
func NewEnv(environ []string) Env {
	if environ == nil {
		environ = os.Environ()
	}
	e := Env{map[string]string{}, map[string]string{}}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			e.terminal[envName(k)] = v
		}
	}
	return e
}

// envName is a variable's name in the terminal. On Windows case doesn't count.
func envName(n string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(n)
	}
	return n
}

// Get returns a variable's value
func (e Env) Get(name string) (string, bool) {
	if v, ok := e.Terminal(name); ok {
		return v, true
	}
	v, ok := e.files[name]
	return v, ok
}

// Terminal returns a variable's value in the terminal
func (e Env) Terminal(name string) (string, bool) {
	v, ok := e.terminal[envName(name)]
	return v, ok
}

// TerminalWith returns the terminal's variables whose names begin with prefix
func (e Env) TerminalWith(prefix string) map[string]string {
	out := map[string]string{}
	for k, v := range e.terminal {
		if strings.HasPrefix(k, prefix) {
			out[k] = v
		}
	}
	return out
}

// File returns a variable's value in the .env files, or ""
func (e Env) File(name string) string { return e.files[name] }

// DefaultEnvFiles are read when the config names none
var DefaultEnvFiles = []string{".env", ".env.local"}

// LoadEnv reads the config's env files, relative to dir. Later files win. One
// that isn't there is left out, because such files are often not committed.
// environ is what NewEnv takes.
func (f *File) LoadEnv(dir string, environ []string) (Env, error) {
	files := DefaultEnvFiles
	if f != nil && len(f.EnvFiles) > 0 {
		files = f.EnvFiles
	}
	env := NewEnv(environ)
	for _, name := range files {
		p := name
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return env, fmt.Errorf("env file: %w", err)
		}
		ParseDotenv(string(data), env)
	}
	return env, nil
}

var envLine = regexp.MustCompile(`^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$`)

// ParseDotenv adds a .env file's variables to into. Values may refer to
// earlier variables as ${NAME}, except in single quotes.
func ParseDotenv(s string, into Env) {
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		m := envLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		v := m[2]
		if v != "" && v[0] == '\'' {
			if end := strings.IndexByte(v[1:], '\''); end >= 0 {
				into.files[m[1]] = v[1 : end+1]
				continue
			}
		}
		if v != "" && v[0] == '"' {
			if q, ok := unquote(v); ok {
				into.files[m[1]] = expandKnown(q, into)
				continue
			}
		}
		if strings.HasPrefix(v, "#") {
			v = ""
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = v[:i]
		}
		into.files[m[1]] = expandKnown(strings.TrimSpace(v), into)
	}
}

// unquote reads a double-quoted value with its escapes
func unquote(s string) (string, bool) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '"':
			return b.String(), true
		case '\\':
			if i+1 < len(s) {
				i++
				switch s[i] {
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				case '"', '\\', '$':
					b.WriteByte(s[i])
				default:
					b.WriteByte('\\')
					b.WriteByte(s[i])
				}
				continue
			}
			b.WriteByte('\\')
		default:
			b.WriteByte(s[i])
		}
	}
	return "", false
}

var variable = regexp.MustCompile(`\$\$|\$\{([A-Za-z_][A-Za-z0-9_]*)(:-([^}]*))?\}`)

// expandKnown fills in the variables that are set and leaves the rest alone
func expandKnown(s string, env Env) string {
	return variable.ReplaceAllStringFunc(s, func(m string) string {
		g := variable.FindStringSubmatch(m)
		if g[1] == "" {
			return m
		}
		if v, ok := env.Get(g[1]); ok {
			return v
		}
		if g[2] != "" {
			return g[3]
		}
		return m
	})
}

// Expand fills in ${VAR} and ${VAR:-default}. $$ is a plain dollar sign.
func Expand(s string, env Env) (string, error) {
	var missing []string
	out := variable.ReplaceAllStringFunc(s, func(m string) string {
		if m == "$$" {
			return "$"
		}
		g := variable.FindStringSubmatch(m)
		if v, ok := env.Get(g[1]); ok && (v != "" || g[2] == "") {
			return v
		}
		if g[2] != "" {
			return g[3]
		}
		missing = append(missing, g[1])
		return ""
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("%s is not set (looked in the environment and the .env files)", strings.Join(missing, " and "))
	}
	return out, nil
}

// Resolve returns the connection with its variables filled in, and a SQLite
// path made absolute from dir
func (c Connection) Resolve(dir string, env Env) (Connection, error) {
	for _, p := range []*string{&c.Path, &c.URL, &c.Host, &c.Port, &c.Database, &c.User, &c.Password} {
		v, err := Expand(*p, env)
		if err != nil {
			return c, err
		}
		*p = v
	}
	if c.Type == SQLite {
		if c.Path == "" {
			return c, errors.New("the path is empty")
		}
		c.Path = strings.TrimPrefix(c.Path, "file:")
		if rest, ok := strings.CutPrefix(c.Path, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return c, err
			}
			c.Path = filepath.Join(home, rest)
		}
		if !filepath.IsAbs(c.Path) {
			c.Path = filepath.Join(dir, c.Path)
		}
		c.Path = filepath.Clean(c.Path)
	}
	return c, nil
}

// Place is the database a connection leads to, however it is written
type Place struct {
	Type, Host, Port, Database string
	User                       string
}

// Place describes a resolved server connection. ok is false when its URL can't
// be read.
func (c Connection) Place() (p Place, ok bool) {
	p = Place{Type: c.Type, Host: c.Host, Port: c.Port, Database: c.Database, User: c.User}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil {
			return p, false
		}
		p.Host, p.Port, p.Database, p.User = u.Hostname(), u.Port(), strings.TrimPrefix(u.Path, "/"), u.User.Username()
		q := u.Query() // PostgreSQL takes these as options too
		for _, o := range []struct {
			name string
			to   *string
		}{{"host", &p.Host}, {"port", &p.Port}, {"dbname", &p.Database}, {"database", &p.Database}, {"user", &p.User}} {
			if v := q.Get(o.name); v != "" && c.Type == PgSQL {
				*o.to = v
			}
		}
	}
	p.Host = strings.ToLower(p.Host)
	switch p.Host {
	case "", "127.0.0.1", "::1":
		p.Host = "localhost"
	}
	if p.Port == "" {
		p.Port = map[string]string{PgSQL: "5432", MySQL: "3306"}[c.Type]
	}
	return p, true
}

// Display describes where a connection points, without its password. It is
// safe to call before and after Resolve.
func (c Connection) Display() string {
	if c.Type == SQLite {
		return c.Path
	}
	if c.URL != "" {
		return RedactURL(c.URL)
	}
	host := c.Host
	if c.Port != "" {
		host = net.JoinHostPort(host, c.Port)
	}
	return host + "/" + c.Database
}

var onlyVariable = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)

// address is a database URL in pieces, as written
type address struct {
	scheme, user, password string
	hasPassword            bool
	place                  string // host and path
	options                string // what follows the ?
	odd                    bool   // the password holds characters that belong in no URL
}

var urlOptions = regexp.MustCompile(`^[A-Za-z0-9_.-]+=[^&]*(&[A-Za-z0-9_.-]+=[^&]*)*$`)

// splitURL finds the parts of a database URL. Passwords are often pasted in
// without escaping their / ? # or @, and must be found all the same.
func splitURL(s string) (a address, ok bool) {
	var rest string
	if a.scheme, rest, ok = strings.Cut(s, "://"); !ok {
		return a, false
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	at := strings.LastIndexByte(rest[:end], '@')
	if tail := rest[end:]; strings.Contains(tail, "@") {
		path, options, _ := strings.Cut(tail, "?")
		if strings.ContainsAny(path, "@#") || !urlOptions.MatchString(options) {
			at, a.odd = strings.LastIndexByte(rest, '@'), true
		}
	}
	if at >= 0 {
		a.user, a.password, a.hasPassword = strings.Cut(rest[:at], ":")
		rest = rest[at+1:]
	}
	a.place, a.options, _ = strings.Cut(rest, "?")
	return a, true
}

// OddURL reports a URL whose password holds characters that end it early, so
// that a part of the password would be taken for the server's name or port
func OddURL(s string) bool {
	a, ok := splitURL(s)
	return ok && a.odd
}

// RedactURL describes a database URL without its password or options, which
// can also hold secrets. What it can't read, it doesn't show.
func RedactURL(s string) string {
	if onlyVariable.MatchString(s) {
		return s
	}
	a, ok := splitURL(s)
	if !ok {
		return "(a connection string)"
	}
	place, _, _ := strings.Cut(a.place, "#")
	if a.odd || a.user == "" {
		if _, err := url.Parse(s); err != nil && a.user == "" {
			return a.scheme + "://…"
		}
		return a.scheme + "://" + place
	}
	return a.scheme + "://" + a.user + "@" + place
}

// isPlain reports whether a password holds any text that isn't a variable. A
// variable's default is text too.
func isPlain(password string) bool {
	return variable.ReplaceAllStringFunc(password, func(m string) string {
		if g := variable.FindStringSubmatch(m); g[1] != "" {
			return g[3]
		}
		return m
	}) != ""
}

var passwordOption = regexp.MustCompile(`(?i)((?:^|[?&])[a-z_.-]*(?:password|passwd|pwd|secret|token)=)([^&#]*)`)

// HasPlainSecret reports a password written into the file itself
func (c Connection) HasPlainSecret() bool {
	if isPlain(c.Password) {
		return true
	}
	a, ok := splitURL(c.URL)
	if !ok {
		return false
	}
	for _, m := range passwordOption.FindAllStringSubmatch(a.options, -1) {
		if isPlain(m[2]) {
			return true
		}
	}
	return isPlain(a.password)
}

// SecretInDefault reports a password that is only written as a variable's
// default, as in ${DB_PASSWORD:-secret}
func (c Connection) SecretInDefault() bool {
	if !c.HasPlainSecret() {
		return false
	}
	for _, p := range []*string{&c.URL, &c.Password} {
		*p = variable.ReplaceAllStringFunc(*p, func(m string) string {
			if g := variable.FindStringSubmatch(m); g[2] != "" {
				return "${" + g[1] + "}"
			}
			return m
		})
	}
	return !c.HasPlainSecret()
}

// TakePassword returns the password written in the connection and puts another
// text, such as ${VAR}, where it was
func (c *Connection) TakePassword(instead string) string {
	if c.Password != "" {
		pw := c.Password
		c.Password = instead
		return pw
	}
	a, _ := splitURL(c.URL)
	if isPlain(a.password) {
		before := len(a.scheme) + len("://") + len(a.user) + len(":")
		c.URL = c.URL[:before] + instead + c.URL[before+len(a.password):]
		return a.password
	}
	if m := passwordOption.FindStringSubmatchIndex(c.URL); m != nil {
		pw := c.URL[m[4]:m[5]]
		c.URL = c.URL[:m[4]] + instead + c.URL[m[5]:]
		return pw
	}
	return ""
}

var plainValue = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=-]+$`)

// AddEnv adds a variable to the end of a .env file, making the file if needed
func AddEnv(path, name, value string) error {
	path = behindLink(path)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	perm := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	switch {
	case plainValue.MatchString(value):
	case !strings.ContainsAny(value, "'\n"):
		value = "'" + value + "'"
	default:
		value = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "\n", `\n`).Replace(value) + `"`
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	return utils.WriteFileAtomic(path, append(data, name+"="+value+"\n"...), perm)
}

// TypeOfURL returns the database type a URL's scheme names, or ""
func TypeOfURL(s string) string {
	scheme, _, ok := strings.Cut(s, "://")
	if !ok {
		return ""
	}
	switch strings.ToLower(scheme) {
	case "postgres", "postgresql", "pgsql":
		return PgSQL
	case "mysql", "mariadb":
		return MySQL
	}
	return ""
}

// RedactText returns a config file's text with every password in it hidden. If
// one can't be found in the text (it may be written with escapes), nothing is
// shown.
func RedactText(data []byte, f *File) string {
	s := string(data)
	hide := func(secret, with string) bool {
		if !strings.Contains(s, secret) {
			return false
		}
		s = strings.ReplaceAll(s, secret, with)
		return true
	}
	if f == nil {
		f = &File{}
	}
	for _, c := range f.Connections {
		if !c.HasPlainSecret() {
			continue
		}
		ok := true
		if c.URL != "" {
			ok = hide(c.URL, RedactURL(c.URL))
		} else {
			ok = hide(c.Password, "••••")
		}
		if !ok {
			return "(hidden, because it holds a password)"
		}
	}
	// examples and old values in comments
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		at := strings.IndexByte(l, '#')
		if at < 0 {
			continue
		}
		note := commentURL.ReplaceAllStringFunc(l[at:], func(m string) string {
			if (Connection{URL: m}).HasPlainSecret() {
				return RedactURL(m)
			}
			return m
		})
		note = commentPassword.ReplaceAllStringFunc(note, func(m string) string {
			g := commentPassword.FindStringSubmatch(m)
			if isPlain(strings.Trim(g[2], `"'`)) {
				return g[1] + "••••"
			}
			return m
		})
		lines[i] = l[:at] + note
	}
	return strings.Join(lines, "\n")
}

var (
	commentURL      = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S+`)
	commentPassword = regexp.MustCompile(`(?i)(\bpass(?:word|wd)?:\s*)(\S+)`)
)
