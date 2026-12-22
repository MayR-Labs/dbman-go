package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/MayR-Labs/dbman-go/internal/utils"
)

// Env looks variables up in the process first, then in the .env files
type Env map[string]string

// Get returns a variable's value
func (e Env) Get(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	v, ok := e[name]
	return v, ok
}

// LoadEnv reads the config's env files, relative to dir. Without envFiles it
// reads .env when there is one. Later files win.
func (f *File) LoadEnv(dir string) (Env, error) {
	var files []string
	if f != nil {
		files = f.EnvFiles
	}
	must := true
	if len(files) == 0 {
		files, must = []string{".env"}, false
	}
	env := Env{}
	for _, name := range files {
		p := name
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) && !must {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("env file: %w", err)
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
				into[m[1]] = v[1 : end+1]
				continue
			}
		}
		if v != "" && v[0] == '"' {
			if q, ok := unquote(v); ok {
				into[m[1]] = expandKnown(q, into)
				continue
			}
		}
		if strings.HasPrefix(v, "#") {
			v = ""
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = v[:i]
		}
		into[m[1]] = expandKnown(strings.TrimSpace(v), into)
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

// RedactURL describes a database URL without its password or options, which
// can also hold secrets. What it can't read, it doesn't show.
func RedactURL(s string) string {
	if onlyVariable.MatchString(s) {
		return s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		scheme, rest, ok := strings.Cut(s, "://")
		if !ok {
			return "(a connection string)"
		}
		if i := strings.LastIndexByte(rest, '@'); i >= 0 {
			rest = rest[i+1:]
		} else {
			return scheme + "://…"
		}
		rest, _, _ = strings.Cut(rest, "?")
		return scheme + "://" + rest
	}
	u.RawQuery, u.Fragment = "", ""
	if u.User != nil {
		u.User = url.User(u.User.Username())
	}
	return u.String()
}

// HasPlainSecret reports a password written into the file itself
func (c Connection) HasPlainSecret() bool {
	if c.Password != "" && !strings.Contains(c.Password, "${") {
		return true
	}
	if _, rest, ok := strings.Cut(c.URL, "://"); ok {
		if i := strings.LastIndexByte(rest, '@'); i >= 0 {
			_, pw, ok := strings.Cut(rest[:i], ":")
			return ok && pw != "" && !strings.Contains(pw, "${")
		}
	}
	return false
}

// TakePassword returns the password written in the connection and puts another
// text, such as ${VAR}, where it was
func (c *Connection) TakePassword(instead string) string {
	if c.Password != "" {
		pw := c.Password
		c.Password = instead
		return pw
	}
	scheme, rest, _ := strings.Cut(c.URL, "://")
	at := strings.LastIndexByte(rest, '@')
	if at < 0 {
		return ""
	}
	user, pw, _ := strings.Cut(rest[:at], ":")
	c.URL = scheme + "://" + user + ":" + instead + rest[at:]
	return pw
}

var plainValue = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=-]+$`)

// AddEnv adds a variable to the end of a .env file, making the file if needed
func AddEnv(path, name, value string) error {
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
		return s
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
	return s
}
