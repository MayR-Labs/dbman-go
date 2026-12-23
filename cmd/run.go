package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/server"
	"github.com/MayR-Labs/dbman-go/internal/state"
	"github.com/MayR-Labs/dbman-go/internal/utils"
	"github.com/MayR-Labs/dbman-go/internal/workspace"
)

var (
	configPath string // --config, for every command that reads the project

	runPort     int
	runNoOpen   bool
	runReadOnly bool
	runCreate   bool
)

var runCmd = &cobra.Command{
	Use:   "run [name...]",
	Short: "Open the web UI with the project's databases (plain `dbman` does the same)",
	Long: `Open the web UI with the databases in dbman.yaml, or only the named ones.
It listens on this computer only. The default port is 4050; when that is busy,
the next free one is used, so several can run at once.`,
	Example: `  dbman
  dbman run shop analytics
  dbman run --port 5000 --no-open`,
	RunE: runProject,
	ValidArgsFunction: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return connectionNames(), cobra.ShellCompDirectiveNoFileComp
	},
}

func runProject(cmd *cobra.Command, args []string) error {
	ws, done, err := project()
	if err != nil {
		return err
	}
	defer done()
	if len(args) > 0 {
		if err := ws.Keep(args); err != nil {
			return err
		}
	}
	if ws.Path() == "" {
		info("No dbman.yaml here. Add a database in the browser, or run `dbman init`.")
	}
	return serve(cmd.Context(), ws)
}

var sqliteCmd = &cobra.Command{
	Use:   "sqlite <path...>",
	Short: "Open one or more SQLite files in the web UI",
	Example: `  dbman sqlite ./data/shop.sqlite
  dbman sqlite app.db logs.db --read-only`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var conns []config.Connection
		var create []bool
		for _, p := range args {
			made := false
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				return fmt.Errorf("%s is a folder", p)
			} else if errors.Is(err, os.ErrNotExist) {
				made = runCreate
				if !made && runReadOnly {
					return fmt.Errorf("%s doesn't exist", p)
				}
				if !made && canPrompt() {
					yes, err := confirmDefault(fmt.Sprintf("%s doesn't exist. Create it?", p), true)
					if err != nil {
						return err
					}
					made = yes
				}
				if !made {
					return fmt.Errorf("%s doesn't exist (--create makes it)", p)
				}
			}
			conns, create = append(conns, config.Connection{Type: config.SQLite, Path: p, ReadOnly: runReadOnly}), append(create, made)
		}
		return openOnly(cmd.Context(), conns, create)
	},
}

func serverCommand(kind, use, name, example string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: "Open a " + name + " database in the web UI",
		Long: "Open a " + name + ` database in the web UI. The address may hold variables, which
are read from the environment and .env files, so the password stays out of your
shell's history. Without an address, DATABASE_URL is used.`,
		Example: example,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			url := "${DATABASE_URL}"
			if len(args) == 1 {
				url = args[0]
				if t := config.TypeOfURL(url); t != kind && !strings.HasPrefix(url, "${") {
					return fmt.Errorf("that isn't a %s address (%s)", name, strings.TrimSpace(strings.SplitN(example, "\n", 2)[0]))
				}
			}
			return openOnly(cmd.Context(), []config.Connection{{Type: kind, URL: url, ReadOnly: runReadOnly}}, []bool{false})
		},
	}
}

var (
	pgsqlCmd = serverCommand(config.PgSQL, "pgsql [url]", "PostgreSQL", "  dbman pgsql 'postgres://user:${DB_PASSWORD}@localhost:5432/app'\n  dbman pgsql --read-only")
	mysqlCmd = serverCommand(config.MySQL, "mysql [url]", "MySQL or MariaDB", "  dbman mysql 'mysql://user:${DB_PASSWORD}@localhost:3306/app'\n  dbman mysql --read-only")
)

