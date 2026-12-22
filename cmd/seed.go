package cmd

import (
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/seed"
)

var (
	seedRows   int
	seedLocale string
	seedNumber uint64
	seedDry    bool
)

var seedCmd = &cobra.Command{
	Use:   "seed [table...]",
	Short: "Fill tables with made-up data that looks real",
	Long: `Add made-up rows to the named tables, or to every table. Columns get values that
suit their names and types, links point to rows that exist, and unique columns
stay unique. Names, cities and banks are a mix of Nigerian ones and others.
Phone numbers, email addresses and account numbers are made so that they can't
belong to anyone.

All of it is added in one transaction, and dbman undo takes it back. The same
--seed gives the same data.`,
	Example: `  dbman seed
  dbman seed customers orders --rows 200 --locale ng
  dbman seed --db ./dev.sqlite --seed 7`,
	RunE: func(cmd *cobra.Command, args []string) error {
		ws, done, err := project()
		if err != nil {
			return err
		}
		defer done()
		name, d, err := target(cmd.Context(), ws, dbName)
		if err != nil {
			return err
		}
		if !cmd.Flags().Changed("seed") {
			seedNumber = rand.Uint64N(1_000_000)
		}
		r, err := seed.Plan(cmd.Context(), d, seed.Options{Tables: args, Rows: seedRows, Locale: seedLocale, Seed: seedNumber})
		if err != nil {
			return err
		}
		var total int64
		for _, in := range r.Inserts {
			n := int64(len(in.Rows))
			total += n
			plain("  %-24s %s", printable(in.Table), count(n, "row"))
		}
		for _, n := range r.Notes {
			warn("%s", n)
		}
		if seedDry {
			in := r.Inserts[len(r.Inserts)-1]
			var rows [][]string
			for _, row := range in.Rows[:min(5, len(in.Rows))] {
				var line []string
				for _, v := range row {
					line = append(line, cell(v))
				}
				rows = append(rows, line)
			}
			plain("\nThe first rows of %s:", printable(in.Table))
			printTable(cmd.ErrOrStderr(), slices.Clone(in.Cols), rows, nil)
			info("Nothing was written. --seed %d gives this data again.", seedNumber)
			return nil
		}
		if err := allowWrite(ws, name); err != nil {
			return err
		}
		if err := confirm("Add "+count(total, "made-up row")+" to "+name+"?", true); err != nil {
			return err
		}
		what := "Seeded " + count(int64(len(r.Inserts)), "table") + " with " + count(total, "row")
		if len(r.Inserts) == 1 {
			what = "Seeded " + r.Inserts[0].Table + " with " + count(total, "row")
		}
		s, err := d.InsertAll(cmd.Context(), what, r.Inserts)
		if err != nil {
			return err
		}
		tellSaved(s)
		info("--seed %d gives this data again.", seedNumber)
		return nil
	},
}

func init() {
	dbFlag(seedCmd)
	writeFlags(seedCmd)
	seedCmd.Flags().IntVarP(&seedRows, "rows", "n", 20, "rows for each table")
	seedCmd.Flags().StringVar(&seedLocale, "locale", "mixed", "where people and places are from: "+strings.Join(seed.Locales, ", "))
	seedCmd.Flags().Uint64Var(&seedNumber, "seed", 0, "a number that gives the same data each time (default: a new one)")
	seedCmd.Flags().BoolVar(&seedDry, "dry-run", false, "show what would be added and stop")
	rootCmd.AddCommand(seedCmd)
}
