package cmd

import (
	"errors"
	"fmt"

	"strconv"
	"strings"

	"github.com/MayR-Labs/dbman-go/internal/utils"
)

// Prompts are plain numbered lists on stderr (no TUI framework).

// canPrompt reports whether dbman may ask questions
func canPrompt() bool {
	return !nonInteractive && utils.StdinIsTerminal()
}

// ask reads a line, returning def when the answer is empty
func ask(label, def string) (string, error) {
	prompt := label + ": "
	if def != "" {
		prompt = fmt.Sprintf("%s [%s]: ", label, def)
	}
	answer, err := utils.ReadLine(prompt)
	if err != nil {
		return "", err
	}
	if answer == "" {
		return def, nil
	}
	return answer, nil
}

// askValid keeps asking until valid accepts the answer
func askValid(label, def string, valid func(string) error) (string, error) {
	for {
		answer, err := ask(label, def)
		if err != nil {
			return "", err
		}
		answer = strings.TrimSpace(answer)
		if err := valid(answer); err != nil {
			warn("%v", err)
			continue
		}
		return answer, nil
	}
}

// choose shows a numbered list and returns the chosen index (def is 0-based)
func choose(title string, options []string, def int) (int, error) {
	if len(options) == 0 {
		return 0, errors.New("nothing to choose from")
	}
	plain("")
	plain("%s", utils.Colorize(utils.ColorBlue, title))
	for i, o := range options {
		marker := "  "
		if i == def {
			marker = "› "
		}
		plain("  %s%d) %s", marker, i+1, o)
	}
	for {
		answer, err := ask("Choose", strconv.Itoa(def+1))
		if err != nil {
			return 0, err
		}
		n, err := strconv.Atoi(answer)
		if err == nil && n >= 1 && n <= len(options) {
			return n - 1, nil
		}
		warn("enter a number from 1 to %d", len(options))
	}
}

// confirmDefault asks a yes/no question. Without a terminal the answer is def.
func confirmDefault(question string, def bool) (bool, error) {
	if !canPrompt() {
		return def, nil
	}
	hint := "(y/N)"
	if def {
		hint = "(Y/n)"
	}
	answer, err := utils.ReadLine(utils.Colorize(utils.ColorYellow, question+" "+hint+": "))
	if err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "":
		return def, nil
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}
