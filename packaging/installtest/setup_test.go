package installtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/setup"
)

// The Windows setup, Halyard-Setup-<version>.exe (packaging/windows/halyard.iss),
// run silently (/VERYSILENT /SUPPRESSMSGBOXES /NORESTART) as the person of a
// world, never with a window on the screen.
//
// The setups here are built by packaging/release -setup-bin with -test-id:
// their own app id ("HalyardInstallTest-<id>", so the real install's entry in
// Installed apps is never touched), their Start menu and desktop shortcuts
// inside the install folder, and stand-in programs:
//
//   - new (newVersion): halyard.exe is the stub built as a window program (it
//     writes "halyard <args>" to the stub log and ends, without a window),
//     halyard-daemon.exe the stub, halyard-mcp.exe the new halyard-mcp;
//   - old (oldVersion): all three are the old halyard-mcp, which runs until its
//     input closes: a window, background program and AI app's server that can
//     be seen running and closed.
//
// The only thing outside the temporary folders is the setup's entry under
// HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\HalyardInstallTest-<id>_is1,
// which each test's uninstall removes (and its cleanup, if a test failed
// before that). The page look and the uninstall question with its tick box
// are left for a person: see docs/PACKAGING.md.

var (
	setupOnce          sync.Once
	setupNew, setupOld string // the two setups
	setupID            string // their test id
	stubGUI            string // the stub as a window program, named halyard.exe
	setupErr           error
	setupSkip          string
)

