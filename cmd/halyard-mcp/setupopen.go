package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"halyard/internal/card"
)

// windowOpener starts Halyard's own window program, halyard (halyard.exe on
// Windows), from the folder this program runs in, with --page=<page>. Never a
// path from outside: not from the card, the AI or the environment. The
// window runs as one instance: a window that is already open is brought to
// the front at that page, and a window that starts starts the background
// program too. Nothing else changes.
type windowOpener struct{}

// windowName is the window program's file name next to halyard-mcp.
func windowName() string {
	if runtime.GOOS == "windows" {
		return "halyard.exe"
	}
	return "halyard"
}

// windowPath is the window program next to this one: a regular file, not a
// link.
func windowPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	p := filepath.Join(filepath.Dir(exe), windowName())
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", errors.New("the window program is not a regular file")
	}
	return p, nil
}

func (o windowOpener) Open(page string) error { return o.start(page, true) }

// OpenQuiet starts the window at page without handing it the foreground.
func (o windowOpener) OpenQuiet(page string) error { return o.start(page, false) }

func (windowOpener) start(page string, foreground bool) error {
	if _, ok := card.WindowURL(page); !ok {
		return errors.New("unknown page")
	}
	p, err := windowPath()
	if err != nil {
		return err
	}
	// no shell: the path and one fixed flag, the window's own folder as its
	// working folder; stdin and stdout stay off (they are the AI app's MCP
	// connection), so nothing of this program's talk reaches the window
	cmd := exec.Command(p, card.PageArg+page)
	cmd.Dir = filepath.Dir(p)
	return startWindowAs(cmd, foreground && grantsForeground(cmd.Args))
}
