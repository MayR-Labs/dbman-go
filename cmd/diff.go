package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/diff"
	"github.com/MayR-Labs/dbman-go/internal/utils"
	"github.com/MayR-Labs/dbman-go/internal/workspace"
)

var (
	diffTables   []string
	diffSchema   bool
	diffJSON     bool
	diffExit     bool
	diffExamples int
)

// errDiffers makes --exit-code end with 1 without an error message
var errDiffers = errors.New("they differ")

var diffCmd = &cobra.Command{
	Use:   "diff <a> <b>",
	Short: "Compare two databases or snapshots: their structure and rows",
	Long: `Say what is different in b, as seen from a: tables, columns, indexes, links and
rows. Each side is a name from dbman.yaml, a SQLite file, a database URL, or a
SQLite database as it was before an entry of dbman history, written name@number.
Nothing is changed.`,
	Example: `  dbman diff shop staging
  dbman diff shop@12 shop
  dbman diff old.sqlite new.sqlite --schema`,
	Args: cobra.ExactArgs(2),
	ValidArgsFunction: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return connectionNames(), cobra.ShellCompDirectiveDefault
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		ws, done, err := project()
		if err != nil {
			return err
		}
		defer done()
		var sides [2]*db.DB
		for i, a := range args {
			d, closing, err := side(cmd.Context(), ws, a)
			if err != nil {
				return err
			}
			defer closing()
			sides[i] = d
		}
		r, err := diff.Compare(cmd.Context(), sides[0], sides[1], diff.Options{Tables: diffTables, SchemaOnly: diffSchema, Examples: diffExamples})
		if err != nil {
			return err
		}
		if diffJSON {
			if err := printJSON(r); err != nil {
				return err
			}
		} else {
			printDiff(r, shown(args[0]), shown(args[1]))
		}
		if diffExit && !r.Same {
			return errDiffers
		}
		return nil
	},
}

// side opens one of the two, which may be a copy dbman kept
func side(ctx context.Context, ws *workspace.Workspace, name string) (*db.DB, func(), error) {
	i := strings.LastIndexByte(name, '@')
	if i <= 0 || config.TypeOfURL(name) != "" || utils.FileExists(name) {
		_, d, err := target(ctx, ws, name)
		return d, func() {}, err
	}
	id, err := number(name[i+1:])
	if err != nil {
		return nil, nil, err
	}
	base, d, err := target(ctx, ws, name[:i])
	if err != nil {
		return nil, nil, err
	}
	e, err := ws.Store.Entry(d.ID(), id)
	if err != nil {
		return nil, nil, err
	}
	if e.File == "" {
		return nil, nil, fmt.Errorf("%d of %s doesn't hold a copy of the database", id, base)
	}
	c, err := db.Open(ctx, config.Connection{Name: name, Type: config.SQLite, Path: e.File}, db.Options{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	return c, c.Close, nil
}

func printDiff(r *diff.Result, a, b string) {
	for _, n := range r.Notes {
		info("Note: %s.", n)
	}
	added, removed, changed := utils.Colorize, utils.Colorize, utils.Colorize
	if !stdoutColor() {
		none := func(_, s string) string { return s }
		added, removed, changed = none, none, none
	}
	plus := func(s string) string { return added(utils.ColorGreen, "+ "+s) }
	minus := func(s string) string { return removed(utils.ColorRed, "- "+s) }
	tilde := func(s string) string { return changed(utils.ColorYellow, "~ "+s) }
	for _, t := range r.Tables {
		rows := ""
		if t.Rows != nil {
			rows = ", with " + count(*t.Rows, "row")
		}
		switch t.Only {
		case "a":
			fmt.Println(minus(printable(t.Name) + "  only in " + a + rows))
			continue
		case "b":
			fmt.Println(plus(printable(t.Name) + "  only in " + b + rows))
			continue
		}
		fmt.Println(tilde(printable(t.Name)))
		for _, c := range t.Schema {
			label := c.What + " " + printable(c.Name)
			switch {
			case c.What == "definition":
				fmt.Println("    " + tilde("its SQL is different"))
			case c.A == "":
				fmt.Println("    " + plus(label+"  "+printable(c.B)))
			case c.B == "":
				fmt.Println("    " + minus(label+"  "+printable(c.A)))
			default:
				fmt.Println("    " + tilde(label+"  "+printable(c.A)+" → "+printable(c.B)))
			}
		}
		var parts []string
		for _, p := range []struct {
			n    int64
			what string
		}{{t.Added, "added"}, {t.Removed, "removed"}, {t.Changed, "changed"}} {
			if p.n > 0 {
				parts = append(parts, count(p.n, "row")+" "+p.what)
			}
		}
		if len(parts) > 0 {
			fmt.Println("    " + strings.Join(parts, ", "))
		}
		for _, e := range t.Examples {
			key := printable(e.Key)
			switch e.Kind {
			case "added":
				fmt.Println("      " + plus(key))
			case "removed":
				fmt.Println("      " + minus(key))
			default:
				var vals []string
				for _, v := range e.Values {
					vals = append(vals, printable(v.Column)+": "+printable(v.A)+" → "+printable(v.B))
				}
				fmt.Println("      " + tilde(key+"  "+strings.Join(vals, ", ")))
			}
		}
		if n := t.Added + t.Removed + t.Changed - int64(len(t.Examples)); n > 0 && len(t.Examples) > 0 {
			fmt.Printf("      and %s more\n", grouped(n))
		}
		if t.Note != "" {
			info("    %s", t.Note)
		}
	}
	for _, t := range r.Tables {
		if t.Skipped {
			warn("Not everything was compared, so they may differ in more than this.")
			break
		}
	}
	if r.Same {
		success("%s and %s are the same", a, b)
	}
}

// stdoutColor reports whether results may have colors: utils only knows stderr
func stdoutColor() bool {
	st, err := os.Stdout.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0 && !utils.NoColor
}

func init() {
	diffCmd.Flags().StringSliceVarP(&diffTables, "table", "t", nil, "only these tables")
	diffCmd.Flags().BoolVar(&diffSchema, "schema", false, "compare the structure only")
	diffCmd.Flags().BoolVar(&diffJSON, "json", false, "print JSON")
	diffCmd.Flags().BoolVar(&diffExit, "exit-code", false, "end with exit code 1 when they differ")
	diffCmd.Flags().IntVarP(&diffExamples, "number", "n", 5, "how many different rows to show of each kind, for each table")
	rootCmd.AddCommand(diffCmd)
}