const uninstallRoot = `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\`

// needSetups builds the two test setups once, or skips without Inno Setup.
func needSetups(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("the setup is for Windows")
	}
	need(t)
	setupOnce.Do(buildSetups)
	if setupSkip != "" {
		t.Skip(setupSkip)
	}
	if setupErr != nil {
		t.Fatalf("building the setups: %v", setupErr)
	}
}

func buildSetups() {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	setupID = "it" + hex.EncodeToString(b)
	dir := filepath.Join(filepath.Dir(release), "setups")
	stubGUI = filepath.Join(dir, "stubgui", "halyard.exe")
	if setupErr = build(stubGUI, "halyard/packaging/installtest/stubapp", "stub", "", true); setupErr != nil {
		return
	}
	oldMCP := filepath.Join(oldRelease, "halyard-mcp.exe")
	bins := map[string]map[string]string{
		"new": {"halyard.exe": stubGUI, "halyard-daemon.exe": filepath.Join(stubDir, "halyard.exe"), "halyard-mcp.exe": filepath.Join(release, "halyard-mcp.exe")},
		"old": {"halyard.exe": oldMCP, "halyard-daemon.exe": oldMCP, "halyard-mcp.exe": oldMCP},
	}
	for _, v := range []struct {
		name, version string
		out           *string
	}{{"new", newVersion, &setupNew}, {"old", oldVersion, &setupOld}} {
		bin := filepath.Join(dir, v.name, "bin")
		for to, from := range bins[v.name] {
			if setupErr = copyFile(from, filepath.Join(bin, to)); setupErr != nil {
				return
			}
		}
		out := filepath.Join(dir, v.name, "out")
		if *v.out, setupErr = releaseSetup(bin, v.version, out); setupErr == errNoISCC {
			setupErr, setupSkip = nil, "Inno Setup's ISCC.exe is not on this PC"
			return
		} else if setupErr != nil {
			return
		}
	}
}

var errNoISCC = errors.New("no ISCC")

// releaseSetup builds a test setup of version from the programs in bin into
// out with packaging/release -setup-bin, and returns its path.
func releaseSetup(bin, version, out string) (string, error) {
	repo, _ := filepath.Abs(filepath.Join("..", ".."))
	cmd := exec.Command(goTool(), "run", "./packaging/release", "-version", version, "-out", out,
		"-setup-bin", bin, "-test-id", setupID)
	cmd.Dir = repo
	cmd.Env = append(cleanEnv(), "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOARCH="+runtime.GOARCH)
	b, err := cmd.CombinedOutput()
	if strings.Contains(string(b), "needs Inno Setup's ISCC.exe") {
		return "", errNoISCC
	}
	if err != nil {
		return "", &buildError{string(b), err}
	}
	return filepath.Join(out, "Halyard-Setup-"+version+".exe"), nil
}

// extraSetup builds one more test setup of version, with the same test id
// and the new programs.
func extraSetup(t *testing.T, version string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(release), "setups")
	p, err := releaseSetup(filepath.Join(dir, "new", "bin"), version, filepath.Join(dir, version, "out"))
	if err != nil {
		t.Fatalf("building the %s setup: %v", version, err)
	}
	return p
}

type buildError struct {
	out string
	err error
}

func (e *buildError) Error() string { return e.err.Error() + "\n" + e.out }

// setupWorld is a world for the setup: AI apps with other servers in their
// settings, and a cleanup that ends every program still running from the
// world's folders and removes a left-over Installed apps entry.
func setupWorld(t *testing.T) (*world, map[string][]byte) {
	t.Helper()
	needSetups(t)
	w := newWorld(t, "")
	t.Cleanup(func() {
		killUnder(w.base)
		if regVersion(t) != "" {
			_ = exec.Command("reg.exe", "delete", uninstallRoot+"HalyardInstallTest-"+setupID+"_is1", "/f").Run()
			t.Error("the Installed apps entry was still there at the end")
		}
	})
	orig := map[string][]byte{}
	for _, id := range scriptClients {
		c, _ := setup.ClientByID(id)
		p := c.Path(w.env)
		orig[p] = doc(c, "normal")
		writeFile(t, p, orig[p])
	}
	return w, orig
}

func (w *world) stubLog() string { return filepath.Join(w.base, "stub-calls.txt") }

func (w *world) setupEnv() []string {
	tmp := filepath.Join(w.base, "temp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		w.t.Fatal(err)
	}
	return append(w.personEnv(w.stubLog()), "TEMP="+tmp, "TMP="+tmp)
}

// runSetup runs a setup silently into the world's install folder and returns
// its exit code and log.
func (w *world) runSetup(exePath string, extra ...string) (int, string) {
	w.t.Helper()
	log := filepath.Join(w.base, "setup-"+time.Now().Format("150405.000000")+".log")
	args := append([]string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/DIR=" + w.root, "/LOG=" + log}, extra...)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exePath, args...)
	cmd.Env = w.setupEnv()
	cmd.Dir = w.env.Home
	err := cmd.Run()
	code := 0
	if xe, ok := err.(*exec.ExitError); ok {
		code = xe.ExitCode()
	} else if err != nil {
		w.t.Fatalf("%s: %v", filepath.Base(exePath), err)
	}
	b, _ := os.ReadFile(log)
	w.t.Logf("%s %s: exit %d", filepath.Base(exePath), strings.Join(extra, " "), code)
	return code, string(b)
}

// uninstall runs the setup's uninstaller silently, as Installed apps would,
// and waits until it has finished (it goes on from a copy in TEMP).
func (w *world) uninstall(extra ...string) string {
	w.t.Helper()
	log := filepath.Join(w.base, "uninstall.log")
	unins := filepath.Join(w.root, "uninstall", "unins000.exe")
	cmd := exec.Command(unins, append([]string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/LOG=" + log}, extra...)...)
	cmd.Env = w.setupEnv()
	cmd.Dir = w.env.Home
	if err := cmd.Run(); err != nil {
		w.t.Fatalf("uninstall: %v", err)
	}
	// the uninstaller's second phase runs from a copy in the world's TEMP and
	// still writes the log (the archive's part comes last) after its entry
	// and unins000.exe are gone: it has finished when nothing runs from there
	tmp := filepath.Join(w.base, "temp")
	for end := time.Now().Add(90 * time.Second); fileExists(unins) || regVersion(w.t) != "" || len(running(w.t, tmp)) > 0; {
		if time.Now().After(end) {
			w.t.Fatal("the uninstaller did not finish within 90 seconds")
		}
		time.Sleep(250 * time.Millisecond)
	}
	b, _ := os.ReadFile(log)
	return string(b)
}

// regVersion is the version in the test setup's Installed apps entry, "" when there is none.
func regVersion(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("reg.exe", "query", uninstallRoot+"HalyardInstallTest-"+setupID+"_is1", "/v", "DisplayVersion").Output()
	if err != nil {
		return ""
	}
	f := strings.Fields(string(out))
	return f[len(f)-1]
}

// running lists the programs that run from below dir (full paths).
func running(t *testing.T, dir string) []string {
	t.Helper()
	cmd := exec.Command(powershell(), "-NoProfile", "-NonInteractive", "-Command",
		`Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith($env:UNDER + '\', 'OrdinalIgnoreCase') } | ForEach-Object { $_.ExecutablePath }`)
	cmd.Env = append(os.Environ(), "UNDER="+dir)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("listing programs: %v", err)
	}
	return strings.Fields(strings.TrimSpace(string(out)))
}

