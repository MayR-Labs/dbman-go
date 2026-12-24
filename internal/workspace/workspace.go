// Package workspace holds the databases one dbman process works with: those in
// dbman.yaml and any opened by path or URL. It opens them when they are first
// used and decides what may be written to.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/git"
	"github.com/MayR-Labs/dbman-go/internal/scan"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

// UnlockFor is how long a production database stays unlocked
const UnlockFor = 15 * time.Minute

// Errors the server and commands tell apart
var (
	ErrLocked  = errors.New("this is a production database: unlock it first by typing its name")
	ErrUnknown = errors.New("there is no database with that name")
	ErrWrong   = errors.New("that isn't its name, so it stays locked")
)

// Workspace is safe for concurrent use
type Workspace struct {
	Dir   string // the project
	Store *state.Store

	mu      sync.Mutex
	path    string // the config file, or "" without one
	seen    time.Time
	file    *config.File
	environ []string // the variables of the terminal it was opened from, or nil for this process's
	env     config.Env
	bad     error // why the config file can't be used right now
	entries []*entry
	only    map[string]bool // the names this run is about, or nil for all of them
	locked  map[string]bool // the names opened with --read-only
	now     func() time.Time
}

type entry struct {
	conn  config.Connection // as written, with ${VAR}
	saved bool              // in the config file

	mu       sync.Mutex // held while opening
	open     *db.DB
	err      error
	tried    time.Time
	create   bool // make the SQLite file if it isn't there
	unlocked time.Time
	gone     bool // another entry has its place, or none
}

// Status describes one database for lists
type Status struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Display    string   `json:"display"` // where it is, without its password
	Saved      bool     `json:"saved"`
	ReadOnly   bool     `json:"readOnly"`
	Production bool     `json:"production"`
	Unlocked   int64    `json:"unlocked,omitempty"` // until this moment, in Unix milliseconds
	Connected  bool     `json:"connected"`
	Error      string   `json:"error,omitempty"`
	Missing    bool     `json:"missing,omitempty"` // a SQLite file that doesn't exist yet
	Tables     int      `json:"tables"`
	Version    string   `json:"version,omitempty"`
	Size       int64    `json:"size,omitempty"`
	Private    []string `json:"private,omitempty"`
	Snapshots  bool     `json:"snapshots"` // the whole database can be copied
	MS         int64    `json:"ms"`
}

// Open reads the project in dir. path is its config file; an empty path looks
// for one and is fine without.
func Open(dir, path string, store *state.Store) (*Workspace, error) {
	return OpenFrom(nil, dir, path, store)
}

// OpenFrom is Open for a project that was opened from another terminal, whose
// variables are in environ
func OpenFrom(environ []string, dir, path string, store *state.Store) (*Workspace, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	w := &Workspace{Dir: dir, Store: store, environ: environ, now: time.Now}
	if path == "" {
		if path, err = config.Find(dir); err != nil && !errors.Is(err, config.ErrNotFound) {
			return nil, err
		}
	}
	if path != "" {
		if path, err = filepath.Abs(path); err != nil {
			return nil, err
		}
		w.path, w.Dir = path, filepath.Dir(path)
	}
	if err := w.load(); err != nil {
		return nil, err
	}
	return w, nil
}

// load reads the config file. The caller holds mu, or nobody else has w yet.
func (w *Workspace) load() error {
	var f *config.File
	if w.path != "" {
		st, err := os.Stat(w.path)
		if err != nil {
			return err
		}
		w.seen = st.ModTime()
		if f, err = config.Load(w.path); err != nil {
			return err
		}
	}
	env, err := f.LoadEnv(w.Dir, w.environ)
	if err != nil {
		return err
	}
	w.file, w.env = f, env
	var next []*entry
	if f != nil {
		for _, c := range f.Connections {
			if w.only != nil && !w.only[c.Name] {
				continue
			}
			// A name that is open for this run only keeps meaning that database:
			// a page may have edits waiting for it.
			if slices.ContainsFunc(w.entries, func(e *entry) bool { return !e.saved && strings.EqualFold(e.conn.Name, c.Name) }) {
				continue
			}
			c.ReadOnly = c.ReadOnly || w.locked[c.Name]
			e := &entry{conn: c, saved: true}
			for _, old := range w.entries {
				if reflect.DeepEqual(old.conn, c) {
					e = old
				}
			}
			next = append(next, e)
		}
	}
	for _, old := range w.entries {
		switch {
		case slices.Contains(next, old):
		case !old.saved:
			next = append(next, old)
		default:
			go old.retire()
		}
	}
	w.entries = next
	return nil
}

func (e *entry) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.open != nil {
		e.open.Close()
		e.open = nil
	}
	e.err = nil
}

