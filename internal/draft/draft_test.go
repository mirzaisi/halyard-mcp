package draft

// Tests adapted in part from Gybra/whatsapp-mcp at commit
// 6589b457981f6358adc256332fa877915bd14a23 (whatsapp-bridge/media_test.go,
// media_unix_test.go). Copyright (c) 2025 Luke Harries, Copyright (c) 2026
// Oreste Acacia. MIT License; see THIRD_PARTY_NOTICES.md.

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var samples = map[string][]byte{
	"photo.jpg":  append([]byte{0xff, 0xd8, 0xff, 0xe0}, "jpeg body"...),
	"photo.png":  append([]byte("\x89PNG\r\n\x1a\n"), "png body"...),
	"anim.gif":   []byte("GIF89a gif body"),
	"pic.webp":   []byte("RIFF\x10\x00\x00\x00WEBPVP8 body"),
	"clip.mp4":   []byte("\x00\x00\x00\x18ftypisom mp4 body"),
	"report.pdf": []byte("%PDF-1.7 report"),
	"notes.txt":  []byte("Release notes ✓\n"),
}

func TestFreezeSupportedTypes(t *testing.T) {
	want := map[string]string{"photo.jpg": "image/jpeg", "photo.png": "image/png", "anim.gif": "image/gif", "pic.webp": "image/webp",
		"clip.mp4": "video/mp4", "report.pdf": "application/pdf", "notes.txt": "text/plain"}
	for name, data := range samples {
		f, err := Freeze(name, data)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if f.MIME != want[name] || !bytes.Equal(f.Data, data) || len(f.SHA256) != 64 {
			t.Errorf("%s: %+v", name, f)
		}
		data[0] ^= 0xff // the frozen copy does not follow later changes
		if bytes.Equal(f.Data, data) {
			t.Errorf("%s: frozen data shares memory with the input", name)
		}
		data[0] ^= 0xff
	}
}

