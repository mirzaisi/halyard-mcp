package draft

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestBareName(t *testing.T) {
	for name, want := range map[string]bool{
		"photo.jpg": true, "Report 2026.pdf": true, "": false, ".": false, "..": false,
		`sub\photo.jpg`: false, "sub/photo.jpg": false, `C:photo.jpg`: false, `C:\photo.jpg`: false, "/photo.jpg": false,
	} {
		if BareName(name) != want {
			t.Errorf("%q: %v", name, !want)
		}
	}
}

// Find looks only where ReadForDraft would read, within its bounds, and
// never follows a junction or enters a hidden, sensitive or forbidden folder.
func TestFind(t *testing.T) {
	root, o := rig(t)
	other := filepath.Join(filepath.Dir(root), "Pictures")
	o.Roots = append(o.Roots, other)
	for _, d := range []string{
		filepath.Join(root, "a", "b"), filepath.Join(root, ".hidden"), filepath.Join(root, "AppData"),
		filepath.Join(root, "1", "2", "3", "4", "5"), other, filepath.Join(root, "halyard-data"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(root, "a", "b", "Plan.pdf"), []byte("%PDF-1"))
	write(t, filepath.Join(other, "plan.pdf"), []byte("%PDF-2"))
	write(t, filepath.Join(root, ".hidden", "plan.pdf"), []byte("%PDF-3"))
	write(t, filepath.Join(root, "AppData", "plan.pdf"), []byte("%PDF-4"))
	write(t, filepath.Join(root, ".ssh", "plan.pdf"), []byte("%PDF-5"))
	write(t, filepath.Join(root, "1", "2", "3", "4", "plan.pdf"), []byte("%PDF-6"))      // 4 folders down: found
	write(t, filepath.Join(root, "1", "2", "3", "4", "5", "plan.pdf"), []byte("%PDF-7")) // 5: too deep
	write(t, filepath.Join(root, "halyard-data", "plan.pdf"), []byte("%PDF-8"))
	o.Forbidden = append(o.Forbidden, filepath.Join(root, "halyard-data")) // skipped even inside a root
	var got []string
	found, complete := Find(context.Background(), "plan.pdf", o)
	for _, f := range found {
		rel, _ := filepath.Rel(filepath.Dir(root), f.Path)
		got = append(got, filepath.ToSlash(rel))
		if f.Size != 6 || f.Modified.IsZero() {
			t.Errorf("%s: size %d, modified %v", rel, f.Size, f.Modified)
		}
	}
	slices.Sort(got)
	want := []string{"Documents/1/2/3/4/plan.pdf", "Pictures/plan.pdf"}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		want = append([]string{"Documents/1/2/3/4/plan.pdf", "Documents/a/b/Plan.pdf"}, "Pictures/plan.pdf")
	}
	if !complete || !slices.Equal(got, want) {
		t.Fatalf("found %v (complete %v), want %v", got, complete, want)
	}
	// names that are not bare, or not acceptable, find nothing
	for _, n := range []string{`a\b\Plan.pdf`, "a/b/Plan.pdf", ".hidden", ""} {
		if f, _ := Find(context.Background(), n, o); len(f) != 0 {
			t.Errorf("%q found %v", n, f)
		}
	}
	if runtime.GOOS == "windows" {
		// a folder with the hidden attribute is never entered
		hid := filepath.Join(root, "Secret stuff")
		_ = os.MkdirAll(hid, 0o700)
		write(t, filepath.Join(hid, "away.txt"), []byte("hidden"))
		if out, err := exec.Command("attrib", "+h", hid).CombinedOutput(); err != nil {
			t.Fatalf("attrib +h: %v %s", err, out)
		}
		if f, _ := Find(context.Background(), "away.txt", o); len(f) != 0 {
			t.Fatalf("entered a hidden folder: %v", f)
		}
		_ = exec.Command("attrib", "-h", hid).Run()
		_ = os.RemoveAll(hid)
	}
	// a junction to a folder outside is never entered
	if runtime.GOOS == "windows" {
		outside := filepath.Join(filepath.Dir(root), "elsewhere")
		_ = os.MkdirAll(outside, 0o700)
		write(t, filepath.Join(outside, "away.txt"), []byte("outside"))
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "jn"), outside).CombinedOutput(); err != nil {
			t.Logf("mklink /J: %v %s", err, out)
		} else if f, _ := Find(context.Background(), "away.txt", o); len(f) != 0 {
			t.Fatalf("followed a junction: %v", f)
		}
	}
}

