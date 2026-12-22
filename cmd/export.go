package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/utils"
)

var (
	exportFormat string
	exportOut    string
	exportForce  bool
)

var exportCmd = &cobra.Command{
	Use:   "export <table>",
	Short: "Write a table's rows as CSV, JSON or SQL",
	Long: `Write a table's rows as CSV, JSON or SQL INSERT statements, to standard output
or a file. The SQL is for the same kind of database. To export part of a table,
or several tables joined, use dbman query with --format csv or json.`,
	Example: `  dbman export customers > customers.csv
  dbman export orders --db shop --out orders.json
  dbman export products --format sql --out products.sql`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		format := exportFormat
		if format == "" {
			format = "csv"
			if ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(exportOut), ".")); slices.Contains(db.Formats, ext) {
				format = ext
			}
		}
		if !slices.Contains(db.Formats, format) {
			return fmt.Errorf("the format is one of %s, not %q", strings.Join(db.Formats, ", "), format)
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
		var n int64
		err = output(exportOut, exportForce, func(w io.Writer) error {
			n, err = d.Export(cmd.Context(), w, db.RowsQuery{Table: args[0]}, format)
			return err
		})
		if err != nil {
			return err
		}
		if exportOut != "" {
			success("Wrote %s to %s", count(n, "row"), exportOut)
		}
		return nil
	},
}

// output writes to a file, or to stdout without one. The file only appears
// once all of it is written, and replacing one takes --force or a yes.
func output(path string, force bool, write func(io.Writer) error) error {
	if path == "" || path == "-" {
		return write(os.Stdout)
	}
	if utils.FileExists(path) && !force {
		if !canPrompt() {
			return fmt.Errorf("%s already exists (--force replaces it)", path)
		}
		if err := confirm(path+" already exists. Replace it?", false); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".dbman-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // it has another name by then, if all went well
	if err := write(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func init() {
	dbFlag(exportCmd)
	exportCmd.Flags().StringVarP(&exportFormat, "format", "f", "", "csv, json or sql (default: the file's extension, or csv)")
	exportCmd.Flags().StringVarP(&exportOut, "out", "o", "", "write to this file")
	exportCmd.Flags().BoolVar(&exportForce, "force", false, "replace the file if it exists")
	rootCmd.AddCommand(exportCmd)
}
