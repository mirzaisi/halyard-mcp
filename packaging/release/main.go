// Command release builds the Windows release zip: halyard.exe,
// halyard-daemon.exe and halyard-mcp.exe in a bin folder, with LICENSE,
// THIRD_PARTY_NOTICES.md and a short README.txt. When Inno Setup's compiler
// (ISCC.exe, Inno Setup 6.7 or later) is on this PC it also builds the
// setup, Halyard-Setup-<version>.exe, from the same files and
// packaging/windows/halyard.iss, and a copy of it named Halyard-Setup.exe,
// so that one fixed address (releases/latest/download/Halyard-Setup.exe)
// always gives the newest setup. SHA256SUMS.txt next to them lists all three.
// It publishes nothing and writes nothing into the repository.
//
//	go run ./packaging/release -version 0.1.0 [-out <folder outside the repository>] [-iscc <ISCC.exe>|none]
//
// For packaging/installtest, -setup-bin <folder> builds only the setup from
// the three programs in that folder (nothing is compiled, no zip, no sums),
// and -test-id <id> gives that setup its own app id and name and keeps its
// shortcuts inside the install folder.
//
// The programs are built as docs/PACKAGING.md says: CGO_ENABLED=0,
// GOOS=windows, GOARCH=amd64, -trimpath, the version stamped into each
// program, the window with -tags production; the window and the background
// program with -H windowsgui (neither opens a console), all three with the
// logo as their icon (icon.go). Set
// SOURCE_DATE_EPOCH to give every file in the zip that time
// (https://reproducible-builds.org/specs/source-date-epoch/).
//
// The zip holds one folder, Halyard. The programs find their data folder
// from their own place (internal/paths): Halyard\bin\halyard-daemon.exe
// keeps the archive in Halyard\data, so the programs must stay in bin.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"halyard/assets"
)

//go:embed README.txt
var readmeTemplate string

// Root is the one folder in the zip.
const Root = "Halyard"

// SumsFile is the checksum list written next to the zip (sha256sum format).
const SumsFile = "SHA256SUMS.txt"

type program struct {
	name, pkg, tags string
	gui             bool
}

var programs = []program{
	{"halyard", "./app/window", "production", true},
	// no console: as a console program, Task Scheduler gave it a terminal
	// window at every sign-in, and closing that window ended Halyard
	{"halyard-daemon", "./cmd/halyard-daemon", "", true},
	{"halyard-mcp", "./cmd/halyard-mcp", "", false},
}

// Entries are the files in the zip, in their order (folders end in /).
var Entries = []string{
	Root + "/",
	Root + "/README.txt",
	Root + "/LICENSE",
	Root + "/THIRD_PARTY_NOTICES.md",
	Root + "/bin/",
	Root + "/bin/halyard.exe",
	Root + "/bin/halyard-daemon.exe",
	Root + "/bin/halyard-mcp.exe",
}

var versionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)

// ZipName is the file name of the zip for a version.
func ZipName(version string) string { return "halyard-" + version + "-windows-x64.zip" }

// SetupName is the file name of the Windows setup for a version.
func SetupName(version string) string { return "Halyard-Setup-" + version + ".exe" }

// LatestSetupName is the copy of the setup without a version in its name,
// for the README's fixed download address. Halyard's Update button keeps
// using SetupName, whose name and signature carry the version.
const LatestSetupName = "Halyard-Setup.exe"

// SetupScript is the Inno Setup script, relative to the repository.
var SetupScript = filepath.Join("packaging", "windows", "halyard.iss")

var testIDRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`)

// compiler runs ISCC with args.
type compiler func(iscc string, args []string) error

// builder compiles one program to out.
type builder func(repo, out string, p program, version string) error

type options struct {
	version  string
	repo     string
	out      string
	date     time.Time
	build    builder
	iscc     string // ISCC.exe; "" builds no setup
	compile  compiler
	setupBin string // build only the setup, from the programs in this folder
	testID   string // a setup for packaging/installtest
}

type result struct {
	zip, sums string
	size      int64
	sha256    string
	setup     string // "" when no setup was built
	setupSize int64
	setupSum  string
	latest    string // the copy named LatestSetupName, "" when none
}

func main() {
	version := flag.String("version", "", "release version, for example 0.1.0 (required)")
	out := flag.String("out", filepath.Join(os.TempDir(), "halyard-release"), "folder for the zip and SHA256SUMS.txt; must be outside the repository")
	repo := flag.String("repo", "", "repository root (default: found from the current folder)")
	iscc := flag.String("iscc", "", `Inno Setup's ISCC.exe for the setup (default: found on this PC; "none": no setup)`)
	setupBin := flag.String("setup-bin", "", "build only the setup, from halyard.exe, halyard-daemon.exe and halyard-mcp.exe in this folder")
	testID := flag.String("test-id", "", "build a setup for packaging/installtest with this id")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "release: unexpected argument", flag.Arg(0))
		os.Exit(2)
	}
	date, err := sourceDate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(2)
	}
	if *repo == "" {
		if *repo, err = findRepo(); err != nil {
			fmt.Fprintln(os.Stderr, "release:", err)
			os.Exit(2)
		}
	}
	switch *iscc {
	case "none":
		*iscc = ""
	case "":
		if *iscc = findISCC(); *iscc == "" {
			if *setupBin != "" {
				fmt.Fprintln(os.Stderr, "release: -setup-bin needs Inno Setup's ISCC.exe; give -iscc")
				os.Exit(2)
			}
			fmt.Fprintln(os.Stderr, "release: Inno Setup's ISCC.exe was not found, so no setup is built (give -iscc)")
		}
	}
	r, err := run(options{version: *version, repo: *repo, out: *out, date: date, build: goBuild,
		iscc: *iscc, compile: runISCC, setupBin: *setupBin, testID: *testID})
	if err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
	if r.zip != "" {
		fmt.Printf("zip:     %s\nsize:    %d bytes\nsha256:  %s\n", r.zip, r.size, r.sha256)
	}
	if r.setup != "" {
		fmt.Printf("setup:   %s\nsize:    %d bytes\nsha256:  %s\n", r.setup, r.setupSize, r.setupSum)
	}
	if r.latest != "" {
		fmt.Printf("copy:    %s (the same setup, for the fixed download address)\n", r.latest)
	}
	if r.sums != "" {
		fmt.Printf("sums:    %s\n", r.sums)
	}
}

// findISCC looks for Inno Setup 6's compiler on PATH and in its usual
// places (per user and for all users). "" when it is not there.
func findISCC() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	if p, err := exec.LookPath("ISCC.exe"); err == nil {
		return p
	}
	var places []string
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		places = append(places, filepath.Join(d, "Programs", "Inno Setup 6", "ISCC.exe"))
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		if d := os.Getenv(env); d != "" {
			places = append(places, filepath.Join(d, "Inno Setup 6", "ISCC.exe"))
		}
	}
	for _, p := range places {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func runISCC(iscc string, args []string) error {
	cmd := exec.Command(iscc, args...)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v\n%s", err, b)
	}
	return nil
}

func sourceDate() (time.Time, error) {
	s := os.Getenv("SOURCE_DATE_EPOCH")
	if s == "" {
		return time.Now(), nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 315532800 { // a zip cannot hold a time before 1980
		return time.Time{}, fmt.Errorf("SOURCE_DATE_EPOCH %q is not a Unix time after 1980", s)
	}
	return time.Unix(n, 0), nil
}

// findRepo walks up from the current folder to the module's go.mod.
func findRepo() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if isRepo(dir) {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", errors.New("run this inside the repository, or give -repo")
		}
		dir = up
	}
}