// retire closes the database of an entry that isn't in the list any more. One
// who found the entry just before looks again, instead of opening it.
func (e *entry) retire() {
	e.mu.Lock()
	e.gone = true
	e.mu.Unlock()
	e.close()
}

// Reload reads the config file again if it changed. A file that can't be read
// leaves everything as it was.
func (w *Workspace) Reload() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.path == "" {
		// one may have been made since
		p, err := config.Find(w.Dir)
		if err != nil {
			return nil
		}
		w.path = p
	} else if st, err := os.Stat(w.path); err == nil && st.ModTime().Equal(w.seen) {
		return w.bad
	}
	w.bad = w.load()
	return w.bad
}

// Renew reads the config and .env files again, and takes over the variables of
// the terminal the project was opened from this time (nil keeps those it has).
// A database that is somewhere else now, or has another password, is opened
// again: from here on nobody gets the old one, which may still be busy. If it
// was unlocked, the new one isn't.
func (w *Workspace) Renew(environ []string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if environ != nil {
		w.environ = environ
	}
	if w.path == "" {
		if p, err := config.Find(w.Dir); err == nil {
			w.path = p
		}
	}
	was := w.env
	if w.bad = w.load(); w.bad != nil {
		return w.bad
	}
	server := maps.Equal(was.TerminalWith("PG"), w.env.TerminalWith("PG"))
	for i, e := range w.entries {
		a, err1 := e.conn.Resolve(w.Dir, was)
		b, err2 := e.conn.Resolve(w.Dir, w.env)
		if err1 != nil || err2 != nil || !reflect.DeepEqual(a, b) || e.conn.Type == config.PgSQL && !server {
			w.entries[i] = &entry{conn: e.conn, saved: e.saved}
			go e.retire()
		}
	}
	return nil
}

// Rest closes the databases until one is used again, so that a project nobody
// looks at holds no files or connections. Nothing may be using them.
func (w *Workspace) Rest() {
	w.mu.Lock()
	entries := slices.Clone(w.entries)
	w.mu.Unlock()
	for _, e := range entries {
		e.close()
	}
}

// Path is the config file, or ""
func (w *Workspace) Path() string { w.mu.Lock(); defer w.mu.Unlock(); return w.path }

// File is the config, which may be nil
func (w *Workspace) File() *config.File { w.mu.Lock(); defer w.mu.Unlock(); return w.file }

// Env is the environment values are filled in from
func (w *Workspace) Env() config.Env { w.mu.Lock(); defer w.mu.Unlock(); return w.env }

// Names lists the databases in order
func (w *Workspace) Names() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, len(w.entries))
	for i, e := range w.entries {
		out[i] = e.conn.Name
	}
	return out
}