func TestFreezeRefusals(t *testing.T) {
	cases := map[string]struct {
		name string
		data []byte
		err  error
	}{
		"type mismatch":   {"photo.png", samples["photo.jpg"], ErrUnsupported},
		"exe":             {"tool.exe", []byte("MZ\x90\x00"), ErrUnsupported},
		"no extension":    {"README", []byte("text"), ErrUnsupported},
		"binary as text":  {"notes.txt", []byte("a\x00b"), ErrUnsupported},
		"empty":           {"notes.txt", nil, ErrUnsupported},
		"too large":       {"notes.txt", bytes.Repeat([]byte("a"), MaxFileBytes+1), ErrTooLarge},
		"private key":     {"notes.txt", []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc"), ErrSecret},
		"env file":        {".env", []byte("A=1"), ErrBadName},
		"env copy":        {".env.local", []byte("A=1"), ErrBadName},
		"credentials":     {"credentials.json", []byte("{}"), ErrSecret},
		"path in name":    {"..\\x.txt", []byte("a"), ErrBadName},
		"slash in name":   {"a/x.txt", []byte("a"), ErrBadName},
		"control char":    {"x\u0007.txt", []byte("a"), ErrBadName},
		"c1 control char": {"x\u0085.txt", []byte("a"), ErrBadName},
		"stream in name":  {"x.txt:hidden", []byte("a"), ErrBadName},
		"bidi override":   {"report‮gpj.pdf", []byte("%PDF-1.7"), ErrBadName},
		"zero width":      {"a​.txt", []byte("a"), ErrBadName},
		"hangul filler":   {"ㅤ.txt", []byte("a"), ErrBadName},
	}
	for what, c := range cases {
		if _, err := Freeze(c.name, c.data); !errors.Is(err, c.err) {
			t.Errorf("%s: got %v, want %v", what, err, c.err)
		}
	}
}

// rig makes an allowed root and a forbidden data folder in a temp dir.
func rig(t *testing.T) (root string, o Options) {
	t.Helper()
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	root = filepath.Join(base, "Documents")
	home := filepath.Join(base, "HalyardHome")
	for _, d := range []string{root, home, filepath.Join(root, ".ssh"), filepath.Join(root, "sub")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return root, Options{Roots: []string{root}, Forbidden: []string{home}}
}

func write(t *testing.T, p string, data []byte) string {
	t.Helper()
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadForDraftAccepts(t *testing.T) {
	root, o := rig(t)
	p := write(t, filepath.Join(root, "sub", "photo.jpg"), samples["photo.jpg"])
	name, data, err := ReadForDraft(p, o)
	if err != nil || name != "photo.jpg" || !bytes.Equal(data, samples["photo.jpg"]) {
		t.Fatalf("%q %v", name, err)
	}
}

func TestReadForDraftRefusals(t *testing.T) {
	root, o := rig(t)
	base := filepath.Dir(root)
	good := write(t, filepath.Join(root, "ok.txt"), []byte("hello"))
	write(t, filepath.Join(root, ".ssh", "notes.txt"), []byte("hello"))
	outside := write(t, filepath.Join(base, "outside.txt"), []byte("hello"))
	write(t, filepath.Join(base, "HalyardHome", "notes.txt"), []byte("hello"))
	write(t, filepath.Join(root, "id_rsa"), []byte("x"))
	write(t, filepath.Join(root, "server.pem"), []byte("x"))
	write(t, filepath.Join(root, "key.txt"), []byte("-----BEGIN RSA PRIVATE KEY-----\n"))
	big := filepath.Join(root, "big.txt")
	f, _ := os.Create(big)
	_ = f.Truncate(MaxFileBytes + 1)
	f.Close()

	cases := map[string]struct {
		path string
		err  error
	}{
		"relative":            {"ok.txt", ErrNotAbsolute},
		"traversal out":       {filepath.Join(root, "..", "outside.txt"), ErrOutsideRoots},
		"outside roots":       {outside, ErrOutsideRoots},
		"the root itself":     {root, ErrOutsideRoots},
		"sensitive dir":       {filepath.Join(root, ".ssh", "notes.txt"), ErrSensitive},
		"own data folder":     {filepath.Join(base, "HalyardHome", "notes.txt"), ErrSensitive},
		"key extension":       {filepath.Join(root, "server.pem"), ErrSensitive},
		"secret name":         {filepath.Join(root, "id_rsa"), ErrSecret},
		"private key content": {filepath.Join(root, "key.txt"), ErrSecret},
		"too large":           {big, ErrTooLarge},
		"directory":           {filepath.Join(root, "sub"), ErrNotRegular},
		"missing":             {filepath.Join(root, "nope.txt"), nil},
	}
	if runtime.GOOS == "windows" {
		cases["UNC"] = struct {
			path string
			err  error
		}{`\\server\share\Documents\ok.txt`, ErrDevicePath}
		cases["UNC localhost"] = struct {
			path string
			err  error
		}{`\\localhost\C$` + good[2:], ErrDevicePath}
		cases["device namespace"] = struct {
			path string
			err  error
		}{`\\.\` + good, ErrDevicePath}
		cases["long-path prefix"] = struct {
			path string
			err  error
		}{`\\?\` + good, ErrDevicePath}
		cases["NT prefix"] = struct {
			path string
			err  error
		}{`\??\` + good, ErrDevicePath}
		cases["alternate stream"] = struct {
			path string
			err  error
		}{good + ":secret", ErrStream}
		cases["default stream"] = struct {
			path string
			err  error
		}{good + "::$DATA", ErrStream}
		cases["device name"] = struct {
			path string
			err  error
		}{filepath.Join(root, "CON.txt"), ErrDevicePath}
		cases["device name nul"] = struct {
			path string
			err  error
		}{filepath.Join(root, "sub", "nul"), ErrDevicePath}
		cases["short name"] = struct {
			path string
			err  error
		}{filepath.Join(root, "SUBFOL~1", "ok.txt"), ErrShortName}
		cases["trailing dot"] = struct {
			path string
			err  error
		}{filepath.Join(root, "sub.", "ok.txt"), ErrShortName}
	}
	for what, c := range cases {
		_, _, err := ReadForDraft(c.path, o)
		if c.err == nil {
			if err == nil {
				t.Errorf("%s: accepted", what)
			}
			continue
		}
		if !errors.Is(err, c.err) {
			t.Errorf("%s: got %v, want %v", what, err, c.err)
		}
	}
}

func TestReadForDraftHardLink(t *testing.T) {
	root, o := rig(t)
	secret := write(t, filepath.Join(filepath.Dir(root), "outside-secret.txt"), []byte("secret"))
	link := filepath.Join(root, "innocent.txt")
	if err := os.Link(secret, link); err != nil {
		t.Skipf("hard links not supported here: %v", err)
	}
	if _, _, err := ReadForDraft(link, o); !errors.Is(err, ErrHardLink) {
		t.Fatalf("hard link to a file outside the roots: %v", err)
	}
}

func TestReadForDraftSymlink(t *testing.T) {
	root, o := rig(t)
	secret := write(t, filepath.Join(filepath.Dir(root), "outside-secret.txt"), []byte("secret"))
	link := filepath.Join(root, "innocent.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("symlinks need a privilege here: %v", err)
	}
	if _, _, err := ReadForDraft(link, o); !errors.Is(err, ErrLink) {
		t.Fatalf("symlink: %v", err)
	}
}

// A junction (no privilege needed on Windows) inside an allowed folder that
// points outside it must be refused, whatever lies behind it.
func TestReadForDraftJunction(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions are a Windows feature")
	}
	root, o := rig(t)
	target := filepath.Join(filepath.Dir(root), "elsewhere")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(target, "notes.txt"), []byte("secret"))
	j := filepath.Join(root, "jn")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", j, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	if _, _, err := ReadForDraft(filepath.Join(j, "notes.txt"), o); !errors.Is(err, ErrLink) {
		t.Fatalf("junction: %v", err)
	}
}

// An allowed root that is itself reached through a link is refused too: the
// checks walk every component from the volume down.
func TestReadForDraftRootBehindLink(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("uses a junction")
	}
	root, _ := rig(t)
	write(t, filepath.Join(root, "ok.txt"), []byte("hello"))
	alias := filepath.Join(filepath.Dir(root), "DocsAlias")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", alias, root).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	if _, _, err := ReadForDraft(filepath.Join(alias, "ok.txt"), Options{Roots: []string{alias}}); !errors.Is(err, ErrLink) {
		t.Fatalf("root behind a junction: %v", err)
	}
}

func TestDefaultRootsAreUserFolders(t *testing.T) {
	rs := DefaultRoots()
	if len(rs) < 4 {
		t.Fatalf("roots: %v", rs)
	}
	for _, r := range rs {
		if !filepath.IsAbs(r) || strings.Contains(strings.ToLower(r), "appdata") {
			t.Errorf("unexpected root %q", r)
		}
	}
}
