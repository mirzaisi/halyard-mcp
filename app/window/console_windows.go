//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// useParentConsole lets `halyard doctor` and `halyard setup` print in the
// console they were started from: the window is a GUI program, which has no
// console of its own. Output already redirected (a pipe or a file, as an AI
// client's shell tool has it) is left as it is.
func useParentConsole() {
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		return
	}
	attach := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	const attachParentProcess = ^uintptr(0) // (DWORD)-1
	if r, _, _ := attach.Call(attachParentProcess); r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
	}
}
