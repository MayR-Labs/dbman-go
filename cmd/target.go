package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
	"github.com/MayR-Labs/dbman-go/internal/utils"
	"github.com/MayR-Labs/dbman-go/internal/workspace"
)

var (
	dbName     string // --db
	unlockName string // --unlock
	assumeYes  bool   // --yes
)

// dbFlag lets a command choose its database
func dbFlag(c *cobra.Command) {
	c.Flags().StringVarP(&dbName, "db", "d", "", "the database: a name from dbman.yaml, a SQLite file or a database URL")
	_ = c.RegisterFlagCompletionFunc("db", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return connectionNames(), cobra.ShellCompDirectiveDefault
	})
}

// writeFlags are for commands that change a database
func writeFlags(c *cobra.Command) {
	c.Flags().BoolVarP(&assumeYes, "yes", "y", false, "don't ask for confirmation")
	c.Flags().StringVar(&unlockName, "unlock", "", "allow changing a production database: repeat its name")
}

// target opens the database a command is about: name, or the project's only
// one, or the one that is chosen from a list
func target(ctx context.Context, ws *workspace.Workspace, name string) (string, *db.DB, error) {
	if name == "" {
		names := ws.Names()
		switch {
		case len(names) == 0:
			return "", nil, errors.New("which database? Add --db with a SQLite file or a URL, or run `dbman init`")
		case len(names) == 1:
			name = names[0]
		case canPrompt():
			i, err := choose("Which database?", names, 0)
			if err != nil {
				return "", nil, err
			}
			name = names[i]
		default:
			return "", nil, fmt.Errorf("which database? Add --db with one of: %s", strings.Join(names, ", "))
		}
	}
	name, err := known(ws, name)
	if err != nil {
		return "", nil, err
	}
	d, err := ws.DB(ctx, name)
	if err != nil {
		return "", nil, fmt.Errorf("can't open %s: %w", name, err)
	}
	return name, d, nil
}

// known finds a database by name. A SQLite file or a URL is added for this run.
func known(ws *workspace.Workspace, name string) (string, error) {
	c, err := ws.Connection(name)
	if err == nil {
		return c.Name, nil
	}
	if t := config.TypeOfURL(name); t != "" {
		return ws.AddTemp(config.Connection{Type: t, URL: name}, false), nil
	}
	if utils.FileExists(name) {
		dir, err := os.Getwd()
		if err != nil {
			return "", err
		}
		return ws.AddTemp(config.Connection{Type: config.SQLite, Path: absolute(dir, name)}, false), nil
	}
	if strings.Contains(name, "://") {
		return "", fmt.Errorf("%s isn't a PostgreSQL or MySQL address", shown(name))
	}
	if names := ws.Names(); len(names) > 0 {
		return "", fmt.Errorf("there is no database or file named %s (dbman.yaml has: %s)", name, strings.Join(names, ", "))
	}
	return "", fmt.Errorf("there is no file named %s", name)
}

// shown is a database as someone typed it, without the password a URL may hold
func shown(arg string) string {
	if strings.Contains(arg, "://") {
		return config.RedactURL(arg)
	}
	return arg
}

// allowWrite checks that a database may be changed. A production one needs its
// name typed first.
func allowWrite(ws *workspace.Workspace, name string) error {
	err := ws.Writable(name)
	if !errors.Is(err, workspace.ErrLocked) {
		return err
	}
	typed := unlockName
	if typed == "" {
		if !canPrompt() {
			return fmt.Errorf("%s is a production database: add --unlock %s to change it", name, name)
		}
		warn("%s is a production database.", name)
		if typed, err = ask("Type its name to change it", ""); err != nil {
			return err
		}
	}
	_, err = ws.Unlock(name, typed)
	return err
}

var errCancelled = errors.New("cancelled: nothing was changed")

// confirm asks before a change. --yes and running without a terminal mean yes.
func confirm(question string, def bool) error {
	if assumeYes || !canPrompt() {
		return nil
	}
	yes, err := confirmDefault(question, def)
	if err != nil {
		return err
	}
	if !yes {
		return errCancelled
	}
	return nil
}

// tellSaved says what a change did and how to take it back
func tellSaved(s *db.Saved) {
	success("%s", s.What)
	tellUndo(s)
}

func tellUndo(s *db.Saved) {
	if s.Undo == db.UndoNone {
		info("This can't be undone: %s.", strings.TrimSuffix(s.Reason, "."))
	} else {
		info("`dbman undo` takes it back.")
	}
}
