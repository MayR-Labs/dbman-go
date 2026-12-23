package db

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Data read from a CSV or JSON file. A nil cell is one the file doesn't have.
type Data struct {
	Columns []string
	Rows    [][]json.RawMessage
	CSV     bool
}

// ReadData reads rows from a CSV file with a header, a JSON list of objects,
// or one JSON object per line. An empty format is worked out from the content.
func ReadData(r io.Reader, format string) (*Data, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	if b, err := br.Peek(3); err == nil && bytes.Equal(b, []byte("\xef\xbb\xbf")) { // Excel's byte order mark
		br.Discard(3)
	}
	if format == "" {
		format = "csv"
		b, _ := br.Peek(512)
		if t := bytes.TrimSpace(b); len(t) > 0 && (t[0] == '[' || t[0] == '{') {
			format = "json"
		}
	}
	switch format {
	case "csv", "tsv":
		return readCSV(br, format)
	case "json", "ndjson", "jsonl":
		return readJSON(br)
	}
	return nil, fmt.Errorf("unknown format %q (use csv or json)", format)
}

// keepCR hides the carriage returns inside quotes from the CSV reader, which
// would drop them. They pass as a byte that no UTF-8 text has.
type keepCR struct {
	r      io.Reader
	quoted bool
}

func (k *keepCR) Read(p []byte) (int, error) {
	n, err := k.r.Read(p)
	for i := range p[:n] {
		switch p[i] {
		case '"':
			k.quoted = !k.quoted // twice for a quote inside a value
		case '\r':
			if k.quoted {
				p[i] = 0xff
			}
		case 0xff:
			p[i] = 0xfe // not UTF-8 either, so it is still refused
		}
	}
	return n, err
}

func readCSV(r *bufio.Reader, format string) (*Data, error) {
	cr := csv.NewReader(&keepCR{r: r})
	cr.FieldsPerRecord = -1
	if format == "tsv" {
		cr.Comma = '\t'
	} else if b, _ := r.Peek(4096); len(b) > 0 { // spreadsheets in many countries use ;
		line, _, _ := bytes.Cut(b, []byte("\n"))
		for _, c := range []byte{';', '\t'} {
			if bytes.Count(line, []byte{c}) > bytes.Count(line, []byte{','}) {
				cr.Comma = rune(c)
			}
		}
	}
	d := &Data{CSV: true}
	for n := 1; ; n++ {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if d.Columns == nil {
			for i, c := range rec {
				c = strings.TrimSpace(strings.ReplaceAll(c, "\xff", "\r"))
				if !utf8.ValidString(c) {
					return nil, errors.New("the file isn't UTF-8 text: save it as UTF-8 first")
				}
				if c == "" {
					c = "column_" + strconv.Itoa(i+1)
				}
				if slices.Contains(d.Columns, c) {
					return nil, fmt.Errorf("two columns of the file are named %q", c)
				}
				d.Columns = append(d.Columns, c)
			}
			continue
		}
		if len(rec) > len(d.Columns) {
			line, _ := cr.FieldPos(0)
			return nil, fmt.Errorf("line %d has %d values, but there are %d columns", line, len(rec), len(d.Columns))
		}
		row := make([]json.RawMessage, len(d.Columns))
		for i, v := range rec {
			v = strings.ReplaceAll(v, "\xff", "\r")
			if !utf8.ValidString(v) {
				line, _ := cr.FieldPos(i)
				return nil, fmt.Errorf("line %d isn't UTF-8 text: save the file as UTF-8 first", line)
			}
			row[i] = raw(v)
		}
		d.Rows = append(d.Rows, row)
	}
	if d.Columns == nil {
		return nil, errors.New("the file is empty")
	}
	return d, nil
}

