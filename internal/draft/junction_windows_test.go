//go:build windows

package draft

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A folder on the way swapped for a junction after the checks
// and before the open never yields bytes from outside the allowed folders.
func TestJunctionSwappedBeforeOpenIsRefused(t *testing.T) {
	base := t.TempDir()
	root, outside := filepath.Join(base, "root"), filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(root, "sub"), filepath.Join(outside, "sub")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "note.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "sub", "note.txt"), []byte("OUTSIDE SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	o := Options{Roots: []string{root}}
	if _, data, err := ReadForDraft(filepath.Join(root, "sub", "note.txt"), o); err != nil || string(data) != "inside" {
		t.Fatalf("plain read: %q %v", data, err)
	}
	swapped := false
	testHookBeforeOpen = func(string) {
		if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "sub-old")); err != nil {
			t.Errorf("rename: %v", err)
			return
		}
		out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "sub"), filepath.Join(outside, "sub")).CombinedOutput()
		if err != nil {
			t.Errorf("mklink: %v %s", err, out)
			return
		}
		swapped = true
	}
	defer func() { testHookBeforeOpen = nil }()
	_, data, err := ReadForDraft(filepath.Join(root, "sub", "note.txt"), o)
	if !swapped {
		t.Fatal("the junction was not swapped in")
	}
	if err == nil || strings.Contains(string(data), "OUTSIDE") {
		t.Fatalf("a junction swapped in before the open was followed: %q %v", data, err)
	}
}