// killUnder ends every program that runs from below dir.
func killUnder(dir string) {
	cmd := exec.Command(powershell(), "-NoProfile", "-NonInteractive", "-Command",
		`Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith($env:UNDER + '\', 'OrdinalIgnoreCase') } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`)
	cmd.Env = append(os.Environ(), "UNDER="+dir)
	_ = cmd.Run()
}

func powershell() string {
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}

// startFrom starts a program the way an AI app starts halyard-mcp: it runs
// until its input closes. done is closed when it has ended.
func (w *world) startFrom(path string) (io.WriteCloser, chan struct{}) {
	w.t.Helper()
	cmd := exec.Command(path)
	cmd.Env = w.personEnv(w.stubLog())
	in, err := cmd.StdinPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	w.t.Cleanup(func() { in.Close(); _ = cmd.Process.Kill(); <-done })
	return in, done
}

func ended(done chan struct{}, within time.Duration) bool {
	select {
	case <-done:
		return true
	case <-time.After(within):
		return false
	}
}

// sameFiles reports whether bin holds exactly the setup's programs from src.
func (w *world) binIs(src map[string]string) {
	w.t.Helper()
	for name, from := range src {
		if !bytes.Equal(readFile(w.t, filepath.Join(w.p.Bin, name)), readFile(w.t, from)) {
			w.t.Errorf("bin\\%s is not the expected program", name)
		}
	}
}

func newPrograms() map[string]string {
	return map[string]string{"halyard.exe": stubGUI, "halyard-daemon.exe": filepath.Join(stubDir, "halyard.exe"), "halyard-mcp.exe": filepath.Join(release, "halyard-mcp.exe")}
}

func oldPrograms() map[string]string {
	m := filepath.Join(oldRelease, "halyard-mcp.exe")
	return map[string]string{"halyard.exe": m, "halyard-daemon.exe": m, "halyard-mcp.exe": m}
}

func (w *world) unchanged(orig map[string][]byte) {
	w.t.Helper()
	for p, b := range orig {
		if !bytes.Equal(readFile(w.t, p), b) || len(backups(w.t, p)) != 0 {
			w.t.Errorf("%s was changed: the setup changes no other program's settings", p)
		}
	}
}