func readJSON(r io.Reader) (*Data, error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	d := &Data{}
	at := map[string]int{}
	object := func() error {
		row := make([]json.RawMessage, len(d.Columns))
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return err
			}
			name := k.(string)
			var v json.RawMessage
			if err := dec.Decode(&v); err != nil {
				return err
			}
			i, ok := at[name]
			if !ok {
				i = len(d.Columns)
				at[name] = i
				d.Columns = append(d.Columns, name)
			}
			for len(row) <= i {
				row = append(row, nil)
			}
			if len(v) > 0 && (v[0] == '{' || v[0] == '[') { // keep nested data as JSON text
				var b bytes.Buffer
				if err := json.Compact(&b, v); err != nil {
					return err
				}
				v = raw(b.String())
			}
			row[i] = v
		}
		_, err := dec.Token() // the closing brace
		d.Rows = append(d.Rows, row)
		return err
	}
	shape := errors.New("the JSON needs to be a list of objects, or one object per line")
	list := false
	for {
		t, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the JSON can't be read after row %d: %w", len(d.Rows), err)
		}
		switch t {
		case json.Delim('['):
			if list || len(d.Rows) > 0 {
				return nil, shape
			}
			list = true
		case json.Delim(']'):
		case json.Delim('{'):
			if err := object(); err != nil {
				return nil, fmt.Errorf("the JSON can't be read at row %d: %w", len(d.Rows)+1, err)
			}
		default:
			return nil, shape
		}
	}
	for i := range d.Rows {
		for len(d.Rows[i]) < len(d.Columns) {
			d.Rows[i] = append(d.Rows[i], nil)
		}
	}
	if len(d.Columns) == 0 {
		return nil, errors.New("the file has no rows")
	}
	return d, nil
}

// Import is where a file's rows go
type Import struct {
	Table  string            `json:"table"`
	Create bool              `json:"create"`            // make the table from the file
	Map    map[string]string `json:"map,omitempty"`     // file column to table column; "" leaves it out
	Source string            `json:"source,omitempty"`  // the file's name, for the history
	What   string            `json:"what,omitempty"`    // replaces the description
	Limit  int               `json:"preview,omitempty"` // rows to show in a preview
}

// ImportPlan is a preview of an import
type ImportPlan struct {
	Plan
	Columns  []string          `json:"columns"` // the file's
	Map      map[string]string `json:"map"`
	Target   []Column          `json:"target"`
	Rows     int               `json:"rows"`
	Preview  [][]any           `json:"preview"` // the first rows as they will be stored
	Problems []string          `json:"problems"`
}

var nameJunk = regexp.MustCompile(`[^a-z0-9]+`)

func looseName(s string) string { return nameJunk.ReplaceAllString(strings.ToLower(s), "") }

func (in *Import) match(d *Data, cols []Column) map[string]string {
	m := map[string]string{}
	used := map[string]bool{}
	for _, f := range d.Columns {
		if to, ok := in.Map[f]; ok {
			m[f] = to
			used[to] = true
		}
	}
	for _, exact := range []bool{true, false} {
		for _, f := range d.Columns {
			if _, done := m[f]; done {
				continue
			}
			for _, c := range cols {
				if used[c.Name] || c.Generated {
					continue
				}
				if c.Name == f || !exact && looseName(c.Name) == looseName(f) {
					m[f], used[c.Name] = c.Name, true
					break
				}
			}
		}
	}
	for _, f := range d.Columns {
		if _, ok := m[f]; !ok {
			m[f] = ""
		}
	}
	return m
}

// columnName makes a file's heading into a tidy column name
func columnName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else if n := b.Len(); n > 0 && !strings.HasSuffix(b.String(), "_") {
			b.WriteByte('_')
		}
	}
	return strings.TrimRight(b.String(), "_")
}

var plainInt = regexp.MustCompile(`^-?(0|[1-9]\d{0,17})$`)
var plainNum = regexp.MustCompile(`^-?(0|[1-9]\d*)(\.\d+)?$`)
var dateLike = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)
var datetimeLike = regexp.MustCompile(`^\d{4}-\d\d-\d\d[ T]\d\d:\d\d(:\d\d(\.\d+)?)?(Z|[+-]\d\d:?\d\d)?$`)

