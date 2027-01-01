package installtest

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"halyard/internal/setup"
)

// The install script (install.ps1 at the repository root) as an AI agent
// runs it for a person, but against a local release folder instead of
// GitHub (-Source) and without opening the window (-NoOpen). The person's
// home, AppData, LocalAppData and TEMP are temporary folders. The made-up
// person already uses Claude Desktop, Claude Code and Codex, each with
// another MCP server holding a made-up token.

// scriptClients are the AI apps the made-up person already uses.
var scriptClients = []string{"claude-desktop", "claude-code", "codex"}

func repoRoot(t *testing.T) string {
	t.Helper()
	r, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// scriptWorld is a world whose AI apps hold other servers. It returns the
// config files and their first contents.
func scriptWorld(t *testing.T) (*world, map[string][]byte) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("install.ps1 is for Windows")
	}
	need(t)
	w := newWorld(t, "")
	orig := map[string][]byte{}
	for _, id := range scriptClients {
		c, _ := setup.ClientByID(id)
		p := c.Path(w.env)
		orig[p] = doc(c, "normal")
		writeFile(t, p, orig[p])
	}
	return w, orig
}

// startMenu is the test's own Start menu folder: the person's is never touched.
func (w *world) startMenu() string {
	d := filepath.Join(w.base, "start-menu")
	if err := os.MkdirAll(d, 0o700); err != nil {
		w.t.Fatal(err)
	}
	return d
}

// installScript runs install.ps1 as the person of w and returns its output
// and exit code. TEMP must be empty again afterwards.
func (w *world) installScript(source string, extra ...string) (string, int) {
	w.t.Helper()
	tmp := filepath.Join(w.base, "temp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		w.t.Fatal(err)
	}
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	args := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", filepath.Join(repoRoot(w.t), "install.ps1"), "-Source", source, "-NoOpen",
		"-StartMenu", w.startMenu()}, extra...)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, ps, args...)
	cmd.Env = append(w.personEnv(filepath.Join(w.base, "stub-calls.txt")), "TEMP="+tmp, "TMP="+tmp)
	cmd.Dir = w.env.Home
	out, err := cmd.CombinedOutput()
	code := 0
	if xe, ok := err.(*exec.ExitError); ok {
		code = xe.ExitCode()
	} else if err != nil {
		w.t.Fatalf("install.ps1: %v\n%s", err, out)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		w.t.Errorf("install.ps1 left %d item(s) in TEMP, first %s", len(left), left[0].Name())
	}
	w.t.Logf("install.ps1 %s (exit %d):\n%s", filepath.Base(source), code, out)
	return string(out), code
}

// utf16le is s as Windows writes it in a shortcut.
func utf16le(s string) []byte {
	var b []byte
	for _, c := range []byte(s) {
		b = append(b, c, 0)
	}
	return b
}

// writeRelease makes a release folder: one zip holding files (zip entry
// name to content) and its SHA256SUMS.txt, as packaging/release writes it.
func writeRelease(t *testing.T, dir, version string, files map[string][]byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, b := range files {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	name := "halyard-" + version + "-windows-x64.zip"
	sum := sha256.Sum256(buf.Bytes())
	writeFile(t, filepath.Join(dir, name), buf.Bytes())
	writeFile(t, filepath.Join(dir, "SHA256SUMS.txt"), []byte(hex.EncodeToString(sum[:])+"  "+name+"\n"))
	return dir
}

// othersKept checks that every config still holds the other server and
// that its newest backup is the file as it was before Halyard.
func (w *world) othersKept(orig map[string][]byte) {
	w.t.Helper()
	for p, b := range orig {
		after := readFile(w.t, p)
		if !bytes.Contains(after, []byte(otherToken)) || !bytes.Contains(after, []byte("/opt/other/bin/other-server")) {
			w.t.Errorf("%s lost the other server's entry", p)
		}
		bk := backups(w.t, p)
		if len(bk) != 1 || !bytes.Equal(readFile(w.t, bk[0]), b) {
			w.t.Errorf("%s: want one backup equal to the old file, have %v", p, bk)
		}
	}
	for _, id := range scriptClients {
		if st := w.scan(w.server())[id]; st.State != setup.StateRegistered {
			w.t.Errorf("%s: state %s, want registered", id, st.State)
		}
	}
}

func snapshot(t *testing.T, files map[string][]byte) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for p := range files {
		out[p] = readFile(t, p)
		for _, b := range backups(t, p) {
			out[b] = readFile(t, b)
		}
	}
	return out
}

