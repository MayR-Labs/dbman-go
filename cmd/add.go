package cmd

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/git"
	"github.com/MayR-Labs/dbman-go/internal/scan"
	"github.com/MayR-Labs/dbman-go/internal/utils"
	"github.com/MayR-Labs/dbman-go/internal/workspace"
)

var (
	addConn  config.Connection
	addPlain bool
)

var addCmd = &cobra.Command{
	Use:   "add [name]",
	Short: "Add a database to dbman.yaml",
	Long: `Add a database to dbman.yaml, keeping the file's comments. Without flags, dbman
asks. The type is worked out from --path or the start of --url when it can be.

dbman.yaml is meant to be committed, so passwords belong in the environment:
write ${VAR} and dbman reads it from your shell or .env. When you type a
password here, dbman offers to put it in .env for you.`,
	Example: `  dbman add
  dbman add shop --path ./data/shop.sqlite
  dbman add live --type pgsql --url '${DATABASE_URL}' --production
  dbman add reports --type mysql --host db.local --database reports --user me --password '${REPORTS_PASSWORD}' --read-only`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ws, done, err := project()
		if err != nil {
			return err
		}
		defer done()
		c := addConn
		if len(args) == 1 {
			c.Name = args[0]
		}
		asked := c.Path == "" && c.URL == "" && c.Host == ""
		if asked {
			if !canPrompt() {
				return errors.New("say where the database is with --path, --url or --host")
			}
			if err := askConnection(ws, &c); err != nil {
				return err
			}
		}
		if c.Type == "" {
			switch {
			case c.Path != "":
				c.Type = config.SQLite
			case config.TypeOfURL(c.URL) != "":
				c.Type = config.TypeOfURL(c.URL)
			case c.URL != "":
				full, _ := config.Expand(c.URL, ws.Env())
				c.Type = config.TypeOfURL(full)
			}
		}
		if c.Name == "" {
			c.Name = scan.Unique(suggestName(c), func(n string) bool { _, err := ws.Connection(n); return err == nil })
			if asked {
				if c.Name, err = askValid("Name", c.Name, func(s string) error {
					if _, err := ws.Connection(s); err == nil {
						return fmt.Errorf("there is already a database named %s", s)
					}
					return config.CheckName(s)
				}); err != nil {
					return err
				}
			}
		}
		if err := c.Check(); err != nil {
			return err
		}
		if c.HasPlainSecret() {
			if err := movePassword(ws, &c); err != nil {
				return err
			}
		}
		if err := ws.Save(c); err != nil {
			return err
		}
		success("Added %s to %s", c.Name, filepath.Base(ws.Path()))
		if _, err := ws.DB(cmd.Context(), c.Name); err != nil {
			warn("It doesn't connect yet: %v", err)
		} else {
			info("It connects.")
		}
		return nil
	},
}

func askConnection(ws *workspace.Workspace, c *config.Connection) error {
	kinds := []string{config.SQLite, config.PgSQL, config.MySQL}
	if c.Type == "" {
		i, err := choose("What kind of database?", []string{"SQLite file", "PostgreSQL", "MySQL or MariaDB"}, 0)
		if err != nil {
			return err
		}
		c.Type = kinds[i]
	}
	var err error
	if c.Type == config.SQLite {
		def := ""
		if found := scan.Files(ws.Dir, nil); len(found) > 0 {
			def = found[0].Connection.Path
		}
		c.Path, err = askValid("Path, from "+ws.Dir, def, func(s string) error {
			if s == "" {
				return errors.New("a path is needed")
			}
			return nil
		})
		return err
	}
	scheme, port := "postgres", "5432"
	if c.Type == config.MySQL {
		scheme, port = "mysql", "3306"
	}
	plain("Variables such as ${DATABASE_URL} are read from your shell and .env when dbman runs.")
	c.URL, err = askValid("URL ("+scheme+"://user:password@host:"+port+"/name), or nothing to answer one by one", "", func(s string) error {
		if t := config.TypeOfURL(s); s != "" && !strings.HasPrefix(s, "${") && t != c.Type {
			return fmt.Errorf("start with %s:// or a variable", scheme)
		}
		return nil
	})
	if err != nil || c.URL != "" {
		return err
	}
	for _, q := range []struct {
		to         *string
		label, def string
	}{{&c.Host, "Host", "127.0.0.1"}, {&c.Port, "Port", port}, {&c.Database, "Database", ""}, {&c.User, "User", ""}} {
		if *q.to != "" {
			continue
		}
		if *q.to, err = ask(q.label, q.def); err != nil {
			return err
		}
	}
	if c.Password == "" {
		c.Password, err = utils.ReadPassword("Password (hidden), or a variable such as ${DB_PASSWORD}: ")
	}
	return err
}

