package installtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"halyard/internal/cli"
	"halyard/internal/paths"
	"halyard/internal/setup"
)

// autostartCalls are the commands the app runs to turn start at login on
// (the last one; on Windows only its start, the XML path differs) and off
// (the first one), for the real user of this process.
func autostartCalls(t *testing.T) (register, unregister string) {
	t.Helper()
	e := setup.Env{OS: runtime.GOOS, Home: filepath.Join(os.TempDir(), "h"), User: "u", UID: os.Getuid(),
		AppData: filepath.Join(os.TempDir(), "r"), LocalAppData: filepath.Join(os.TempDir(), "l")}
	a, err := setup.AutostartFor(e, filepath.Join(os.TempDir(), "bin", exe("halyard-daemon")), nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := a.Register[len(a.Register)-1]
	if runtime.GOOS == "windows" {
		reg = reg[:4] // schtasks /Create /TN \Halyard\Daemon
	}
	return strings.Join(reg, " "), strings.Join(a.Unregister[0], " ")
}

// The v0.1.0 package as a person gets it: the zip from packaging/release,
// checked against SHA256SUMS.txt and unpacked into an empty folder whose
// name has spaces and Turkish letters, under a temporary home. Then the
// real halyard.exe runs doctor and setup in JSON and in plain words, an MCP
// client (Go SDK, not a Claude client) starts halyard-mcp from each entry
// setup wrote, and `halyard uninstall` removes the entries and start at
// login while the archive stays byte for byte and still opens.
//
// The doctor's keychain check writes and deletes one throwaway item
// (service halyard-doctor) in this user's keychain, as it does for every
// person; the store's key stays in the test's in-memory keychain. Task
// Scheduler is never called: a stand-in named schtasks is first on PATH.
func TestZipInstall(t *testing.T) {
	need(t)
	if runtime.GOOS != "windows" {
		t.Skip("the v0.1.0 package is the Windows zip")
	}
	w := newWorld(t, "")

	// The download: checksum, then exactly the listed files.
	zb := readFile(t, zipFile)
	sum := sha256.Sum256(zb)
	// Its line comes first; the setup's line follows when Inno Setup was on the PC.
	if want := hex.EncodeToString(sum[:]) + "  " + filepath.Base(zipFile) + "\n"; !strings.HasPrefix(string(readFile(t, sumsFile)), want) {
		t.Fatalf("SHA256SUMS.txt %q, want it to start %q", readFile(t, sumsFile), want)
	}
	folder := filepath.Join(w.env.Home, "İndirilenler Ğüşİıöç", "Halyard sürüm 0.1")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unzip(zipFile, folder); err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(folder, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return err
	})
	sort.Strings(got)
	want := []string{"Halyard/LICENSE", "Halyard/README.txt", "Halyard/THIRD_PARTY_NOTICES.md",
		"Halyard/bin/halyard-daemon.exe", "Halyard/bin/halyard-mcp.exe", "Halyard/bin/halyard.exe"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("zip holds %q, want %q", got, want)
	}
	readme := string(readFile(t, filepath.Join(folder, "Halyard", "README.txt")))
	for _, s := range []string{"Halyard " + newVersion + " for Windows", "Get-FileHash", "certutil", "not signed", "Run anyway", "bin\\halyard.exe uninstall"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README.txt lacks %q", s)
		}
	}
	w.root = filepath.Join(folder, "Halyard")
	w.p = paths.At(w.root, "")
	w.detectAll()
	log := filepath.Join(w.base, "stub-calls.txt")

	if out, _, code := run(t, w.mcpPath(), "version"); code != 0 || strings.TrimSpace(out) != newVersion {
		t.Fatalf("halyard-mcp version: %d %q", code, out)
	}

	// Doctor before setup: JSON and plain words.
	out, errOut, code := w.app(log, "doctor", "--json")
	var r setup.Report
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("doctor --json: %v\n%s\n%s", err, out, errOut)
	}
	if code != 1 || r.OK || r.Schema != 1 {
		t.Fatalf("doctor before setup: exit %d %+v", code, r)
	}
	for id, fix := range map[string]string{"daemon": "start_daemon", "clients": "register_client", "autostart": "install_autostart"} {
		if c := check(r, id); c.Fix != fix || c.Advice == "" {
			t.Errorf("doctor before setup, %s: %+v", id, c)
		}
	}
	if c := check(r, "keychain"); c.Level != setup.LevelOK {
		t.Errorf("doctor, keychain: %+v", c)
	}
	out, _, code = w.app(log, "doctor")
	if code != 1 || !strings.Contains(out, "[fail] "+check(r, "daemon").Summary) || strings.Contains(out, "{") {
		t.Fatalf("doctor in plain words: exit %d\n%s", code, out)
	}

	// Setup: register every AI app found (an empty home has no .claude.json,
	// so Claude Code is named on its own), start at login; JSON, then plain.
	d := w.startDaemon()
	n := d.messages(t)
	out, errOut, code = w.app(log, "setup", "--register-detected", "--register", "claude-code", "--autostart", "on", "--json")
	var sr cli.SetupReport
	if err := json.Unmarshal([]byte(out), &sr); err != nil || code != 0 {
		t.Fatalf("setup --json: exit %d %v\n%s\n%s", code, err, out, errOut)
	}
	if len(sr.Changes) != len(w.clients()) || len(sr.Problems) != 0 || sr.Autostart != string(setup.AutostartInstalled) {
		t.Fatalf("setup: %+v", sr)
	}
	for _, st := range sr.Clients {
		if st.State != setup.StateRegistered && st.State != setup.StateUnsupported {
			t.Errorf("%s: %s after setup", st.ID, st.State)
		}
	}
	reg, unreg := autostartCalls(t)
	if calls := stubCalls(t, log); len(calls) != 1 || !strings.HasPrefix(calls[0], reg+" ") {
		t.Fatalf("start at login ran %q, want %q ...", calls, reg)
	}
	out, _, code = w.app(log, "setup")
	if code != 0 || strings.Contains(out, "changed ") || strings.Count(out, string(setup.StateRegistered)) < len(w.clients()) || !strings.Contains(out, "halyard-mcp.exe") {
		t.Fatalf("setup again, plain words: exit %d\n%s", code, out)
	}

	// Doctor after setup. Whether Task Scheduler has the task turned on is
	// not asked yet (docs/PACKAGING.md), so that check stays "unknown"
	// without a fix.
	out, _, code = w.app(log, "doctor", "--json")
	r = setup.Report{}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"daemon", "clients", "keychain"} {
		if c := check(r, id); c.Level != setup.LevelOK {
			t.Errorf("doctor after setup, %s: %+v", id, c)
		}
	}
	if c := check(r, "autostart"); c.Fix != "" {
		t.Errorf("doctor after setup, autostart: %+v", c)
	}
	if _, _, pcode := w.app(log, "doctor"); pcode != code {
		t.Errorf("doctor exit codes differ: plain %d, JSON %d", pcode, code)
	}
	t.Logf("doctor after setup (real webview and keychain probes): exit %d ok=%v", code, r.OK)

	// Every AI app starts the unpacked halyard-mcp from its entry.
	for _, c := range w.clients() {
		t.Run(c.ID, func(t *testing.T) {
			e := readEntry(t, c, c.Path(w.env))
			if e.Command != w.mcpPath() {
				t.Fatalf("entry: %+v", e)
			}
			s, _ := session(t, e)
			checkReads(t, s)
		})
	}
	if _, err := keyring.Get("halyard-doctor", "probe"); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("the doctor left its throwaway keychain item: %v", err)
	}

	// Uninstall: JSON, then again in plain words.
	d.stop()
	data := hashTree(t, w.p.Data)
	out, errOut, code = w.app(log, "uninstall", "--json")
	var ur struct {
		Removed     []setup.Result `json:"removed"`
		Skipped     []any          `json:"skipped"`
		ArchiveKept string         `json:"archive_kept"`
		Autostart   string         `json:"autostart"`
	}
	if err := json.Unmarshal([]byte(out), &ur); err != nil || code != 0 {
		t.Fatalf("uninstall --json: exit %d %v\n%s\n%s", code, err, out, errOut)
	}
	if len(ur.Removed) != len(w.clients()) || len(ur.Skipped) != 0 || ur.ArchiveKept != w.p.Data || ur.Autostart != "removed" {
		t.Fatalf("uninstall: %+v", ur)
	}
	if calls := stubCalls(t, log); calls[len(calls)-1] != unreg {
		t.Fatalf("turning off start at login ran %q, want %q", calls, unreg)
	}
	out, _, code = w.app(log, "uninstall")
	if code != 0 || strings.Contains(out, "removed from") || !strings.Contains(out, w.p.Data) {
		t.Fatalf("second uninstall, plain words: exit %d\n%s", code, out)
	}
	for id, st := range w.scan(w.server()) {
		if st.State == setup.StateRegistered {
			t.Errorf("%s still registered", id)
		}
	}
	if a := w.autostart(); fileExists(a.Path) {
		t.Errorf("autostart file still there: %s", a.Path)
	}
	if !sameTree(data, hashTree(t, w.p.Data)) {
		t.Fatal("uninstall changed the data folder")
	}

	// README.txt: then delete the bin folder. The archive stays and opens.
	if err := os.RemoveAll(w.p.Bin); err != nil {
		t.Fatal(err)
	}
	if !sameTree(data, hashTree(t, w.p.Data)) {
		t.Fatal("removing the programs changed the data folder")
	}
	d = w.startDaemon()
	if got := d.messages(t); got != n {
		t.Fatalf("messages after uninstall: %d, want %d", got, n)
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