// Fresh install, then the same command again.
func TestInstallScriptFreshAndAgain(t *testing.T) {
	w, orig := scriptWorld(t)
	rel := filepath.Dir(zipFile)

	out, code := w.installScript(rel)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, name := range programs {
		if !bytes.Equal(readFile(t, filepath.Join(w.p.Bin, exe(name))), readFile(t, filepath.Join(release, exe(name)))) {
			t.Errorf("bin\\%s is not the released file", exe(name))
		}
	}
	if b := readFile(t, filepath.Join(w.startMenu(), "Halyard.lnk")); !bytes.Contains(b, []byte("halyard.exe")) && !bytes.Contains(b, utf16le("halyard.exe")) {
		t.Error("the Start menu entry does not open halyard.exe")
	}
	w.othersKept(orig)
	for _, want := range []string{"SHA-256 matches", "Halyard is in your Start menu", "added to Claude Desktop", "added to Claude Code", "added to ChatGPT desktop app and Codex",
		"Close and reopen Claude Desktop, Claude Code, ChatGPT desktop app and Codex", "scan the code", "Choose the chats"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if strings.Contains(out, otherToken) {
		t.Error("the output shows a settings file's content")
	}
	if _, err := os.Stat(w.p.Data); err == nil {
		t.Error("the script created the data folder; that is the window's job")
	}
	// The entries it wrote start halyard-mcp and read the allowed chat.
	w.startDaemon()
	for _, id := range scriptClients {
		c, _ := setup.ClientByID(id)
		sess, _ := session(t, readEntry(t, c, c.Path(w.env)))
		checkReads(t, sess)
	}

	before := snapshot(t, orig)
	out, code = w.installScript(rel)
	if code != 0 {
		t.Fatalf("second run: exit %d", code)
	}
	for _, want := range []string{"no file was changed", "already set up in Claude Desktop"} {
		if !strings.Contains(out, want) {
			t.Errorf("second run: output lacks %q", want)
		}
	}
	if strings.Contains(out, "Close and reopen") || strings.Contains(out, "added to") {
		t.Error("second run: claims a change")
	}
	after := snapshot(t, orig)
	if len(after) != len(before) {
		t.Errorf("second run: %d files and backups, before %d", len(after), len(before))
	}
	for p, b := range before {
		if !bytes.Equal(after[p], b) {
			t.Errorf("second run changed %s", p)
		}
	}
}

// A zip that does not match SHA256SUMS.txt changes nothing.
func TestInstallScriptWrongChecksum(t *testing.T) {
	w, orig := scriptWorld(t)
	bad := filepath.Join(w.base, "bad-release")
	zb := append(readFile(t, zipFile), 0) // one extra byte: still a zip, not the published one
	writeFile(t, filepath.Join(bad, filepath.Base(zipFile)), zb)
	writeFile(t, filepath.Join(bad, "SHA256SUMS.txt"), readFile(t, sumsFile))

	out, code := w.installScript(bad)
	if code == 0 {
		t.Fatal("exit 0 for a wrong checksum")
	}
	if !strings.Contains(out, "Halyard: stopped: halyard-0.2.0-installtest-windows-x64.zip does not match SHA256SUMS.txt") {
		t.Error("the output does not say that the checksum was wrong and nothing was installed")
	}
	if _, err := os.Stat(w.root); err == nil {
		t.Error("the install folder was created")
	}
	for p, b := range orig {
		if !bytes.Equal(readFile(t, p), b) || len(backups(t, p)) != 0 {
			t.Errorf("%s was touched", p)
		}
	}

	// A release folder whose SHA256SUMS.txt names no Windows zip.
	none := writeRelease(t, filepath.Join(w.base, "no-zip"), "9.9.9", map[string][]byte{"Halyard/README.txt": []byte("x")})
	writeFile(t, filepath.Join(none, "SHA256SUMS.txt"), []byte("0000  something-else.tar.gz\n"))
	if out, code := w.installScript(none); code == 0 || !strings.Contains(out, "Halyard: stopped: SHA256SUMS.txt in "+none+" does not name exactly one Windows zip") {
		t.Errorf("no zip in SHA256SUMS.txt: exit %d", code)
	}
}

// An update over a running Halyard: the background program from the install
// folder is closed, a halyard-mcp an AI app still runs is renamed instead,
// the data folder stays byte for byte, and the next run removes the old copy.
func TestInstallScriptUpdateOverRunning(t *testing.T) {
	w, orig := scriptWorld(t)
	// The older release. Its "background program" is a copy of halyard-mcp,
	// which runs until its input closes: a stand-in that never touches the
	// keychain or WhatsApp.
	oldMCP := readFile(t, filepath.Join(oldRelease, exe("halyard-mcp")))
	old := writeRelease(t, filepath.Join(w.base, "old-release"), "0.0.9", map[string][]byte{
		"Halyard/README.txt":             []byte("Halyard 0.0.9\n"),
		"Halyard/bin/halyard.exe":        readFile(t, filepath.Join(release, "halyard.exe")),
		"Halyard/bin/halyard-daemon.exe": oldMCP,
		"Halyard/bin/halyard-mcp.exe":    oldMCP,
		"Halyard/THIRD_PARTY_NOTICES.md": []byte("old notices\n"),
		"Halyard/LICENSE":                []byte("old licence\n"),
	})
	if _, code := w.installScript(old); code != 0 {
		t.Fatalf("old release: exit %d", code)
	}
	store := filepath.Join(w.p.Data, "store.db")
	writeFile(t, store, []byte("made-up archive, must stay"))

	// done is closed when the program has ended.
	start := func(bin string) (io.WriteCloser, chan struct{}) {
		cmd := exec.Command(bin)
		cmd.Env = w.personEnv(filepath.Join(w.base, "stub-calls.txt"))
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		t.Cleanup(func() { in.Close(); _ = cmd.Process.Kill(); <-done })
		return in, done
	}
	_, daemonDone := start(w.daemonPath())
	mcpIn, mcpDone := start(w.mcpPath())
	time.Sleep(time.Second)

	out, code := w.installScript(filepath.Dir(zipFile))
	if code != 0 {
		t.Fatalf("update: exit %d", code)
	}
	if !strings.Contains(out, "closing the Halyard window and background program") {
		t.Error("the output does not say that the background program was closed")
	}
	if !strings.Contains(out, "close and reopen your AI apps to use the new one") {
		t.Error("the output does not ask to reopen the AI apps that run the old halyard-mcp")
	}
	select {
	case <-daemonDone:
	case <-time.After(20 * time.Second):
		t.Error("the background program from the install folder still runs")
	}
	select {
	case <-mcpDone:
		t.Error("the AI app's halyard-mcp was stopped")
	default:
	}
	for _, name := range programs {
		if !bytes.Equal(readFile(t, filepath.Join(w.p.Bin, exe(name))), readFile(t, filepath.Join(release, exe(name)))) {
			t.Errorf("bin\\%s was not updated", exe(name))
		}
	}
	if m, _ := filepath.Glob(filepath.Join(w.p.Bin, "halyard-mcp.exe.old-*")); len(m) != 1 {
		t.Errorf("the running halyard-mcp.exe was not set aside: %v", m)
	}
	if !bytes.Equal(readFile(t, store), []byte("made-up archive, must stay")) {
		t.Error("the data folder was changed")
	}
	if strings.Contains(out, "added to") {
		t.Error("the update registered again although the entries were in place")
	}
	w.othersKept(orig)

	mcpIn.Close()
	select {
	case <-mcpDone:
	case <-time.After(20 * time.Second):
		t.Fatal("halyard-mcp did not stop after its input closed")
	}
	if out, code := w.installScript(filepath.Dir(zipFile)); code != 0 || !strings.Contains(out, "no file was changed") {
		t.Fatalf("run after the update: exit %d", code)
	}
	if m, _ := filepath.Glob(filepath.Join(w.p.Bin, "*.old-*")); len(m) != 0 {
		t.Errorf("old copies left: %v", m)
	}
}
