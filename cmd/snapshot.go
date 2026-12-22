package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/db"
)

var (
	snapshotNote  string
	snapshotJSON  bool
	undoForce     bool
	historyNumber int
)

var snapshotCmd = &cobra.Command{
	Use:   "snapshot",
	Short: "Copy a SQLite database now, to go back to later",
	Long: `Copy a SQLite database, so that you can go back to it with dbman undo <number>.
Copies hold real data: they are kept in your own dbman folder, readable by you
alone, and never in the project. They stay until you delete them.

PostgreSQL and MySQL databases can't be copied this way. Changes made to them
with dbman can still be undone; see dbman history.`,
	Example: `  dbman snapshot --note "before the import"
  dbman history
  dbman undo 12`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return withDB(cmd.Context(), func(name string, d *db.DB) error {
			e, err := d.Snapshot(cmd.Context(), snapshotNote)
			if err != nil {
				return err
			}
			success("Snapshot %d of %s: %s", e.ID, name, size(e.Size))
			info("`dbman undo %d` goes back to it.", e.ID)
			return nil
		})
	},
}

var historyCmd = &cobra.Command{
	Use:   "history",
	Short: "List the changes and snapshots dbman kept, newest first",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return withDB(cmd.Context(), func(name string, d *db.DB) error {
			items, err := d.History()
			if err != nil {
				return err
			}
			if len(items) > historyNumber && historyNumber > 0 {
				items = items[:historyNumber]
			}
			if snapshotJSON {
				if items == nil {
					items = []db.Item{}
				}
				return printJSON(items)
			}
			if len(items) == 0 {
				info("Nothing yet: changes made with dbman to %s are listed here.", name)
				return nil
			}
			rows := make([][]string, len(items))
			for i, it := range items {
				state, kept := "", ""
				switch {
				case it.Latest:
					state = "the last change"
				case !it.Can:
					state = "can't go back"
				case it.Active:
					state = "in place"
				}
				if it.Copy {
					kept = size(it.Size)
				}
				rows[i] = []string{strconv.FormatInt(it.ID, 10), ago(it.At), printable(it.What), kept, state}
			}
			printTable(os.Stdout, []string{"No.", "When", "What", "Copy", ""}, rows, []bool{true, false, false, true})
			return nil
		})
	},
}

var historyDeleteCmd = &cobra.Command{
	Use:   "delete <number...>",
	Short: "Delete entries and the copies they hold",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return withDB(cmd.Context(), func(name string, d *db.DB) error {
			for _, a := range args {
				id, err := number(a)
				if err != nil {
					return err
				}
				if err := d.DeleteEntry(id); err != nil {
					return err
				}
				success("Deleted %d", id)
			}
			return nil
		})
	},
}

var undoCmd = &cobra.Command{
	Use:   "undo [number]",
	Short: "Undo the last change made with dbman, or go back to an earlier moment",
	Long: `Undo the last change made with dbman, on the command line or in the browser. Run
it again to undo the one before that. With a number from dbman history, go back
to how the database was before that change, or when that snapshot was taken.
Going back can itself be reversed: dbman prints the number that does it.

A SQLite database goes back as a whole, so anything other programs wrote since
then goes too. dbman says so first, and refuses without --force.`,
	Example: `  dbman undo
  dbman undo 12 --db shop`,
	Args: cobra.MaximumNArgs(1),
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
		id := d.LastChange()
		if len(args) == 1 {
			if id, err = number(args[0]); err != nil {
				return err
			}
		} else if id == 0 {
			return fmt.Errorf("there is nothing to undo in %s (dbman history lists what was done)", name)
		}
		if err := allowWrite(ws, name); err != nil {
			return err
		}
		plan, err := d.PlanBack(cmd.Context(), id)
		if err != nil {
			return err
		}
		plain("%s", printable(plan.Entry.What)+", "+ago(plan.Entry.At))
		if len(plan.Undoes) > 1 {
			plain("Going back undoes %d changes:", len(plan.Undoes))
			for _, u := range plan.Undoes {
				plain("  - %s", printable(u))
			}
		}
		force := undoForce
		if plan.Others != "no" && !force {
			if plan.OthersAt != nil {
				warn("Another program changed this database %s, after that moment. Going back removes that too.", ago(*plan.OthersAt))
			} else {
				warn("Another program may have changed this database since then: dbman wasn't running the whole time. Going back would remove that too.")
			}
			if !canPrompt() {
				return errors.New("nothing was changed (--force goes back anyway)")
			}
			if err := confirm("Go back anyway? The database as it is now is kept.", false); err != nil {
				return err
			}
			force = true
		} else if err := confirm("Undo it?", true); err != nil {
			return err
		}
		s, err := d.Back(cmd.Context(), id, force)
		if err != nil {
			return err
		}
		success("%s", s.What)
		if s.ID > 0 && s.Undo != db.UndoNone {
			info("`dbman undo %d` reverses this. `dbman undo` goes one change further back.", s.ID)
		}
		return nil
	},
}

func number(s string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimPrefix(s, "#"), 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%q is not a number from dbman history", s)
	}
	return id, nil
}

// withDB runs f with the database a command is about
func withDB(ctx context.Context, f func(name string, d *db.DB) error) error {
	ws, done, err := project()
	if err != nil {
		return err
	}
	defer done()
	name, d, err := target(ctx, ws, dbName)
	if err != nil {
		return err
	}
	return f(name, d)
}

// ago says when something was, roughly
func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case t.Local().YearDay() == time.Now().YearDay() && d < 24*time.Hour:
		return "today at " + t.Local().Format("15:04")
	case d < 7*24*time.Hour:
		return t.Local().Format("Mon 15:04")
	}
	return t.Local().Format("2 Jan 2006")
}

func init() {
	for _, c := range []*cobra.Command{snapshotCmd, historyCmd, historyDeleteCmd, undoCmd} {
		dbFlag(c)
	}
	writeFlags(undoCmd)
	snapshotCmd.Flags().StringVarP(&snapshotNote, "note", "m", "", "what to call it")
	historyCmd.Flags().BoolVar(&snapshotJSON, "json", false, "print JSON")
	historyCmd.Flags().IntVarP(&historyNumber, "number", "n", 20, "how many to list (0 for all)")
	undoCmd.Flags().BoolVar(&undoForce, "force", false, "go back even if that removes what other programs wrote")
	historyCmd.AddCommand(historyDeleteCmd)
	rootCmd.AddCommand(snapshotCmd, historyCmd, undoCmd)
}