func (w *Workspace) entry(name string) (*entry, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.entries {
		if e.conn.Name == name {
			return e, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrUnknown, name)
}

// Connection is a database's settings as written
func (w *Workspace) Connection(name string) (config.Connection, error) {
	e, err := w.entry(name)
	if err != nil {
		return config.Connection{}, err
	}
	return e.conn, nil
}

// Keep drops every database but the named ones, in that order. The others stay
// away when the config file changes.
func (w *Workspace) Keep(names []string) error {
	var next []*entry
	for _, n := range names {
		e, err := w.entry(n)
		if err != nil {
			return fmt.Errorf("%w (there are: %s)", err, strings.Join(w.Names(), ", "))
		}
		if !slices.Contains(next, e) {
			next = append(next, e)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.only = map[string]bool{}
	for _, e := range next {
		w.only[e.conn.Name] = true
	}
	for _, e := range w.entries {
		if !slices.Contains(next, e) {
			go e.retire()
		}
	}
	w.entries = next
	return nil
}

// AddTemp opens a database for this run only and returns its name, which is
// made unique. A database that is already here, or in the config file, keeps
// that name and its settings, so opening a production database by its path
// doesn't go around the lock.
func (w *Workspace) AddTemp(c config.Connection, create bool) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if c.Name == "" {
		c.Name = nameOf(c)
	}
	// those in the config file that aren't part of this run count as well
	all := slices.Clone(w.entries)
	if w.file != nil {
		for _, f := range w.file.Connections {
			if !slices.ContainsFunc(all, func(e *entry) bool { return e.saved && e.conn.Name == f.Name }) {
				all = append(all, &entry{conn: f, saved: true})
			}
		}
	}
	want, bad := c.Resolve(w.Dir, w.env)
	for i, e := range all {
		if bad != nil {
			break
		}
		have, err := e.conn.Resolve(w.Dir, w.env)
		if err != nil {
			continue
		}
		database, login := same(have, want)
		switch {
		case !database:
			continue
		case !login || i >= len(w.entries) && w.taken(e.conn.Name, true):
			// another user, or its name is in use for something else
			c.Production, c.ReadOnly = c.Production || have.Production, c.ReadOnly || have.ReadOnly
			c.Private = append(slices.Clone(c.Private), have.Private...)
			continue
		case c.ReadOnly && !e.conn.ReadOnly:
			if w.locked == nil {
				w.locked = map[string]bool{}
			}
			w.locked[e.conn.Name] = true
			conn := e.conn
			conn.ReadOnly = true
			go e.retire()
			e = &entry{conn: conn, saved: e.saved}
		}
		if i < len(w.entries) {
			w.entries[i] = e
		} else {
			w.entries = append(w.entries, e)
			if w.only != nil {
				w.only[e.conn.Name] = true
			}
		}
		if create {
			e.mu.Lock()
			e.create = true
			e.mu.Unlock()
		}
		return e.conn.Name
	}
	c.Name = scan.Unique(c.Name, func(n string) bool { return w.taken(n, false) })
	w.entries = append(w.entries, &entry{conn: c, create: create})
	return c.Name
}

// Has reports whether a database is already here or in the config file
func (w *Workspace) Has(c config.Connection) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	want, err := c.Resolve(w.Dir, w.env)
	if err != nil {
		return false
	}
	var all []config.Connection
	if w.file != nil {
		all = append(all, w.file.Connections...)
	}
	for _, e := range w.entries {
		all = append(all, e.conn)
	}
	return slices.ContainsFunc(all, func(o config.Connection) bool {
		have, err := o.Resolve(w.Dir, w.env)
		if err != nil {
			return false
		}
		database, _ := same(have, want)
		return database
	})
}

// same compares two resolved connections: whether they lead to one database,
// and whether they do so as the same user
func same(a, b config.Connection) (database, login bool) {
	if a.Type != b.Type {
		return false, false
	}
	if a.Type == config.SQLite {
		if a.Path == b.Path {
			return true, true
		}
		x, err1 := os.Stat(a.Path)
		y, err2 := os.Stat(b.Path)
		ok := err1 == nil && err2 == nil && os.SameFile(x, y)
		return ok, ok
	}
	p, ok1 := a.Place()
	q, ok2 := b.Place()
	if !ok1 || !ok2 {
		return a.URL == b.URL && a.URL != "", a.URL == b.URL
	}
	login = p.User == q.User
	p.User, q.User = "", ""
	return p == q, login
}

// taken reports whether a name is in use in this run, or also anywhere in the
// config file
func (w *Workspace) taken(n string, run bool) bool {
	if !run && w.file != nil && slices.ContainsFunc(w.file.Connections, func(c config.Connection) bool { return strings.EqualFold(c.Name, n) }) {
		return true
	}
	return slices.ContainsFunc(w.entries, func(e *entry) bool { return strings.EqualFold(e.conn.Name, n) })
}

func nameOf(c config.Connection) string {
	s := c.Database
	if c.Type == config.SQLite {
		s = strings.TrimSuffix(filepath.Base(c.Path), filepath.Ext(c.Path))
	} else if c.URL != "" {
		s = c.URL
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			s = s[:i]
		}
		s = s[strings.LastIndexByte(s, '/')+1:]
		if strings.ContainsAny(s, "@:$") || s == "" {
			s = c.Type
		}
	}
	return scan.CleanName(s)
}

