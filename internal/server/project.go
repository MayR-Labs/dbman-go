package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/workspace"
)

// project is one that is open: a folder with its databases, or some of them
type project struct {
	srv     *Server
	id      string
	saved   Saved
	ws      *workspace.Workspace
	handler http.Handler
	opened  time.Time

	mu       sync.Mutex
	busy     int       // requests being answered
	last     time.Time // when the last one ended
	resting  bool      // its databases are closed until someone needs them
	tickets  map[string]ticket
	data     []*dataset // files being imported
	switched []workspace.Switched

	branch sync.Mutex // held while looking for a branch switch, which may copy databases
}

var (
	errClosed   = errors.New("this project isn't open any more")
	projectPath = regexp.MustCompile(`^/p/[a-z0-9_.-]{1,80}/$`)
)

func pathOf(id string) string { return "/p/" + id + "/" }

func (s *project) path() string { return pathOf(s.id) }

func (s *project) api(f endpoint) http.HandlerFunc { return s.srv.api(f) }

// Saved says how to open a project again. It is kept on disk, so it never
// holds a password.
type Saved struct {
	Dir    string   `json:"dir"`
	Config string   `json:"config,omitempty"` // when it isn't the folder's own
	Names  []string `json:"names,omitempty"`  // only these of its databases
	Add    []Added  `json:"add,omitempty"`    // only these, which needn't be in its config
}

// Added is a database opened by its path or address
type Added struct {
	config.Connection
	Create bool `json:"create,omitempty"` // make a SQLite file that doesn't exist
}

// Recent is a project on the home screen
type Recent struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
	Saved
}

const keepRecent = 60

func (v Saved) nameOf(a Added) string {
	if a.Name != "" {
		return a.Name
	}
	if a.Type == config.SQLite {
		return filepath.Base(a.Path)
	}
	return a.Display()
}

func (v Saved) title() string {
	if len(v.Add) > 0 {
		names := make([]string, len(v.Add))
		for i, a := range v.Add {
			names[i] = v.nameOf(a)
		}
		return strings.Join(names, ", ")
	}
	return filepath.Base(v.Dir)
}

// id tells apart what is open at the same time: a folder, the same folder with
// only some of its databases, and files opened from it
func (v Saved) id() string {
	if d, err := filepath.EvalSymlinks(v.Dir); err == nil {
		v.Dir = d
	}
	v.Add = slices.Clone(v.Add)
	for i := range v.Add {
		v.Add[i].Create = false
	}
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	name := strings.Trim(slug.ReplaceAllString(strings.ToLower(filepath.Base(v.Dir)), "-"), "-.")
	if name = name[:min(len(name), 40)]; name == "" {
		name = "project"
	}
	return name + "-" + hex.EncodeToString(h[:5])
}

var slug = regexp.MustCompile(`[^a-z0-9_.]+`)

// secret reports whether opening it takes a password that is only in v
func (v Saved) secret() bool {
	return slices.ContainsFunc(v.Add, func(a Added) bool { return a.HasPlainSecret() })
}

// Request opens a project
type Request struct {
	ID string `json:"id,omitempty"` // one of the home screen, instead of the rest
	Saved
	Env  []string `json:"env,omitempty"`  // the terminal's variables, which are only kept in memory
	Link bool     `json:"link,omitempty"` // answer with a link that opens it in a browser
}

// Opened answers a Request
type Opened struct {
	Linked
	ID   string             `json:"id"`
	Name string             `json:"name"`
	Dir  string             `json:"dir"`
	File string             `json:"config"` // its config file, or ""
	DBs  []workspace.Status `json:"dbs"`
}

func (s *Server) project(id string) *project {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projects[id]
}

func (s *Server) open(r *http.Request) (any, error) {
	in, err := read[Request](r)
	if err != nil {
		return nil, err
	}
	v := in.Saved
	if in.ID != "" {
		if v, err = s.known(in.ID); err != nil {
			return nil, err
		}
	} else if v, err = v.clean(); err != nil {
		return nil, err
	}
	p, err := s.load(r.Context(), v, in.Env)
	if err != nil {
		return nil, err
	}
	defer p.enter()()
	out := Opened{ID: p.id, Name: v.title(), Dir: p.ws.Dir, File: p.ws.Path(), DBs: p.ws.Status(r.Context(), in.Link)}
	out.Path = p.path()
	if in.Link {
		out.Link = s.link(out.Path)
	}
	if len(in.Env) > 0 { // from a terminal
		s.wants(out.Path)
	}
	return out, nil
}

// known finds a project of the home screen
func (s *Server) known(id string) (Saved, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.projects[id]; p != nil {
		return p.saved, nil
	}
	for _, r := range s.recent {
		if r.ID == id {
			return r.Saved, nil
		}
	}
	return Saved{}, errClosed
}

