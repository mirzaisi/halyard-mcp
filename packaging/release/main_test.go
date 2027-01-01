package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeBuild writes a small stand-in program and records what was asked.
func fakeBuild(got *[]string) builder {
	return func(repo, out string, p program, version string) error {
		*got = append(*got, p.name+" "+p.pkg+" "+p.tags+" "+version)
		return os.WriteFile(out, []byte("MZ "+p.name+" "+version), 0o755)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	r, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil || !isRepo(r) {
		t.Fatalf("repository root not found: %v", err)
	}
	return r
}

func TestZipLayoutAndChecksum(t *testing.T) {
	var built []string
	out := t.TempDir()
	date := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	r, err := run(options{version: "0.1.0", repo: repoRoot(t), out: out, date: date, build: fakeBuild(&built)})
	if err != nil {
		t.Fatal(err)
	}
	if len(built) != 3 || !strings.Contains(built[0], "./app/window production 0.1.0") {
		t.Fatalf("builds: %q", built)
	}
	if filepath.Base(r.zip) != "halyard-0.1.0-windows-x64.zip" {
		t.Fatalf("zip name %s", r.zip)
	}
	b, err := os.ReadFile(r.zip)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	sums, err := os.ReadFile(filepath.Join(out, SumsFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := hex.EncodeToString(sum[:]) + "  halyard-0.1.0-windows-x64.zip\n"; string(sums) != want || r.sha256 != hex.EncodeToString(sum[:]) || r.size != int64(len(b)) {
		t.Fatalf("SHA256SUMS.txt %q, want %q", sums, want)
	}
	left, _ := os.ReadDir(out)
	if len(left) != 2 {
		t.Fatalf("output folder holds more than the zip and the sums: %v", left)
	}

	zr, err := zip.OpenReader(r.zip)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) != len(Entries) {
		t.Fatalf("%d entries, want %d", len(zr.File), len(Entries))
	}
	for i, f := range zr.File {
		if f.Name != Entries[i] || strings.Contains(f.Name, `\`) {
			t.Fatalf("entry %d: %q, want %q", i, f.Name, Entries[i])
		}
		if !f.Modified.Equal(date) {
			t.Errorf("%s: time %v", f.Name, f.Modified)
		}
	}
	read := func(name string) string {
		f, err := zr.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		var sb strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := f.Read(buf)
			sb.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return sb.String()
	}
	if got := read("Halyard/bin/halyard-mcp.exe"); got != "MZ halyard-mcp 0.1.0" {
		t.Fatalf("program %q", got)
	}
	lic, _ := os.ReadFile(filepath.Join(repoRoot(t), "LICENSE"))
	if read("Halyard/LICENSE") != string(lic) {
		t.Fatal("LICENSE differs from the repository's")
	}
	txt := read("Halyard/README.txt")
	for _, want := range []string{
		"Halyard 0.1.0 for Windows",
		"Get-FileHash .\\halyard-0.1.0-windows-x64.zip -Algorithm SHA256",
		"certutil -hashfile halyard-0.1.0-windows-x64.zip SHA256",
		"not signed", "Run anyway", "keeps your\r\narchive", "not affiliated",
		"Halyard-Setup-0.1.0.exe", "Installed apps", "Also delete my\r\nsaved chats", "tag,\r\nv0.1.0.",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("README.txt lacks %q", want)
		}
	}
	if strings.Contains(txt, "{{") || strings.Contains(strings.ReplaceAll(txt, "\r\n", ""), "\n") {
		t.Error("README.txt has a placeholder left or a bare line feed")
	}
}

func TestRefusals(t *testing.T) {
	repo := repoRoot(t)
	var built []string
	for _, c := range []struct {
		name    string
		o       options
		wantErr string
	}{
		{"no version", options{repo: repo, out: t.TempDir()}, "version"},
		{"bad version", options{version: "v0.1", repo: repo, out: t.TempDir()}, "version"},
		{"path in version", options{version: "0.1.0-../x", repo: repo, out: t.TempDir()}, "version"},
		{"output in the repository", options{version: "0.1.0", repo: repo, out: filepath.Join(repo, "dist")}, "inside the repository"},
		{"output is the repository", options{version: "0.1.0", repo: repo, out: strings.ToUpper(repo[:1]) + repo[1:]}, "inside the repository"},
		{"not the repository", options{version: "0.1.0", repo: t.TempDir(), out: t.TempDir()}, "no go.mod"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.o.build = fakeBuild(&built)
			_, err := run(c.o)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err %v, want %q", err, c.wantErr)
			}
		})
	}
	if len(built) != 0 {
		t.Fatalf("something was built: %q", built)
	}
	if _, err := os.Stat(filepath.Join(repo, "dist")); err == nil {
		t.Fatal("a refused run created dist in the repository")
	}
}

func TestBuildEnvTargetsWindows(t *testing.T) {
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "386")
	t.Setenv("CGO_ENABLED", "1")
	t.Setenv("HALYARD_HOME", "x")
	env := strings.Join(buildEnv(), "\n") + "\n"
	for _, bad := range []string{"GOOS=linux\n", "GOARCH=386\n", "CGO_ENABLED=1\n", "HALYARD_HOME="} {
		if strings.Contains(env, bad) {
			t.Errorf("build environment keeps %q", bad)
		}
	}
	for _, want := range []string{"GOOS=windows\n", "GOARCH=amd64\n", "CGO_ENABLED=0\n", "GOTOOLCHAIN=local\n"} {
		if !strings.Contains(env, want) {
			t.Errorf("build environment lacks %q", want)
		}
	}
}

// A release is refused while THIRD_PARTY_NOTICES.md does not name a font or
// the icons the window carries; the repository's own file names them all.
func TestNoticesCoverTheWindowAssets(t *testing.T) {
	if err := checkNotices(repoRoot(t)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "app", "ui", "fonts"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"THIRD_PARTY_NOTICES.md":      "# Third-party notices\n",
		"app/ui/fonts/new-font.woff2": "wOF2",
		"app/ui/core.js":              "// Lucide icons (ISC)\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	err := checkNotices(dir)
	if err == nil || !strings.Contains(err.Error(), "app/ui/fonts/new-font.woff2") || !strings.Contains(err.Error(), "SIL Open Font License") || !strings.Contains(err.Error(), "Lucide") {
		t.Fatalf("err %v, want the font, its licence and the icons named", err)
	}
}

// fakeISCC stands in for Inno Setup's compiler: it checks what the setup is
// built from, records the arguments and writes the setup where ISCC would.
func fakeISCC(t *testing.T, got *[]string) compiler {
	return func(iscc string, args []string) error {
		*got = append(*got, iscc)
		*got = append(*got, args...)
		def := map[string]string{}
		var outDir, base string
		for _, a := range args {
			switch {
			case strings.HasPrefix(a, "/D"):
				k, v, _ := strings.Cut(a[2:], "=")
				def[k] = v
			case strings.HasPrefix(a, "/O"):
				outDir = a[2:]
			case strings.HasPrefix(a, "/F"):
				base = a[2:]
			}
		}
		for _, name := range []string{"README.txt", "LICENSE", "THIRD_PARTY_NOTICES.md", `bin\halyard.exe`, `bin\halyard-daemon.exe`, `bin\halyard-mcp.exe`} {
			if _, err := os.Stat(filepath.Join(def["SourceDir"], filepath.FromSlash(strings.ReplaceAll(name, `\`, "/")))); err != nil {
				t.Errorf("the setup's source lacks %s: %v", name, err)
			}
		}
		for _, size := range logoSizes {
			b, err := os.ReadFile(filepath.Join(def["ImageDir"], fmt.Sprintf("logo-%d.png", size)))
			if err != nil || !strings.HasPrefix(string(b), "\x89PNG") {
				t.Errorf("logo-%d.png: %v", size, err)
			}
		}
		return os.WriteFile(filepath.Join(outDir, base+".exe"), []byte("MZ setup "+def["AppVersion"]), 0o755)
	}
}

func TestSetupNextToZip(t *testing.T) {
	var built, compiled []string
	out := t.TempDir()
	r, err := run(options{version: "0.2.0-rc1", repo: repoRoot(t), out: out, date: time.Now(), build: fakeBuild(&built),
		iscc: `C:\fake\ISCC.exe`, compile: fakeISCC(t, &compiled)})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(r.setup) != "Halyard-Setup-0.2.0-rc1.exe" || filepath.Dir(r.setup) != out {
		t.Fatalf("setup %s", r.setup)
	}
	args := strings.Join(compiled, "\n") + "\n"
	for _, want := range []string{`C:\fake\ISCC.exe` + "\n", "/DAppVersion=0.2.0-rc1\n", "/DNumVersion=0.2.0\n", "/FHalyard-Setup-0.2.0-rc1\n",
		filepath.Join(repoRoot(t), "packaging", "windows", "halyard.iss") + "\n"} {
		if !strings.Contains(args, want) {
			t.Errorf("ISCC arguments lack %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "TestId") {
		t.Error("a release setup was built as a test setup")
	}
	b, _ := os.ReadFile(r.setup)
	sum := sha256.Sum256(b)
	zb, _ := os.ReadFile(r.zip)
	zsum := sha256.Sum256(zb)
	sums, _ := os.ReadFile(filepath.Join(out, SumsFile))
	want := hex.EncodeToString(zsum[:]) + "  halyard-0.2.0-rc1-windows-x64.zip\n" + hex.EncodeToString(sum[:]) + "  Halyard-Setup-0.2.0-rc1.exe\n" +
		hex.EncodeToString(sum[:]) + "  Halyard-Setup.exe\n"
	if string(sums) != want || r.setupSum != hex.EncodeToString(sum[:]) || r.setupSize != int64(len(b)) {
		t.Fatalf("SHA256SUMS.txt %q, want %q", sums, want)
	}
	// the copy without a version, for releases/latest/download/Halyard-Setup.exe
	if lb, err := os.ReadFile(filepath.Join(out, "Halyard-Setup.exe")); err != nil || !bytes.Equal(lb, b) || r.latest != filepath.Join(out, LatestSetupName) {
		t.Fatalf("Halyard-Setup.exe is not a copy of the setup (%v)", err)
	}
	if left, _ := os.ReadDir(out); len(left) != 4 {
		t.Fatalf("output folder: %v, want the zip, the setup, its copy and the sums", left)
	}
}

// -setup-bin: a setup alone from given programs, for the install test.
func TestSetupOnly(t *testing.T) {
	bin := t.TempDir()
	for _, p := range programs {
		if err := os.WriteFile(filepath.Join(bin, p.name+".exe"), []byte("MZ stand-in "+p.name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var built, compiled []string
	out := t.TempDir()
	r, err := run(options{version: "0.2.0", repo: repoRoot(t), out: out, date: time.Now(), build: fakeBuild(&built),
		iscc: "ISCC.exe", compile: fakeISCC(t, &compiled), setupBin: bin, testID: "ab12"})
	if err != nil {
		t.Fatal(err)
	}
	if len(built) != 0 {
		t.Errorf("programs were compiled: %q", built)
	}
	if !strings.Contains(strings.Join(compiled, " "), "/DTestId=ab12") {
		t.Errorf("no test id: %q", compiled)
	}
	if left, _ := os.ReadDir(out); len(left) != 1 || left[0].Name() != "Halyard-Setup-0.2.0.exe" || r.zip != "" || r.sums != "" {
		t.Fatalf("output folder: %v, want the setup alone", left)
	}

	for _, c := range []struct {
		name    string
		o       options
		wantErr string
	}{
		{"no compiler", options{version: "0.2.0", repo: repoRoot(t), out: t.TempDir(), setupBin: bin}, "ISCC"},
		{"bad test id", options{version: "0.2.0", repo: repoRoot(t), out: t.TempDir(), iscc: "ISCC.exe", setupBin: bin, testID: `a\b`}, "test id"},
		{"missing program", options{version: "0.2.0", repo: repoRoot(t), out: t.TempDir(), iscc: "ISCC.exe", setupBin: t.TempDir()}, "halyard"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.o.build, c.o.compile = fakeBuild(&built), fakeISCC(t, &compiled)
			if _, err := run(c.o); err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err %v, want %q", err, c.wantErr)
			}
		})
	}
}

// The setup shows the window's own logo: PNGs from assets/halyard.ico.
func TestLogoImages(t *testing.T) {
	dir := t.TempDir()
	if err := writeLogoImages(dir); err != nil {
		t.Fatal(err)
	}
	for _, size := range logoSizes {
		b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("logo-%d.png", size)))
		if err != nil {
			t.Fatal(err)
		}
		// The PNG header's width, bytes 16 to 19, big-endian.
		if len(b) < 24 || int(b[16])<<24|int(b[17])<<16|int(b[18])<<8|int(b[19]) != size {
			t.Errorf("logo-%d.png is not %d pixels wide", size, size)
		}
	}
	if _, err := icoPNGs([]byte("not an icon")); err == nil {
		t.Error("a file that is no icon was accepted")
	}
}

// packaging/windows/halyard.iss compiles with the real Inno Setup, when it
// is on this PC, into a Windows program (stand-in programs inside).
func TestSetupScriptCompiles(t *testing.T) {
	iscc := findISCC()
	if iscc == "" {
		t.Skip("Inno Setup's ISCC.exe is not on this PC")
	}
	bin := t.TempDir()
	for _, p := range programs {
		if err := os.WriteFile(filepath.Join(bin, p.name+".exe"), []byte("MZ stand-in "+p.name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"", "compiletest"} {
		out := t.TempDir()
		r, err := run(options{version: "0.2.0-rc1", repo: repoRoot(t), out: out, date: time.Now(), iscc: iscc, compile: runISCC, setupBin: bin, testID: id})
		if err != nil {
			t.Fatalf("test id %q: %v", id, err)
		}
		b, err := os.ReadFile(r.setup)
		if err != nil || len(b) < 100_000 || string(b[:2]) != "MZ" {
			t.Fatalf("test id %q: %s is no setup program (%d bytes, %v)", id, r.setup, len(b), err)
		}
	}
}
