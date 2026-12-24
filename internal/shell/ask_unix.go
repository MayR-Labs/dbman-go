//go:build !windows

package shell

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

var kept struct {
	sync.Mutex
	at  time.Time
	all []string
}

// Environ gives the variables for a project that isn't opened from a terminal:
// those a new terminal would have. They are asked for again after a minute.
func Environ() []string {
	kept.Lock()
	defer kept.Unlock()
	if kept.all != nil && time.Since(kept.at) < time.Minute {
		return kept.all
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	exe, err := os.Executable()
	if err != nil {
		return os.Environ()
	}
	if kept.all = ask(shell, exe); len(kept.all) == 0 { // the shell is broken, or waits for something
		kept.all = os.Environ()
	}
	kept.at = time.Now()
	return kept.all
}

// ask starts the shell the way a terminal does, and has it run this program,
// which prints what it was given. What the shell prints itself is passed over.
func ask(shell, exe string) []string {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	word := rand.Text()
	c := exec.CommandContext(ctx, shell, "-i", "-l", "-c", `"$`+program+`" shell-env`)
	c.Env = append(os.Environ(), program+"="+exe, Mark+"="+word)
	if h, err := os.UserHomeDir(); err == nil {
		c.Dir = h
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // there is no terminal for it to take
	c.WaitDelay = time.Second                          // for what it leaves in the background
	out, _ := c.Output()
	_, rest, ok := bytes.Cut(out, []byte(word))
	if !ok {
		return nil
	}
	var all []string
	if json.NewDecoder(bytes.NewReader(rest)).Decode(&all) != nil {
		return nil
	}
	return slices.DeleteFunc(all, func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name == "" || slices.Contains([]string{program, Mark, "SHLVL", "PWD", "OLDPWD", "_"}, name)
	})
}
