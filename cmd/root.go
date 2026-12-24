// Package cmd defines dbman's CLI commands (Cobra). Commands stay thin:
// the logic lives in internal/.
package cmd

import (
	"errors"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/app"
)

var (
	// Version is set at build time with -ldflags "-X .../cmd.Version=vX.Y.Z";
	// see useModuleVersion for `go install` builds.
	Version = "dev"

	// Global flags
	nonInteractive bool
)

var rootCmd = &cobra.Command{
	Use:           "dbman",
	Short:         "dbman - a local database manager with a web UI",
	Version:       Version,
	SilenceUsage:  true,
	SilenceErrors: true, // Execute prints the error itself
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		if truthy(os.Getenv("CI")) {
			nonInteractive = true
		}
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) { offerAfter(cmd) },
}

// Execute runs the root command
func Execute() {
	useModuleVersion()
	rootCmd.Version = Version
	if app.Opened() {
		if err := app.Run(host()); err != nil {
			printError(err)
			os.Exit(1)
		}
		return
	}
	if err := rootCmd.Execute(); err != nil {
		if !errors.Is(err, errDiffers) { // the exit code is the answer
			printError(err)
		}
		os.Exit(1)
	}
}

func init() {
	rootCmd.PersistentFlags().BoolVar(&nonInteractive, "non-interactive", false, "never prompt (on automatically when CI=true)")
	rootCmd.PersistentFlags().StringVarP(&configPath, "config", "c", "", "config file (default: dbman.yaml or dbman.json in this folder)")
	rootCmd.SetVersionTemplate("dbman {{.Version}}\n")
}

func truthy(s string) bool {
	switch strings.ToLower(s) {
	case "1", "true", "yes":
		return true
	}
	return false
}
