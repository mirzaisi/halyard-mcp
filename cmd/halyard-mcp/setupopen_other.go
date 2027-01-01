//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// startWindow starts the window in its own session, so it stays when the AI
// app ends this program.
func startWindow(cmd *exec.Cmd) error { return startWindowAs(cmd, false) }

// startWindowAs is startWindow; there is no foreground to hand on here.
func startWindowAs(cmd *exec.Cmd, _ bool) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
