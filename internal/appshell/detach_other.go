//go:build !windows

package appshell

import (
	"os/exec"
	"syscall"
)

// detach starts the daemon in its own session so it outlives the window.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