// infer plans a table for a file. Codes such as phone numbers, which start
// with a zero, stay text.
func (d *DB) infer(table string, data *Data) (Op, map[string]string) {
	kinds := map[string][5]string{ // whole numbers, decimals, booleans, dates, dates with times
		"sqlite": {"INTEGER", "REAL", "BOOLEAN", "DATE", "DATETIME"},
		"pgsql":  {"BIGINT", "NUMERIC", "BOOLEAN", "DATE", "TIMESTAMPTZ"},
		"mysql":  {"BIGINT", "DOUBLE", "BOOLEAN", "DATE", "DATETIME"},
	}[d.Type()]
	op := Op{Op: CreateTable, Table: table}
	m := map[string]string{}
	taken := map[string]bool{}
	hasKey := false
	for i, f := range data.Columns {
		c := NewColumn{Name: columnName(f), NotNull: true}
		if c.Name == "" {
			c.Name = "column_" + strconv.Itoa(i+1)
		}
		for base, n := c.Name, 2; taken[c.Name]; n++ {
			c.Name = base + "_" + strconv.Itoa(n)
		}
		taken[c.Name] = true
		m[f] = c.Name
		fits := [5]bool{true, true, true, true, true}
		filled, fraction, longest := false, false, 0
		seen := map[string]bool{}
		for _, row := range data.Rows {
			var x any
			dec := json.NewDecoder(bytes.NewReader(row[i]))
			dec.UseNumber()
			if row[i] == nil || dec.Decode(&x) != nil || x == nil || x == "" {
				c.NotNull = false
				continue
			}
			s, isBool := fmt.Sprint(x), false
			if _, ok := x.(bool); ok {
				isBool = true
			}
			filled = true
			fraction = fraction || strings.Contains(s, ".")
			longest = max(longest, len(s))
			seen[s] = true
			for k, ok := range [5]bool{plainInt.MatchString(s), plainNum.MatchString(s) && len(s) <= 16, isBool || s == "true" || s == "false", dateLike.MatchString(s), dateLike.MatchString(s) || datetimeLike.MatchString(s)} {
				fits[k] = fits[k] && ok
			}
		}
		c.Type = "TEXT"
		if d.Type() == "mysql" && longest <= 255 {
			c.Type = "VARCHAR(255)"
		}
		if filled {
			for k, ok := range fits {
				if ok {
					c.Type = kinds[k]
					if c.Type == "DATETIME" && fraction && d.Type() == "mysql" {
						c.Type = "DATETIME(6)" // without it, MySQL rounds to whole seconds
					}
					break
				}
			}
		}
		if c.Name == "id" && c.NotNull && len(seen) == len(data.Rows) && (fits[0] || longest <= 255) {
			c.PK, hasKey = true, true
		}
		op.Columns = append(op.Columns, c)
	}
	if !hasKey && !taken["id"] {
		op.Columns = append([]NewColumn{{Name: "id", Type: kinds[0], PK: true, NotNull: true}}, op.Columns...)
	}
	return op, m
}

type importRow []setColumn

// load turns the file's rows into values for the table
func (in *Import) load(data *Data, cols []Column, m map[string]string) (rows []importRow, problems []string) {
	at := make([]*Column, len(data.Columns))
	for i, f := range data.Columns {
		for j := range cols {
			if cols[j].Name == m[f] && m[f] != "" {
				at[i] = &cols[j]
			}
		}
	}
	for n, row := range data.Rows {
		var out importRow
		for i, cell := range row {
			c := at[i]
			if c == nil || cell == nil {
				continue
			}
			var v Value
			var err error
			if data.CSV && string(cell) == `""` {
				// CSV can't tell nothing from empty text
				switch {
				case !c.NotNull:
					v = null()
				case c.Default != nil || c.Auto:
					continue
				default:
					v, err = c.FromText("", nil)
				}
			} else {
				v, err = c.input(cell, nil)
			}
			if err != nil {
				problems = append(problems, fmt.Sprintf("Row %d: %v", n+1, err))
				continue
			}
			if v.T == Null && c.Auto {
				continue
			}
			out = append(out, setColumn{c, v})
		}
		rows = append(rows, out)
	}
	return rows, problems
}

const importBatch = 200 // rows per INSERT

