//go:build windows

package appshell

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// detach lets the daemon outlive the window and keeps a console from
// opening.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
		HideWindow:    true,
	}
}
