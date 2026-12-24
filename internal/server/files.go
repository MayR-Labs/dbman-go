package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/scan"
)

// ---------- downloads ----------

// ticket lets the browser fetch one file by a plain link, which can't carry
// the token. It works once, for a minute.
type ticket struct {
	ends  time.Time
	name  string
	write func(ctx context.Context, w io.Writer) error
}

type downloadIn struct {
	Rows   *db.RowsQuery `json:"rows"` // a table, or
	SQL    string        `json:"sql"`  // a query
	Name   string        `json:"name"`
	Format string        `json:"format"`
}

func (s *project) makeTicket(r *http.Request, d *db.DB) (any, error) {
	in, err := read[downloadIn](r)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(db.Formats, in.Format) {
		return nil, bad("unknown format %q", in.Format)
	}
	t := ticket{ends: time.Now().Add(time.Minute)}
	name := in.Name
	switch {
	case in.Rows != nil:
		q := *in.Rows
		q.Limit, q.Offset = 0, 0
		name = q.Table
		t.write = func(ctx context.Context, w io.Writer) error { _, err := d.Export(ctx, w, q, in.Format); return err }
	case strings.TrimSpace(in.SQL) != "":
		t.write = func(ctx context.Context, w io.Writer) error {
			_, err := d.WriteResult(ctx, w, in.SQL, in.Format)
			return err
		}
	default:
		return nil, bad("nothing to download")
	}
	if name == "" {
		name = "result"
	}
	t.name = scan.CleanName(name) + "." + in.Format
	id := random()
	s.mu.Lock()
	for k, old := range s.tickets {
		if time.Now().After(old.ends) {
			delete(s.tickets, k)
		}
	}
	s.tickets[id] = t
	s.mu.Unlock()
	return map[string]string{"url": s.path() + "download/" + id}, nil
}

func (s *project) download(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("ticket")
	s.mu.Lock()
	t, ok := s.tickets[id]
	delete(s.tickets, id)
	s.mu.Unlock()
	if !ok || time.Now().After(t.ends) {
		http.Error(w, "This download link was used already. Go back to dbman and export again.", http.StatusGone)
		return
	}
	out := &lateHeader{w: w, name: t.name}
	if err := t.write(r.Context(), out); err != nil {
		if !out.sent {
			http.Error(w, "The export failed: "+err.Error(), http.StatusUnprocessableEntity)
			return
		}
		log.Printf("dbman: the export of %s stopped: %v", t.name, err)
		panic(http.ErrAbortHandler) // the browser then shows a failed download, not a short file
	}
	if !out.sent {
		out.start()
	}
}

// lateHeader sends the headers with the first bytes, so that a failure before
// them can still be told properly
type lateHeader struct {
	w    http.ResponseWriter
	name string
	sent bool
}

func (l *lateHeader) start() {
	h := l.w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", `attachment; filename="`+strings.NewReplacer(`"`, "", `\`, "", "\n", "", "\r", "").Replace(l.name)+`"`)
	h.Set("Cache-Control", "no-store")
	l.w.WriteHeader(http.StatusOK)
	l.sent = true
}

func (l *lateHeader) Write(b []byte) (int, error) {
	if !l.sent {
		l.start()
	}
	return l.w.Write(b)
}

// ---------- imports ----------

const (
	maxImport   = 64 << 20
	keepImports = 3
)

// dataset is a file being imported, kept between the preview and the import
type dataset struct {
	id   string
	name string
	at   time.Time
	data *db.Data
}

type importRequest struct {
	db.Import
	ID     string `json:"id"`
	Expect string `json:"expect"`
}

func (s *project) importFile(r *http.Request, _ *db.DB) (any, error) {
	name := filepath.Base(filepath.ToSlash(r.URL.Query().Get("name")))
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxImport))
	if err != nil {
		return nil, fmt.Errorf("files over %d MB are for `dbman import` in the terminal: %w", maxImport>>20, err)
	}
	format := ""
	switch strings.ToLower(filepath.Ext(name)) {
	case ".tsv":
		format = "tsv"
	case ".csv":
		format = "csv"
	}
	data, err := db.ReadData(bytes.NewReader(b), format)
	if err != nil {
		return nil, err
	}
	d := &dataset{id: random(), name: name, at: time.Now(), data: data}
	s.mu.Lock()
	s.data = append(s.data, d)
	s.data = slices.DeleteFunc(s.data, func(o *dataset) bool { return time.Since(o.at) > 20*time.Minute })
	if n := len(s.data); n > keepImports {
		s.data = slices.Delete(s.data, 0, n-keepImports)
	}
	s.mu.Unlock()
	return map[string]any{"id": d.id, "name": name, "columns": data.Columns, "rows": len(data.Rows)}, nil
}

func (s *project) importIn(r *http.Request) (importRequest, *db.Data, error) {
	in, err := read[importRequest](r)
	if err != nil {
		return in, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.data {
		if d.id == in.ID {
			in.Source, d.at = d.name, time.Now()
			return in, d.data, nil
		}
	}
	return in, nil, bad("choose the file again: dbman only keeps it for a while")
}