func (d *DB) importer(in Import, data *Data, out *ImportPlan) builder {
	return func(ctx context.Context, s session, w *work) error {
		sc, err := d.schema(ctx, s)
		if err != nil {
			return err
		}
		var t *Table
		var m map[string]string
		if in.Create {
			op, auto := d.infer(in.Table, data)
			if err := op.check(sc); err != nil {
				return err
			}
			m = auto
			if err := d.e.structure(w, sc, op); err != nil {
				return err
			}
			w.structure = true
			t = d.e.place(sc, in.Table)
			t.Kind = "table"
			for i, c := range op.Columns {
				col := Column{Name: c.Name, Type: c.Type, Class: classOf(c.Type), NotNull: c.NotNull, Auto: c.PK && i == 0 && classOf(c.Type) == ClassInt}
				if c.PK {
					col.PK = 1
				}
				t.Columns = append(t.Columns, col)
			}
			t.key = t.PrimaryKey()
		} else {
			if t = sc.Table(in.Table); t == nil {
				return fmt.Errorf("there is no table named %q", in.Table)
			}
			if !t.Editable {
				return fmt.Errorf("can't import into %s: %s", t.Name, t.Why)
			}
			m = in.match(data, t.Columns)
			for f, to := range m {
				if to != "" && t.Column(to) == nil {
					return fmt.Errorf("%s has no column %q (for %q)", t.Name, to, f)
				}
			}
		}
		rows, problems := in.load(data, t.Columns, m)
		filled := false
		for _, to := range m {
			filled = filled || to != ""
		}
		if !filled {
			problems = append(problems, "None of the file's columns match a column of "+t.Name)
		}
		for i := range t.Columns {
			c := &t.Columns[i]
			if c.NotNull && c.Default == nil && !c.Auto && !c.Generated && !slices.Contains(mapValues(m), c.Name) {
				problems = append(problems, c.Name+" is required, but nothing in the file goes there")
			}
		}
		from := ""
		if in.Source != "" {
			from = " from " + in.Source
		}
		w.What = fmt.Sprintf("Imported %s into %s%s", rowsText(int64(len(rows))), in.Table, from)
		if in.What != "" {
			w.What = in.What
		}
		if out != nil {
			out.Columns, out.Map, out.Target, out.Rows, out.Problems = data.Columns, m, t.Columns, len(rows), problems
			if len(problems) > 20 {
				out.Problems = append(problems[:20:20], fmt.Sprintf("and %d more", len(problems)-20))
			}
			if out.Problems == nil {
				out.Problems = []string{}
			}
			out.Preview = [][]any{}
			for i := range min(len(rows), max(in.Limit, 1)) {
				line := make([]any, len(t.Columns))
				for _, set := range rows[i] {
					for j := range t.Columns {
						if t.Columns[j].Name == set.col.Name {
							line[j] = set.v.Present(false)
						}
					}
				}
				out.Preview = append(out.Preview, line)
			}
		} else if len(problems) > 0 {
			more := ""
			if len(problems) > 1 {
				more = fmt.Sprintf(" (and %d more problems)", len(problems)-1)
			}
			return errors.New(problems[0] + more)
		}
		creates := len(w.Statements)
		switch {
		case w.Undo == UndoRows && in.Create && d.lite == nil:
			w.noUndo("structure changes on " + productName(d.Type()) + " can't be undone from here")
		case w.Undo == UndoRows && in.Create:
			w.noUndo("this database is too large to copy first")
		case len(rows) > maxLogRows:
			w.noUndo(fmt.Sprintf("it adds more than %d rows", maxLogRows))
		case replaces(t):
			w.noUndo("new rows of " + t.Name + " may take the place of others (ON CONFLICT REPLACE)")
		}
		if len(problems) > 0 {
			return nil
		}
		if w.Undo == UndoRows { // one by one, to know each row's key
			for _, r := range rows {
				p := prepared{Edit: Edit{Table: t.Name, Kind: "insert"}, table: t, set: r}
				st, err := d.editSQL(&p, nil)
				if err != nil {
					return err
				}
				w.t = append(w.t, p)
				w.Statements = append(w.Statements, st)
			}
			w.run = d.runEdits
		} else if err := d.batches(t, rows, w); err != nil {
			return err
		}
		d.recount(w, t, rows)
		if in.Create && d.Type() == "mysql" {
			w.run = d.runThenDrop(t, creates)
		}
		w.record = w.sql()
		if n := creates + 3; len(w.record) > n {
			w.record = append(w.record[:n:n], fmt.Sprintf("-- and %d more statements", len(w.Statements)-n))
		}
		for i, s := range w.record {
			if r := []rune(s); len(r) > 2000 {
				w.record[i] = string(r[:2000]) + " …"
			}
		}
		return nil
	}
}

func mapValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// batches writes INSERTs of many rows. Rows that fill the same columns share
// one.
func (d *DB) batches(t *Table, rows []importRow, w *work) error {
	var names, tuples []string
	var set []setColumn
	last := ""
	flush := func() {
		if len(tuples) == 0 {
			return
		}
		s := d.insertSQL(t, set, names, []string{"\x00"}, false)
		w.Statements = append(w.Statements, Statement{SQL: strings.Replace(s, "(\x00)", "\n  "+strings.Join(tuples, ",\n  "), 1), rows: int64(len(tuples))})
		tuples = nil
	}
	size := 0
	for n, r := range rows {
		var cols, lits []string
		for _, c := range r {
			lit, err := d.e.literal(c.v, c.col)
			if err != nil {
				return fmt.Errorf("row %d: %s: %w", n+1, c.col.Name, err)
			}
			cols, lits = append(cols, d.e.quote(c.col.Name)), append(lits, lit)
			size += len(lit)
		}
		key := strings.Join(cols, ",")
		if key != last || len(tuples) >= importBatch || size > 1<<20 {
			flush()
			names, set, last, size = cols, r, key, 0
		}
		if len(cols) == 0 {
			w.Statements = append(w.Statements, Statement{SQL: d.insertSQL(t, nil, nil, nil, false), rows: 1})
			last = "\x00"
			continue
		}
		tuples = append(tuples, "("+strings.Join(lits, ", ")+")")
	}
	flush()
	return nil
}

