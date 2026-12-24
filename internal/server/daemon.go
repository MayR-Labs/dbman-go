package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/scan"
)

const (
	settingsKey = "ui"
	recentKey   = "projects"
)

// routes are those of the home screen and of dbman itself. A project's own
// are in project.routes.
func (s *Server) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", s.page)
	assets := http.FileServerFS(s.files)
	m.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		assets.ServeHTTP(w, r)
	})
	m.HandleFunc("GET /favicon.svg", func(w http.ResponseWriter, r *http.Request) { assets.ServeHTTP(w, r) })
	m.HandleFunc("GET /p/{id}/{$}", s.page) // also for one that isn't open yet: the page opens it
	m.HandleFunc("/p/{id}/", s.within)

	m.HandleFunc("POST /api/session", s.session)
	m.Handle("GET /api/home", s.api(s.home))
	m.Handle("GET /api/folders", s.api(s.folders))
	m.Handle("POST /api/open", s.api(s.open))
	m.Handle("DELETE /api/projects/{id}", s.api(s.forget))
	m.Handle("GET /api/settings", s.api(s.settings))
	m.Handle("PUT /api/settings", s.api(s.saveSettings))
	m.Handle("GET /api/status", s.api(func(*http.Request) (any, error) { return s.status(), nil }))
	m.Handle("POST /api/link", s.api(s.makeLink))
	m.Handle("POST /api/stop", s.api(s.stop))
	m.HandleFunc("/", nothing)
	return m
}

func nothing(w http.ResponseWriter, _ *http.Request) {
	fail(w, http.StatusNotFound, "not_found", "there is nothing here")
}

// within hands a request to its project
func (s *Server) within(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p := s.project(id)
	if p == nil {
		s.api(func(*http.Request) (any, error) { return nil, errClosed })(w, r)
		return
	}
	defer p.enter()()
	http.StripPrefix("/p/"+id, p.handler).ServeHTTP(w, r)
}

// session exchanges a one-time code for the token
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	in, err := read[struct {
		Code string `json:"code"`
	}](r)
	if err != nil {
		fail(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !s.trade(in.Code) {
		fail(w, http.StatusUnauthorized, "unauthorized", "this link was used already or is too old: run `dbman` again for a new one")
		return
	}
	reply(w, http.StatusOK, map[string]string{"token": s.token})
}

// Status is what `dbman status` shows
type Status struct {
	Version  string    `json:"version"`
	PID      int       `json:"pid"`
	Port     int       `json:"port"`
	Started  time.Time `json:"started"`
	Projects []string  `json:"projects"` // the folders of those that are open
}

func (s *Server) status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Status{Version: s.version, PID: os.Getpid(), Port: s.Port, Started: s.started, Projects: []string{}}
	for _, p := range s.projects {
		if !slices.Contains(out.Projects, p.ws.Dir) {
			out.Projects = append(out.Projects, p.ws.Dir)
		}
	}
	slices.Sort(out.Projects)
	return out
}

type stopIn struct {
	Stay bool `json:"stay"` // another one takes its place, so its pages should go on
}

func (s *Server) stop(r *http.Request) (any, error) {
	in, err := read[stopIn](r)
	if err != nil {
		return nil, err
	}
	was := s.status()
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.quit:
	default:
		s.stay = in.Stay
		close(s.quit)
	}
	return was, nil
}

// Linked is a page that a one-time link opens
type Linked struct {
	Link string `json:"link"`
	Path string `json:"path"` // of the page, to find a window that shows it
	// Asked means that a terminal wanted this page just now
	Asked bool `json:"asked,omitempty"`
}

type linkIn struct {
	Path string `json:"path"` // "" asks for the page a terminal wanted just now, or the home screen
	Ask  bool   `json:"ask"`  // a terminal wants it
}

// makeLink is for the Mac app, and for "Copy link" in the UI
func (s *Server) makeLink(r *http.Request) (any, error) {
	in, err := read[linkIn](r)
	if err != nil {
		return nil, err
	}
	asked := false
	if in.Path == "" {
		in.Path = "/"
		s.mu.Lock()
		if asked = s.asked != "" && time.Since(s.since) < time.Minute; asked {
			in.Path = s.asked
		}
		s.asked = ""
		s.mu.Unlock()
	}
	if in.Path != "/" && !projectPath.MatchString(in.Path) {
		return nil, bad("that isn't a page of dbman")
	}
	if in.Ask {
		s.wants(in.Path)
	}
	return Linked{s.link(in.Path), in.Path, asked}, nil
}

// wants remembers what a terminal asked for, for the Mac app
func (s *Server) wants(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked, s.since = path, time.Now()
}

