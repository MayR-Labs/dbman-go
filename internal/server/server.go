// Package server serves the web UI and its JSON API on this computer only.
//
// What it guards against: other computers (it listens on loopback), other
// programs and users on this one (every call needs a token made for this run),
// and other websites open in the same browser (Host and Origin have to be this
// server's own, which also defeats DNS rebinding).
package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/queries"
	"github.com/MayR-Labs/dbman-go/internal/state"
	"github.com/MayR-Labs/dbman-go/internal/web"
	"github.com/MayR-Labs/dbman-go/internal/workspace"
)

// TokenHeader carries the token of this run
const TokenHeader = "X-Dbman-Token"

// Server is one `dbman run`
type Server struct {
	ws      *workspace.Workspace
	version string
	token   string
	files   fs.FS
	handler http.Handler

	Port   int // the port in use
	Wanted int // the port asked for
	lns    []net.Listener

	mu       sync.Mutex
	code     string // exchanged once for the token, by the browser dbman opens
	codeEnds time.Time
	tickets  map[string]ticket
	data     []*dataset // files being imported
	switched []workspace.Switched

	branch sync.Mutex // held while looking for a branch switch, which may copy databases
}

// New makes a server for a workspace
func New(ws *workspace.Workspace, version string) *Server {
	s := &Server{ws: ws, version: version, token: random(), files: web.Files(), tickets: map[string]ticket{}}
	s.handler = s.routes()
	return s
}

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Listen takes the port, or the next free one when it is busy
func (s *Server) Listen(port int) error {
	s.Wanted = port
	for p := port; p < port+100 && p <= 65535; p++ {
		lns, err := listen(p)
		if err == nil {
			s.lns, s.Port = lns, lns[0].Addr().(*net.TCPAddr).Port
			return nil
		}
		if p == 0 {
			return err
		}
	}
	lns, err := listen(0)
	if err != nil {
		return fmt.Errorf("no port is free: %w", err)
	}
	s.lns, s.Port = lns, lns[0].Addr().(*net.TCPAddr).Port
	return nil
}

// listen takes a port on both loopback addresses. "localhost" may mean either,
// so one of them being busy makes the port busy.
func listen(port int) ([]net.Listener, error) {
	four, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	lns := []net.Listener{four}
	port = four.Addr().(*net.TCPAddr).Port
	six, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	if err == nil {
		return append(lns, six), nil
	}
	if probe, perr := net.Listen("tcp6", "[::1]:0"); perr == nil { // IPv6 works here, so the port is taken
		probe.Close()
		four.Close()
		return nil, err
	}
	return lns, nil
}

// Address is where the UI is, without the token
func (s *Server) Address() string { return "http://localhost:" + strconv.Itoa(s.Port) }

// Link opens the UI from any browser on this computer. Browsers never send
// what follows the #, so the token stays out of logs and history sync.
func (s *Server) Link() string { return s.Address() + "/#token=" + s.token }

// OpenLink is for handing to another program, whose arguments other users of
// this computer can see: it holds a code that works once, for a short time
func (s *Server) OpenLink() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.code, s.codeEnds = random(), time.Now().Add(2*time.Minute)
	return s.Address() + "/#code=" + s.code
}

// Serve answers until ctx ends
func (s *Server) Serve(ctx context.Context) error {
	h := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, ErrorLog: log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return ctx }}
	errs := make(chan error, len(s.lns))
	for _, ln := range s.lns {
		go func() { errs <- h.Serve(ln) }()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if herr := h.Shutdown(stop); herr != nil {
		h.Close()
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				panic(p)
			}
			log.Printf("dbman: a bug while answering %s: %v\n%s", r.URL.Path, p, debug.Stack())
			fail(w, http.StatusInternalServerError, "bug", "dbman hit a bug: the terminal shows the details")
		}
	}()
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	if err := local(r); err != nil {
		fail(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	s.handler.ServeHTTP(w, r)
}

// local checks that the request was made to this computer, by this server's
// own page
func local(r *http.Request) error {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("dbman only answers on localhost")
	}
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || u.Scheme != "http" || u.Host != r.Host {
			return errors.New("requests from other websites aren't allowed")
		}
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/download/") {
			return errors.New("requests from other websites aren't allowed")
		}
	}
	return nil
}

func (s *Server) authorized(r *http.Request) bool {
	return subtle.ConstantTimeCompare([]byte(r.Header.Get(TokenHeader)), []byte(s.token)) == 1
}

// page serves index.html with the person's theme already in place, so it
// doesn't flash, and a nonce that lets the SQL editor add its styles
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(s.files, "index.html")
	if err != nil {
		http.Error(w, "the UI isn't built into this copy of dbman", http.StatusInternalServerError)
		return
	}
	nonce := random()
	var look struct{ Theme, Accent string }
	s.ws.Store.Setting(settingsKey, &look)
	attrs := `<html lang="en"`
	if plainWord.MatchString(look.Theme) && look.Theme != "system" {
		attrs += ` data-theme="` + look.Theme + `"`
	}
	if !plainWord.MatchString(look.Accent) {
		look.Accent = "cobalt"
	}
	attrs += ` data-accent="` + look.Accent + `"`
	b = bytes.Replace(b, []byte(`<html lang="en"`), []byte(attrs), 1)
	b = bytes.ReplaceAll(b, []byte("__NONCE__"), []byte(nonce))
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'nonce-"+nonce+"'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	_, _ = w.Write(b)
}

var plainWord = regexp.MustCompile(`^[a-z]{1,20}$`)

// ---------- answers ----------

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	reply(w, status, map[string]string{"error": code, "message": msg})
}

type badRequest struct{ error }

func bad(format string, a ...any) error { return badRequest{fmt.Errorf(format, a...)} }

func failure(err error) (status int, code string) {
	var b badRequest
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &b):
		return http.StatusBadRequest, "bad_request"
	case errors.As(err, &tooBig):
		return http.StatusRequestEntityTooLarge, "too_large"
	case errors.Is(err, workspace.ErrLocked):
		return http.StatusForbidden, "locked"
	case errors.Is(err, workspace.ErrWrong):
		return http.StatusForbidden, "wrong_name"
	case errors.Is(err, db.ErrReadOnly):
		return http.StatusForbidden, "read_only"
	case errors.Is(err, db.ErrConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, db.ErrReview):
		return http.StatusConflict, "review"
	case errors.Is(err, db.ErrNeedsWrite):
		return http.StatusConflict, "needs_write"
	case errors.Is(err, db.ErrOthersWrote):
		return http.StatusConflict, "others_wrote"
	case errors.Is(err, queries.ErrExists):
		return http.StatusConflict, "exists"
	case errors.Is(err, workspace.ErrUnknown), errors.Is(err, state.ErrNoEntry):
		return http.StatusNotFound, "not_found"
	}
	return http.StatusUnprocessableEntity, "failed"
}

// endpoint answers with JSON. A nil value is an empty answer.
type endpoint func(r *http.Request) (any, error)

func (s *Server) api(f endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			fail(w, http.StatusUnauthorized, "unauthorized", "open the link that dbman printed in the terminal: this page has no key for it, or dbman was started again")
			return
		}
		v, err := f(r)
		if err != nil {
			if r.Context().Err() != nil {
				return // nobody is waiting
			}
			status, code := failure(err)
			fail(w, status, code, err.Error())
			return
		}
		if v == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		reply(w, http.StatusOK, v)
	}
}

const maxBody = 32 << 20

func read[T any](r *http.Request) (T, error) {
	var v T
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return v, err
		}
		return v, bad("the request can't be read: %v", err)
	}
	return v, nil
}
