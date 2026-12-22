package cmd

import (
	"errors"
	"os"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/utils"
)

var (
	listJSON  bool
	listCheck bool
)

var listCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List the project's databases and whether each one connects",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ws, done, err := project()
		if err != nil {
			return err
		}
		defer done()
		all := ws.Status(cmd.Context(), true)
		bad := false
		for _, s := range all {
			bad = bad || !s.Connected
		}
		if listJSON {
			if err := printJSON(all); err != nil {
				return err
			}
		} else if len(all) == 0 {
			info("No databases yet. `dbman init` looks for the project's, and `dbman add` adds one.")
		} else {
			var rows [][]string
			for _, s := range all {
				state := "connects"
				switch {
				case s.Missing:
					state = "no file yet"
				case !s.Connected:
					state = printable(s.Error)
				}
				if s.ReadOnly {
					state += ", read-only"
				}
				if s.Production {
					state += ", production"
				}
				tables, bytes := "", ""
				if s.Connected {
					tables = grouped(int64(s.Tables))
				}
				if s.Size > 0 {
					bytes = size(s.Size)
				}
				rows = append(rows, []string{s.Name, s.Type, s.Display, tables, bytes, state})
			}
			printTable(os.Stdout, []string{"Name", "Type", "Where", "Tables", "Size", "State"}, rows, []bool{false, false, false, true, true})
			if ws.Path() != "" {
				plain("%s", utils.Colorize(utils.ColorGray, ws.Path()))
			}
		}
		if listCheck && bad {
			return errors.New("not every database connects")
		}
		return nil
	},
}

func init() {
	listCmd.Flags().BoolVar(&listJSON, "json", false, "print JSON")
	listCmd.Flags().BoolVar(&listCheck, "check", false, "end with exit code 1 when one doesn't connect")
	rootCmd.AddCommand(listCmd)
}