func (s *Server) settings(*http.Request) (any, error) {
	v := map[string]any{}
	s.store.Setting(settingsKey, &v)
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
	s.store.Setting(settingsKey, &have)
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
	return have, s.store.SetSetting(settingsKey, have)
}

// ---------- the home screen ----------

type shownDB struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Production bool   `json:"production,omitempty"`
}

type shown struct {
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	Dir     string    `json:"dir"`
	Config  string    `json:"config"`
	Only    bool      `json:"only"` // opened with some of its databases, or with files
	At      time.Time `json:"at"`
	Open    bool      `json:"open"`
	Missing bool      `json:"missing,omitempty"` // its folder is gone
	Error   string    `json:"error,omitempty"`
	DBs     []shownDB `json:"dbs"`
}

func (s *Server) home(*http.Request) (any, error) {
	s.mu.Lock()
	recent := slices.Clone(s.recent)
	open := map[string]bool{}
	for id, p := range s.projects {
		open[id] = true
		if !slices.ContainsFunc(recent, func(r Recent) bool { return r.ID == id }) { // one that isn't remembered
			recent = append([]Recent{{ID: id, At: p.opened, Saved: p.saved}}, recent...)
		}
	}
	s.mu.Unlock()
	slices.SortStableFunc(recent, func(a, b Recent) int { return b.At.Compare(a.At) })
	list := make([]shown, len(recent))
	for i, r := range recent {
		list[i] = r.show()
		list[i].Open = open[r.ID]
	}
	home, _ := os.UserHomeDir()
	return map[string]any{"version": s.version, "port": s.Port, "wanted": s.Wanted, "home": home, "stateDir": s.store.Dir(), "projects": list}, nil
}

func (r Recent) show() shown {
	out := shown{ID: r.ID, Path: pathOf(r.ID), Name: r.title(), Dir: r.Dir, At: r.At, Only: len(r.Names)+len(r.Add) > 0, DBs: []shownDB{}}
	if st, err := os.Stat(r.Dir); err != nil || !st.IsDir() {
		out.Missing = true
		return out
	}
	for _, a := range r.Add {
		out.DBs = append(out.DBs, shownDB{r.nameOf(a), a.Type, a.Production})
	}
	path := r.Config
	if path == "" {
		path, _ = config.Find(r.Dir)
	}
	if path == "" {
		return out
	}
	out.Config = filepath.Base(path)
	f, err := config.Load(path)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	for _, c := range f.Connections {
		if !out.Only || slices.Contains(r.Names, c.Name) {
			out.DBs = append(out.DBs, shownDB{c.Name, c.Type, c.Production})
		}
	}
	return out
}

type folder struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Project bool   `json:"project,omitempty"` // it has a config file
}

const maxFolders = 2000

// guarded are folders macOS asks about when a program looks inside. They are
// listed, but looked into only when someone chooses them.
var guarded = map[string]bool{"Desktop": true, "Documents": true, "Downloads": true, "Library": true, "Movies": true, "Music": true, "Pictures": true}

// folders lists a folder, to choose a project or a database in: browsers don't
// tell a page where a chosen file is
func (s *Server) folders(r *http.Request) (any, error) {
	home, _ := os.UserHomeDir()
	dir := r.URL.Query().Get("path")
	switch {
	case dir == "":
		dir = home
	case dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`):
		dir = filepath.Join(home, dir[1:])
	}
	if !filepath.IsAbs(dir) {
		return nil, bad("type the full path, from %s", filepath.VolumeName(home)+string(filepath.Separator))
	}
	dir = filepath.Clean(dir)
	st, err := os.Stat(dir)
	if err != nil {
		return nil, bad("there is no folder %s", dir)
	}
	if !st.IsDir() { // a file was typed: show where it is
		return map[string]any{"file": dir, "path": filepath.Dir(dir)}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	folders, files := []folder{}, []folder{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" || len(folders)+len(files) >= maxFolders {
			continue
		}
		full := filepath.Join(dir, name)
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(full); err == nil {
				isDir = st.IsDir()
			}
		}
		if isDir {
			mine := false
			if dir != home || !guarded[name] {
				_, err := config.Find(full)
				mine = err == nil
			}
			folders = append(folders, folder{name, full, mine})
		} else if scan.IsDatabaseName(name) {
			files = append(files, folder{Name: name, Path: full})
		}
	}
	up := filepath.Dir(dir)
	if up == dir {
		up = ""
	}
	_, err = config.Find(dir)
	return map[string]any{"path": dir, "up": up, "folders": folders, "files": files, "project": err == nil, "home": dir == home}, nil
}
