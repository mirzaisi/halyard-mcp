//go:build windows

package setup

import (
	"testing"

	"golang.org/x/sys/windows"
)

// windowsArgs must quote like the Windows runtime's own EscapeArg, which
// follows the CommandLineToArgvW rules Task Scheduler's process start uses.
func TestWindowsArgsMatchesEscapeArg(t *testing.T) {
	for _, a := range []string{"", "a", "a b", `a\`, `a b\`, `a\\b`, `"`, `a"b`, `a\"b`, `\\server\share\x y`, "t\tab", `C:\Program Files\Halyard\`} {
		if got, want := windowsArgs([]string{a}), windows.EscapeArg(a); got != want {
			t.Errorf("%q: got %s, want %s", a, got, want)
		}
	}
}