func isRepo(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false
	}
	first, _, _ := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	return strings.TrimSpace(first) == "module halyard"
}

// inside reports whether path is dir or below it (both absolute). Windows
// file names ignore case, so the comparison does too.
func inside(path, dir string) bool {
	if runtime.GOOS == "windows" {
		path, dir = strings.ToLower(path), strings.ToLower(dir)
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// checkNotices refuses a release whose THIRD_PARTY_NOTICES.md does not cover
// what the window carries besides Go modules: every font file in app/ui/fonts
// (named by its path, with the SIL Open Font License text) and the Lucide icon
// shapes in app/ui/core.js (with the ISC License text).
func checkNotices(repo string) error {
	b, err := os.ReadFile(filepath.Join(repo, "THIRD_PARTY_NOTICES.md"))
	if err != nil {
		return err
	}
	notices := string(b)
	fonts, err := filepath.Glob(filepath.Join(repo, "app", "ui", "fonts", "*.woff2"))
	if err != nil {
		return err
	}
	var missing []string
	for _, f := range fonts {
		if name := "app/ui/fonts/" + filepath.Base(f); !strings.Contains(notices, name) {
			missing = append(missing, name)
		}
	}
	if len(fonts) > 0 && !strings.Contains(notices, "SIL Open Font License, Version 1.1") {
		missing = append(missing, "the SIL Open Font License text")
	}
	if core, err := os.ReadFile(filepath.Join(repo, "app", "ui", "core.js")); err == nil && strings.Contains(string(core), "Lucide") &&
		(!strings.Contains(notices, "Lucide") || !strings.Contains(notices, "ISC License")) {
		missing = append(missing, "the Lucide icons and the ISC License text")
	}
	if len(missing) > 0 {
		return fmt.Errorf("THIRD_PARTY_NOTICES.md does not cover what the window ships: %s", strings.Join(missing, ", "))
	}
	return nil
}

func run(o options) (result, error) {
	if !versionRE.MatchString(o.version) {
		return result{}, fmt.Errorf("version %q: use MAJOR.MINOR.PATCH, optionally with -suffix", o.version)
	}
	if o.testID != "" && !testIDRE.MatchString(o.testID) {
		return result{}, fmt.Errorf("test id %q: use 1 to 40 letters, digits and -", o.testID)
	}
	if o.setupBin != "" && o.iscc == "" {
		return result{}, errors.New("a setup alone needs Inno Setup's ISCC.exe")
	}
	repo, err := filepath.Abs(o.repo)
	if err != nil {
		return result{}, err
	}
	if !isRepo(repo) {
		return result{}, fmt.Errorf("%s holds no go.mod of module halyard", repo)
	}
	if err := checkNotices(repo); err != nil {
		return result{}, err
	}
	out, err := filepath.Abs(o.out)
	if err != nil {
		return result{}, err
	}
	refuse := fmt.Errorf("the output folder %s is inside the repository; built files never go there", out)
	if inside(out, repo) {
		return result{}, refuse
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return result{}, err
	}
	// The same check through links and junctions.
	realRepo, err1 := filepath.EvalSymlinks(repo)
	realOut, err2 := filepath.EvalSymlinks(out)
	if err1 != nil || err2 != nil {
		return result{}, errors.Join(err1, err2)
	}
	if inside(realOut, realRepo) {
		return result{}, refuse
	}
	stage, err := os.MkdirTemp(out, ".stage-")
	if err != nil {
		return result{}, err
	}
	defer os.RemoveAll(stage)

	files := map[string][]byte{}
	for _, p := range programs {
		exe := filepath.Join(stage, p.name+".exe")
		if o.setupBin != "" {
			exe = filepath.Join(o.setupBin, p.name+".exe")
		} else if err := o.build(repo, exe, p, o.version); err != nil {
			return result{}, fmt.Errorf("build %s: %w", p.name, err)
		}
		b, err := os.ReadFile(exe)
		if err != nil || len(b) == 0 {
			return result{}, fmt.Errorf("build %s: no program written (%v)", p.name, err)
		}
		files[Root+"/bin/"+p.name+".exe"] = b
	}
	for _, name := range []string{"LICENSE", "THIRD_PARTY_NOTICES.md"} {
		b, err := os.ReadFile(filepath.Join(repo, name))
		if err != nil {
			return result{}, err
		}
		files[Root+"/"+name] = b
	}
	files[Root+"/README.txt"] = readme(o.version)

	var r result
	if o.iscc != "" {
		setup, err := buildSetup(o, repo, stage, out, files)
		if err != nil {
			return result{}, err
		}
		b, err := os.ReadFile(setup)
		if err != nil {
			return result{}, err
		}
		sum := sha256.Sum256(b)
		r.setup, r.setupSize, r.setupSum = setup, int64(len(b)), hex.EncodeToString(sum[:])
	}
	if o.setupBin != "" {
		return r, nil
	}

	name := ZipName(o.version)
	zipPath := filepath.Join(out, name)
	tmp := filepath.Join(stage, name)
	if err := writeZip(tmp, files, o.date); err != nil {
		return result{}, err
	}
	b, err := os.ReadFile(tmp)
	if err != nil {
		return result{}, err
	}
	sum := sha256.Sum256(b)
	hexSum := hex.EncodeToString(sum[:])
	if err := os.Rename(tmp, zipPath); err != nil {
		return result{}, err
	}
	lines := hexSum + "  " + name + "\n"
	if r.setup != "" {
		sb, err := os.ReadFile(r.setup)
		if err != nil {
			return result{}, err
		}
		latest := filepath.Join(out, LatestSetupName)
		if err := os.WriteFile(latest, sb, 0o644); err != nil {
			return result{}, err
		}
		r.latest = latest
		lines += r.setupSum + "  " + filepath.Base(r.setup) + "\n"
		lines += r.setupSum + "  " + LatestSetupName + "\n"
	}
	sums := filepath.Join(out, SumsFile)
	if err := os.WriteFile(sums, []byte(lines), 0o644); err != nil {
		return result{}, err
	}
	r.zip, r.sums, r.size, r.sha256 = zipPath, sums, int64(len(b)), hexSum
	return r, nil
}

// buildSetup lays the zip's files out in stage, as the zip unpacks, and
// compiles the setup from them into out.
func buildSetup(o options, repo, stage, out string, files map[string][]byte) (string, error) {
	src := filepath.Join(stage, "setup", Root)
	for name, b := range files {
		p := filepath.Join(stage, "setup", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return "", err
		}
	}
	images := filepath.Join(stage, "setup", "images")
	if err := writeLogoImages(images); err != nil {
		return "", err
	}
	base := strings.TrimSuffix(SetupName(o.version), ".exe")
	numeric, _, _ := strings.Cut(o.version, "-")
	args := []string{"/Q",
		"/DAppVersion=" + o.version,
		"/DNumVersion=" + numeric,
		"/DSourceDir=" + src,
		"/DImageDir=" + images,
	}
	if o.testID != "" {
		args = append(args, "/DTestId="+o.testID)
	}
	args = append(args, "/O"+stage, "/F"+base, filepath.Join(repo, SetupScript))
	if err := o.compile(o.iscc, args); err != nil {
		return "", fmt.Errorf("setup: %w", err)
	}
	setup := filepath.Join(out, SetupName(o.version))
	if err := os.Rename(filepath.Join(stage, base+".exe"), setup); err != nil {
		return "", fmt.Errorf("setup: %w", err)
	}
	return setup, nil
}

// logoSizes are the logo pictures the setup shows: the small one at the top
// of its pages (two sizes, for the screen's scaling) and the large one on
// the last page.
var logoSizes = []int{64, 128, 256}

// writeLogoImages writes logo-<size>.png for each of logoSizes into dir,
// taken from the program icon (assets/halyard.ico, which holds the logo as
// PNG images), so the setup shows the same logo as the window.
func writeLogoImages(dir string) error {
	pngs, err := icoPNGs(assets.Icon)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, size := range logoSizes {
		b, ok := pngs[size]
		if !ok {
			return fmt.Errorf("assets/halyard.ico holds no %d-pixel image", size)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("logo-%d.png", size)), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// icoPNGs returns the PNG images in an ICO file by their width.
func icoPNGs(ico []byte) (map[int][]byte, error) {
	le := func(b []byte) int {
		n := 0
		for i := len(b) - 1; i >= 0; i-- {
			n = n<<8 | int(b[i])
		}
		return n
	}
	if len(ico) < 6 || le(ico[0:2]) != 0 || le(ico[2:4]) != 1 {
		return nil, errors.New("assets/halyard.ico is not an icon file")
	}
	out := map[int][]byte{}
	for i := 0; i < le(ico[4:6]); i++ {
		e := 6 + 16*i
		if e+16 > len(ico) {
			return nil, errors.New("assets/halyard.ico is cut short")
		}
		w, size, off := int(ico[e]), le(ico[e+8:e+12]), le(ico[e+12:e+16])
		if w == 0 {
			w = 256
		}
		if off < 0 || size < 8 || off+size > len(ico) {
			return nil, errors.New("assets/halyard.ico is cut short")
		}
		if b := ico[off : off+size]; bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
			out[w] = b
		}
	}
	return out, nil
}

// readme fills in the version and uses Windows line ends, for Notepad.
func readme(version string) []byte {
	s := strings.ReplaceAll(readmeTemplate, "\r\n", "\n")
	s = strings.ReplaceAll(s, "{{VERSION}}", version)
	return []byte(strings.ReplaceAll(s, "\n", "\r\n"))
}

func writeZip(path string, files map[string][]byte, date time.Time) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	for _, name := range Entries {
		h := &zip.FileHeader{Name: name, Modified: date, Method: zip.Deflate}
		if strings.HasSuffix(name, "/") {
			h.Method = zip.Store
			h.SetMode(os.ModeDir | 0o755)
		} else if strings.HasSuffix(name, ".exe") {
			h.SetMode(0o755)
		} else {
			h.SetMode(0o644)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			f.Close()
			return err
		}
		if strings.HasSuffix(name, "/") {
			continue
		}
		b, ok := files[name]
		if !ok {
			f.Close()
			return fmt.Errorf("zip: %s is missing", name)
		}
		if _, err := io.Copy(w, bytes.NewReader(b)); err != nil {
			f.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// goTool is the go command of the toolchain running this program.
func goTool() string {
	p := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return "go"
}

// buildEnv is the environment without anything that would change the
// target or the toolchain, plus the release settings.
func buildEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "GOOS", "GOARCH", "CGO_ENABLED", "GOFLAGS", "GOTOOLCHAIN", "GOAMD64":
			continue
		}
		if strings.HasPrefix(strings.ToUpper(k), "HALYARD_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "CGO_ENABLED=0", "GOOS=windows", "GOARCH=amd64", "GOTOOLCHAIN=local")
}

func goBuild(repo, out string, p program, version string) error {
	ld := "-s -w -X main.version=" + version
	if p.gui {
		ld += " -H windowsgui"
	}
	args := []string{"build", "-p", "2", "-trimpath"}
	if p.tags != "" {
		args = append(args, "-tags", p.tags)
	}
	args = append(args, "-ldflags", ld, "-o", out, p.pkg)
	done, err := withIcon(repo, p.pkg)
	if err != nil {
		return err
	}
	defer done()
	cmd := exec.Command(goTool(), args...)
	cmd.Dir = repo
	cmd.Env = buildEnv()
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v\n%s", err, b)
	}
	return nil
}
