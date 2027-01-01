//go:build !windows

package installtest

import (
	"os"
	"path/filepath"
	"testing"
)

// denyWrite makes dir read-only for its owner. Root ignores the mode, so
// the case is skipped there.
func denyWrite(t *testing.T, dir string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root: file modes do not restrict writes")
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	probe := filepath.Join(dir, "write-probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err == nil {
		_ = os.Remove(probe)
		t.Fatal("the folder is still writable; the case cannot be shown here")
	}
}
