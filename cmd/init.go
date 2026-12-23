package cmd

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/scan"
	"github.com/MayR-Labs/dbman-go/internal/utils"
)

var (
	initJSON   bool
	initNoScan bool
	initPort   int
)

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Write dbman.yaml, with the databases this project already uses",
	Long: `Write a commented dbman.yaml (or dbman.json). dbman first looks for SQLite files
and for database settings in the project's .env files (DATABASE_URL, Laravel's
DB_*), and offers to add what it finds. Passwords aren't copied: the file refers
to the variables instead, so it is safe to commit.

Without a terminal, or with --yes, everything found is added.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if p, err := config.Find("."); err == nil {
			return fmt.Errorf("%s already exists (dbman add adds a database to it)", p)
		}
		if initPort < 1 || initPort > 65535 {
			return fmt.Errorf("the port is from 1 to 65535, not %d", initPort)
		}
		var conns []config.Connection
		var envFiles []string
		if !initNoScan {
			found := scan.Project(".", db.IsOpen)
			if len(found) > 0 {
				info("Found in this project:")
				for i, f := range found {
					from := f.From
					if f.Connection.Type == config.SQLite && f.Size > 0 {
						from = size(f.Size)
					}
					plain("  %d) %-16s %-7s %s  %s", i+1, f.Connection.Name, f.Connection.Type, f.Connection.Display(), utils.Colorize(utils.ColorGray, from))
				}
			} else {
				info("No SQLite files or database settings found here.")
			}
			picked := found
			if len(found) > 0 && !assumeYes && canPrompt() {
				answer, err := askValid("Add which? (all, none, or numbers such as 1,3)", "all", func(s string) error {
					_, err := choice(s, len(found))
					return err
				})
				if err != nil {
					return err
				}
				at, _ := choice(answer, len(found))
				picked = nil
				for _, i := range at {
					picked = append(picked, found[i])
				}
			}
			envFiles = scan.NeedsEnvFiles(".", picked)
			for _, f := range picked {
				conns = append(conns, f.Connection)
			}
		}
		name := config.DefaultNames[0]
		if initJSON {
			name = "dbman.json"
		}
		data, err := config.Starter(initPort, initJSON, envFiles, conns)
		if err != nil {
			return err
		}
		if _, err := config.Decode(data); err != nil {
			return fmt.Errorf("the starter config is invalid (please report this): %w", err)
		}
		if err := utils.WriteFileAtomic(name, data, 0o644); err != nil {
			return err
		}
		success("Wrote %s with %s", name, count(int64(len(conns)), "database"))
		if len(conns) == 0 {
			plain("Next: %s", utils.Colorize(utils.ColorCyan, "dbman add"))
		} else {
			plain("Next: %s", utils.Colorize(utils.ColorCyan, "dbman"))
		}
		return nil
	},
}

// choice reads "all", "none" or numbers from 1, and returns indexes
func choice(s string, n int) ([]int, error) {
	var out []int
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "all", "a", "y", "yes":
		for i := range n {
			out = append(out, i)
		}
		return out, nil
	case "none", "n", "no", "0":
		return nil, nil
	}
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		i, err := strconv.Atoi(p)
		if err != nil || i < 1 || i > n {
			return nil, fmt.Errorf("answer all, none, or numbers from 1 to %d", n)
		}
		if !slices.Contains(out, i-1) {
			out = append(out, i-1)
		}
	}
	return out, nil
}

func init() {
	initCmd.Flags().BoolVar(&initJSON, "json", false, "write dbman.json instead of dbman.yaml")
	initCmd.Flags().BoolVar(&initNoScan, "no-scan", false, "don't look for databases")
	initCmd.Flags().IntVar(&initPort, "port", config.DefaultPort, "port for the web UI")
	initCmd.Flags().BoolVarP(&assumeYes, "yes", "y", false, "add everything that is found, without asking")
	rootCmd.AddCommand(initCmd)
}
