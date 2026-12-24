package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/MayR-Labs/dbman-go/internal/app"
	"github.com/MayR-Labs/dbman-go/internal/daemon"
	"github.com/MayR-Labs/dbman-go/internal/state"
	"github.com/MayR-Labs/dbman-go/internal/utils"
)

var (
	appRemove  bool
	appNoOpen  bool
	runBrowser bool
)

var appCmd = &cobra.Command{
	Use:   "app",
	Short: "Make dbman an app on this Mac, with its own windows and icon",
	Long: `Make the dbman app and open it. It is put together on this Mac from the program
you are running, in the Applications folder of your home folder.

The app starts dbman by itself, so you need no terminal and no address. From
then on, dbman opens projects in the app instead of your browser. After an
update of dbman, the app updates itself when you open it.`,
	Example: `  dbman app
  dbman app --remove`,
	Args: cobra.NoArgs,
	RunE: func(*cobra.Command, []string) error {
		if runtime.GOOS != "darwin" {
			return app.ErrOther
		}
		if appRemove {
			at, err := app.Remove()
			if err != nil {
				return err
			}
			if at == "" {
				info("There is no dbman app.")
			} else {
				success("Removed %s. Your projects and databases stay as they are.", at)
			}
			return saveChoice(true) // whoever takes it away doesn't want to be asked about it
		}
		if err := makeApp(); err != nil || appNoOpen {
			return err
		}
		return app.Open(Version)
	},
}

func makeApp() error {
	at, err := app.Install(Version)
	if err != nil {
		return err
	}
	success("dbman is an app now: %s", at)
	return saveChoice(false) // forgets an earlier never
}

const choiceFile = "app.json"

type appChoice struct {
	Never bool `json:"never"` // don't ask about the app
}

func saveChoice(never bool) error {
	dir, err := state.Home()
	if err != nil {
		return err
	}
	b, err := json.Marshal(appChoice{never})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return utils.WriteFileAtomic(filepath.Join(dir, choiceFile), b, 0o600)
}

// hasScreen tells whether an app makes sense here. It has the usual state
// folder, so it can't show what is in another one.
func hasScreen() bool {
	return runtime.GOOS == "darwin" && os.Getenv("SSH_CONNECTION") == "" && os.Getenv(state.HomeEnv) == "" && !nonInteractive
}

var offered bool

// offer asks a person without the app whether they want it. It asks with every
// command, until they say yes or never.
func offer() {
	if offered || !hasScreen() || app.Find() != "" {
		return
	}
	for _, f := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		if !term.IsTerminal(int(f.Fd())) {
			return // a script
		}
	}
	dir, err := state.Home()
	if err != nil {
		return
	}
	var was appChoice
	if b, err := os.ReadFile(filepath.Join(dir, choiceFile)); err == nil && json.Unmarshal(b, &was) == nil && was.Never {
		return
	}
	offered = true
	plain("\ndbman can be an app on this Mac, with its own windows and icon.\nThen you open it like any other app, without a terminal or an address to remember.")
	answer, err := utils.ReadLine("Make the app? [Y]es, [n]ot now, ne[v]er: ")
	if err != nil {
		plain("")
		return
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "", "y", "yes":
		if err = makeApp(); err == nil {
			plain("   It is in the Applications folder of your home folder. To take it away: dbman app --remove")
		}
	case "v", "never":
		if err = saveChoice(true); err == nil {
			plain("Fine. If you change your mind: dbman app")
		}
	}
	if err != nil {
		printError(err)
	}
	plain("")
}

// offerAfter is offer for the commands that don't open a page
func offerAfter(c *cobra.Command) {
	quiet := []string{"app", "daemon", "shell-env", "version", "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd}
	for ; c != nil; c = c.Parent() {
		if slices.Contains(quiet, c.Name()) {
			return
		}
	}
	offer()
}

// inApp opens the app, which shows what this terminal asked for
func inApp() bool {
	if runBrowser || !hasScreen() || app.Find() == "" {
		return false
	}
	if err := app.Open(Version); err != nil {
		warn("The app didn't open, so this uses your browser: %v", err)
		return false
	}
	return true
}

// host is what the windows of the app need
func host() app.Host {
	ctx := context.Background()
	return app.Host{
		Link: func(path string, first bool) (app.Page, error) {
			c, err := daemon.Find(ctx)
			if err != nil {
				return app.Page{}, err
			}
			if c == nil || first { // connect also replaces one from before an update
				if c, err = connect(ctx, 0); err != nil {
					return app.Page{}, err
				}
			}
			l, err := c.Link(ctx, path)
			return app.Page{Link: l.Link, Path: l.Path, Asked: l.Asked}, err
		},
		Stop: func() error {
			c, err := daemon.Find(ctx)
			if err != nil || c == nil {
				return err
			}
			_, err = c.Stop(ctx, false)
			return err
		},
	}
}

func init() {
	appCmd.Flags().BoolVar(&appRemove, "remove", false, "delete the app; projects and databases stay")
	appCmd.Flags().BoolVar(&appNoOpen, "no-open", false, "make the app without opening it")
	rootCmd.AddCommand(appCmd)
}
