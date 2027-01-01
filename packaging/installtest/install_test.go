package installtest

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"halyard/internal/keystore"
	"halyard/internal/setup"
	"halyard/internal/tools"
)

// A made-up token in another server's entry: no message may ever show it.
const otherToken = "token-for-test-only-123"

// Fresh install: programs laid out, nothing set up yet. The doctor names
// every missing step, setup does them, and every client can then start
// halyard-mcp from its own config entry.
func TestFreshInstall(t *testing.T) {
	need(t)
	w := newWorld(t, "")
	w.detectAll()
	w.install(release)

	out, _, code := run(t, w.mcpPath(), "version")
	if code != 0 || strings.TrimSpace(out) != newVersion {
		t.Fatalf("halyard-mcp version: %d %q", code, out)
	}
	// The real daemon runs from the layout; a wrong argument stops it
	// before it takes the lock or touches the keychain.
	_, errOut, code := run(t, w.daemonPath(), "no-such-command")
	if code != 7 || !strings.Contains(errOut, "usage: halyard-daemon") {
		t.Fatalf("halyard-daemon usage: %d %q", code, errOut)
	}
	// It opens no console: a person could close that window, and Halyard with it.
	if runtime.GOOS == "windows" {
		f, err := pe.Open(w.daemonPath())
		if err != nil {
			t.Fatal(err)
		}
		h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
		f.Close()
		if !ok || h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
			t.Fatal("halyard-daemon.exe is a console program: Windows opens a terminal window for it at every sign-in")
		}
	}
	if _, err := os.Stat(filepath.Join(w.root, "data", "logs")); err != nil {
		t.Fatalf("the daemon did not resolve its data folder next to the programs: %v", err)
	}

	r := w.doctor()
	for id, fix := range map[string]string{"daemon": "start_daemon", "clients": "register_client", "autostart": "install_autostart"} {
		if c := check(r, id); c.Fix != fix || c.Advice == "" {
			t.Errorf("doctor before setup, %s: %+v", id, c)
		}
	}
	if r.OK {
		t.Error("doctor says OK while the daemon is not running")
	}

	// An AI app started before the daemon gets a plain message.
	s, _ := session(t, entry{Command: w.mcpPath()})
	if out, isErr := callTool(t, s, tools.Status, map[string]any{}); !isErr || !strings.Contains(out, "background program is not running") {
		t.Fatalf("status without daemon: %v %q", isErr, out)
	}
	_ = s.Close()

	w.startDaemon()
	res := w.registerAll(w.server())
	for id, r := range res {
		if !r.Changed || r.Backup != "" {
			t.Errorf("%s: first register should create the file without a backup: %+v", id, r)
		}
	}
	a := w.autostart()
	if changed, err := setup.WriteAutostart(a); err != nil || !changed {
		t.Fatalf("autostart: %v %v", changed, err)
	}
	// The commands that turn it on are only listed here, never run.
	want := setup.SystemdUnit // systemd finds the unit by name
	if runtime.GOOS != "linux" {
		want = a.Path
	}
	if len(a.Register) == 0 || len(a.Unregister) == 0 || !strings.Contains(strings.Join(a.Register[len(a.Register)-1], "\x00"), want) {
		t.Fatalf("autostart commands: %v %v", a.Register, a.Unregister)
	}

	r = w.doctor()
	if c := check(r, "clients"); c.Level != setup.LevelOK {
		t.Errorf("doctor after setup, clients: %+v", c)
	}
	if c := check(r, "daemon"); c.Level != setup.LevelOK {
		t.Errorf("doctor after setup, daemon: %+v", c)
	}
	if c := check(r, "autostart"); c.Fix != "" {
		t.Errorf("doctor after setup, autostart still asks for a fix: %+v", c)
	}
	if !r.OK {
		t.Errorf("doctor after setup not OK: %s", r.Text())
	}
	if _, err := r.JSON(); err != nil {
		t.Fatal(err)
	}

	for _, c := range w.clients() {
		t.Run(c.ID, func(t *testing.T) {
			e := readEntry(t, c, c.Path(w.env))
			if e.Command != w.mcpPath() || len(e.Env) != 0 {
				t.Fatalf("entry: %+v", e)
			}
			s, _ := session(t, e)
			checkReads(t, s)
		})
	}
}