// calls are the programs started, without the setup's own hidden "halyard setup --json" (startTask).
func (w *world) calls() string {
	var out []string
	for _, c := range stubCalls(w.t, w.stubLog()) {
		if c != startTask {
			out = append(out, c)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

// startTask is how the setup brings an older start task up to date.
const startTask = "halyard setup --json"

func oldCopies(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "*.old-*"))
	return m
}

// A new install into an empty account, the same setup again with a desktop
// icon, an older setup refused, and an uninstall that keeps the archive.
func TestSetupFreshInstall(t *testing.T) {
	w, orig := setupWorld(t)
	if code, log := w.runSetup(setupNew); code != 0 {
		t.Fatalf("exit %d\n%s", code, log)
	}
	w.binIs(newPrograms())
	for _, name := range []string{"README.txt", "LICENSE", "THIRD_PARTY_NOTICES.md"} {
		if !fileExists(filepath.Join(w.root, name)) {
			t.Errorf("%s is missing", name)
		}
	}
	if first, _, _ := strings.Cut(string(readFile(t, filepath.Join(w.root, "README.txt"))), "\r\n"); first != "Halyard "+newVersion+" for Windows (64-bit)" {
		t.Errorf("README.txt starts %q", first)
	}
	title := "Halyard install test " + setupID
	if !fileExists(filepath.Join(w.root, "test-start-menu", title+".lnk")) {
		t.Error("no Start menu entry")
	}
	if fileExists(filepath.Join(w.root, "test-desktop", title+".lnk")) {
		t.Error("a desktop icon without the tick")
	}
	if v := regVersion(t); v != newVersion {
		t.Errorf("Installed apps shows version %q", v)
	}
	if fileExists(w.p.Data) {
		t.Error("the setup made the data folder; that is the programs' job")
	}
	if c := w.calls(); strings.Contains(c, "halyard") {
		t.Errorf("a silent install started a program:\n%s", c)
	}
	w.unchanged(orig)

	// Again, with the desktop icon: a repair that keeps everything.
	writeFile(t, filepath.Join(w.p.Data, "store.db"), []byte("made-up archive, must stay"))
	if code, log := w.runSetup(setupNew, "/DESKTOPICON=1"); code != 0 {
		t.Fatalf("second run: exit %d\n%s", code, log)
	}
	if !fileExists(filepath.Join(w.root, "test-desktop", title+".lnk")) {
		t.Error("/DESKTOPICON=1 made no desktop icon")
	}

	// An older setup is refused and changes nothing.
	code, log := w.runSetup(setupOld)
	if code == 0 || !strings.Contains(log, "A newer Halyard ("+newVersion+") is already on this computer") {
		t.Errorf("older setup: exit %d, log:\n%s", code, log)
	}
	w.binIs(newPrograms())
	if v := regVersion(t); v != newVersion {
		t.Errorf("after the refused downgrade Installed apps shows %q", v)
	}

	// Uninstall from Installed apps, keeping the archive.
	ulog := w.uninstall()
	if !strings.Contains(w.calls(), "halyard uninstall --quiet\n") {
		t.Errorf("the uninstaller did not run halyard uninstall:\n%s", w.calls())
	}
	for _, name := range []string{"bin", "uninstall", "test-start-menu", "test-desktop", "README.txt", "LICENSE"} {
		if fileExists(filepath.Join(w.root, name)) {
			t.Errorf("%s is left after the uninstall", name)
		}
	}
	if !bytes.Equal(readFile(t, filepath.Join(w.p.Data, "store.db")), []byte("made-up archive, must stay")) {
		t.Error("the archive was not kept")
	}
	if !strings.Contains(ulog, "The archive was kept.") {
		t.Errorf("uninstall log:\n%s", ulog)
	}
	w.unchanged(orig)
}

// Pre-release versions with numbers in them are compared as numbers: rc10
// is newer than rc9, so the rc10 setup updates an rc9 install and the rc9
// setup is refused over rc10 (before, rc10 counted as older by its text).
func TestSetupPreReleaseNumbers(t *testing.T) {
	w, _ := setupWorld(t)
	rc9, rc10 := extraSetup(t, "0.3.0-rc9"), extraSetup(t, "0.3.0-rc10")
	if code, log := w.runSetup(rc9); code != 0 {
		t.Fatalf("rc9: exit %d\n%s", code, log)
	}
	if code, log := w.runSetup(rc10); code != 0 || regVersion(t) != "0.3.0-rc10" {
		t.Fatalf("rc10 over rc9: exit %d, Installed apps shows %q\n%s", code, regVersion(t), log)
	}
	if code, log := w.runSetup(rc9); code == 0 || !strings.Contains(log, "A newer Halyard (0.3.0-rc10) is already on this computer") {
		t.Errorf("rc9 over rc10: exit %d, log:\n%s", code, log)
	}
	if v := regVersion(t); v != "0.3.0-rc10" {
		t.Errorf("after the refused rc9 Installed apps shows %q", v)
	}
	// the final release is newer than its pre-releases
	rel := extraSetup(t, "0.3.0")
	if code, log := w.runSetup(rel); code != 0 || regVersion(t) != "0.3.0" {
		t.Errorf("0.3.0 over 0.3.0-rc10: exit %d, Installed apps shows %q\n%s", code, regVersion(t), log)
	}
	w.uninstall()
}

// The setup over an install made by install.ps1 (the real zip), then
// install.ps1 over the setup's install, then uninstalling from Installed
// apps: the real halyard.exe removes its entries from the AI apps.
func TestSetupOverInstallScript(t *testing.T) {
	w, orig := setupWorld(t)
	if _, code := w.installScript(filepath.Dir(zipFile)); code != 0 {
		t.Fatalf("install.ps1: exit %d", code)
	}
	w.othersKept(orig)
	writeFile(t, filepath.Join(w.p.Data, "store.db"), []byte("made-up archive, must stay"))
	before := snapshot(t, orig)

	if code, log := w.runSetup(setupNew); code != 0 {
		t.Fatalf("setup over install.ps1: exit %d\n%s", code, log)
	}
	w.binIs(newPrograms())
	after := snapshot(t, orig)
	for p, b := range before {
		if !bytes.Equal(after[p], b) {
			t.Errorf("the setup changed %s", p)
		}
	}

	// The other way round: install.ps1 over the setup's install.
	out, code := w.installScript(filepath.Dir(zipFile))
	if code != 0 || !strings.Contains(out, "file(s) written") {
		t.Fatalf("install.ps1 over the setup: exit %d", code)
	}
	for _, name := range programs {
		if !bytes.Equal(readFile(t, filepath.Join(w.p.Bin, exe(name))), readFile(t, filepath.Join(release, exe(name)))) {
			t.Errorf("install.ps1 did not write bin\\%s", exe(name))
		}
	}

	w.uninstall()
	if fileExists(w.p.Bin) {
		t.Error("bin is left after the uninstall")
	}
	for p := range orig {
		b := readFile(t, p)
		if !bytes.Contains(b, []byte(otherToken)) {
			t.Errorf("%s lost the other server's entry", p)
		}
	}
	for _, id := range scriptClients {
		if st := w.scan(w.server())[id]; st.State == setup.StateRegistered {
			t.Errorf("%s still has Halyard's entry after the uninstall", id)
		}
	}
	if !strings.Contains(w.calls(), "schtasks /Delete") {
		t.Errorf("start at sign-in was not turned off:\n%s", w.calls())
	}
	if !bytes.Equal(readFile(t, filepath.Join(w.p.Data, "store.db")), []byte("made-up archive, must stay")) {
		t.Error("the archive was not kept")
	}
}

// Halyard's Update button: a silent update while the window and the
// background program run and an AI app runs halyard-mcp.exe. Then the next
// run tidies up, and an uninstall that deletes the archive while the AI app
// still runs halyard-mcp.exe.
func TestSetupSilentUpdateWhileRunning(t *testing.T) {
	w, orig := setupWorld(t)
	if code, log := w.runSetup(setupOld); code != 0 {
		t.Fatalf("old setup: exit %d\n%s", code, log)
	}
	w.binIs(oldPrograms())
	store := filepath.Join(w.p.Data, "store.db")
	writeFile(t, store, []byte("made-up archive, must stay"))

	_, windowDone := w.startFrom(filepath.Join(w.p.Bin, "halyard.exe"))
	_, daemonDone := w.startFrom(w.daemonPath())
	mcpIn, mcpDone := w.startFrom(w.mcpPath())
	// Every open chat session of an AI app runs a helper of its own.
	type helper struct {
		in   io.Closer
		done chan struct{}
	}
	var more []helper
	for range 15 {
		in, done := w.startFrom(w.mcpPath())
		more = append(more, helper{in, done})
	}
	time.Sleep(time.Second)

	code, log := w.runSetup(setupNew, "/UPDATE=1")
	if code != 0 {
		t.Fatalf("update: exit %d\n%s", code, log)
	}
	if !ended(windowDone, 20*time.Second) || !ended(daemonDone, 5*time.Second) {
		t.Error("the window or the background program from the install folder still runs")
	}
	if ended(mcpDone, 0) {
		t.Error("the AI app's halyard-mcp was stopped")
	}
	for i, h := range more {
		if ended(h.done, 0) {
			t.Errorf("helper %d of an open session was stopped", i+2)
		}
	}
	w.binIs(newPrograms())
	// A session opened now starts the new helper beside the 16 old ones.
	newIn, newDone := w.startFrom(w.mcpPath())
	time.Sleep(time.Second)
	if ended(newDone, 0) {
		t.Error("the new halyard-mcp did not keep running")
	}
	newIn.Close()
	ended(newDone, 20*time.Second)
	for _, h := range more {
		h.in.Close()
		ended(h.done, 20*time.Second)
	}
	if m := oldCopies(t, w.p.Bin); len(m) != 1 || !strings.Contains(filepath.Base(m[0]), "halyard-mcp.exe.old-") {
		t.Errorf("old copies: %v, want the running halyard-mcp.exe alone", m)
	}
	if !bytes.Equal(readFile(t, store), []byte("made-up archive, must stay")) {
		t.Error("the data folder was changed")
	}
	if !strings.Contains(log, "Reopen needed: To finish, quit your AI app completely and open it again.") {
		t.Errorf("the log does not ask to reopen the AI app:\n%s", log)
	}
	if !slices.Contains(stubCalls(t, w.stubLog()), startTask) {
		t.Error("the update did not bring the start task up to date")
	}
	// The background program started again (it was running), and the window
	// opened again (/UPDATE=1).
	if c := w.calls(); !strings.Contains(c, "halyard-daemon\n") || !strings.Contains(c, "\nhalyard\n") && !strings.HasPrefix(c, "halyard\n") {
		t.Errorf("stub calls:\n%s", c)
	}
	if v := regVersion(t); v != newVersion {
		t.Errorf("Installed apps shows %q", v)
	}
	w.unchanged(orig)

	// The AI app restarts: the next run removes the old copy and asks nothing.
	mcpIn.Close()
	if !ended(mcpDone, 20*time.Second) {
		t.Fatal("halyard-mcp did not stop after its input closed")
	}
	calls := w.calls()
	if code, log := w.runSetup(setupNew); code != 0 || strings.Contains(log, "Reopen needed") {
		t.Fatalf("run after the update: exit %d\n%s", code, log)
	}
	if m := oldCopies(t, w.p.Bin); len(m) != 0 {
		t.Errorf("old copies left: %v", m)
	}
	if w.calls() != calls {
		t.Errorf("a silent run without /UPDATE=1 started a program:\n%s", w.calls())
	}

	// Uninstall with the archive, while an AI app runs halyard-mcp.exe again.
	mcpIn, mcpDone = w.startFrom(w.mcpPath())
	time.Sleep(time.Second)
	ulog := w.uninstall("/DELETEARCHIVE=1")
	if fileExists(w.p.Data) || !strings.Contains(ulog, "Deleted the archive") {
		t.Errorf("the archive was not deleted:\n%s", ulog)
	}
	if ended(mcpDone, 0) {
		t.Error("the uninstaller stopped the AI app's halyard-mcp")
	}
	left, _ := os.ReadDir(w.p.Bin)
	if len(left) != 1 || !strings.HasPrefix(left[0].Name(), "halyard-mcp.exe.old-") {
		t.Errorf("bin after the uninstall: %v, want only the halyard-mcp.exe the AI app runs", left)
	}
	mcpIn.Close()
	ended(mcpDone, 20*time.Second)
	w.unchanged(orig)
}

// keepStarting stands in for the start task, which starts the background
// program again when it does not run (every 5 minutes; here at once, so every
// gap is hit): one at a time, until off says the task is gone. stop ends it
// and returns how many times it started the program and whether one still runs.
func (w *world) keepStarting(off func() bool) (stop func() (int, bool)) {
	quit, out := make(chan struct{}), make(chan struct{})
	n, alive := 0, false
	go func() {
		defer close(out)
		for {
			select {
			case <-quit:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if off() {
				continue
			}
			cmd := exec.Command(w.daemonPath())
			cmd.Env = w.personEnv(w.stubLog())
			in, err := cmd.StdinPipe()
			if err != nil || cmd.Start() != nil {
				continue // no program there at the moment
			}
			n++
			done := make(chan struct{})
			go func() { _ = cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-quit:
				alive = !ended(done, 2*time.Second)
				_ = cmd.Process.Kill()
				<-done
			}
			in.Close()
		}
	}()
	return func() (int, bool) { close(quit); <-out; return n, alive }
}

// The start task starts the background program again while the setup or the
// uninstaller works: an update still ends with the new programs and no old
// one running, and an uninstalled Halyard stays gone.
func TestSetupWhileTheTaskStartsTheDaemon(t *testing.T) {
	w, _ := setupWorld(t)
	if code, log := w.runSetup(setupOld); code != 0 {
		t.Fatalf("old setup: exit %d\n%s", code, log)
	}
	stop := w.keepStarting(func() bool { return false })
	time.Sleep(time.Second)
	code, log := w.runSetup(setupNew, "/UPDATE=1")
	n, alive := stop() // the new background program is a stand-in that ends at once
	if code != 0 {
		t.Fatalf("update: exit %d\n%s", code, log)
	}
	if n < 2 {
		t.Fatalf("the background program was started %d time(s): the gap was not tried", n)
	}
	if alive {
		t.Error("the old background program still runs after the update")
	}
	w.binIs(newPrograms())
	if m := oldCopies(t, w.p.Bin); len(m) != 0 {
		t.Errorf("old copies left: %v", m)
	}

	// Uninstall: a background program that keeps running once started.
	if err := copyFile(oldPrograms()["halyard-daemon.exe"], w.daemonPath()); err != nil {
		t.Fatal(err)
	}
	stop = w.keepStarting(func() bool { return strings.Contains(w.calls(), "halyard uninstall --quiet") })
	for end := time.Now().Add(60 * time.Second); len(running(t, w.p.Bin)) == 0; {
		if time.Now().After(end) {
			t.Fatal("the stand-in background program did not start")
		}
	}
	ulog := w.uninstall("/DELETEARCHIVE=1")
	// how often it came back between the two steps depends on the computer
	n, alive = stop()
	t.Logf("uninstall: started %d time(s)", n)
	if alive {
		t.Errorf("the background program still runs after the uninstall\n%s", ulog)
	}
	if fileExists(w.p.Bin) || fileExists(w.p.Data) {
		t.Errorf("the uninstall left %s or %s\n%s", w.p.Bin, w.p.Data, ulog)
	}
}

// A silent update that fails half way (a folder stands where LICENSE goes):
// non-zero exit, the old programs are back and work, nothing is left over.
func TestSetupFailedUpdate(t *testing.T) {
	w, _ := setupWorld(t)
	// An install as the zip leaves it: the old programs, with a window that
	// opens no window (the stub), and a README naming the old version.
	old := map[string]string{"halyard.exe": stubGUI, "halyard-daemon.exe": filepath.Join(oldRelease, "halyard-mcp.exe"), "halyard-mcp.exe": filepath.Join(oldRelease, "halyard-mcp.exe")}
	for name, from := range old {
		if err := copyFile(from, filepath.Join(w.p.Bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(w.root, "README.txt"), []byte("Halyard "+oldVersion+" for Windows (64-bit)\r\n"))
	writeFile(t, filepath.Join(w.root, "LICENSE", "in-the-way.txt"), []byte("x"))
	store := filepath.Join(w.p.Data, "store.db")
	writeFile(t, store, []byte("made-up archive, must stay"))
	_, daemonDone := w.startFrom(w.daemonPath())
	time.Sleep(time.Second)

	code, log := w.runSetup(setupNew, "/UPDATE=1")
	if code == 0 {
		t.Fatalf("exit 0 for a failed update\n%s", log)
	}
	if !ended(daemonDone, 20*time.Second) {
		t.Error("the background program was not closed for the update")
	}
	w.binIs(old)
	if m := oldCopies(t, w.p.Bin); len(m) != 0 {
		t.Errorf("left over: %v", m)
	}
	if !strings.Contains(log, "putting the old programs back") {
		t.Errorf("log:\n%s", log)
	}
	// The old background program runs again, from the old file.
	found := false
	for end := time.Now().Add(10 * time.Second); !found && time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
		for _, p := range running(t, w.p.Bin) {
			found = found || strings.EqualFold(p, w.daemonPath())
		}
	}
	if !found {
		t.Error("the old background program was not started again")
	}
	if !bytes.Equal(readFile(t, store), []byte("made-up archive, must stay")) {
		t.Error("the data folder was changed")
	}
	if v := regVersion(t); v != "" {
		t.Errorf("a failed first setup left an Installed apps entry (%s)", v)
	}
}

// The release built by packaging/release holds the setup next to the zip,
// listed in SHA256SUMS.txt, when Inno Setup is on this PC.
func TestReleaseHasSetup(t *testing.T) {
	needSetups(t)
	sums := string(readFile(t, sumsFile))
	name := "Halyard-Setup-" + newVersion + ".exe"
	if !strings.Contains(sums, "  "+name+"\n") {
		t.Fatalf("SHA256SUMS.txt does not list %s:\n%s", name, sums)
	}
	b := readFile(t, filepath.Join(filepath.Dir(zipFile), name))
	if len(b) < 1<<20 || string(b[:2]) != "MZ" {
		t.Errorf("%s is no setup program (%d bytes)", name, len(b))
	}
}