// Save writes a connection into the config file, making the file if there is
// none, and adds it here
func (w *Workspace) Save(c config.Connection) error {
	if err := c.Check(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.entries {
		if strings.EqualFold(e.conn.Name, c.Name) && e.saved {
			return fmt.Errorf("there is already a database named %s", e.conn.Name)
		}
	}
	if w.path == "" {
		data, err := config.Starter(w.file.Port(), false, nil, []config.Connection{c})
		if err != nil {
			return err
		}
		path := filepath.Join(w.Dir, config.DefaultNames[0])
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		w.path = path
	} else if err := config.Add(w.path, c); err != nil {
		return err
	}
	// one opened for this run only becomes the saved one
	w.entries = slices.DeleteFunc(w.entries, func(e *entry) bool {
		if strings.EqualFold(e.conn.Name, c.Name) && !e.saved {
			go e.retire()
			return true
		}
		return false
	})
	if w.only != nil {
		w.only[c.Name] = true
	}
	return w.load()
}

// Remove closes a database that was only opened for this run
func (w *Workspace) Remove(name string) error {
	e, err := w.entry(name)
	if err != nil {
		return err
	}
	if e.saved {
		return errors.New(name + " is in " + filepath.Base(w.Path()) + ": remove it there")
	}
	w.mu.Lock()
	w.entries = slices.DeleteFunc(w.entries, func(o *entry) bool { return o == e })
	w.mu.Unlock()
	e.retire()
	return nil
}

const retryAfter = 3 * time.Second // a server that didn't answer isn't asked again at once

// DB opens a database, or returns the open one
func (w *Workspace) DB(ctx context.Context, name string) (*db.DB, error) {
	e, err := w.entry(name)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	dir, env, limits := w.Dir, w.env, w.file.Limits()
	w.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gone {
		return w.DB(ctx, name)
	}
	if e.open != nil && !e.open.Replaced() {
		return e.open, nil
	}
	if e.open != nil { // a reset, or a checkout, put another file there
		e.open.Close()
		e.open = nil
	}
	if e.err != nil && e.conn.Type != config.SQLite && time.Since(e.tried) < retryAfter {
		return nil, e.err
	}
	c, err := e.conn.Resolve(dir, env)
	if err == nil {
		octx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		e.open, err = db.Open(octx, c, db.Options{Create: e.create, Limits: limits, Store: w.Store, Env: env.Terminal, Branch: func() string { return git.Branch(dir) }})
	}
	e.err, e.tried = err, time.Now()
	if err != nil {
		if ctx.Err() != nil {
			e.err = nil // the one who asked left; that says nothing about the database
		}
		return nil, err
	}
	e.create = false
	return e.open, nil
}

// Create makes the SQLite file of a database that doesn't exist yet
func (w *Workspace) Create(ctx context.Context, name string) error {
	e, err := w.entry(name)
	if err != nil {
		return err
	}
	if e.conn.Type != config.SQLite {
		return errors.New("only SQLite files can be created here")
	}
	e.mu.Lock()
	e.create = true
	e.mu.Unlock()
	_, err = w.DB(ctx, name)
	return err
}

// Writable reports whether a database may be changed right now
func (w *Workspace) Writable(name string) error {
	e, err := w.entry(name)
	if err != nil {
		return err
	}
	if e.conn.ReadOnly {
		return db.ErrReadOnly
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.conn.Production && !w.now().Before(e.unlocked) {
		return ErrLocked
	}
	return nil
}

// Production reports whether every change to a database needs a review
func (w *Workspace) Production(name string) bool {
	e, err := w.entry(name)
	return err == nil && e.conn.Production
}

// Unlock lets a production database be changed for a while. typed has to be
// its name.
func (w *Workspace) Unlock(name, typed string) (time.Time, error) {
	e, err := w.entry(name)
	if err != nil {
		return time.Time{}, err
	}
	if e.conn.ReadOnly {
		return time.Time{}, errors.New(name + " is set to readOnly in the config, so it can't be unlocked here")
	}
	if strings.TrimSpace(typed) != name {
		return time.Time{}, ErrWrong
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.unlocked = w.now().Add(UnlockFor)
	return e.unlocked, nil
}

// Lock ends an unlock early
func (w *Workspace) Lock(name string) error {
	e, err := w.entry(name)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.unlocked = time.Time{}
	e.mu.Unlock()
	return nil
}

// Status describes every database. connect opens each one to see whether it
// answers, all at the same time.
func (w *Workspace) Status(ctx context.Context, connect bool) []Status {
	w.mu.Lock()
	entries, dir, env := slices.Clone(w.entries), w.Dir, w.env
	w.mu.Unlock()
	out := make([]Status, len(entries))
	var wg sync.WaitGroup
	for i, e := range entries {
		e.mu.Lock()
		until := e.unlocked
		e.mu.Unlock()
		s := &out[i]
		*s = Status{Name: e.conn.Name, Type: e.conn.Type, Display: e.conn.Display(), Saved: e.saved, ReadOnly: e.conn.ReadOnly,
			Production: e.conn.Production, Private: e.conn.Private, Snapshots: e.conn.Type == config.SQLite}
		if e.conn.Production && w.now().Before(until) {
			s.Unlocked = until.UnixMilli()
		}
		if !connect {
			continue
		}
		wg.Go(func() {
			start := time.Now()
			defer func() { s.MS = time.Since(start).Milliseconds() }()
			d, err := w.DB(ctx, e.conn.Name)
			if err != nil {
				s.Error = err.Error()
				if r, rerr := e.conn.Resolve(dir, env); rerr == nil && r.Type == config.SQLite {
					_, serr := os.Stat(r.Path)
					s.Missing = errors.Is(serr, os.ErrNotExist)
				}
				return
			}
			sc, err := d.Schema(ctx, false)
			if err != nil {
				s.Error = err.Error()
				return
			}
			s.Connected, s.Tables, s.Version, s.Size = true, len(sc.Tables), sc.Version, sc.Size
		})
	}
	wg.Wait()
	return out
}

// Close closes every database
func (w *Workspace) Close() {
	w.mu.Lock()
	entries := w.entries
	w.entries = nil
	w.mu.Unlock()
	for _, e := range entries {
		e.close()
	}
}