// Running setup a second time writes nothing and makes no backup.
func TestSetupTwice(t *testing.T) {
	need(t)
	w := newWorld(t, "")
	w.detectAll()
	w.install(release)
	w.registerAll(w.server())
	a := w.autostart()
	if _, err := setup.WriteAutostart(a); err != nil {
		t.Fatal(err)
	}
	before := map[string][]byte{}
	for _, c := range w.clients() {
		before[c.ID] = readFile(t, c.Path(w.env))
	}
	for id, r := range w.registerAll(w.server()) {
		if r.Changed || r.Backup != "" {
			t.Errorf("%s: second register changed something: %+v", id, r)
		}
	}
	if changed, err := setup.WriteAutostart(a); err != nil || changed {
		t.Errorf("second autostart write: %v %v", changed, err)
	}
	for _, c := range w.clients() {
		p := c.Path(w.env)
		if !bytes.Equal(readFile(t, p), before[c.ID]) || len(backups(t, p)) != 0 || len(leftovers(t, p)) != 0 {
			t.Errorf("%s: file, backup or temporary file changed by the second run", c.ID)
		}
	}
}

// Upgrades: new programs over an existing data folder, entries from an
// older install place, and a plain archive from the read-only predecessor.
func TestUpgrade(t *testing.T) {
	need(t)
	t.Run("programs over existing data", func(t *testing.T) {
		w := newWorld(t, "")
		w.detectAll()
		w.install(oldRelease)
		d := w.startDaemon()
		n := d.messages(t)
		w.registerAll(w.server())
		if out, _, _ := run(t, w.mcpPath(), "version"); strings.TrimSpace(out) != oldVersion {
			t.Fatalf("old version: %q", out)
		}
		d.stop() // the installer replaces the programs while the daemon is stopped
		w.install(release)
		if out, _, _ := run(t, w.mcpPath(), "version"); strings.TrimSpace(out) != newVersion {
			t.Fatalf("new version: %q", out)
		}
		d = w.startDaemon() // same keychain entry, same store
		if got := d.messages(t); got != n {
			t.Fatalf("messages after upgrade: %d, want %d", got, n)
		}
		for id, r := range w.registerAll(w.server()) {
			if r.Changed {
				t.Errorf("%s: same install path, but the entry was rewritten", id)
			}
		}
		c, _ := setup.ClientByID("gemini-cli")
		s, _ := session(t, readEntry(t, c, c.Path(w.env)))
		checkReads(t, s)
	})

	t.Run("entries from an older install place", func(t *testing.T) {
		w := newWorld(t, "")
		w.detectAll()
		old := setup.Server{Name: setup.DefaultServerName, Command: filepath.Join(w.base, "old place", "bin", exe("halyard-mcp"))}
		w.registerAll(old)
		w.install(release)
		w.startDaemon()
		for id, st := range w.scan(w.server()) {
			if st.State != setup.StateOutdated && st.State != setup.StateUnsupported {
				t.Errorf("%s: %s, want outdated", id, st.State)
			}
		}
		if c := check(w.doctor(), "clients"); c.Fix != "register_client" {
			t.Errorf("doctor does not offer to update the entries: %+v", c)
		}
		for id, r := range w.registerAll(w.server()) {
			if !r.Changed || r.Backup == "" {
				t.Errorf("%s: update without change or backup: %+v", id, r)
			}
		}
		if c := check(w.doctor(), "clients"); c.Level != setup.LevelOK {
			t.Errorf("doctor after the update: %+v", c)
		}
		c, _ := setup.ClientByID("codex")
		s, _ := session(t, readEntry(t, c, c.Path(w.env)))
		checkReads(t, s)
	})

	t.Run("plain archive from the read-only version", func(t *testing.T) {
		w := newWorld(t, "")
		w.install(release)
		old := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte("made-up plain archive "), 200)...)
		writeFile(t, w.p.LegacyArchive, old)
		// The real daemon stops on this before it reads the keychain.
		_, errOut, code := run(t, w.daemonPath())
		if code != 4 || !strings.Contains(errOut, "plain archive.db") || !strings.Contains(errOut, "nothing was changed") {
			t.Fatalf("daemon with a plain archive: %d %q", code, errOut)
		}
		if !bytes.Equal(readFile(t, w.p.LegacyArchive), old) {
			t.Fatal("the plain archive was changed")
		}
		if _, err := os.Stat(w.p.Store); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("a store was created next to the plain archive: %v", err)
		}
		if c := check(w.doctor(), "plain_archive"); c.Level != setup.LevelFail || c.Fix != "migrate_archive" {
			t.Errorf("doctor: %+v", c)
		}
	})
}

