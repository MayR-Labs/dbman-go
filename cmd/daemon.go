package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/daemon"
	"github.com/MayR-Labs/dbman-go/internal/server"
	"github.com/MayR-Labs/dbman-go/internal/shell"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

var (
	daemonPort int
	statusJSON bool
)

var daemonCmd = &cobra.Command{
	Use:    "daemon",
	Short:  "Run dbman in this terminal instead of the background",
	Hidden: true, // `dbman` starts it
	Args:   cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return daemon.Run(cmd.Context(), version(), daemonPort)
	},
}

var stopCmd = &cobra.Command{
	Use:     "stop",
	Aliases: []string{"kill", "close", "quit", "end"},
	Short:   "Stop the dbman in the background (also kill, close, quit, end)",
	Long: `Stop the dbman in the background and close its databases. Changes that you
haven't saved stay on their page: run dbman again and the page goes on.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := daemon.Find(cmd.Context())
		if err != nil {
			return err
		}
		if c == nil {
			info("dbman isn't running.")
			return nil
		}
		if _, err := c.Stop(cmd.Context(), false); err != nil {
			return err
		}
		success("dbman stopped.")
		return nil
	},
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show whether dbman is running, where, and for which projects",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		dir, err := state.Home()
		if err != nil {
			return err
		}
		c, err := daemon.Find(cmd.Context())
		if err != nil {
			return err
		}
		if c == nil {
			if statusJSON {
				fmt.Println(`{"running":false}`)
				return nil
			}
			info("dbman isn't running.")
			plain("   Your undo history and its log are in %s", dir)
			return nil
		}
		s, err := c.Status(cmd.Context())
		if err != nil {
			return err
		}
		if statusJSON {
			return json.NewEncoder(os.Stdout).Encode(struct {
				Running bool          `json:"running"`
				Address string        `json:"address"`
				Status  server.Status `json:"status"`
			}{true, server.Address(s.Port), s})
		}
		success("dbman %s is running", s.Version)
		plain("   Address    %s", server.Address(s.Port))
		plain("   Since      %s (process %d)", s.Started.Local().Format("Mon 2 Jan, 15:04"), s.PID)
		for i, p := range s.Projects {
			label := ""
			if i == 0 {
				label = "Projects"
			}
			plain("   %-10s %s", label, p)
		}
		plain("   Log        %s", filepath.Join(dir, daemon.LogFile))
		if v := version(); s.Version != v {
			warn("This command is %s. Run `dbman` to start using it.", v)
		}
		return nil
	},
}

// shellEnvCmd is how dbman learns what the person's shell sets, for projects
// that aren't opened from a terminal
var shellEnvCmd = &cobra.Command{
	Use:    "shell-env",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(*cobra.Command, []string) error {
		fmt.Print(os.Getenv(shell.Mark))
		return json.NewEncoder(os.Stdout).Encode(os.Environ())
	},
}

func init() {
	daemonCmd.Flags().IntVar(&daemonPort, "port", 0, "port to try first")
	statusCmd.Flags().BoolVar(&statusJSON, "json", false, "print it as JSON")
	rootCmd.AddCommand(daemonCmd, stopCmd, statusCmd, shellEnvCmd)
}
