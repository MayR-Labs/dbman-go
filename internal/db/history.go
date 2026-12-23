package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/state"
)

// rowLog is what undoing by rows needs
type rowLog struct {
	Ops  []rowOp `json:"ops"`
	Head int64   `json:"head,omitempty"` // for going back: the head it left
}

// Item is a history entry with what can be done with it now
type Item struct {
	*state.Entry
	Active bool   `json:"active"` // a change that still applies
	Latest bool   `json:"latest"` // the change that Undo undoes
	Can    bool   `json:"can"`    // can go back to before it
	Why    string `json:"why,omitempty"`
	Copy   bool   `json:"copy"` // holds the whole database
}

// others is what is known about other programs' writes since a moment
type others string

const (
	othersNo      others = "no"
	othersUnknown others = "unknown" // dbman wasn't watching the whole time
	othersYes     others = "yes"
)

func (d *DB) othersSince(at time.Time) others {
	switch {
	case d.lite == nil, !at.Before(d.quiet):
		return othersNo
	case !d.external.IsZero() && at.Before(d.external):
		return othersYes
	}
	return othersUnknown
}

var errNoHistory = errors.New("history is off")

// chain lists the ids of the changes that still apply, newest first
func chain(entries []*state.Entry, head int64) []int64 {
	by := map[int64]*state.Entry{}
	for _, e := range entries {
		by[e.ID] = e
	}
	var out []int64
	for e := by[head]; e != nil && e.Kind == state.Change; e = by[e.Parent] {
		out = append(out, e.ID)
	}
	return out
}

// History lists what was done to this database, newest first
func (d *DB) History() ([]Item, error) {
	items, _, err := d.history()
	return items, err
}

// history also returns the newest change that still applies
func (d *DB) history() ([]Item, int64, error) {
	if d.o.Store == nil {
		return nil, 0, errNoHistory
	}
	head := d.o.Store.Head(d.id)
	entries, err := d.o.Store.Entries(d.id)
	if err != nil {
		return nil, 0, err
	}
	active := chain(entries, head)
	by := map[int64]*state.Entry{}
	for _, e := range entries {
		by[e.ID] = e
	}
	out := make([]Item, 0, len(entries))
	blocked := "" // why nothing further back can be undone by rows
	for _, e := range entries {
		it := Item{Entry: e, Copy: e.File != "", Active: slices.Contains(active, e.ID), Latest: e.ID == head && e.Kind == state.Change}
		hasLog := len(e.Log) > 0
		switch {
		case it.Copy:
			it.Can = true
			if _, err := os.Stat(e.File); err != nil {
				it.Can, it.Why = false, "its copy is gone"
			}
		case e.Kind == state.Change && !it.Active:
			it.Why = "already undone"
		case e.Kind == state.Change && blocked != "":
			it.Why = blocked
		case e.Kind == state.Change && !hasLog:
			it.Why = e.Reason
			if it.Why == "" {
				it.Why = "nothing was kept to undo it with"
			}
		case e.Kind == state.Back && hasLog:
			// only while nothing has changed since
			full, err := d.o.Store.Entry(d.id, e.ID)
			var l rowLog
			if err == nil && json.Unmarshal(full.Log, &l) == nil && l.Head == head {
				it.Can = true
			} else {
				it.Why = "other changes were made since"
			}
		case e.Kind == state.Change:
			it.Can = true
		}
		if it.Active && !it.Can && blocked == "" {
			blocked = "a later change can't be undone"
		}
		if it.Active && it.Copy && blocked == "" {
			// rows can't be undone through a later change that has a copy
			blocked = "undo the later changes first"
		}
		out = append(out, it)
	}
	return out, head, nil
}

// Snapshot copies the database now, until someone deletes the copy
func (d *DB) Snapshot(ctx context.Context, note string) (*state.Entry, error) {
	if note = strings.TrimSpace(note); note == "" {
		note = "Snapshot you took"
	}
	return d.snapshot(ctx, note, state.Manual, d.branch())
}

// LeaveBranch keeps the database as a Git branch left it. Only the newest copy
// of each branch is kept.
func (d *DB) LeaveBranch(ctx context.Context, branch string) (*state.Entry, error) {
	return d.snapshot(ctx, "As "+branch+" left it", state.Branch, branch)
}

// TooLarge reports whether the database is over the limit for copies dbman
// makes by itself
func (d *DB) TooLarge() bool { return d.lite == nil || d.lite.fileSize() > d.o.Limits.MaxBytes }

