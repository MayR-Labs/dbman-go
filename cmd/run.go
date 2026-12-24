package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/daemon"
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
In your home folder it shows the projects you opened before.

dbman runs in the background, once, for all your projects, and only this
computer can reach it. Running it again opens another project beside the ones
that are open. ` + "`dbman stop`" + ` ends it. The default port is 4050; when that is busy,
the next free one is used.`,
	Example: `  dbman
  dbman run shop analytics
  dbman run --port 5000 --no-open`,
	RunE: runProject,
	ValidArgsFunction: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return connectionNames(), cobra.ShellCompDirectiveNoFileComp
	},
}

func runProject(cmd *cobra.Command, args []string) error {
	if len(args) == 0 && configPath == "" && atHome() {
		c, err := connect(cmd.Context(), runPort)
		if err != nil {
			return err
		}
		l, err := c.Ask(cmd.Context(), "/")
		if err != nil {
			return err
		}
		success("dbman %s: your projects", Version)
		return visit(l)
	}
	return show(cmd.Context(), server.Saved{Names: args})
}

// atHome reports whether this is the person's home folder, which is no
// project unless it has a config file
func atHome() bool {
	dir, err := os.Getwd()
	home, herr := os.UserHomeDir()
	if err != nil || herr != nil {
		return false
	}
	a, err1 := os.Stat(dir)
	b, err2 := os.Stat(home)
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		return false
	}
	_, err = config.Find(dir)
	return errors.Is(err, config.ErrNotFound)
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
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	add := make([]server.Added, len(conns))
	for i, c := range conns {
		if c.Type == config.SQLite {
			c.Path = absolute(dir, c.Path) // the project may be another folder
		}
		add[i] = server.Added{Connection: c, Create: create[i]}
	}
	return show(ctx, server.Saved{Add: add})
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

func version() string { return strings.TrimPrefix(Version, "v") }

// connect finds the dbman in the background or starts it. One left from before
// an update is replaced, and the pages it had open go on with the new one.
func connect(ctx context.Context, port int) (*daemon.Client, error) {
	c, err := daemon.Find(ctx)
	if err != nil {
		return nil, err
	}
	if c != nil && c.Version != version() {
		if _, err := c.Stop(ctx, true); err != nil {
			return nil, err
		}
		c = nil
	}
	if c == nil {
		if c, err = daemon.Start(ctx, port); err != nil {
			return nil, err
		}
		if port != 0 && c.Port != port {
			info("Port %d is busy, so dbman uses %d.", port, c.Port)
		}
	} else if runPort != 0 && runPort != c.Port {
		info("dbman is running on port %d already. To move it, run `dbman stop` first.", c.Port)
	}
	return c, nil
}

// show opens a project of this folder in the web UI
func show(ctx context.Context, v server.Saved) error {
	var err error
	if v.Dir, err = os.Getwd(); err != nil {
		return err
	}
	if configPath != "" {
		if v.Config, err = filepath.Abs(configPath); err != nil {
			return err
		}
		if _, err := os.Stat(v.Config); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s doesn't exist", configPath)
		} else if err != nil {
			return err
		}
	}
	c, err := connect(ctx, wantedPort(v))
	if err != nil {
		return err
	}
	o, err := c.Open(ctx, server.Request{Saved: v, Env: os.Environ(), Link: true})
	if err != nil {
		return err
	}
	if o.File == "" && len(v.Add) == 0 {
		info("No dbman.yaml here. Add a database in the browser, or run `dbman init`.")
	}
	success("dbman %s: %s", Version, o.Name)
	for _, s := range o.DBs {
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
	return visit(o.Linked)
}

// visit opens a page of the UI and says where it is
func visit(l server.Linked) error {
	at, code, _ := strings.Cut(l.Link, "#")
	opens := !runNoOpen && !nonInteractive
	if opens {
		offer()
	}
	if opens && inApp() {
		plain("\n   It is open in the dbman app. To use your browser:  dbman --browser")
	} else if !opens {
		plain("\n   Open:  %s", utils.Colorize(utils.ColorBlue, at+"#"+code))
		plain("          The link works once, for 10 minutes.")
	} else if err := openBrowser(l.Link); err != nil {
		info("Couldn't open your browser. Use this link, which works once: %s", l.Link)
	} else {
		plain("\n   Open in your browser:  %s", utils.Colorize(utils.ColorBlue, at))
	}
	plain("\n   Only this computer can reach it. It runs in the background until `dbman stop`.\n")
	return nil
}

// wantedPort is the port to start on: the flag's, or the one the project names
func wantedPort(v server.Saved) int {
	if runPort != 0 {
		return runPort
	}
	path := v.Config
	if path == "" {
		var err error
		if path, err = config.Find(v.Dir); err != nil {
			return 0
		}
	}
	if f, err := config.Load(path); err == nil {
		return f.Port()
	}
	return 0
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
		c.Flags().IntVarP(&runPort, "port", "p", 0, "port to try first when dbman starts (default: the config's, or 4050)")
		c.Flags().BoolVar(&runNoOpen, "no-open", false, "print the link without opening the app or the browser")
		c.Flags().BoolVar(&runBrowser, "browser", false, "open the browser, even if you have the Mac app")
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
