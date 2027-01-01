//go:build windows

package daemon

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// SingleInstance takes a per-user named mutex (one per data folder, so test
// installs never collide with a real one) and an exclusive lock on the data
// folder's lock file. Either one failing means another daemon runs.
func SingleInstance(instanceID, lockPath string) (func(), error) {
	name, _ := windows.UTF16PtrFromString(`Local\HalyardDaemon-` + instanceID)
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return nil, errors.New("mutex held")
		}
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol); err != nil {
		f.Close()
		windows.CloseHandle(h)
		return nil, errors.New("lock file held")
	}
	return func() {
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
		f.Close()
		windows.CloseHandle(h)
	}, nil
}

// LowerCPUPriority makes this process (and the transcriber it starts) give
// way to the user's programs. Only the CPU class is lowered: low disk and
// memory priority froze the daemon on a busy disk.
func LowerCPUPriority() {
	_ = windows.SetPriorityClass(windows.CurrentProcess(), windows.BELOW_NORMAL_PRIORITY_CLASS)
}

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// The Python launcher, isolated mode (-I: no user site, no script-dir imports).
var (
	pythonExe  = "py"
	pythonArgs = []string{"-3", "-I"}
)
