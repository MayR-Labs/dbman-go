package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/git"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

// Switched tells of a Git branch change that affects a database
type Switched struct {
	DB    string    `json:"db"`
	From  string    `json:"from"`
	To    string    `json:"to"`
	Entry int64     `json:"entry,omitempty"` // a copy of the database as To left it
	At    time.Time `json:"at,omitzero"`     // when that copy was made
	Kept  bool      `json:"kept"`            // From's data was copied
	Note  string    `json:"note,omitempty"`  // why it wasn't
	Same  bool      `json:"-"`               // both branches have the same data, so there is nothing to say
}

// Branch is the project's Git branch, or ""
func (w *Workspace) Branch() string { return git.Branch(w.Dir) }

// FollowsBranch reports whether snapshots follow the Git branch, which a
// project turns on in its config
func (w *Workspace) FollowsBranch() bool {
	f := w.File()
	return f != nil && f.Snapshots.FollowBranch
}

// CheckBranch looks for a branch switch since a SQLite database was last used.
// It keeps the data as the old branch left it, and finds the data the new
// branch had. It never changes the database: going back to that data is
// offered, not done.
func (w *Workspace) CheckBranch(ctx context.Context) []Switched {
	if !w.FollowsBranch() {
		return nil
	}
	to := w.Branch()
	if to == "" {
		return nil
	}
	var out []Switched
	for _, name := range w.Names() {
		c, err := w.Connection(name)
		if err != nil || c.Type != config.SQLite || c.ReadOnly {
			continue
		}
		d, err := w.DB(ctx, name)
		if err != nil {
			continue
		}
		from := w.Store.LastBranch(d.ID())
		if from == to {
			continue
		}
		if err := w.Store.SetBranch(d.ID(), c.Display(), to); err != nil || from == "" {
			continue // the first time: nothing to compare with
		}
		s := Switched{DB: name, From: from, To: to}
		var left *state.Entry
		if d.TooLarge() {
			s.Note = fmt.Sprintf("%s is too large to copy by itself (snapshots.maxSizeMB), so its data on %s wasn't kept", name, from)
		} else if left, err = d.LeaveBranch(ctx, from); err != nil {
			s.Note = err.Error()
		} else {
			s.Kept = true
		}
		if e := branchCopy(d, to); e != nil {
			s.Entry, s.At = e.ID, e.At
			s.Same = left != nil && sameFile(left.File, e.File)
		}
		out = append(out, s)
	}
	return out
}

func branchCopy(d *db.DB, branch string) *db.Item {
	items, err := d.History()
	if err != nil {
		return nil
	}
	for i := range items {
		if items[i].Kind == state.Branch && items[i].Branch == branch && items[i].Can {
			return &items[i]
		}
	}
	return nil
}

// sameFile reports whether two copies hold exactly the same
func sameFile(a, b string) bool {
	x, err := os.Open(a)
	if err != nil {
		return false
	}
	defer x.Close()
	y, err := os.Open(b)
	if err != nil {
		return false
	}
	defer y.Close()
	p, q := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, err1 := io.ReadFull(x, p)
		m, err2 := io.ReadFull(y, q)
		if n != m || !bytes.Equal(p[:n], q[:m]) {
			return false
		}
		if err1 != nil || err2 != nil {
			return errors.Is(err1, io.EOF) || errors.Is(err1, io.ErrUnexpectedEOF)
		}
	}
}