// openOnly opens databases that needn't be in dbman.yaml
func openOnly(ctx context.Context, conns []config.Connection, create []bool) error {
	ws, done, err := project()
	if err != nil {
		return err
	}
	defer done()
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	names := make([]string, len(conns))
	for i, c := range conns {
		if c.Type == config.SQLite {
			c.Path = absolute(dir, c.Path) // the project may be another folder
		}
		names[i] = ws.AddTemp(c, create[i])
	}
	if err := ws.Keep(names); err != nil {
		return err
	}
	for i, name := range names {
		c := conns[i]
		if _, err := ws.DB(ctx, name); err != nil {
			return fmt.Errorf("can't open %s: %w", c.Display(), err)
		}
	}
	return serve(ctx, ws)
}

// project opens dbman's state and the databases of this folder. The caller
// calls done at the end.
func project() (ws *workspace.Workspace, done func(), err error) {
	st, err := state.Open("")
	if err != nil {
		return nil, nil, err
	}
	ws, err = workspace.Open(".", configPath, st)
	if err != nil {
		st.Close()
		return nil, nil, err
	}
	return ws, func() { ws.Close(); st.Close() }, nil
}

// serve runs the web UI until it is stopped
func serve(ctx context.Context, ws *workspace.Workspace) error {
	port := runPort
	if port == 0 {
		port = ws.File().Port()
	}
	srv := server.New(ws, strings.TrimPrefix(Version, "v"))
	if err := srv.Listen(port); err != nil {
		return err
	}
	if srv.Port != srv.Wanted {
		info("Port %d is busy, so this one uses %d.", srv.Wanted, srv.Port)
	}
	success("dbman %s is running", Version)
	for _, s := range ws.Status(ctx, true) {
		note := ""
		switch {
		case s.Missing:
			note = utils.Colorize(utils.ColorYellow, "no file yet")
		case s.Error != "":
			note = utils.Colorize(utils.ColorRed, s.Error)
		case s.ReadOnly:
			note = "read-only"
		case s.Production:
			note = "production, locked until you type its name"
		}
		plain("   %-14s %s  %s", s.Name, s.Display, note)
	}
	plain("\n   Open:  %s\n\n   Only this computer can reach it. Press Ctrl+C to stop.\n", utils.Colorize(utils.ColorBlue, srv.Link()))
	if !runNoOpen && !nonInteractive {
		if err := openBrowser(srv.OpenLink()); err != nil {
			info("Couldn't open your browser: use the link above.")
		}
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := srv.Serve(ctx)
	plain("")
	info("dbman stopped.")
	return err
}

// openBrowser opens u with the system's default handler
func openBrowser(u string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", u)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		c = exec.Command("xdg-open", u)
	}
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

// connectionNames completes names in the shell
func connectionNames() []string {
	path := configPath
	if path == "" {
		p, err := config.Find(".")
		if err != nil {
			return nil
		}
		path = p
	}
	f, err := config.Load(path)
	if err != nil {
		return nil
	}
	out := make([]string, len(f.Connections))
	for i, c := range f.Connections {
		out[i] = c.Name
	}
	return out
}

func init() {
	for _, c := range []*cobra.Command{rootCmd, runCmd, sqliteCmd, pgsqlCmd, mysqlCmd} {
		c.Flags().IntVarP(&runPort, "port", "p", 0, "port to try first (default: the config's, or 4050)")
		c.Flags().BoolVar(&runNoOpen, "no-open", false, "print the link without opening the browser")
	}
	for _, c := range []*cobra.Command{sqliteCmd, pgsqlCmd, mysqlCmd} {
		c.Flags().BoolVar(&runReadOnly, "read-only", false, "never change anything")
	}
	sqliteCmd.Flags().BoolVar(&runCreate, "create", false, "create files that don't exist, without asking")
	rootCmd.Args = cobra.NoArgs
	rootCmd.RunE = runProject
	rootCmd.AddCommand(runCmd, sqliteCmd, pgsqlCmd, mysqlCmd)
}

func absolute(dir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}
