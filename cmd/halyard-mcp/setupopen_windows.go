//go:build windows

package main

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// createBreakawayFromJob lets the window leave a job object the AI app may
// run its servers in, so the window stays when the app ends this program.
const createBreakawayFromJob = 0x01000000

var allowSetForeground = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")

// startWindow starts the window on its own. Opened at a page, it may come to
// the front: this program was started by the AI app the person is using, so
// Windows lets it hand the next foreground change on
// (AllowSetForegroundWindow, ASFW_ANY), to the new window or to the one
// already open. Where Windows does not allow it, the window's taskbar button
// flashes instead. A start at a draft hands nothing on (grantsForeground):
// that window shows itself without taking the keyboard.
func startWindow(cmd *exec.Cmd) error { return startWindowAs(cmd, grantsForeground(cmd.Args)) }

// startWindowAs is startWindow, handing the foreground on only when grant.
func startWindowAs(cmd *exec.Cmd, grant bool) error {
	if grant && allowSetForeground.Find() == nil {
		_, _, _ = allowSetForeground.Call(uintptr(0xFFFFFFFF))
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | createBreakawayFromJob}
	err := cmd.Start()
	if err != nil {
		// the job does not allow leaving it: start the window inside it
		again := exec.Command(cmd.Path, cmd.Args[1:]...)
		again.Dir = cmd.Dir
		again.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
		if err = again.Start(); err != nil {
			return err
		}
		cmd = again
	}
	return cmd.Process.Release()
}