// recount follows rows that filled a column the database numbers itself
func (d *DB) recount(w *work, t *Table, rows []importRow) {
	for i := range t.Columns {
		c := &t.Columns[i]
		if !c.Auto || !slices.ContainsFunc(rows, func(r importRow) bool {
			return slices.ContainsFunc(r, func(s setColumn) bool { return s.col.Name == c.Name })
		}) {
			continue
		}
		if q := d.e.recount(t, c); q != "" {
			w.add(q)
		}
	}
}

// runThenDrop runs the statements of an import into a new table, which the
// first few make. MySQL keeps the table even if the rows then fail, so it is
// dropped again.
func (d *DB) runThenDrop(t *Table, creates int) func(context.Context, session, *work) error {
	return func(ctx context.Context, s session, w *work) error {
		made := false
		for i, st := range w.Statements {
			err := runStatement(ctx, s, st)
			if err == nil && i == creates-1 {
				made = true
				// that ended the transaction: start one for the rows
				_, err = s.exec(ctx, "START TRANSACTION")
			}
			if err == nil {
				continue
			}
			if made {
				s.rollback()
				if derr := d.dropNew(t); derr != nil {
					return fmt.Errorf("%w. The new table %s is still there, with no rows: %w", err, t.Name, derr)
				}
			}
			return err
		}
		return nil
	}
}

// dropNew uses a connection of its own: when the caller has left, the one that
// made the table is closed
func (d *DB) dropNew(t *Table) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := d.e.write(ctx)
	if err != nil {
		return err
	}
	defer s.rollback()
	if _, err := s.exec(ctx, "DROP TABLE "+d.e.rel(t)); err != nil {
		return err
	}
	return s.commit(ctx)
}

// PlanImport previews an import
func (d *DB) PlanImport(ctx context.Context, in Import, data *Data) (*ImportPlan, error) {
	out := &ImportPlan{}
	if in.Limit == 0 {
		in.Limit = 20
	}
	p, err := d.plan(ctx, d.importer(in, data, out))
	if err != nil {
		return nil, err
	}
	p.Statements = p.Statements[:min(len(p.Statements), 3)]
	out.Plan = *p
	return out, nil
}

// Import adds a file's rows, all or none of them
func (d *DB) Import(ctx context.Context, in Import, data *Data, o ChangeOptions) (*Saved, error) {
	return d.change(ctx, o, false, d.importer(in, data, nil))
}

// Insert adds rows of values to one or more tables, for seeding. Tables are
// filled in the order given.
type Insert struct {
	Table string
	Cols  []string
	Rows  [][]Value
}

// InsertAll adds every row or none
func (d *DB) InsertAll(ctx context.Context, what string, ins []Insert) (*Saved, error) {
	return d.change(ctx, ChangeOptions{}, false, func(ctx context.Context, s session, w *work) error {
		sc, err := d.schema(ctx, s)
		if err != nil {
			return err
		}
		total := 0
		for _, in := range ins {
			total += len(in.Rows)
		}
		if total > maxLogRows {
			w.noUndo(fmt.Sprintf("it adds more than %d rows", maxLogRows))
		}
		for _, in := range ins {
			t := sc.Table(in.Table)
			if t == nil {
				return fmt.Errorf("there is no table named %q", in.Table)
			}
			if replaces(t) {
				w.noUndo("new rows of " + t.Name + " may take the place of others (ON CONFLICT REPLACE)")
			}
			var rows []importRow
			defer func() { d.recount(w, t, rows) }() // once every row is in
			for _, r := range in.Rows {
				var line importRow
				for i, v := range r {
					c := t.Column(in.Cols[i])
					if c == nil {
						return fmt.Errorf("%s has no column %q", t.Name, in.Cols[i])
					}
					line = append(line, setColumn{c, v})
				}
				rows = append(rows, line)
			}
			if w.Undo != UndoRows {
				if err := d.batches(t, rows, w); err != nil {
					return err
				}
				continue
			}
			for _, r := range rows {
				p := prepared{Edit: Edit{Table: t.Name, Kind: "insert"}, table: t, set: r}
				st, err := d.editSQL(&p, nil)
				if err != nil {
					return err
				}
				w.t, w.Statements = append(w.t, p), append(w.Statements, st)
			}
			w.run = d.runEdits
		}
		w.What = what
		w.record = []string{fmt.Sprintf("-- %s in %d statements", rowsText(int64(total)), len(w.Statements))}
		return nil
	})
}