// Find stops at FindMax matches and says it did not look everywhere.
func TestFindBounds(t *testing.T) {
	root, o := rig(t)
	for i := range FindMax + 2 {
		d := filepath.Join(root, "d"+strings.Repeat("x", i))
		_ = os.MkdirAll(d, 0o700)
		write(t, filepath.Join(d, "same.txt"), []byte("x"))
	}
	found, complete := Find(context.Background(), "same.txt", o)
	if len(found) != FindMax || complete {
		t.Fatalf("%d found, complete %v", len(found), complete)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if found, complete := Find(ctx, "same.txt", o); len(found) != 0 || complete {
		t.Fatalf("cancelled: %d found, complete %v", len(found), complete)
	}
}

// A file the person chose in the system's dialog may be outside the allowed
// folders; every other rule still holds.
func TestReadPicked(t *testing.T) {
	root, o := rig(t)
	outside := filepath.Join(filepath.Dir(root), "Elsewhere")
	for _, d := range []string{outside, filepath.Join(outside, ".ssh"), filepath.Join(outside, "AppData")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p := write(t, filepath.Join(outside, "photo.jpg"), samples["photo.jpg"])
	if runtime.GOOS == "windows" {
		// the temporary folder lies in AppData, a sensitive name anywhere in a picked path
		if _, _, err := ReadPicked(p, o); !errors.Is(err, ErrSensitive) {
			t.Fatalf("picked below AppData: %v", err)
		}
	}
	o.Unchecked = []string{filepath.Dir(root)}
	if _, _, err := ReadForDraft(p, o); !errors.Is(err, ErrOutsideRoots) {
		t.Fatalf("by name or path outside the folders: %v", err)
	}
	if name, data, err := ReadPicked(p, o); err != nil || name != "photo.jpg" || len(data) != len(samples["photo.jpg"]) {
		t.Fatalf("picked: %q %v", name, err)
	}
	for name, c := range map[string]struct {
		path string
		data []byte
		want error
	}{
		"ssh folder":     {filepath.Join(outside, ".ssh", "photo.jpg"), samples["photo.jpg"], ErrSensitive},
		"appdata folder": {filepath.Join(outside, "AppData", "photo.jpg"), samples["photo.jpg"], ErrSensitive},
		"key extension":  {filepath.Join(outside, "server.key"), []byte("x"), ErrSensitive},
		"secret name":    {filepath.Join(outside, ".env"), []byte("A=1"), ErrBadName},
		"credentials":    {filepath.Join(outside, "credentials.json"), []byte("{}"), ErrSecret},
		"private key":    {filepath.Join(outside, "notes.txt"), []byte("-----BEGIN RSA PRIVATE KEY-----\nx"), ErrSecret},
		"tool data":      {filepath.Join(o.Forbidden[0], "photo.jpg"), samples["photo.jpg"], ErrSensitive},
		"too large":      {filepath.Join(outside, "big.pdf"), make([]byte, MaxFileBytes+1), ErrTooLarge},
	} {
		write(t, c.path, c.data)
		if _, _, err := ReadPicked(c.path, o); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if runtime.GOOS == "windows" {
		if _, _, err := ReadPicked(`\\server\share\photo.jpg`, o); !errors.Is(err, ErrDevicePath) {
			t.Errorf("UNC: %v", err)
		}
		j := filepath.Join(filepath.Dir(root), "jn")
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", j, outside).CombinedOutput(); err != nil {
			t.Logf("mklink /J: %v %s", err, out)
		} else if _, _, err := ReadPicked(filepath.Join(j, "photo.jpg"), o); !errors.Is(err, ErrLink) {
			t.Errorf("through a junction: %v", err)
		}
	}
}
