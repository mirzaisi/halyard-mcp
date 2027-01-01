//go:build windows

package installtest

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// "Also delete my saved chats" in the uninstall (review-4 m9), silently with
// /DELETEARCHIVE=1: nothing is deleted while a background program of the
// install still runs; then data\ goes and a junction inside it is removed,
// not followed; the archive's keys (named by data\install-id, and the older
// name from the folder's path) leave Windows Credential Manager with it, and
// stay when the archive is kept. The keys here are made up, under names only
// this test's temporary folder can have.
func TestSetupUninstallDeletesArchiveSafely(t *testing.T) {
	w, orig := setupWorld(t)
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	names := []string{"store-" + id, "store-" + w.p.InstanceID}
	for _, n := range names {
		if err := keyring.Set("halyard", n, strings.Repeat("ab", 32)); err != nil {
			t.Skipf("Credential Manager cannot be used here: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, n := range names {
			_ = keyring.Delete("halyard", n)
		}
	})
	keys := func() (n int) {
		for _, name := range names {
			if _, err := keyring.Get("halyard", name); err == nil {
				n++
			}
		}
		return n
	}
	install := func() {
		t.Helper()
		if code, log := w.runSetup(setupNew); code != 0 {
			t.Fatalf("setup: exit %d\n%s", code, log)
		}
	}
	store := filepath.Join(w.p.Data, "store.db")
	outside := filepath.Join(w.base, "outside")
	keep := filepath.Join(outside, "keep.txt")

	install()
	writeFile(t, store, []byte("made-up archive"))
	writeFile(t, filepath.Join(w.p.Data, "install-id"), []byte(id+"\n"))
	writeFile(t, filepath.Join(w.p.Data, "media", "a.jpg"), []byte("made-up picture"))
	writeFile(t, keep, []byte("not Halyard's, must stay"))
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(w.p.Data, "media", "link"), outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}

	// A plain uninstall keeps the archive and its keys.
	if ulog := w.uninstall(); !strings.Contains(ulog, "The archive was kept.") || !fileExists(store) || keys() != 2 {
		t.Fatalf("plain uninstall: store %v, keys %d\n%s", fileExists(store), keys(), ulog)
	}

	// A background program of the install that did not end (a name the setup
	// does not close): the archive and its keys stay.
	install()
	daemon := filepath.Join(w.p.Bin, "halyard-daemon-test.exe")
	if err := copyFile(filepath.Join(oldRelease, exe("halyard-mcp")), daemon); err != nil {
		t.Fatal(err)
	}
	in, done := w.startFrom(daemon)
	time.Sleep(time.Second)
	ulog := w.uninstall("/DELETEARCHIVE=1")
	if !strings.Contains(ulog, "The archive was kept: Halyard's background program did not end.") || !fileExists(store) || keys() != 2 {
		t.Fatalf("with the background program running: store %v, keys %d\n%s", fileExists(store), keys(), ulog)
	}
	in.Close()
	if !ended(done, 20*time.Second) {
		t.Fatal("the stand-in background program did not end")
	}

	// It ended: the archive goes, the junction's target stays, the keys go.
	install()
	ulog = w.uninstall("/DELETEARCHIVE=1")
	if fileExists(w.p.Data) || !strings.Contains(ulog, "Deleted the archive") {
		t.Errorf("the archive was not deleted:\n%s", ulog)
	}
	if !strings.Contains(ulog, "A link inside the archive was removed, not followed") {
		t.Errorf("the junction is not in the log:\n%s", ulog)
	}
	if !bytes.Equal(readFile(t, keep), []byte("not Halyard's, must stay")) {
		t.Error("the uninstall deleted through a junction inside the archive")
	}
	if n := keys(); n != 0 {
		t.Errorf("%d of the archive's keys are still in Credential Manager:\n%s", n, ulog)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("the folder the junction pointed at: %v", err)
	}
	w.unchanged(orig)
}
