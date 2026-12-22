package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/db"
)

var (
	importTable  string
	importCreate bool
	importMap    []string
	importFormat string
	importDry    bool
)

var importCmd = &cobra.Command{
	Use:   "import <file>",
	Short: "Add the rows of a CSV or JSON file to a table",
	Long: `Add the rows of a CSV file (with a header), a JSON list of objects, or a file with
one JSON object per line. The first rows are shown before anything is written,
and either every row is added or none. Use - to read standard input.`,
	Example: `  dbman import customers.csv
  dbman import people.json --table customers --map "full name=name" --map notes=
  dbman import cities.csv --table cities --create`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if importFormat != "" && importFormat != "csv" && importFormat != "json" {
			return fmt.Errorf("the format is csv or json, not %q", importFormat)
		}
		in := db.Import{Table: importTable, Create: importCreate, Source: filepath.Base(args[0]), Limit: 5}
		if in.Table == "" {
			if args[0] == "-" {
				return fmt.Errorf("say which table with --table")
			}
			in.Table = strings.TrimSuffix(in.Source, filepath.Ext(in.Source))
		}
		for _, m := range importMap {
			from, to, ok := strings.Cut(m, "=")
			if !ok {
				return fmt.Errorf(`--map is "file column=table column", not %q`, m)
			}
			if in.Map == nil {
				in.Map = map[string]string{}
			}
			in.Map[from] = to
		}
		data, err := readData(args[0], importFormat)
		if err != nil {
			return err
		}
		ws, done, err := project()
		if err != nil {
			return err
		}
		defer done()
		name, d, err := target(cmd.Context(), ws, dbName)
		if err != nil {
			return err
		}
		if in.Map != nil { // the columns that weren't named still go where they would
			whole := in
			whole.Map = nil
			p, err := d.PlanImport(cmd.Context(), whole, data)
			if err != nil {
				return err
			}
			for from := range in.Map {
				if _, ok := p.Map[from]; !ok {
					return fmt.Errorf("%s has no column %q (it has: %s)", in.Source, from, strings.Join(p.Columns, ", "))
				}
			}
			for from, to := range p.Map {
				if _, ok := in.Map[from]; !ok {
					in.Map[from] = to
				}
			}
		}
		plan, err := d.PlanImport(cmd.Context(), in, data)
		if err != nil {
			return err
		}
		if len(plan.Problems) > 0 {
			for _, p := range plan.Problems {
				plain("  - %s", printable(p))
			}
			return fmt.Errorf("these rows can't be added, so nothing was imported")
		}
		showImport(in, plan)
		if importDry {
			info("Nothing was written.")
			return nil
		}
		if err := allowWrite(ws, name); err != nil {
			return err
		}
		if err := confirm(fmt.Sprintf("Add %s to %s in %s?", count(int64(plan.Rows), "row"), in.Table, name), true); err != nil {
			return err
		}
		s, err := d.Import(cmd.Context(), in, data, db.ChangeOptions{})
		if err != nil {
			return fmt.Errorf("nothing was imported: %w", err)
		}
		tellSaved(s)
		return nil
	},
}

func readData(path, format string) (*db.Data, error) {
	var r io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	if format == "" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".csv":
			format = "csv"
		case ".json", ".jsonl", ".ndjson":
			format = "json"
		}
	}
	data, err := db.ReadData(r, format)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return data, nil
}

// showImport prints where the columns go and the first rows, to stderr
func showImport(in db.Import, plan *db.ImportPlan) {
	var head []string
	var left []string
	for _, from := range plan.Columns {
		if plan.Map[from] == "" {
			left = append(left, from)
		}
	}
	for _, c := range plan.Target {
		head = append(head, c.Name)
	}
	rows := make([][]string, len(plan.Preview))
	for i, r := range plan.Preview {
		for _, v := range r {
			rows[i] = append(rows[i], cell(v))
		}
	}
	used := []int{} // the columns that get something
	for i := range head {
		for _, r := range rows {
			if i < len(r) && r[i] != "NULL" {
				used = append(used, i)
				break
			}
		}
	}
	pick := func(from []string) []string {
		out := make([]string, 0, len(used))
		for _, i := range used {
			out = append(out, from[i])
		}
		return out
	}
	for i := range rows {
		rows[i] = pick(rows[i])
	}
	printTable(os.Stderr, pick(head), rows, nil)
	if n := plan.Rows - len(rows); n > 0 {
		plain("and %s", count(int64(n), "more row"))
	}
	if len(left) > 0 {
		warn("Left out, because %s has no such column: %s", in.Table, strings.Join(left, ", "))
	}
	for _, w := range plan.Warnings {
		warn("%s", w)
	}
}

func init() {
	dbFlag(importCmd)
	writeFlags(importCmd)
	importCmd.Flags().StringVarP(&importTable, "table", "t", "", "the table to add to (default: the file's name)")
	importCmd.Flags().BoolVar(&importCreate, "create", false, "make the table from the file's columns")
	importCmd.Flags().StringArrayVar(&importMap, "map", nil, `put a column somewhere else, as "from=to"; "from=" leaves it out`)
	importCmd.Flags().StringVarP(&importFormat, "format", "f", "", "csv or json (default: worked out from the file)")
	importCmd.Flags().BoolVar(&importDry, "dry-run", false, "show what would be added and stop")
	rootCmd.AddCommand(importCmd)
}
