//go:build !windows

package client

import (
	"os/exec"
	"syscall"
)

// detach starts the process in its own session, so closing the terminal does not stop it.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
