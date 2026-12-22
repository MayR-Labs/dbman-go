// Package utils holds terminal prompts, colored output and atomic file helpers.
package utils

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/term"
)

// ANSI color codes
const (
	ColorReset  = "\033[0m"
	ColorRed    = "\033[0;31m"
	ColorGreen  = "\033[0;32m"
	ColorYellow = "\033[1;33m"
	ColorBlue   = "\033[0;34m"
	ColorGray   = "\033[0;90m"
	ColorCyan   = "\033[0;36m"
)

// NoColor turns colors off (NO_COLOR, or stderr is not a terminal)
var NoColor = os.Getenv("NO_COLOR") != "" || !term.IsTerminal(int(os.Stderr.Fd()))

// Colorize adds color to text
func Colorize(color, text string) string {
	if NoColor {
		return text
	}
	return color + text + ColorReset
}

// stdin is shared by every prompt. Creating a new bufio.Reader per prompt can
// swallow input that was read ahead into a discarded buffer (e.g. when answers
// are piped in), so all line reads go through this single reader.
var stdin = bufio.NewReader(os.Stdin)

// StdinIsTerminal reports whether stdin is an interactive terminal
func StdinIsTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// ErrNoInput is returned when a prompt needs input but stdin is closed/empty
var ErrNoInput = errors.New("no input available on stdin")

// ReadLine prints prompt and reads a line of text from stdin
func ReadLine(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	text, err := stdin.ReadString('\n')
	if err != nil {
		// Accept a final line without a trailing newline
		if errors.Is(err, io.EOF) && text != "" {
			return strings.TrimSpace(text), nil
		}
		if errors.Is(err, io.EOF) {
			return "", ErrNoInput
		}
		return "", fmt.Errorf("failed to read input: %w", err)
	}
	return strings.TrimSpace(text), nil
}

// ReadPassword reads a line without showing it. The terminal is put back as it
// was even if the user presses Ctrl+C.
func ReadPassword(prompt string) (string, error) {
	if !StdinIsTerminal() {
		return ReadLine(prompt)
	}
	fmt.Fprint(os.Stderr, prompt)
	fd := int(os.Stdin.Fd())
	before, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	sig, done := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer func() {
		signal.Stop(sig)
		close(done)
	}()
	go func() {
		select {
		case <-sig:
			_ = term.Restore(fd, before)
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-done:
		}
	}()
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

// WriteFileAtomic writes data to a temp file in the same directory, sets perm,
// and renames it over path. Readers (and the hot-reload watcher) never see a
// half-written file.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("failed to create temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Chmod(perm); err != nil && runtime.GOOS != "windows" {
		return fail(fmt.Errorf("failed to set permissions: %w", err))
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(fmt.Errorf("failed to write %s: %w", path, err))
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("failed to close %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return fmt.Errorf("failed to replace %s: %w", path, err)
	}
	return nil
}

// FileExists checks if a file exists
func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Gitignores reports whether .gitignore content lists entry (with or without slashes)
func Gitignores(data []byte, entry string) bool {
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Trim(strings.TrimSpace(line), "/") == entry {
			return true
		}
	}
	return false
}
