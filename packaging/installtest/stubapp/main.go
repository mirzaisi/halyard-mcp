// stubapp stands in for a program the install test must not run for real:
// the system tools `halyard setup --autostart` and `halyard uninstall` call
// (schtasks, launchctl, systemctl; the test puts copies with those names
// first on PATH). It appends one line, its own name and its arguments, to
// the file named by INSTALLTEST_STUB_LOG (default: stub-args.txt next to
// itself) and exits 0. It is never shipped.
package main

import (
	"os"
	"path/filepath"
	"strings"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	out := os.Getenv("INSTALLTEST_STUB_LOG")
	if out == "" {
		out = filepath.Join(filepath.Dir(exe), "stub-args.txt")
	}
	name := strings.TrimSuffix(filepath.Base(exe), ".exe")
	f, err := os.OpenFile(out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(1)
	}
	line := strings.Join(append([]string{name}, os.Args[1:]...), " ") + "\n"
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		os.Exit(1)
	}
	if err := f.Close(); err != nil {
		os.Exit(1)
	}
}
