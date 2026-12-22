package cmd

import (
	"fmt"
	"os"

	"github.com/MayR-Labs/dbman-go/internal/utils"
)

// All status output goes to stderr so stdout stays clean for results
// (list --json).

func info(format string, a ...any) {
	fmt.Fprintln(os.Stderr, utils.Colorize(utils.ColorBlue, fmt.Sprintf(format, a...)))
}

func success(format string, a ...any) {
	fmt.Fprintln(os.Stderr, utils.Colorize(utils.ColorGreen, "✅ "+fmt.Sprintf(format, a...)))
}

func warn(format string, a ...any) {
	fmt.Fprintln(os.Stderr, utils.Colorize(utils.ColorYellow, "⚠️  "+fmt.Sprintf(format, a...)))
}

func printError(err error) {
	fmt.Fprintln(os.Stderr, utils.Colorize(utils.ColorRed, "❌ "+err.Error()))
}

func plain(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
}
