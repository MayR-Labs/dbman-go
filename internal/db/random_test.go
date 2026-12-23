package db

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

// TestRandomUndo makes tables that link to each other in random ways, changes
// them, and goes back and forth. An undo that is offered has to work, and has
// to bring back exactly what was there. DBMAN_RANDOM sets how many it tries.
func TestRandomUndo(t *testing.T) {
	t.Parallel()
	seeds := int64(150)
	if s := os.Getenv("DBMAN_RANDOM"); s != "" {
		seeds, _ = strconv.ParseInt(s, 10, 64)
	}
	count := map[string]int{}
	for seed := range seeds {
		what, log := randomUndo(t, rand.New(rand.NewSource(seed)))
		count[what]++
		if strings.HasPrefix(what, "!") && count[what] < 3 {
			t.Errorf("seed %d: %s\n%s", seed, what, log)
		}
	}
	t.Log(count)
	if count["went back and forth"] < int(seeds)/4 {
		t.Error("too few of them could be undone to say much")
	}
}

func randomUndo(t *testing.T, r *rand.Rand) (what, log string) {
	const rows = 3
	n := 2 + r.Intn(2)
	pick := func(of ...string) string { return of[r.Intn(len(of))] }
	name := func(i int) string { return fmt.Sprintf("t%d", i) }
	var said strings.Builder
	links := make([]int, n)
	var schema []string
	for i := range n {
		cols, more := "id INTEGER PRIMARY KEY, g INTEGER, v TEXT", ", UNIQUE (g, id)"
		links[i] = 1 + r.Intn(3)
		for j := range links[i] {
			do := pick("ON DELETE CASCADE", "ON DELETE SET NULL", "ON DELETE SET NULL", "") + pick(" ON UPDATE CASCADE", "")
			cols += fmt.Sprintf(", f%d INTEGER", j)
			if to := name(r.Intn(n)); r.Intn(3) == 0 { // shares g with others
				more += fmt.Sprintf(", FOREIGN KEY (g, f%d) REFERENCES %s (g, id) %s", j, to, do)
			} else {
				more += fmt.Sprintf(", FOREIGN KEY (f%d) REFERENCES %s (id) %s", j, to, do)
			}
		}
		schema = append(schema, fmt.Sprintf("CREATE TABLE %s (%s%s)", name(i), cols, more))
	}
	fmt.Fprintln(&said, strings.Join(schema, ";\n"))
	link := func() any {
		if r.Intn(3) == 0 {
			return nil
		}
		return 1 + r.Intn(rows)
	}
	path := filepath.Join(t.TempDir(), "r.sqlite")
	o := another(t, path)
	exec(t, o, "PRAGMA foreign_keys = 0")
	for i, q := range schema {
		exec(t, o, q)
		for id := 1; id <= rows; id++ {
			vals := ""
			for range links[i] {
				if v := link(); v == nil {
					vals += ", NULL"
				} else {
					vals += fmt.Sprint(", ", v)
				}
			}
			exec(t, o, fmt.Sprintf("INSERT INTO %s VALUES (%d, 1, 'r%d'%s)", name(i), id, id, vals))
		}
	}
	o.Close()
	s, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	opt := Options{Store: s}
	byRows(&opt)
	d, err := Open(ctx, config.Connection{Type: config.SQLite, Path: path}, opt)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	dump := func() (s string) {
		for i := range n {
			s += "  " + name(i) + " " + get(t, d, "SELECT * FROM "+name(i)+" ORDER BY id") + "\n"
		}
		return s
	}
	var states []string
	var ids []int64
	for step := range 1 + r.Intn(4) {
		var edits []Edit
		seen := map[string]bool{}
		for range 1 + r.Intn(4) {
			i, id := r.Intn(n), 1+r.Intn(rows)
			if k := fmt.Sprint(i, id); seen[k] {
				continue
			} else {
				seen[k] = true
			}
			switch r.Intn(9) {
			case 0:
				edits = append(edits, addition(name(i), "g", 1, "v", "new", "f0", link()))
			case 1:
				edits = append(edits, addition(name(i), "id", 20+step, "g", 1, "f0", 20+step)) // may point to itself
			case 2:
				edits = append(edits, change(name(i), id, "f0", link(), "v", fmt.Sprint("s", step)))
			case 3:
				edits = append(edits, change(name(i), id, "id", 10+r.Intn(5)))
			default:
				edits = append(edits, removal(name(i), id))
			}
		}
		before := dump()
		saved, err := d.SaveEdits(ctx, edits, ChangeOptions{})
		text, _ := json.Marshal(edits)
		switch {
		case err != nil:
			if dump() != before {
				return "! refused, but changed", said.String() + before + string(text) + err.Error()
			}
		case saved.Undo == UndoNone:
			states, ids = nil, nil
			fmt.Fprintf(&said, "no undo: %s\n", saved.Reason)
		default:
			states, ids = append(states, before), append(ids, saved.ID)
			fmt.Fprintf(&said, "%s%s\n", before, text)
		}
	}
	if len(ids) == 0 {
		return "nothing to undo", ""
	}
	end, at := dump(), r.Intn(len(ids))
	said.WriteString(end)
	back, err := d.Back(ctx, ids[at], false)
	if err != nil {
		return "! undo failed", fmt.Sprintf("%sback to state %d: %v", said.String(), at, err)
	}
	if got := dump(); got != states[at] {
		return "! undo was wrong", fmt.Sprintf("%sback to state %d gave\n%s", said.String(), at, got)
	}
	if _, err := d.Back(ctx, back.ID, false); err != nil {
		return "! reversing it failed", fmt.Sprintf("%sback to state %d and forth: %v", said.String(), at, err)
	}
	if got := dump(); got != end {
		return "! reversing it was wrong", fmt.Sprintf("%sback to state %d and forth gave\n%s", said.String(), at, got)
	}
	return "went back and forth", ""
}
