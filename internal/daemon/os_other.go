//go:build !windows

package daemon

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// SingleInstance takes an exclusive, non-blocking lock on the data folder's
// lock file. The lock dies with the process.
func SingleInstance(instanceID, lockPath string) (func(), error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("lock file held")
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// LowerCPUPriority lowers the scheduling priority a little.
func LowerCPUPriority() {
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 5)
}

func hideWindow(cmd *exec.Cmd) {}

var (
	pythonExe  = "python3"
	pythonArgs = []string{"-I"}
)