func (d *DB) snapshot(ctx context.Context, note, kind, branch string) (*state.Entry, error) {
	if d.o.Store == nil {
		return nil, errNoHistory
	}
	if d.lite == nil {
		return nil, errors.New("snapshots are copies of SQLite files. For PostgreSQL and MySQL, dbman undoes row changes one by one; use pg_dump or mysqldump for a full copy")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if n := d.lite.fileSize(); n > d.o.Limits.MaxTotal {
		return nil, fmt.Errorf("this database is %s, more than the %s all snapshots together may use (snapshots.maxTotalMB)", size(n), size(d.o.Limits.MaxTotal))
	}
	if kept := d.o.Store.Kept(); kind == state.Manual && kept > 0 && kept+d.lite.fileSize() > d.o.Limits.MaxTotal {
		return nil, fmt.Errorf("the snapshots you took already use %s of the %s allowed: delete one first, or raise snapshots.maxTotalMB", size(kept), size(d.o.Limits.MaxTotal))
	}
	d.notice(ctx)
	e := &state.Entry{DB: d.id, What: note, Kind: kind, Branch: branch}
	var err error
	if e.File, e.Size, err = d.copyNow(ctx); err != nil {
		return nil, d.fail(ctx, err)
	}
	if err := d.o.Store.Add(e, d.Conn.Display()); err != nil {
		os.Remove(e.File)
		return nil, err
	}
	return e, d.o.Store.Prune(d.id, d.o.Limits.Keep, d.o.Limits.MaxTotal)
}

// DeleteEntry removes a snapshot or a history entry
func (d *DB) DeleteEntry(id int64) error {
	if d.o.Store == nil {
		return errNoHistory
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.o.Store.Delete(d.id, id)
}

// BackPlan is what going back to before an entry would do
type BackPlan struct {
	Entry    *state.Entry `json:"entry"`
	Copy     bool         `json:"copy"` // replaces the whole database
	SQL      []string     `json:"sql"`
	Undoes   []string     `json:"undoes"` // the changes that are undone with it
	Others   string       `json:"others"`
	OthersAt *time.Time   `json:"othersAt,omitempty"`
}

// LastChange is the change Undo would undo, or 0
func (d *DB) LastChange() int64 {
	if d.o.Store == nil {
		return 0
	}
	return d.o.Store.Head(d.id)
}

// item finds an entry to go back to, and returns the whole history and its head
func (d *DB) item(id int64) (Item, []Item, int64, error) {
	items, head, err := d.history()
	if err != nil {
		return Item{}, nil, 0, err
	}
	for _, it := range items {
		if it.ID == id {
			if !it.Can {
				return it, nil, 0, fmt.Errorf("can't go back to before “%s”: %s", it.What, it.Why)
			}
			return it, items, head, nil
		}
	}
	return Item{}, nil, 0, state.ErrNoEntry
}

func undoes(it Item, items []Item) []string {
	out := []string{}
	for _, o := range items {
		if o.Active && o.ID >= it.ID {
			out = append(out, o.What)
		}
	}
	return out
}

// PlanBack says what going back to before an entry would do
func (d *DB) PlanBack(ctx context.Context, id int64) (*BackPlan, error) {
	if d.o.ReadOnly {
		return nil, ErrReadOnly
	}
	ctx, cancel := d.timeout(ctx)
	defer cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notice(ctx)
	it, items, _, err := d.item(id)
	if err != nil {
		return nil, err
	}
	p := &BackPlan{Entry: it.Entry, Copy: it.Copy, SQL: []string{}, Undoes: undoes(it, items), Others: string(othersNo)}
	if it.Copy {
		p.Others = string(d.othersSince(it.At))
		if p.Others == string(othersYes) {
			at := d.external
			p.OthersAt = &at
		}
		return p, nil
	}
	// do it and take it back: the only way to be sure it would work
	s, err := d.e.write(ctx)
	if err != nil {
		return nil, d.fail(ctx, err)
	}
	defer s.rollback()
	p.SQL, _, _, err = d.backByRows(ctx, s, it, items)
	return p, d.fail(ctx, err)
}

// Back returns the database to how it was before an entry. The state it leaves
// is kept, so this can be reversed. force allows removing what other programs
// wrote since.
func (d *DB) Back(ctx context.Context, id int64, force bool) (*Saved, error) {
	if d.o.ReadOnly {
		return nil, ErrReadOnly
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	it, _, _, err := d.item(id)
	if err != nil {
		return nil, err
	}
	var back *state.Entry
	if it.Copy {
		back, err = d.backByCopy(ctx, id, force)
	} else {
		back, err = d.backRows(ctx, id)
	}
	if err != nil {
		return nil, d.fail(ctx, err)
	}
	out := &Saved{ID: back.ID, What: back.What, SQL: back.SQL, Undo: UndoRows, Warnings: []string{}}
	if it.Copy {
		out.Undo = UndoCopy
	}
	if err := d.o.Store.Prune(d.id, d.o.Limits.Keep, d.o.Limits.MaxTotal); err != nil {
		out.Warnings = append(out.Warnings, "couldn't clean up old snapshots: "+err.Error())
	}
	return out, nil
}

// backEntry is what history says of going back to before it
func (d *DB) backEntry(it Item, items []Item) *state.Entry {
	back := &state.Entry{DB: d.id, Kind: state.Back, Branch: d.branch()}
	switch it.Kind {
	case state.Change:
		back.What = "Undid: " + it.What
		if n := len(undoes(it, items)); n > 1 {
			back.What = fmt.Sprintf("Undid %d changes, back to before: %s", n, it.What)
		}
	case state.Back:
		back.What = "Reversed: " + it.What
	default:
		back.What = "Went back to: " + it.What
	}
	return back
}

func (d *DB) backByCopy(ctx context.Context, id int64, force bool) (*state.Entry, error) {
	ctx = context.WithoutCancel(ctx) // half a restore helps nobody
	for try := 0; ; try++ {
		// Hold the write lock while copying the current state, so nothing
		// written before that moment is missed. The history is read under it
		// too, since another dbman may be adding to it.
		s, err := d.e.write(ctx)
		if err != nil {
			return nil, err
		}
		d.notice(ctx)
		it, items, head, err := d.item(id)
		if err == nil && !force && d.othersSince(it.At) == othersYes {
			err = ErrOthersWrote
		}
		if err != nil {
			s.rollback()
			return nil, err
		}
		back := d.backEntry(it, items)
		back.File, back.Size, err = d.copyNow(ctx)
		stamp := d.lite.settled()
		s.rollback()
		if err != nil {
			return nil, fmt.Errorf("couldn't copy the current state first, so nothing was changed: %w", err)
		}
		// SQLite can't restore inside a transaction, so the lock is let go for
		// a moment. If someone writes in it, start again with a new copy.
		err = d.lite.restoreFrom(ctx, it.File, stamp, func() error {
			return d.o.Store.AddBack(back, d.Conn.Display(), head, it.Parent)
		})
		if err == nil {
			return back, nil
		}
		if back.ID != 0 {
			d.o.Store.Cancel(back)
		}
		os.Remove(back.File) // if it wasn't recorded
		if try == 5 || !errors.Is(err, errMoved) && !errors.Is(err, state.ErrMoved) {
			return nil, err
		}
	}
}

func (d *DB) backRows(ctx context.Context, id int64) (*state.Entry, error) {
	s, err := d.e.write(ctx)
	if err != nil {
		return nil, err
	}
	defer s.rollback()
	d.notice(ctx)
	it, items, head, err := d.item(id)
	if err != nil {
		return nil, err
	}
	back := d.backEntry(it, items)
	sql, ops, to, err := d.backByRows(ctx, s, it, items)
	if err != nil {
		return nil, err
	}
	back.SQL = sql
	if back.Log, err = json.Marshal(rowLog{Ops: ops, Head: to}); err != nil {
		return nil, err
	}
	if err := d.o.Store.AddBack(back, d.Conn.Display(), head, to); err != nil {
		return nil, err
	}
	if err := s.commit(context.WithoutCancel(ctx)); err != nil {
		s.rollback()
		d.o.Store.Cancel(back)
		return nil, err
	}
	return back, nil
}

// backByRows writes earlier values back, newest change first. It returns the
// SQL it ran, what would reverse it, and the new head.
func (d *DB) backByRows(ctx context.Context, s session, it Item, items []Item) (sql []string, redo []rowOp, head int64, err error) {
	sc, err := d.schema(ctx, s)
	if err != nil {
		return nil, nil, 0, err
	}
	if u, ok := s.(interface{ undoing(context.Context) error }); ok {
		if err := u.undoing(ctx); err != nil {
			return nil, nil, 0, err
		}
	}
	sql = []string{}
	for _, o := range items {
		if o.ID != it.ID && (it.Kind != state.Change || !o.Active || o.ID < it.ID) {
			continue
		}
		full, err := d.o.Store.Entry(d.id, o.ID)
		if err != nil {
			return nil, nil, 0, err
		}
		var l rowLog
		if err := json.Unmarshal(full.Log, &l); err != nil {
			return nil, nil, 0, errors.New("the undo record can't be read")
		}
		for i := len(l.Ops) - 1; i >= 0; i-- {
			q, r, err := d.invert(ctx, s, sc, l.Ops[i])
			if err != nil {
				return nil, nil, 0, err
			}
			if q != "" {
				sql, redo = append(sql, q), append(redo, r)
			}
		}
	}
	return sql, redo, it.Parent, nil
}

// invert undoes one row's change, unless the row has moved on since
func (d *DB) invert(ctx context.Context, s session, sc *Schema, op rowOp) (string, rowOp, error) {
	conflict := func(format string, a ...any) (string, rowOp, error) {
		return "", rowOp{}, fmt.Errorf("%w: "+format, append([]any{ErrConflict}, a...)...)
	}
	t := sc.Table(op.Table)
	if t == nil {
		return conflict("the table %s is gone", op.Table)
	}
	if !slices.Equal(t.names(), op.Cols) {
		return conflict("the columns of %s are different now", t.Name)
	}
	where, err := d.keyWhere(t, op.Key)
	if err != nil {
		return "", rowOp{}, err
	}
	now, err := one(ctx, s, "SELECT "+d.columns(t, true)+" FROM "+d.e.rel(t)+" WHERE "+where+d.e.lock())
	if err != nil {
		return "", rowOp{}, err
	}
	if now != nil {
		now = now[t.skip():]
	}
	back := rowOp{Table: op.Table, Cols: op.Cols, Before: op.After, After: op.Before}
	var q string
	switch op.Kind {
	case "insert":
		if now == nil {
			return conflict("a row added to %s is gone", t.Name)
		}
		if !slices.Equal(now, op.After) {
			return conflict("a row added to %s was changed since", t.Name)
		}
		for _, in := range sc.incoming(t) {
			lw, _, ok, err := d.linkWhere(in.from, in.fk, t, append(make([]Value, t.skip()), now...))
			if err != nil {
				return "", rowOp{}, err
			}
			if !ok {
				continue
			}
			if in.from == t { // a row that points to itself goes with it
				lw += " AND NOT (" + where + ")"
			}
			if v, err := all(ctx, s, "SELECT 1 FROM "+d.e.rel(in.from)+" WHERE "+lw+" LIMIT 1"); err != nil {
				return "", rowOp{}, err
			} else if len(v) > 0 {
				return conflict("rows of %s now point to a row added to %s", in.from.Name, t.Name)
			}
		}
		back.Kind, back.Key = "delete", op.Key
		q = "DELETE FROM " + d.e.rel(t) + " WHERE " + where
	case "delete":
		if now != nil {
			return conflict("%s has a new row in the place of a deleted one", t.Name)
		}
		var names, lits []string
		var set []setColumn
		if t.rowid != "" && t.rowidAlias() == "" {
			names, lits = append(names, t.rowid), append(lits, op.Key.Rowid)
		}
		for i := range t.Columns {
			c := &t.Columns[i]
			if c.Generated {
				continue
			}
			lit, err := d.e.literal(op.Before[i], c)
			if err != nil {
				return "", rowOp{}, err
			}
			names, lits, set = append(names, d.e.quote(c.Name)), append(lits, lit), append(set, setColumn{c, op.Before[i]})
		}
		q = strings.TrimSuffix(d.insertSQL(t, set, names, lits, false), ";")
		back.Kind, back.Key = "insert", op.Key
	case "update":
		if now == nil {
			return conflict("a changed row of %s is gone", t.Name)
		}
		var sets []string
		after := slices.Clone(now) // others may have changed other columns
		for i := range t.Columns {
			c := &t.Columns[i]
			if op.Before[i] == op.After[i] || c.Generated {
				continue
			}
			if now[i] == op.Before[i] { // a link already put it back
				continue
			}
			if now[i] != op.After[i] {
				return conflict("%s in %s was changed again since", c.Name, t.Name)
			}
			lit, err := d.e.literal(op.Before[i], c)
			if err != nil {
				return "", rowOp{}, err
			}
			sets = append(sets, d.e.quote(c.Name)+" = "+lit)
			after[i] = op.Before[i]
		}
		if len(sets) == 0 {
			return "", rowOp{}, nil
		}
		back.Kind, back.Key = "update", t.keyIn(after, op.Key)
		back.Before, back.After = now, after
		q = "UPDATE " + d.e.rel(t) + " SET " + strings.Join(sets, ", ") + " WHERE " + where
	default:
		return "", rowOp{}, fmt.Errorf("unknown change %q", op.Kind)
	}
	r, err := s.exec(ctx, q)
	if err != nil {
		return "", rowOp{}, err
	}
	if r.affected != 1 {
		return conflict("a row of %s changed while undoing", t.Name)
	}
	return q + ";", back, nil
}

// keyIn is the key of a row with these values; old is used where the values
// don't say (a rowid that isn't a column)
func (t *Table) keyIn(vals []Value, old *Key) *Key {
	at := func(name string) Value {
		for i := range t.Columns {
			if t.Columns[i].Name == name {
				return vals[i]
			}
		}
		return Value{}
	}
	if t.rowid != "" {
		if a := t.rowidAlias(); a != "" {
			return &Key{Rowid: at(a).V}
		}
		return old
	}
	k := &Key{}
	for _, n := range t.key {
		k.Cols = append(k.Cols, at(n))
	}
	return k
}
