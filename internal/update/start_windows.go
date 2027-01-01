package update

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// openLocked opens path for reading and lets others only read it: while
// the handle is open nobody can write, rename or delete the file. Starting
// it is still possible (that is a read).
func openLocked(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// startSetup starts the setup on its own, so it goes on when it closes the
// daemon that started it. The channel is closed when the setup has ended.
func startSetup(path string, args []string) (<-chan struct{}, error) {
	run := func(flags uint32) (*os.Process, error) {
		cmd := exec.Command(path, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	}
	base := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS)
	// Out of the daemon's job if the job allows it. A job that allows no
	// breakaway (a daemon started at sign-in by Task Scheduler) refuses that
	// flag, and the setup then stays in the job. That is enough: tried on one
	// Windows 11 PC on 28 Dec 2026, a program started by a scheduled task
	// whose job allows no breakaway goes on after the task's own program has
	// ended, so the setup survives the end of the daemon it closes.
	p, err := run(base | windows.CREATE_BREAKAWAY_FROM_JOB)
	if err != nil {
		if p, err = run(base); err != nil {
			return nil, err
		}
	}
	ended := make(chan struct{})
	go func() {
		_, _ = p.Wait()
		close(ended)
	}()
	return ended, nil
}
