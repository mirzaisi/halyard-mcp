//go:build !windows

package main

import (
	"os/exec"
	"path/filepath"
	"syscall"
)

// startAgain starts a new copy of this daemon in its own session. Only an
// update on Windows calls it (internal/update starts no setup elsewhere).
func startAgain(exe string) error {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
