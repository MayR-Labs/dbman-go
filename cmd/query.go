package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/utils"
)

var (
	queryFormat string
	queryLimit  int
	queryFile   string
	queryWrite  bool
)

var queryCmd = &cobra.Command{
	Use:   `query "SELECT ..."`,
	Short: "Run SQL and print the result",
	Long: `Run SQL and print the result as a table, CSV or JSON. Only SQL that reads runs,
unless --write is given; then everything runs in one transaction, and the change
can be undone like any other. Use - to read the SQL from standard input.`,
	Example: `  dbman query "SELECT city, COUNT(*) FROM customers GROUP BY city"
  dbman query --db shop --format csv --file report.sql > report.csv
  dbman query --write "UPDATE orders SET status = 'paid' WHERE id = 7"`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if queryFormat != "table" && queryFormat != "csv" && queryFormat != "json" {
			return fmt.Errorf("the format is table, csv or json, not %q", queryFormat)
		}
		if queryLimit < 1 {
			return errors.New("--limit is 1 or more")
		}
		sql, err := querySQL(args)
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
		if !queryWrite {
			var run *db.Run
			if queryFormat == "table" {
				run, err = d.Query(cmd.Context(), sql, queryLimit)
			} else {
				_, err = d.WriteResult(cmd.Context(), os.Stdout, sql, queryFormat)
			}
			if errors.Is(err, db.ErrNeedsWrite) {
				return errors.New("this SQL changes the database: add --write to run it")
			}
			if err != nil {
				return err
			}
			if run != nil {
				printRun(run)
			}
			return nil
		}
		if queryFormat != "table" {
			return errors.New("--format csv and json are for SQL that only reads")
		}
		if err := allowWrite(ws, name); err != nil {
			return err
		}
		plan, err := d.PlanScript(cmd.Context(), sql)
		if err != nil {
			return err
		}
		for _, w := range plan.Warnings {
			warn("%s", w)
		}
		if plan.Undo == db.UndoNone && len(plan.Statements) > 0 {
			warn("This can't be undone: %s.", strings.TrimSuffix(plan.Reason, "."))
			if err := confirm("Run it?", false); err != nil {
				return err
			}
		}
		run, err := d.Script(cmd.Context(), sql, queryLimit, db.ChangeOptions{})
		if err != nil {
			return err
		}
		printRun(run)
		if run.Saved != nil {
			success("%s", run.Saved.What)
			if plan.Undo != db.UndoNone { // otherwise it was said before
				tellUndo(run.Saved)
			}
		}
		return nil
	},
}

func querySQL(args []string) (string, error) {
	if (len(args) == 0) == (queryFile == "") {
		return "", errors.New(`give the SQL in quotes, or a file with --file: dbman query "SELECT ..."`)
	}
	var sql string
	switch {
	case queryFile != "":
		b, err := os.ReadFile(queryFile)
		if err != nil {
			return "", err
		}
		sql = string(b)
	case args[0] == "-":
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		sql = string(b)
	default:
		sql = args[0]
	}
	if strings.TrimSpace(sql) == "" {
		return "", errors.New("the SQL is empty")
	}
	return sql, nil
}

// printRun writes results to stdout and what happened to stderr
func printRun(run *db.Run) {
	for i, r := range run.Results {
		if len(r.Columns) == 0 {
			if r.Affected != nil {
				info("%s changed", count(*r.Affected, "row"))
			}
			continue
		}
		if i > 0 {
			fmt.Println()
		}
		head, right := make([]string, len(r.Columns)), make([]bool, len(r.Columns))
		for i, c := range r.Columns {
			head[i], right[i] = printable(c.Name), true
		}
		rows := make([][]string, len(r.Rows))
		for y, row := range r.Rows {
			rows[y] = make([]string, len(row))
			for x, v := range row {
				rows[y][x] = cell(v)
				if _, text := v.(string); text {
					right[x] = false
				}
			}
		}
		if len(rows) == 0 {
			clear(right)
		}
		printTable(os.Stdout, head, rows, right)
		note := count(int64(len(rows)), "row")
		if r.More {
			note = "the first " + note + "; --limit shows more"
		}
		if r.MS > 0 {
			note += ", " + (time.Duration(r.MS) * time.Millisecond).String()
		}
		plain("%s", utils.Colorize(utils.ColorCyan, note))
	}
}

func init() {
	dbFlag(queryCmd)
	writeFlags(queryCmd)
	queryCmd.Flags().StringVarP(&queryFormat, "format", "f", "table", "table, csv or json (csv and json give every row)")
	queryCmd.Flags().IntVar(&queryLimit, "limit", 200, "most rows to show in a table")
	queryCmd.Flags().StringVar(&queryFile, "file", "", "read the SQL from this file")
	queryCmd.Flags().BoolVar(&queryWrite, "write", false, "allow SQL that changes the database")
	rootCmd.AddCommand(queryCmd)
}
