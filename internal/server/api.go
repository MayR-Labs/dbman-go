package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/migrate"
	"github.com/MayR-Labs/dbman-go/internal/queries"
	"github.com/MayR-Labs/dbman-go/internal/scan"
	"github.com/MayR-Labs/dbman-go/internal/state"
	"github.com/MayR-Labs/dbman-go/internal/workspace"
)

const settingsKey = "ui"

func (s *Server) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", s.page)
	assets := http.FileServerFS(s.files)
	m.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		assets.ServeHTTP(w, r)
	})
	m.HandleFunc("GET /favicon.svg", func(w http.ResponseWriter, r *http.Request) { assets.ServeHTTP(w, r) })
	m.HandleFunc("POST /api/session", s.session)
	m.HandleFunc("GET /download/{ticket}", s.download)

	m.Handle("GET /api/info", s.api(s.info))
	m.Handle("GET /api/pulse", s.api(s.pulse))
	m.Handle("DELETE /api/switched", s.api(s.dismissSwitched))
	m.Handle("GET /api/settings", s.api(s.settings))
	m.Handle("PUT /api/settings", s.api(s.saveSettings))
	m.Handle("GET /api/config", s.api(s.configText))
	m.Handle("GET /api/dbs", s.api(s.databases))
	m.Handle("POST /api/dbs", s.api(s.addDatabase))
	m.Handle("POST /api/dbs/test", s.api(s.testDatabase))
	m.Handle("GET /api/found", s.api(s.found))
	m.Handle("POST /api/files/find", s.api(s.findFile))
	m.Handle("POST /api/files/upload", s.api(s.uploadFile))
	m.Handle("GET /api/queries", s.api(s.savedQueries))
	m.Handle("PUT /api/queries", s.api(s.saveQuery))
	m.Handle("DELETE /api/queries/{file}", s.api(s.deleteQuery))

	m.Handle("DELETE /api/db/{db}", s.api(func(r *http.Request) (any, error) { return nil, s.ws.Remove(r.PathValue("db")) }))
	m.Handle("POST /api/db/{db}/create", s.api(func(r *http.Request) (any, error) { return nil, s.ws.Create(r.Context(), r.PathValue("db")) }))
	m.Handle("POST /api/db/{db}/unlock", s.api(s.unlock))
	m.Handle("POST /api/db/{db}/lock", s.api(func(r *http.Request) (any, error) { return nil, s.ws.Lock(r.PathValue("db")) }))

	on := func(pattern string, f func(*http.Request, *db.DB) (any, error)) {
		method, path, _ := strings.Cut(pattern, " ")
		m.Handle(method+" /api/db/{db}/"+path, s.api(func(r *http.Request) (any, error) {
			d, err := s.ws.DB(r.Context(), r.PathValue("db"))
			if err != nil {
				return nil, err
			}
			return f(r, d)
		}))
	}
	// changes are refused here, whatever the page thinks is allowed
	change := func(pattern string, f func(*http.Request, *db.DB) (any, error)) {
		on(pattern, func(r *http.Request, d *db.DB) (any, error) {
			if err := s.ws.Writable(r.PathValue("db")); err != nil {
				return nil, err
			}
			return f(r, d)
		})
	}
	on("GET schema", func(r *http.Request, d *db.DB) (any, error) {
		return d.Schema(r.Context(), r.URL.Query().Get("counts") == "1")
	})
	on("GET table", func(r *http.Request, d *db.DB) (any, error) {
		return d.Table(r.Context(), r.URL.Query().Get("name"))
	})
	on("POST rows", func(r *http.Request, d *db.DB) (any, error) {
		q, err := read[db.RowsQuery](r)
		if err != nil {
			return nil, err
		}
		return d.Rows(r.Context(), q)
	})
	on("POST current", func(r *http.Request, d *db.DB) (any, error) {
		in, err := read[struct {
			Table string    `json:"table"`
			Keys  []*db.Key `json:"keys"`
		}](r)
		if err != nil {
			return nil, err
		}
		return d.Current(r.Context(), in.Table, in.Keys)
	})
	on("POST cell", s.cell)
	on("POST linked", func(r *http.Request, d *db.DB) (any, error) {
		in, err := read[rowRef](r)
		if err != nil {
			return nil, err
		}
		return d.Linked(r.Context(), in.Table, in.Key)
	})
	change("POST plan", func(r *http.Request, d *db.DB) (any, error) {
		in, err := read[editsIn](r)
		if err != nil {
			return nil, err
		}
		return d.PlanEdits(r.Context(), in.Edits, in.Private)
	})
	change("POST save", func(r *http.Request, d *db.DB) (any, error) {
		in, err := read[editsIn](r)
		if err != nil {
			return nil, err
		}
		if err := s.reviewed(r, in.Expect); err != nil {
			return nil, err
		}
		return d.SaveEdits(r.Context(), in.Edits, db.ChangeOptions{Expect: in.Expect})
	})
	change("POST structure/plan", func(r *http.Request, d *db.DB) (any, error) {
		op, err := read[db.Op](r)
		if err != nil {
			return nil, err
		}
		return d.PlanStructure(r.Context(), op)
	})
	change("POST structure", func(r *http.Request, d *db.DB) (any, error) {
		in, err := read[struct {
			Op     db.Op  `json:"op"`
			Expect string `json:"expect"`
		}](r)
		if err != nil {
			return nil, err
		}
		if err := s.reviewed(r, in.Expect); err != nil {
			return nil, err
		}
		return d.Structure(r.Context(), in.Op, db.ChangeOptions{Expect: in.Expect})
	})
	on("POST query", s.query)
	change("POST script", s.script)
	on("POST explain", func(r *http.Request, d *db.DB) (any, error) {
		in, err := read[sqlIn](r)
		if err != nil {
			return nil, err
		}
		plan, err := d.Explain(r.Context(), in.SQL)
		return map[string]string{"plan": plan}, err
	})
	on("GET recent", func(_ *http.Request, d *db.DB) (any, error) { return s.ws.Store.Queries(d.ID(), 50) })
	on("DELETE recent", func(_ *http.Request, d *db.DB) (any, error) { return nil, s.ws.Store.ClearQueries(d.ID()) })
	on("GET history", func(_ *http.Request, d *db.DB) (any, error) { return d.History() })
	on("POST snapshot", func(r *http.Request, d *db.DB) (any, error) {
		in, err := read[struct {
			Note string `json:"note"`
		}](r)
		if err != nil {
			return nil, err
		}
		if len(in.Note) > 200 {
			return nil, bad("that note is too long")
		}
		return d.Snapshot(r.Context(), in.Note)
	})
	on("DELETE history/{id}", func(r *http.Request, d *db.DB) (any, error) {
		id, err := entryID(r)
		if err != nil {
			return nil, err
		}
		return nil, d.DeleteEntry(id)
	})
	change("GET history/{id}/back", func(r *http.Request, d *db.DB) (any, error) {
		id, err := entryID(r)
		if err != nil {
			return nil, err
		}
		return d.PlanBack(r.Context(), id)
	})
	change("POST history/{id}/back", func(r *http.Request, d *db.DB) (any, error) {
		id, err := entryID(r)
		if err != nil {
			return nil, err
		}
		in, err := read[struct {
			Force bool `json:"force"`
		}](r)
		if err != nil {
			return nil, err
		}
		saved, err := d.Back(r.Context(), id, in.Force)
		if err == nil { // the branch's data was used, or this notice no longer fits
			s.forgetSwitched(r.PathValue("db"))
		}
		return saved, err
	})
	on("POST download", s.makeTicket)
	change("POST import/file", s.importFile)
	change("POST import/plan", func(r *http.Request, d *db.DB) (any, error) {
		in, data, err := s.importIn(r)
		if err != nil {
			return nil, err
		}
		return d.PlanImport(r.Context(), in.Import, data)
	})
	change("POST import", func(r *http.Request, d *db.DB) (any, error) {
		in, data, err := s.importIn(r)
		if err != nil {
			return nil, err
		}
		if err := s.reviewed(r, in.Expect); err != nil {
			return nil, err
		}
		return d.Import(r.Context(), in.Import, data, db.ChangeOptions{Expect: in.Expect})
	})
	on("GET migration", s.migration)
	on("POST migration", s.writeMigration)
	m.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		fail(w, http.StatusNotFound, "not_found", "there is nothing here")
	})
	return m
}

