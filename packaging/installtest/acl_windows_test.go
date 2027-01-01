package installtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// denyWrite takes away the right to create or change files in dir (and
// below it) from everyone, with an explicit deny entry on that test folder
// only. Cleanup removes the entry again. It changes no system setting.
func denyWrite(t *testing.T, dir string) {
	t.Helper()
	const everyone = "*S-1-1-0"
	// Only the data rights: the generic W would also deny SYNCHRONIZE,
	// which blocks reading and starting programs too.
	out, err := exec.Command("icacls", dir, "/deny", everyone+":(OI)(CI)(WD,AD,WEA,WA)").CombinedOutput()
	if err != nil {
		t.Fatalf("icacls deny: %v %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("icacls", dir, "/remove:d", everyone).CombinedOutput(); err != nil {
			t.Errorf("icacls remove: %v %s", err, out)
		}
	})
	probe := filepath.Join(dir, "write-probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err == nil {
		_ = os.Remove(probe)
		t.Fatal("the folder is still writable; the case cannot be shown here")
	}
}
