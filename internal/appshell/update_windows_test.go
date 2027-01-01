package appshell

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// After an update, a halyard-mcp.exe.old-<n> that cannot be opened for
// writing is still run by an AI app: the window asks to close and open
// that app. One that is free, or none, asks nothing.
func TestOldMCPStillRunning(t *testing.T) {
	bin := t.TempDir()
	if oldMCPRunning(bin) {
		t.Fatal("nothing set aside, still asks")
	}
	old := filepath.Join(bin, "halyard-mcp.exe.old-638712345678901234")
	if err := os.WriteFile(old, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	if oldMCPRunning(bin) {
		t.Fatal("a free leftover counts as running")
	}
	// a running program's file: open, others may only read it
	p, _ := windows.UTF16PtrFromString(old)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !oldMCPRunning(bin) {
		t.Error("a running old halyard-mcp is not seen")
	}
	windows.CloseHandle(h)
	if oldMCPRunning("") {
		t.Error("no folder, still asks")
	}
}
