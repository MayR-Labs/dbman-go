package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/typegen"
)

var (
	typesOut     string
	typesPackage string
	typesForce   bool
)

var typesCmd = &cobra.Command{
	Use:   "types <ts|dart|go> [table...]",
	Short: "Write the tables as TypeScript, Dart or Go types",
	Example: `  dbman types ts > src/db.ts
  dbman types dart customers orders --out lib/models.dart
  dbman types go --package store --out internal/store/models.go`,
	Args:      cobra.MinimumNArgs(1),
	ValidArgs: typegen.Languages,
	RunE: func(cmd *cobra.Command, args []string) error {
		lang, ok := typegen.Language(args[0])
		if !ok {
			return fmt.Errorf("the language is one of %s, not %q", strings.Join(typegen.Languages, ", "), args[0])
		}
		ws, done, err := project()
		if err != nil {
			return err
		}
		defer done()
		_, d, err := target(cmd.Context(), ws, dbName)
		if err != nil {
			return err
		}
		sc, err := d.Schema(cmd.Context(), false)
		if err != nil {
			return err
		}
		out, err := typegen.Generate(sc, typegen.Options{Language: lang, Tables: args[1:], Package: typesPackage})
		if err != nil {
			return err
		}
		if err := output(typesOut, typesForce || generated(typesOut), func(w io.Writer) error { _, err := io.WriteString(w, out); return err }); err != nil {
			return err
		}
		if typesOut != "" {
			success("Wrote %s", typesOut)
		}
		return nil
	},
}

// generated reports a file dbman wrote before, which is meant to be replaced
func generated(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && strings.HasPrefix(string(b), "// "+typegen.Header)
}

func init() {
	dbFlag(typesCmd)
	typesCmd.Flags().StringVarP(&typesOut, "out", "o", "", "write to this file")
	typesCmd.Flags().BoolVar(&typesForce, "force", false, "replace the file even if dbman didn't write it")
	typesCmd.Flags().StringVar(&typesPackage, "package", "models", "the Go package's name")
	rootCmd.AddCommand(typesCmd)
}
