package state

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "dbman"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func add(t *testing.T, s *Store, db, kind, branch string, size int) *Entry {
	t.Helper()
	e := &Entry{DB: db, What: "x", Kind: kind, Branch: branch, Size: int64(size)}
	if size > 0 {
		f, err := s.NewCopy(db)
		if err != nil {
			t.Fatal(err)
		}
		e.File = f
	}
	if err := s.Add(e, "label"); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}
	s := open(t)
	f := add(t, s, "a", Manual, "", 5).File
	for p, want := range map[string]os.FileMode{s.Dir(): 0o700, filepath.Join(s.Dir(), "state.sqlite"): 0o600, filepath.Dir(f): 0o700, f: 0o600} {
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s is %v, want %v (%v)", p, st.Mode().Perm(), want, err)
		}
	}
}

func TestChain(t *testing.T) {
	s := open(t)
	a := add(t, s, "x", Change, "", 0)
	m := add(t, s, "x", Manual, "", 0)
	b := add(t, s, "x", Change, "", 0)
	if a.Parent != 0 || m.Parent != a.ID || b.Parent != a.ID || s.Head("x") != b.ID {
		t.Errorf("got %d %d %d head %d", a.Parent, m.Parent, b.Parent, s.Head("x"))
	}
	s.Cancel(b)
	if s.Head("x") != a.ID {
		t.Errorf("head is %d", s.Head("x"))
	}
	if _, err := s.Entry("x", b.ID); !errors.Is(err, ErrNoEntry) {
		t.Errorf("got %v", err)
	}
	if _, err := s.Entry("y", a.ID); !errors.Is(err, ErrNoEntry) {
		t.Error("another database's entry was returned")
	}
}

func TestPrune(t *testing.T) {
	s := open(t)
	mine := add(t, s, "x", Manual, "", 100)
	oldBranch := add(t, s, "x", Branch, "main", 100)
	newBranch := add(t, s, "x", Branch, "main", 100)
	var changes []*Entry
	for range 5 {
		changes = append(changes, add(t, s, "x", Change, "", 100))
	}
	other := add(t, s, "y", Change, "", 100)
	if err := s.Prune("x", 3, 1<<30); err != nil {
		t.Fatal(err)
	}
	exists := func(e *Entry) bool { _, err := os.Stat(e.File); return err == nil }
	for i, want := range []bool{false, false, true, true, true} {
		if exists(changes[i]) != want {
			t.Errorf("change %d kept: %v", i, !want)
		}
	}
	if !exists(mine) || exists(oldBranch) || !exists(newBranch) || !exists(other) {
		t.Error("pruned the wrong snapshot")
	}
	if err := s.Prune("x", 3, 250); err != nil {
		t.Fatal(err)
	}
	if !exists(mine) || !exists(changes[4]) || exists(other) || exists(changes[3]) || s.Total() != 200 {
		t.Errorf("total is %d", s.Total())
	}
}

func TestTwoProcesses(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for range 4 {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if err := s.Add(&Entry{DB: "x", Kind: Change, What: "w"}, "l"); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	s, _ := Open(dir)
	defer s.Close()
	es, err := s.Entries("x")
	if err != nil || len(es) != 80 {
		t.Fatalf("%d entries, %v", len(es), err)
	}
	for i, e := range es { // an unbroken chain
		want := int64(0)
		if i+1 < len(es) {
			want = es[i+1].ID
		}
		if e.Parent != want {
			t.Fatalf("entry %d has parent %d, want %d", e.ID, e.Parent, want)
		}
	}
}

func TestQueriesAndSettings(t *testing.T) {
	s := open(t)
	for _, q := range []string{"a", "b", "a", " "} {
		if err := s.AddQuery("x", q, true); err != nil {
			t.Fatal(err)
		}
	}
	if qs, _ := s.Queries("x", 10); len(qs) != 2 || qs[0].SQL != "a" {
		t.Errorf("got %+v", qs)
	}
	var v map[string]int
	if s.Setting("k", &v) {
		t.Error("found a missing setting")
	}
	_ = s.SetSetting("k", map[string]int{"n": 1})
	_ = s.SetSetting("k", map[string]int{"n": 2})
	if !s.Setting("k", &v) || v["n"] != 2 {
		t.Errorf("got %v", v)
	}
}
