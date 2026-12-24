//go:build !windows

package daemon

import (
	"os/exec"
	"syscall"
)

// detach gives the daemon a session of its own, so closing the terminal
// doesn't end it
func detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
