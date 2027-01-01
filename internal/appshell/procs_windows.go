//go:build windows

package appshell

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// findProcs lists the running processes whose program file is exactly exe
// (case-insensitive, as Windows compares paths). A process this user may not
// query is left out: it cannot be ours to restart anyway.
func findProcs(exe string) ([]Proc, bool) {
	pids := make([]uint32, 1024)
	for {
		var got uint32
		if err := windows.EnumProcesses(pids, &got); err != nil {
			return nil, false // not known: nothing is ended, nothing called foreign
		}
		if n := int(got / 4); n < len(pids) {
			pids = pids[:n]
			break
		}
		pids = make([]uint32, 2*len(pids)) // the list was full: ask with more room
	}
	want := filepath.Clean(exe)
	var out []Proc
	for _, pid := range pids {
		if pid == 0 {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil {
			continue
		}
		path, started, ok := imageOf(h)
		windows.CloseHandle(h)
		if ok && strings.EqualFold(filepath.Clean(path), want) {
			out = append(out, Proc{PID: int(pid), Started: started})
		}
	}
	return out, true
}

// imageOf is a process's program file and start time.
func imageOf(h windows.Handle) (string, time.Time, bool) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", time.Time{}, false
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return "", time.Time{}, false
	}
	return windows.UTF16ToString(buf[:n]), time.Unix(0, created.Nanoseconds()), true
}

var errNotOurs = errors.New("the process is not the daemon of this install any more")

// killProc ends p and waits until it ended, only if it still is the same
// process of exactly exe: its program file and its start time are checked
// again on the handle that ends it, so a process number Windows gave to
// another program meanwhile is never touched.
func killProc(exe string, p Proc) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(p.PID))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	path, started, ok := imageOf(h)
	if !ok || !strings.EqualFold(filepath.Clean(path), filepath.Clean(exe)) || !started.Equal(p.Started) {
		return errNotOurs
	}
	if err := windows.TerminateProcess(h, 1); err != nil {
		return err
	}
	if r, _ := windows.WaitForSingleObject(h, 10_000); r != windows.WAIT_OBJECT_0 {
		return errors.New("the process did not end")
	}
	return nil
}