// Interrupted setup: stopped after some clients, with a temporary file
// left by an edit that was cut off; an AI client killed mid-session; a
// program file copied only halfway.
func TestInterrupted(t *testing.T) {
	need(t)
	w := newWorld(t, "")
	w.detectAll()
	w.install(release)
	w.startDaemon()
	cs := w.clients()
	half := len(cs) / 2
	for _, c := range cs[:half] {
		if _, err := setup.Register(w.env, c, w.server(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	cut := cs[half]
	cutPath := cut.Path(w.env)
	stale := filepath.Join(filepath.Dir(cutPath), "."+filepath.Base(cutPath)+".halyard-tmp-123456")
	writeFile(t, stale, []byte(`{"mcpServers": {"halyard": {"comm`))

	for _, c := range cs {
		r, err := setup.Register(w.env, c, w.server(), time.Now())
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		done := false
		for _, d := range cs[:half] {
			done = done || d.ID == c.ID
		}
		if r.Changed == done {
			t.Errorf("%s: changed=%v after an interrupted run (already done: %v)", c.ID, r.Changed, done)
		}
	}
	for id, st := range w.scan(w.server()) {
		if st.State != setup.StateRegistered && st.State != setup.StateUnsupported {
			t.Errorf("%s: %s after the second run", id, st.State)
		}
	}
	if b := readFile(t, stale); !bytes.HasPrefix(b, []byte(`{"mcpServers"`)) {
		t.Error("the stale temporary file was rewritten")
	}
	t.Logf("a temporary file left by a cut-off edit stays in place: %s", filepath.Base(stale))

	// An AI app killed mid-session does not take the daemon with it.
	s, cmd := session(t, readEntry(t, cut, cutPath))
	checkReads(t, s)
	_ = cmd.Process.Kill()
	_ = s.Close()
	s2, _ := session(t, readEntry(t, cut, cutPath))
	checkReads(t, s2)
	// While an AI app runs halyard-mcp, Windows keeps the file locked: an
	// installer must close or wait for it (see docs/PACKAGING.md).
	_ = s2.Close()

	// A program file copied only halfway does not run; copying it again
	// (a repair or a new install) fixes it.
	full := readFile(t, w.mcpPath())
	if err := os.WriteFile(w.mcpPath(), full[:len(full)/2], 0o755); err != nil {
		t.Fatal(err)
	}
	cmd2 := exec.Command(w.mcpPath(), "version")
	cmd2.Env = cleanEnv()
	if err := cmd2.Run(); err == nil {
		t.Fatal("a half-copied program ran")
	}
	// Windows can keep the refused program's image mapped for a moment
	// ("a file with a user-mapped section open"), so the repair retries.
	var err error
	for i := 0; i < 40; i++ {
		if err = copyFile(filepath.Join(release, exe("halyard-mcp")), w.mcpPath()); err == nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if out, _, code := run(t, w.mcpPath(), "version"); code != 0 || strings.TrimSpace(out) != newVersion {
		t.Fatalf("after repair: %d %q", code, out)
	}
}

// Spaces, Turkish letters and an emoji in every folder: install, register,
// autostart, read through each client, uninstall.
func TestPathWithSpecialCharacters(t *testing.T) {
	need(t)
	w := newWorld(t, "Program Files Ğüşİıöç Çalışma 🚢 test")
	w.detectAll()
	w.install(release)
	w.startDaemon()
	w.registerAll(w.server())
	a := w.autostart()
	if _, err := setup.WriteAutostart(a); err != nil {
		t.Fatal(err)
	}
	if st, err := setup.CheckAutostart(a); err != nil || st != setup.AutostartInstalled {
		t.Fatalf("autostart: %v %v", st, err)
	}
	for _, c := range w.clients() {
		t.Run(c.ID, func(t *testing.T) {
			e := readEntry(t, c, c.Path(w.env))
			if e.Command != w.mcpPath() {
				t.Fatalf("entry command %q, want %q", e.Command, w.mcpPath())
			}
			s, _ := session(t, e)
			checkReads(t, s)
		})
	}
	rep := setup.UninstallClients(w.env, w.server(), w.p, time.Now())
	if len(rep.Skipped) != 0 || len(rep.Removed) != len(w.clients()) {
		t.Fatalf("uninstall: %+v", rep)
	}
	if _, err := setup.RemoveAutostart(a); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.p.Store); err != nil {
		t.Fatalf("archive gone after uninstall: %v", err)
	}
}

// No write rights: a client's folder, and the data folder.
func TestNoWriteRights(t *testing.T) {
	need(t)
	t.Run("client folder", func(t *testing.T) {
		w := newWorld(t, "")
		w.detectAll()
		w.install(release)
		c, _ := setup.ClientByID("cursor")
		p := c.Path(w.env)
		orig := jsonDoc(c, "normal")
		writeFile(t, p, orig)
		denyWrite(t, filepath.Dir(p))
		_, err := setup.Register(w.env, c, w.server(), time.Now())
		if err == nil {
			t.Fatal("register succeeded in a folder without write rights")
		}
		t.Logf("message: %v", err)
		var se *setup.Error
		if !errors.As(err, &se) || se.Key != setup.ErrNoWriteRights || strings.Contains(err.Error(), otherToken) {
			t.Fatalf("not the plain message: %v", err)
		}
		if !bytes.Equal(readFile(t, p), orig) || len(backups(t, p)) != 0 {
			t.Fatal("the file changed or got a backup")
		}
		// The other clients still work, and uninstall skips this one with a reason.
		for _, o := range w.clients() {
			if o.ID != c.ID {
				if _, err := setup.Register(w.env, o, w.server(), time.Now()); err != nil {
					t.Fatalf("%s: %v", o.ID, err)
				}
			}
		}
		rep := setup.UninstallClients(w.env, w.server(), w.p, time.Now())
		if len(rep.Removed) != len(w.clients())-1 {
			t.Errorf("uninstall removed %d entries, want %d: %+v", len(rep.Removed), len(w.clients())-1, rep)
		}
	})

	t.Run("data folder", func(t *testing.T) {
		w := newWorld(t, "")
		w.install(release)
		denyWrite(t, w.root)
		// The real daemon cannot create its data folder and stops before
		// the lock and the keychain.
		_, errOut, code := run(t, w.daemonPath())
		if code != 2 || !strings.Contains(errOut, "halyard-daemon:") {
			t.Fatalf("daemon without write rights: %d %q", code, errOut)
		}
		t.Logf("daemon says: %s", strings.TrimSpace(errOut))
		if c := check(w.doctor(), "daemon"); c.Level != setup.LevelFail {
			t.Errorf("doctor daemon: %+v", c)
		}
	})
}

type brokenKeychain struct{}

func (brokenKeychain) Get(string, string) (string, error) {
	return "", errors.New("the secret service is not running")
}
func (brokenKeychain) Set(string, string, string) error {
	return errors.New("the secret service is not running")
}

// Missing keychain: no key, no store, a clear message; the doctor fails
// the check with advice and no automatic fix. (The real daemon uses the
// real keychain, so this runs the daemon's own key code with a broken
// keychain instead.)
func TestMissingKeychain(t *testing.T) {
	need(t)
	w := newWorld(t, "")
	w.install(release)
	if _, err := keystore.MasterKey(brokenKeychain{}, w.p.InstanceID, false); err == nil || !strings.Contains(err.Error(), "keychain is not available") {
		t.Fatalf("broken keychain: %v", err)
	}
	if _, err := keystore.MasterKey(&keystore.Memory{}, w.p.InstanceID, true); err == nil || !strings.Contains(err.Error(), "refusing to create a new key") {
		t.Fatalf("store without its key: %v", err)
	}
	pr := setup.Probes{Keychain: func() error { return errors.New("the secret service is not running") }}
	r := setup.Doctor(setup.DoctorInput{Env: w.env, Paths: w.p, Server: w.server(), Daemon: w.daemonPath()}, pr)
	c := check(r, "keychain")
	if c.Level != setup.LevelFail || c.Advice == "" || c.Fix != "" || r.OK {
		t.Fatalf("doctor: %+v", c)
	}
	t.Logf("doctor: %s / %s", c.Summary, c.Advice)
}

// jsonDoc and tomlDoc are a client's config in each starting state.
func jsonDoc(c setup.Client, state string) []byte {
	k := c.Container[0]
	switch state {
	case "normal":
		return []byte("{\n  \"" + k + "\": {\n    \"other\": {\n      \"command\": \"/opt/other/bin/other-server\",\n      \"env\": {\n        \"OTHER_TOKEN\": \"" + otherToken + "\"\n      }\n    }\n  },\n  \"theme\": \"dark\"\n}\n")
	case "comments":
		return []byte("// written by hand\n{\n  /* servers */\n  \"" + k + "\": {\n    \"other\": {\n      \"command\": \"/opt/other/bin/other-server\", // keep\n      \"env\": {\n        \"OTHER_TOKEN\": \"" + otherToken + "\",\n      },\n    },\n  },\n  \"theme\": \"dark\",\n}\n")
	case "broken":
		return []byte("{\n  \"" + k + "\": {\n    \"other\": {\n      \"command\": \"/opt/other/bin/other-server\"\n      \"env\": {\"OTHER_TOKEN\": \"" + otherToken + "\"}\n")
	case "foreign":
		return []byte("{\n  \"" + k + "\": {\n    \"" + c.EntryName(setup.Server{Name: setup.DefaultServerName}) + "\": {\n      \"command\": \"/opt/someone-else/bin/another-tool\"\n    }\n  }\n}\n")
	}
	return nil
}

func tomlDoc(state string) []byte {
	switch state {
	case "normal":
		return []byte("model = \"test-model\"\n\n[mcp_servers.other]\ncommand = \"/opt/other/bin/other-server\"\n\n[mcp_servers.other.env]\nOTHER_TOKEN = \"" + otherToken + "\"\n")
	case "comments":
		return []byte("# Codex settings, written by hand\nmodel = \"test-model\" # chosen\n\n# another server\n[mcp_servers.other]\ncommand = \"/opt/other/bin/other-server\"\n\n[mcp_servers.other.env]\nOTHER_TOKEN = \"" + otherToken + "\" # keep\n")
	case "broken":
		return []byte("model = \"test-model\"\n[mcp_servers.other\ncommand = \"/opt/other/bin/other-server\"\nOTHER_TOKEN = \"" + otherToken + "\n")
	case "foreign":
		return []byte("[mcp_servers.halyard]\ncommand = \"/opt/someone-else/bin/another-tool\"\n")
	}
	return nil
}

func doc(c setup.Client, state string) []byte {
	if c.Format == setup.FormatTOML {
		return tomlDoc(state)
	}
	return jsonDoc(c, state)
}

func noBlankLines(b []byte) string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// Every known client x every starting state of its config file.
func TestClientConfigStates(t *testing.T) {
	need(t)
	w := newWorld(t, "")
	w.install(release)
	w.startDaemon()
	s := w.server()
	for _, c := range w.clients() {
		for _, state := range []string{"absent", "normal", "comments", "broken", "read-only", "foreign"} {
			t.Run(c.ID+"/"+state, func(t *testing.T) {
				e := w.env
				e.Home = filepath.Join(w.base, "homes", c.ID+"-"+state)
				if e.OS == "windows" {
					e.AppData = filepath.Join(e.Home, "AppData", "Roaming")
					e.LocalAppData = filepath.Join(e.Home, "AppData", "Local")
				}
				p := c.Path(e)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				var orig []byte
				switch state {
				case "absent":
				case "read-only":
					orig = doc(c, "normal")
					writeFile(t, p, orig)
					if err := os.Chmod(p, 0o444); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
				default:
					orig = doc(c, state)
					writeFile(t, p, orig)
				}
				refused := state == "broken" || state == "read-only" || state == "foreign" ||
					state == "comments" && c.Format == setup.FormatJSON
				res, err := setup.Register(e, c, s, time.Now())
				if refused {
					if err == nil {
						t.Fatalf("register was not refused: %+v", res)
					}
					t.Logf("message: %v", err)
					if strings.Contains(err.Error(), otherToken) {
						t.Fatal("the message shows file content")
					}
					if !bytes.Equal(readFile(t, p), orig) {
						t.Fatal("a refused file was changed")
					}
					if len(backups(t, p)) != 0 || len(leftovers(t, p)) != 0 {
						t.Fatalf("a refused file left a backup or temporary file: %v %v", backups(t, p), leftovers(t, p))
					}
					rep := setup.UninstallClients(e, s, w.p, time.Now())
					if len(rep.Removed) != 0 || !bytes.Equal(readFile(t, p), orig) {
						t.Fatalf("uninstall touched a refused file: %+v", rep)
					}
					return
				}
				if err != nil || !res.Changed {
					t.Fatalf("register: %+v %v", res, err)
				}
				if (orig != nil) != (res.Backup != "") {
					t.Fatalf("backup %q for state %s", res.Backup, state)
				}
				if res.Backup != "" && !bytes.Equal(readFile(t, res.Backup), orig) {
					t.Fatal("the backup is not the old file")
				}
				after := readFile(t, p)
				if orig != nil && (!bytes.Contains(after, []byte(otherToken)) || !bytes.Contains(after, []byte("/opt/other/bin/other-server"))) {
					t.Fatal("the other server's entry was lost")
				}
				if state == "comments" && !bytes.Contains(after, []byte("# another server")) && !bytes.Contains(after, []byte("/* servers */")) {
					t.Fatal("comments were lost")
				}
				if c.Format != setup.FormatJSONC || state != "comments" {
					sess, _ := session(t, readEntry(t, c, p))
					checkReads(t, sess)
				}
				rep := setup.UninstallClients(e, s, w.p, time.Now())
				if len(rep.Removed) != 1 || len(rep.Skipped) != 0 {
					t.Fatalf("uninstall: %+v", rep)
				}
				back := readFile(t, p)
				switch {
				case orig == nil:
					if bytes.Contains(back, []byte(s.Command)) || bytes.Contains(back, []byte("halyard-mcp")) {
						t.Fatalf("entry left after uninstall: %s", back)
					}
				case c.Format == setup.FormatTOML:
					if noBlankLines(back) != noBlankLines(orig) {
						t.Fatalf("uninstall did not give back the file:\n%s\nwant\n%s", back, orig)
					}
				default:
					if !bytes.Equal(back, orig) {
						t.Fatalf("uninstall did not give back the bytes:\n%s\nwant\n%s", back, orig)
					}
				}
			})
		}
	}
}

// An unknown client gets the snippet; pasted into its own file, the entry
// starts halyard-mcp like the known ones.
func TestUnknownClientSnippet(t *testing.T) {
	need(t)
	w := newWorld(t, "")
	w.install(release)
	w.startDaemon()
	snip, err := setup.GenericSnippet(w.server())
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(w.env.Home, ".some-other-ai-app", "mcp.json")
	writeFile(t, p, []byte(snip))
	var v struct {
		MCPServers map[string]entry `json:"mcpServers"`
	}
	if err := json.Unmarshal(readFile(t, p), &v); err != nil {
		t.Fatalf("snippet is not JSON: %v\n%s", err, snip)
	}
	e, ok := v.MCPServers[setup.DefaultServerName]
	if !ok || e.Command != w.mcpPath() {
		t.Fatalf("snippet entry: %+v\n%s", v, snip)
	}
	s, _ := session(t, e)
	checkReads(t, s)
}

// hashTree maps every file below dir to its SHA-256.
func hashTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		out[p] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// Uninstall removes every entry (leaving other content as it was) and the
// autostart file, keeps the archive byte for byte, and is safe to repeat.
// The uninstall script then removes only the program files.
func TestUninstallKeepsArchive(t *testing.T) {
	need(t)
	w := newWorld(t, "")
	w.detectAll()
	orig := map[string][]byte{}
	for _, c := range w.clients() {
		orig[c.ID] = doc(c, "normal")
		writeFile(t, c.Path(w.env), orig[c.ID])
	}
	w.install(release)
	d := w.startDaemon()
	n := d.messages(t)
	w.registerAll(w.server())
	a := w.autostart()
	if _, err := setup.WriteAutostart(a); err != nil {
		t.Fatal(err)
	}
	d.stop()
	data := hashTree(t, w.p.Data)
	if len(data) == 0 {
		t.Fatal("no data to keep")
	}

	rep := setup.UninstallClients(w.env, w.server(), w.p, time.Now())
	if len(rep.Removed) != len(w.clients()) || len(rep.Skipped) != 0 || rep.ArchiveKept != w.p.Data || rep.Note == "" {
		t.Fatalf("uninstall: %+v", rep)
	}
	if removed, err := setup.RemoveAutostart(a); err != nil || !removed {
		t.Fatalf("autostart: %v %v", removed, err)
	}
	for _, c := range w.clients() {
		back := readFile(t, c.Path(w.env))
		if c.Format == setup.FormatTOML && noBlankLines(back) != noBlankLines(orig[c.ID]) ||
			c.Format != setup.FormatTOML && !bytes.Equal(back, orig[c.ID]) {
			t.Errorf("%s: not given back:\n%s", c.ID, back)
		}
	}
	if !sameTree(data, hashTree(t, w.p.Data)) {
		t.Fatal("uninstall changed the data folder")
	}
	if rep2 := setup.UninstallClients(w.env, w.server(), w.p, time.Now()); len(rep2.Removed) != 0 || len(rep2.Skipped) != 0 {
		t.Fatalf("second uninstall: %+v", rep2)
	}
	if c := check(w.doctor(), "autostart"); c.Fix != "install_autostart" {
		t.Errorf("doctor after uninstall, autostart: %+v", c)
	}

	// The uninstall script for an archive install runs the real app's
	// `uninstall`; the system tools it calls are stand-ins.
	log := filepath.Join(w.base, "stub-calls.txt")
	script, _ := filepath.Abs(filepath.Join("..", "uninstall", "uninstall.sh"))
	cmd := exec.Command("sh", script, w.p.Bin)
	if runtime.GOOS == "windows" {
		script, _ = filepath.Abs(filepath.Join("..", "uninstall", "uninstall.ps1"))
		cmd = exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script, "-BinDir", w.p.Bin)
	}
	cmd.Env = w.personEnv(log)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Your archive was kept") || strings.Contains(string(out), "could not finish") {
		t.Fatalf("uninstall script: %v\n%s", err, out)
	}
	_, unreg := autostartCalls(t)
	if calls := stubCalls(t, log); len(calls) == 0 || calls[0] != unreg {
		t.Fatalf("the app did not turn off start at login: %q\n%s", calls, out)
	}
	for _, name := range programs {
		if _, err := os.Stat(filepath.Join(w.p.Bin, exe(name))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s still there after the script: %v", name, err)
		}
	}
	if !sameTree(data, hashTree(t, w.p.Data)) {
		t.Fatal("the script changed the data folder")
	}
	d = w.startDaemon() // the kept archive still opens with its key
	if got := d.messages(t); got != n {
		t.Fatalf("messages after uninstall: %d, want %d", got, n)
	}
}

// Deleting the archive is its own step: the exact phrase, the daemon
// stopped, and nothing else removed.
func TestDeleteArchiveNeedsItsOwnChoice(t *testing.T) {
	need(t)
	w := newWorld(t, "")
	w.detectAll()
	w.install(release)
	d := w.startDaemon()
	w.registerAll(w.server())
	keyErr := func(err error, want setup.Text) bool {
		var se *setup.Error
		return errors.As(err, &se) && se.Key == want
	}
	if err := setup.DeleteArchive(w.p, setup.DeleteArchivePhrase, w.daemonUp); !keyErr(err, setup.ErrDaemonRunning) {
		t.Fatalf("delete while the daemon runs: %v", err)
	}
	d.stop()
	for _, phrase := range []string{"", "yes", "DELETE", "delete archive", "uninstall --quiet"} {
		if err := setup.DeleteArchive(w.p, phrase, w.daemonUp); !keyErr(err, setup.ErrConfirmPhrase) {
			t.Fatalf("phrase %q: %v", phrase, err)
		}
	}
	if err := setup.DeleteArchive(w.p, setup.DeleteArchivePhrase, nil); !keyErr(err, setup.ErrDaemonRunning) {
		t.Fatalf("no daemon check: %v", err)
	}
	if _, err := os.Stat(w.p.Store); err != nil {
		t.Fatalf("store gone before the real choice: %v", err)
	}
	if err := setup.DeleteArchive(w.p, setup.DeleteArchivePhrase, w.daemonUp); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.p.Data); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("data folder still there: %v", err)
	}
	for _, name := range programs {
		if _, err := os.Stat(filepath.Join(w.p.Bin, exe(name))); err != nil {
			t.Errorf("deleting the archive removed %s", name)
		}
	}
	for id, st := range w.scan(w.server()) {
		if st.State != setup.StateRegistered && st.State != setup.StateUnsupported {
			t.Errorf("%s: %s after deleting the archive", id, st.State)
		}
	}
	if err := setup.DeleteArchive(w.p, setup.DeleteArchivePhrase, w.daemonUp); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}
