package db

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strings"
)

// Formats that rows can be exported in
var Formats = []string{"csv", "json", "sql"}

// Export writes the rows q matches as csv, json or sql. The sql is for the same
// kind of database.
func (d *DB) Export(ctx context.Context, w io.Writer, q RowsQuery, format string) (int64, error) {
	out := bufio.NewWriterSize(w, 64<<10)
	var n int64
	var each func([]Value) error
	end := func() error { return nil }
	head := func(t *Table) error {
		switch format {
		case "csv":
			each, end = csvWriter(out, t.names())
		case "json":
			each, end = jsonWriter(out, t.names())
		case "sql":
			each = d.insertWriter(out, t)
			end = func() error {
				for i := range t.Columns {
					if q := d.e.recount(t, &t.Columns[i]); t.Columns[i].Auto && q != "" && n > 0 {
						if _, err := out.WriteString("\n" + q + ";\n"); err != nil {
							return err
						}
					}
				}
				return nil
			}
		default:
			return fmt.Errorf("unknown format %q (use csv, json or sql)", format)
		}
		return nil
	}
	err := d.Scan(ctx, q, head, func(v []Value) error { n++; return each(v) })
	if err == nil {
		err = end()
	}
	if err != nil {
		return n, err
	}
	return n, out.Flush()
}

func csvWriter(out io.Writer, names []string) (func([]Value) error, func() error) {
	cw := csv.NewWriter(out)
	rec := make([]string, len(names))
	write := func() error {
		if len(rec) == 1 && rec[0] == "" { // an empty line would read as no row
			cw.Flush()
			_, err := io.WriteString(out, "\"\"\n")
			return err
		}
		return cw.Write(rec)
	}
	copy(rec, names)
	_ = write()
	return func(v []Value) error {
			for i := range v {
				rec[i] = v[i].Plain()
			}
			return write()
		}, func() error {
			cw.Flush()
			return cw.Error()
		}
}

func jsonWriter(out io.Writer, names []string) (func([]Value) error, func() error) {
	keys := make([]string, len(names))
	for i, n := range names {
		b, _ := marshalPlain(n)
		keys[i] = string(b)
	}
	first := true
	return func(v []Value) error {
			var b strings.Builder
			if first {
				b.WriteByte('[')
			} else {
				b.WriteByte(',')
			}
			first = false
			b.WriteString("\n  {")
			for i := range v {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(keys[i] + ": ")
				b.Write(v[i].JSON())
			}
			b.WriteByte('}')
			_, err := io.WriteString(out, b.String())
			return err
		}, func() error {
			s := "\n]\n"
			if first {
				s = "[]\n"
			}
			_, err := io.WriteString(out, s)
			return err
		}
}

func (d *DB) insertWriter(out io.Writer, t *Table) func([]Value) error {
	if t.SQL != "" {
		fmt.Fprintf(out, "%s;\n\n", strings.TrimSuffix(strings.TrimSpace(t.SQL), ";"))
	}
	return func(v []Value) error {
		var names, lits []string
		var set []setColumn
		for i := range t.Columns {
			c := &t.Columns[i]
			if c.Generated {
				continue
			}
			lit, err := d.e.literal(v[i], c)
			if err != nil {
				return err
			}
			names, lits, set = append(names, d.e.quote(c.Name)), append(lits, lit), append(set, setColumn{c, v[i]})
		}
		_, err := io.WriteString(out, d.insertSQL(t, set, names, lits, false)+"\n")
		return err
	}
}

// WriteResult writes a query's rows as csv or json
func (d *DB) WriteResult(ctx context.Context, w io.Writer, sql, format string) (int64, error) {
	sts, err := d.statements(sql)
	if err != nil {
		return 0, err
	}
	for _, st := range sts {
		if !st.reads() {
			return 0, ErrNeedsWrite
		}
	}
	if len(sts) != 1 {
		return 0, fmt.Errorf("export one statement at a time")
	}
	if format != "csv" && format != "json" {
		return 0, fmt.Errorf("unknown format %q (use csv or json)", format)
	}
	s, err := d.e.console(ctx)
	if err != nil {
		return 0, d.fail(ctx, err)
	}
	defer s.rollback()
	out := bufio.NewWriterSize(w, 64<<10)
	var n int64
	var each func([]Value) error
	end := func() error { return nil }
	err = s.query(ctx, sts[0].SQL, func(c []ResultColumn) {
		names := make([]string, len(c))
		for i := range c {
			names[i] = c[i].Name
		}
		if format == "csv" {
			each, end = csvWriter(out, names)
		} else {
			each, end = jsonWriter(out, names)
		}
	}, func(v []Value) error { n++; return each(v) })
	if err == nil {
		err = end()
	}
	if err != nil {
		return n, d.fail(ctx, err)
	}
	return n, out.Flush()
}