// clean checks what came in and writes it one way, so that opening the same
// thing twice is seen
func (v Saved) clean() (Saved, error) {
	if !filepath.IsAbs(v.Dir) || v.Config != "" && !filepath.IsAbs(v.Config) {
		return v, bad("a project needs the full path of its folder")
	}
	v.Dir = filepath.Clean(v.Dir)
	if v.Config != "" {
		v.Config = filepath.Clean(v.Config)
		v.Dir = filepath.Dir(v.Config)
		if own, err := config.Find(v.Dir); err == nil && own == v.Config {
			v.Config = ""
		}
	}
	if st, err := os.Stat(v.Dir); err != nil || !st.IsDir() {
		return v, bad("there is no folder %s", v.Dir)
	}
	for _, a := range v.Add {
		if a.Type == config.SQLite && !filepath.IsAbs(a.Path) {
			return v, bad("a file needs its full path")
		}
	}
	return v, nil
}

// load opens a project, or brings an open one up to date
func (s *Server) load(ctx context.Context, v Saved, env []string) (*project, error) {
	id := v.id()
	p := s.project(id)
	if p == nil {
		if len(env) == 0 {
			env = s.environ()
		}
		ws, err := workspace.OpenFrom(env, v.Dir, v.Config, s.store)
		if err != nil {
			return nil, err
		}
		if err := v.fill(ctx, ws); err != nil {
			ws.Close()
			return nil, err
		}
		p = &project{srv: s, id: id, saved: v, ws: ws, opened: time.Now(), last: time.Now(), tickets: map[string]ticket{}}
		p.handler = p.routes()
		s.mu.Lock()
		if other := s.projects[id]; other != nil { // opened twice at the same time
			s.mu.Unlock()
			ws.Close()
			p = other
		} else {
			s.projects[id] = p
			s.mu.Unlock()
		}
	} else {
		if len(env) > 0 {
			if err := p.ws.Renew(env); err != nil {
				return nil, err
			}
		}
		defer p.enter()()
		if err := v.check(ctx, p.ws); err != nil {
			return nil, err
		}
	}
	s.remember(p)
	return p, nil
}

// fill leaves only what was asked for in the workspace
func (v Saved) fill(ctx context.Context, ws *workspace.Workspace) error {
	names := v.Names
	for _, a := range v.Add {
		names = append(names, ws.AddTemp(a.Connection, a.Create))
	}
	if len(names) == 0 {
		return nil
	}
	if err := ws.Keep(names); err != nil {
		return err
	}
	return v.check(ctx, ws)
}

// check opens what was named by its path or address, so that a mistake is told
// where it was made
func (v Saved) check(ctx context.Context, ws *workspace.Workspace) error {
	if len(v.Add) == 0 {
		return nil
	}
	for i, name := range ws.Names() {
		if _, err := ws.DB(ctx, name); err != nil && i < len(v.Add) {
			return fmt.Errorf("can't open %s: %w", v.Add[i].Display(), err)
		}
	}
	return nil
}

// remember puts a project first on the home screen
func (s *Server) remember(p *project) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.opened = time.Now()
	if p.saved.secret() {
		return
	}
	v := p.saved
	v.Add = slices.Clone(v.Add)
	for i := range v.Add {
		v.Add[i].Create = false // a file that is gone later isn't made again by itself
	}
	s.recent = slices.DeleteFunc(s.recent, func(r Recent) bool { return r.ID == p.id })
	s.recent = slices.Insert(s.recent, 0, Recent{ID: p.id, At: p.opened, Saved: v})
	s.recent = s.recent[:min(len(s.recent), keepRecent)]
	_ = s.store.SetSetting(recentKey, s.recent)
}

// forget closes a project and takes it off the home screen. Its files and
// databases stay as they are.
func (s *Server) forget(r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.mu.Lock()
	p := s.projects[id]
	delete(s.projects, id)
	s.recent = slices.DeleteFunc(s.recent, func(r Recent) bool { return r.ID == id })
	err := s.store.SetSetting(recentKey, s.recent)
	s.mu.Unlock()
	if p != nil {
		p.ws.Close()
	}
	return nil, err
}

// enter counts a request, and the function it returns ends it
func (s *project) enter() (leave func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy++
	s.resting = false
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.busy--
		s.last = time.Now()
	}
}

const restAfter = 5 * time.Minute

// rest closes the databases of projects nobody has looked at for a while. A
// page asks every few seconds, and opens them again when someone returns to it.
func (s *Server) rest(after time.Duration) {
	s.mu.Lock()
	all := make([]*project, 0, len(s.projects))
	for _, p := range s.projects {
		all = append(all, p)
	}
	s.mu.Unlock()
	for _, p := range all {
		p.mu.Lock()
		if p.busy == 0 && !p.resting && time.Since(p.last) >= after {
			p.ws.Rest()
			p.resting = true
		}
		p.mu.Unlock()
	}
}