type rowRef struct {
	Table  string  `json:"table"`
	Column string  `json:"column"`
	Key    *db.Key `json:"key"`
}

type editsIn struct {
	Edits   []db.Edit `json:"edits"`
	Private []string  `json:"private"`
	Expect  string    `json:"expect"`
}

type sqlIn struct {
	SQL    string `json:"sql"`
	Limit  int    `json:"limit"`
	Expect string `json:"expect"`
}

// reviewed makes sure a change to production was looked at first, so
// auto-sync can't reach it
func (s *Server) reviewed(r *http.Request, expect string) error {
	if expect == "" && s.ws.Production(r.PathValue("db")) {
		return db.ErrReview
	}
	return nil
}

func entryID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, bad("that isn't a snapshot")
	}
	return id, nil
}

// session exchanges the one-time code for the token
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	in, err := read[struct {
		Code string `json:"code"`
	}](r)
	if err != nil {
		fail(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.mu.Lock()
	ok := s.code != "" && time.Now().Before(s.codeEnds) && subtle.ConstantTimeCompare([]byte(in.Code), []byte(s.code)) == 1
	if ok {
		s.code = ""
	}
	s.mu.Unlock()
	if !ok {
		fail(w, http.StatusUnauthorized, "unauthorized", "this link was used already: open the one dbman printed in the terminal")
		return
	}
	reply(w, http.StatusOK, map[string]string{"token": s.token})
}

func (s *Server) info(r *http.Request) (any, error) {
	broken := ""
	if err := s.ws.Reload(); err != nil {
		broken = err.Error()
	}
	f := s.ws.File()
	limits := f.Limits()
	out := map[string]any{
		"version": s.version, "port": s.Port, "wanted": s.Wanted, "project": filepath.Base(s.ws.Dir), "dir": s.ws.Dir,
		"config": base(s.ws.Path()), "configError": broken, "branch": s.ws.Branch(), "followBranch": s.ws.FollowsBranch(),
		"keep": limits.Keep, "maxSizeMB": limits.MaxBytes >> 20, "maxTotalMB": limits.MaxTotal >> 20, "configPort": f.Port(),
		"migrations": map[string]any{"dir": f.MigrationsDir(), "style": f.MigrationStyle(), "styles": config.MigrationStyles},
		"used":       s.ws.Store.Total(), "stateDir": s.ws.Store.Dir(), "dbs": s.ws.Status(r.Context(), false), "queriesDir": queries.Dir,
	}
	return out, nil
}

func base(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Base(p)
}

// pulse is asked every few seconds: what changed outside this page
func (s *Server) pulse(r *http.Request) (any, error) {
	broken := ""
	if err := s.ws.Reload(); err != nil {
		broken = err.Error()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	s.branch.Lock()
	found := s.ws.CheckBranch(ctx)
	s.branch.Unlock()
	s.mu.Lock()
	for _, x := range found {
		s.switched = slices.DeleteFunc(s.switched, func(o workspace.Switched) bool { return o.DB == x.DB })
		if !x.Same {
			s.switched = append(s.switched, x)
		}
	}
	switched := slices.Clone(s.switched)
	s.mu.Unlock()
	out := map[string]any{"configError": broken, "dbs": s.ws.Status(ctx, false), "switched": switched, "branch": s.ws.Branch()}
	if name := r.URL.Query().Get("db"); name != "" {
		if d, err := s.ws.DB(ctx, name); err == nil {
			out["revision"] = d.Revision(ctx)
		} else {
			out["error"] = err.Error()
		}
	}
	return out, nil
}

// dismissSwitched forgets the notices about the databases in ?db=
func (s *Server) dismissSwitched(r *http.Request) (any, error) {
	s.forgetSwitched(r.URL.Query()["db"]...)
	return nil, nil
}

func (s *Server) forgetSwitched(names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.switched = slices.DeleteFunc(s.switched, func(o workspace.Switched) bool { return slices.Contains(names, o.DB) })
}

func (s *Server) settings(*http.Request) (any, error) {
	v := map[string]any{}
	s.ws.Store.Setting(settingsKey, &v)
	return v, nil
}

func (s *Server) saveSettings(r *http.Request) (any, error) {
	in, err := read[map[string]json.RawMessage](r)
	if err != nil {
		return nil, err
	}
	have := map[string]json.RawMessage{}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ws.Store.Setting(settingsKey, &have)
	total := 0
	for k, v := range in {
		have[k] = v
	}
	for k, v := range have {
		total += len(k) + len(v)
	}
	if total > 1<<20 {
		return nil, bad("that is too much to remember")
	}
	return have, s.ws.Store.SetSetting(settingsKey, have)
}

func (s *Server) configText(*http.Request) (any, error) {
	path := s.ws.Path()
	if path == "" {
		return map[string]string{"text": ""}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f, err := config.Decode(b)
	if err != nil {
		return map[string]string{"file": base(path), "text": "", "error": err.Error()}, nil
	}
	return map[string]string{"file": base(path), "text": config.RedactText(b, f)}, nil
}

func (s *Server) databases(r *http.Request) (any, error) {
	return s.ws.Status(r.Context(), true), nil
}

type addIn struct {
	config.Connection
	Create bool `json:"create"` // make a SQLite file that doesn't exist
	Save   bool `json:"save"`   // write it to dbman.yaml
}

func (s *Server) addDatabase(r *http.Request) (any, error) {
	in, err := read[addIn](r)
	if err != nil {
		return nil, err
	}
	c := in.Connection
	if err := c.Check(); err != nil {
		return nil, err
	}
	name := c.Name
	if in.Save {
		if err := s.ws.Save(c); err != nil {
			return nil, err
		}
		if in.Create {
			if err := s.ws.Create(r.Context(), name); err != nil {
				return nil, fmt.Errorf("saved, but %w", err)
			}
		}
	} else {
		name = s.ws.AddTemp(c, in.Create)
	}
	return map[string]any{"name": name, "plainPassword": in.Save && c.HasPlainSecret()}, nil
}

func (s *Server) testDatabase(r *http.Request) (any, error) {
	in, err := read[addIn](r)
	if err != nil {
		return nil, err
	}
	if in.Name == "" {
		in.Name = "test"
	}
	if err := in.Check(); err != nil {
		return nil, err
	}
	c, err := in.Resolve(s.ws.Dir, s.ws.Env())
	if err != nil {
		return nil, err
	}
	if c.Type == config.SQLite && db.IsOpen(c.Path) {
		return map[string]any{"version": "SQLite", "tables": -1}, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	d, err := db.Open(ctx, c, db.Options{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer d.Close()
	sc, err := d.Schema(ctx, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"version": sc.Version, "tables": len(sc.Tables)}, nil
}

// found lists databases the project seems to use that aren't open yet
func (s *Server) found(*http.Request) (any, error) {
	type item struct {
		config.Connection
		From string `json:"from"`
		Size int64  `json:"size,omitempty"`
	}
	out := []item{}
	for _, f := range scan.Project(s.ws.Dir, db.IsOpen) {
		if s.ws.Has(f.Connection) {
			continue
		}
		if _, err := f.Connection.Resolve(s.ws.Dir, s.ws.Env()); err != nil {
			continue // its variables are in a file that dbman doesn't read here
		}
		out = append(out, item{f.Connection, f.From, f.Size})
	}
	return out, nil
}

// findFile looks for a file dropped on the page. Browsers don't say where it
// came from, but its name and size usually find it in the project.
func (s *Server) findFile(r *http.Request) (any, error) {
	in, err := read[struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}](r)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, f := range scan.Files(s.ws.Dir, db.IsOpen) {
		if filepath.Base(f.Connection.Path) == in.Name && f.Size == in.Size {
			out = append(out, f.Connection.Path)
		}
	}
	return out, nil
}

const maxUpload = 2 << 30

// uploadFile copies a dropped database into the project, under a free name
func (s *Server) uploadFile(r *http.Request) (any, error) {
	name := filepath.Base(filepath.ToSlash(r.URL.Query().Get("name")))
	ext := filepath.Ext(name)
	stem := scan.CleanName(strings.TrimSuffix(name, ext))
	if !slices.Contains([]string{".sqlite", ".sqlite3", ".db", ".db3"}, strings.ToLower(ext)) {
		ext = ".sqlite"
	}
	body := http.MaxBytesReader(nil, r.Body, maxUpload)
	head := make([]byte, 16)
	if _, err := io.ReadFull(body, head); err != nil || string(head) != "SQLite format 3\x00" {
		return nil, errors.New("that isn't a SQLite database")
	}
	var f *os.File
	var err error
	for n := 1; ; n++ {
		name = stem + ext
		if n > 1 {
			name = fmt.Sprintf("%s-%d%s", stem, n, ext)
		}
		f, err = os.OpenFile(filepath.Join(s.ws.Dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	_, err = f.Write(head)
	if err == nil {
		_, err = io.Copy(f, body)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return nil, err
	}
	return map[string]string{"path": "./" + name}, nil
}

func (s *Server) savedQueries(*http.Request) (any, error) { return queries.List(s.ws.Dir) }

func (s *Server) saveQuery(r *http.Request) (any, error) {
	in, err := read[queries.Query](r)
	if err != nil {
		return nil, err
	}
	return queries.Save(s.ws.Dir, in.File, in.Name, in.SQL)
}

func (s *Server) deleteQuery(r *http.Request) (any, error) {
	return nil, queries.Delete(s.ws.Dir, r.PathValue("file"))
}

func (s *Server) unlock(r *http.Request) (any, error) {
	in, err := read[struct {
		Name string `json:"name"`
	}](r)
	if err != nil {
		return nil, err
	}
	until, err := s.ws.Unlock(r.PathValue("db"), in.Name)
	if err != nil {
		return nil, err
	}
	return map[string]int64{"until": until.UnixMilli()}, nil
}

func (s *Server) cell(r *http.Request, d *db.DB) (any, error) {
	in, err := read[rowRef](r)
	if err != nil {
		return nil, err
	}
	v, err := d.Cell(r.Context(), in.Table, in.Column, in.Key)
	return map[string]any{"value": v}, err
}

const maxResult = 5000 // rows of a query's result shown at once

func (in *sqlIn) limit() int {
	if in.Limit <= 0 || in.Limit > maxResult {
		return 1000
	}
	return in.Limit
}

// query runs SQL that reads. For SQL that would write it answers with a plan
// to review instead of running anything.
func (s *Server) query(r *http.Request, d *db.DB) (any, error) {
	in, err := read[sqlIn](r)
	if err != nil {
		return nil, err
	}
	run, err := d.Query(r.Context(), in.SQL, in.limit())
	if errors.Is(err, db.ErrNeedsWrite) {
		if werr := s.ws.Writable(r.PathValue("db")); werr != nil {
			return nil, werr
		}
		plan, err := d.PlanScript(r.Context(), in.SQL)
		if err != nil {
			return nil, err
		}
		return map[string]any{"needsWrite": true, "plan": plan}, nil
	}
	if r.Context().Err() == nil {
		_ = s.ws.Store.AddQuery(d.ID(), in.SQL, err == nil)
	}
	return run, err
}

func (s *Server) script(r *http.Request, d *db.DB) (any, error) {
	in, err := read[sqlIn](r)
	if err != nil {
		return nil, err
	}
	if err := s.reviewed(r, in.Expect); err != nil {
		return nil, err
	}
	run, err := d.Script(r.Context(), in.SQL, in.limit(), db.ChangeOptions{Expect: in.Expect})
	_ = s.ws.Store.AddQuery(d.ID(), in.SQL, err == nil)
	return run, err
}

// ---------- migrations ----------

type migrationChange struct {
	ID   int64     `json:"id"`
	At   time.Time `json:"at"`
	What string    `json:"what"`
	SQL  []string  `json:"sql"`
	Down []string  `json:"down"`
	Done bool      `json:"done"` // in a migration file already
}

func migratedKey(d *db.DB) string { return "migrated:" + d.ID() }

// structureChanges lists the structure changes that still apply, oldest first
func (s *Server) structureChanges(d *db.DB) ([]migrationChange, error) {
	items, err := d.History()
	if err != nil {
		return nil, err
	}
	var done []int64
	s.ws.Store.Setting(migratedKey(d), &done)
	out := []migrationChange{}
	for _, it := range slices.Backward(items) {
		if it.Kind == state.Change && it.Active && it.Structure {
			out = append(out, migrationChange{it.ID, it.At, it.What, it.SQL, it.Down, slices.Contains(done, it.ID)})
		}
	}
	return out, nil
}

func (s *Server) migration(_ *http.Request, d *db.DB) (any, error) {
	changes, err := s.structureChanges(d)
	return map[string]any{"changes": changes}, err
}

func (s *Server) writeMigration(r *http.Request, d *db.DB) (any, error) {
	in, err := read[struct {
		IDs   []int64 `json:"ids"`
		Name  string  `json:"name"`
		Style string  `json:"style"`
		Write bool    `json:"write"`
	}](r)
	if err != nil {
		return nil, err
	}
	all, err := s.structureChanges(d)
	if err != nil {
		return nil, err
	}
	var changes []migrate.Change
	for _, c := range all {
		if slices.Contains(in.IDs, c.ID) {
			changes = append(changes, migrate.Change{What: c.What, Up: c.SQL, Down: c.Down})
		}
	}
	f := s.ws.File()
	if in.Style == "" {
		in.Style = f.MigrationStyle()
	}
	files, err := migrate.Files(in.Style, in.Name, time.Now(), changes)
	if err != nil {
		return nil, err
	}
	dir := f.MigrationsDir()
	if in.Write {
		full := dir
		if !filepath.IsAbs(full) {
			full = filepath.Join(s.ws.Dir, dir)
		}
		if err := migrate.Write(full, files); err != nil {
			return nil, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var done []int64
		s.ws.Store.Setting(migratedKey(d), &done)
		done = append(done, in.IDs...)
		if err := s.ws.Store.SetSetting(migratedKey(d), done[max(0, len(done)-500):]); err != nil {
			return nil, err
		}
	}
	return map[string]any{"files": files, "dir": dir}, nil
}