func suggestName(c config.Connection) string {
	s := c.Database
	switch {
	case c.Path != "":
		s = strings.TrimSuffix(filepath.Base(c.Path), filepath.Ext(c.Path))
	case c.URL != "" && !strings.HasPrefix(c.URL, "${"):
		u, _, _ := strings.Cut(c.URL, "?")
		if s = u[strings.LastIndexByte(u, '/')+1:]; strings.ContainsAny(s, "@:$") {
			s = ""
		}
	}
	if s == "" || strings.Contains(s, "$") {
		s = c.Type
	}
	return scan.CleanName(s)
}

var notName = regexp.MustCompile(`[^A-Za-z0-9]+`)

// movePassword puts a typed password in the project's .env file, and a variable
// where it was
func movePassword(ws *workspace.Workspace, c *config.Connection) error {
	base := strings.ToUpper(strings.Trim(notName.ReplaceAllString(c.Name, "_"), "_")) + "_PASSWORD"
	if base[0] >= '0' && base[0] <= '9' {
		base = "DB_" + base
	}
	name := base
	for i := 2; ; i++ {
		if _, taken := ws.Env().Get(name); !taken {
			break
		}
		name = fmt.Sprintf("%s_%d", base, i)
	}
	if addPlain {
		warn("The password is written into the config file. Don't commit it.")
		return nil
	}
	if c.SecretInDefault() {
		return errors.New("the text after :- in a ${VARIABLE:-default} is a password here, and the config file is meant to be committed. Leave it out and set the variable in .env, or add --plain-password")
	}
	if !canPrompt() {
		return fmt.Errorf("that puts the password in a file that is meant to be committed. Put it in .env as %s and write ${%s} instead, or add --plain-password", name, name)
	}
	file := ".env"
	if f := ws.File(); f != nil && len(f.EnvFiles) > 0 {
		file = f.EnvFiles[0]
	}
	i, err := choose("Where should the password go? The config file is meant to be committed.", []string{
		"In " + file + ", with ${" + name + "} in the config",
		"In the config file, as it is",
	}, 0)
	if err != nil {
		return err
	}
	if i == 1 {
		c.Password = strings.ReplaceAll(c.Password, "$$", "$$$$") // $$ is one dollar sign there
		return nil
	}
	secret := c.TakePassword("${" + name + "}")
	if err := config.AddEnv(absolute(ws.Dir, file), name, secret); err != nil {
		return err
	}
	success("Put the password in %s as %s", file, name)
	if !git.Ignores(ws.Dir, file) {
		warn("Git doesn't ignore %s. Add it to .gitignore before you commit.", file)
	}
	return nil
}

func init() {
	f := addCmd.Flags()
	f.StringVar(&addConn.Type, "type", "", "sqlite, pgsql or mysql")
	f.StringVar(&addConn.Path, "path", "", "a SQLite file, from the config file's folder")
	f.StringVar(&addConn.URL, "url", "", "a database URL")
	f.StringVar(&addConn.Host, "host", "", "a server's host")
	f.StringVar(&addConn.Port, "port", "", "its port")
	f.StringVar(&addConn.Database, "database", "", "the database's name on the server")
	f.StringVar(&addConn.User, "user", "", "the user")
	f.StringVar(&addConn.Password, "password", "", "the password, best as '${VAR}'")
	f.BoolVar(&addConn.ReadOnly, "read-only", false, "never allow changes")
	f.BoolVar(&addConn.Production, "production", false, "lock it until its name is typed")
	f.StringSliceVar(&addConn.Private, "private", nil, "columns to hide when sharing your screen, such as customers.email")
	f.BoolVar(&addPlain, "plain-password", false, "write the password into the config file anyway")
	rootCmd.AddCommand(addCmd)
}
