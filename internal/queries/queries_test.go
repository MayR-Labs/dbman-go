package queries

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveListDelete(t *testing.T) {
	root := t.TempDir()
	if l, err := List(root); err != nil || len(l) != 0 {
		t.Fatalf("got %v, %v", l, err)
	}
	q, err := Save(root, "", "  Top  customers ", "SELECT 1\n")
	if err != nil || q.File != "top-customers.sql" || q.Name != "Top customers" {
		t.Fatalf("got %+v, %v", q, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, Dir, q.File)); string(b) != "-- Top customers\nSELECT 1\n" {
		t.Errorf("wrote %q", b)
	}
	if _, err := Save(root, "", "Top customers", "SELECT 2"); !errors.Is(err, ErrExists) {
		t.Errorf("got %v", err)
	}
	if _, err := Save(root, q.File, "Top customers", "SELECT 2"); err != nil {
		t.Error(err)
	}
	// written by hand
	_ = os.WriteFile(filepath.Join(root, Dir, "unpaid_orders.sql"), []byte("-- the finance team uses this\r\nSELECT 3"), 0o644)
	l, err := List(root)
	if err != nil || len(l) != 2 || l[0].SQL != "SELECT 2" || l[1].Name != "Unpaid orders" || l[1].SQL != "-- the finance team uses this\nSELECT 3" {
		t.Fatalf("got %+v, %v", l, err)
	}
	if r, err := Save(root, q.File, "Best customers", "SELECT 2"); err != nil || r.File != "best-customers.sql" {
		t.Errorf("got %+v, %v", r, err)
	}
	if l, _ := List(root); len(l) != 2 {
		t.Errorf("renaming left %d files", len(l))
	}
	if err := Delete(root, "best-customers.sql"); err != nil {
		t.Error(err)
	}
}

func TestNoWayOut(t *testing.T) {
	root := t.TempDir()
	secret := filepath.Join(root, "secret.sql")
	_ = os.WriteFile(secret, []byte("x"), 0o644)
	for _, f := range []string{"../../secret.sql", "..\\..\\secret.sql", "/etc/passwd", secret, ".hidden.sql", "", "x.txt"} {
		if err := Delete(root, f); err == nil {
			t.Errorf("deleted %q", f)
		}
		if f != "" {
			if _, err := Save(root, f, "n", "SELECT 1"); err == nil {
				t.Errorf("replaced %q", f)
			}
		}
	}
	if q, err := Save(root, "", "../../evil", "SELECT 1"); err != nil || q.File != "evil.sql" {
		t.Errorf("got %+v, %v", q, err)
	}
	if _, err := Save(root, "", "../..", "SELECT 1"); err == nil {
		t.Error("saved without a name")
	}
	if _, err := os.Stat(secret); err != nil {
		t.Error("the file outside is gone")
	}
}

// Files that someone named by hand keep their name, unless the query's changes
func TestFilesNamedByHand(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, Dir)
	_ = os.MkdirAll(dir, 0o755)
	for _, f := range []string{"01_daily_report.sql", "Totals.sql"} {
		_ = os.WriteFile(filepath.Join(dir, f), []byte("SELECT 1\n"), 0o644)
		l, err := List(root)
		if err != nil || len(l) != 1 {
			t.Fatalf("got %+v, %v", l, err)
		}
		q, err := Save(root, f, l[0].Name, "SELECT 2")
		if err != nil || q.File != f {
			t.Fatalf("%s: got %+v, %v", f, q, err)
		}
		files, _ := os.ReadDir(dir)
		if len(files) != 1 || files[0].Name() != f {
			t.Errorf("%s: now %v", f, files)
		}
		after, err := List(root)
		if err != nil || len(after) != 1 || after[0].Name != l[0].Name || after[0].SQL != "SELECT 2" {
			t.Errorf("%s: got %+v, %v", f, after, err)
		}
		if q, err = Save(root, f, "New name", "SELECT 3"); err != nil || q.File != "new-name.sql" {
			t.Errorf("%s: got %+v, %v", f, q, err)
		}
		if err := Delete(root, "new-name.sql"); err != nil {
			t.Error(err)
		}
	}
	// only the capitals of the file's name change
	_ = os.WriteFile(filepath.Join(dir, "TOTALS.sql"), []byte("SELECT 1\n"), 0o644)
	if q, err := Save(root, "TOTALS.sql", "Totals", "SELECT 2"); err != nil || q.File != "totals.sql" {
		t.Errorf("got %+v, %v", q, err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 || files[0].Name() != "totals.sql" {
		t.Errorf("now %v", files)
	}
}
