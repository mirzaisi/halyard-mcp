//go:build !windows

package appshell

import "errors"

// findProcs is not available here: the window cannot tell a daemon of this
// install that does not answer from another program, so it never ends one.
func findProcs(string) ([]Proc, bool) { return nil, false }

func killProc(string, Proc) error {
	return errors.New("ending the daemon is not available on this system")
}
