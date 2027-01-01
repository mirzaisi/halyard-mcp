package setup

import (
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// These tests only build and compare files under a temporary folder. No
// test runs schtasks, launchctl or systemctl.

func decodeUTF16LE(t *testing.T, b []byte) string {
	t.Helper()
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE || len(b)%2 != 0 {
		t.Fatal("not UTF-16LE with a byte order mark")
	}
	u := make([]uint16, 0, len(b)/2-1)
	for i := 2; i < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

func TestAutostartWindowsTask(t *testing.T) {
	e := testEnv(t, "windows")
	daemon := `C:\Users\tester\AppData\Local\Programs\Halyard\bin\halyard-daemon.exe`
	a, err := AutostartFor(e, daemon, []string{"--background", `C:\a b\c\`, `say "hi"`})
	if err != nil {
		t.Fatal(err)
	}
	if a.Path != filepath.Join(e.LocalAppData, "Halyard", "autostart", "halyard-daemon-task.xml") {
		t.Fatal(a.Path)
	}
	want := [][]string{{"schtasks", "/Create", "/TN", TaskName, "/XML", a.Path, "/F"}}
	if !equalCmds(a.Register, want) || !equalCmds(a.Unregister, [][]string{{"schtasks", "/Delete", "/TN", TaskName, "/F"}}) {
		t.Fatalf("commands: %v %v", a.Register, a.Unregister)
	}
	text := decodeUTF16LE(t, a.Content)
	// encoding/xml cannot switch to UTF-16 itself; the text is already
	// decoded, so declare it as UTF-8 for the check.
	text8 := strings.Replace(text, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)
	var task struct {
		XMLName  xml.Name `xml:"Task"`
		Version  string   `xml:"version,attr"`
		Triggers struct {
			Logon struct {
				Enabled bool   `xml:"Enabled"`
				UserID  string `xml:"UserId"`
			} `xml:"LogonTrigger"`
		} `xml:"Triggers"`
		Principal struct {
			UserID    string `xml:"UserId"`
			LogonType string `xml:"LogonType"`
			RunLevel  string `xml:"RunLevel"`
		} `xml:"Principals>Principal"`
		Settings struct {
			Limit        string `xml:"ExecutionTimeLimit"`
			Battery      bool   `xml:"DisallowStartIfOnBatteries"`
			RestartCount int    `xml:"RestartOnFailure>Count"`
			Priority     int    `xml:"Priority"`
		} `xml:"Settings"`
		Exec struct {
			Command   string `xml:"Command"`
			Arguments string `xml:"Arguments"`
		} `xml:"Actions>Exec"`
	}
	if err := xml.Unmarshal([]byte(text8), &task); err != nil {
		t.Fatalf("task XML does not parse: %v", err)
	}
	if task.Principal.RunLevel != "LeastPrivilege" || task.Principal.LogonType != "InteractiveToken" ||
		task.Principal.UserID != e.User || task.Triggers.Logon.UserID != e.User || !task.Triggers.Logon.Enabled {
		t.Fatalf("principal or trigger: %+v %+v", task.Principal, task.Triggers)
	}
	// priority 4: Windows' default 7 also means a very low disk priority,
	// which held the daemon back for half an hour on a busy disk
	if task.Settings.Limit != "PT0S" || task.Settings.Battery || task.Settings.RestartCount == 0 || task.Settings.Priority != 4 {
		t.Fatalf("settings: %+v", task.Settings)
	}
	// a daemon that was ended from outside comes back without a sign-in
	if !strings.Contains(text8, "<TimeTrigger>") || !strings.Contains(text8, "<Interval>PT5M</Interval>") {
		t.Fatal("no trigger starts the daemon again every 5 minutes")
	}
	if task.Exec.Command != `"`+daemon+`"` && task.Exec.Command != daemon {
		t.Fatalf("command %q", task.Exec.Command)
	}
	if task.Exec.Arguments != `--background "C:\a b\c\\" "say \"hi\""` {
		t.Fatalf("arguments %q", task.Exec.Arguments)
	}
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Fatal("task XML must use CRLF line ends")
	}
	if os.Getenv("HALYARD_TEST_TASK_XML_OUT") != "" {
		// Opt-in: lets a person validate the file with Task Scheduler's own
		// parser (see docs/PACKAGING.md) without registering anything.
		if err := os.WriteFile(os.Getenv("HALYARD_TEST_TASK_XML_OUT"), a.Content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := AutostartFor(Env{OS: "windows", LocalAppData: e.LocalAppData}, daemon, nil); errKey(err) != ErrUnsupported {
		t.Fatalf("no user: %v", err)
	}
}

func TestWindowsArgs(t *testing.T) {
	cases := map[string][]string{
		`a b`:                      {"a", "b"},
		`""`:                       {""},
		`"a b"`:                    {"a b"},
		`a\b`:                      {`a\b`},
		`"a\\b c\\"`:               {`a\\b c\`},
		`\"q\"`:                    {`"q"`},
		`x\\\"y`:                   {`x\"y`},
		`"a\"b c"`:                 {`a"b c`},
		`C:\path\no-space\x.exe`:   {`C:\path\no-space\x.exe`},
		"\"tab\there\"":            {"tab\there"},
		`--flag=1 "two words" end`: {"--flag=1", "two words", "end"},
	}
	for want, args := range cases {
		if got := windowsArgs(args); got != want {
			t.Errorf("windowsArgs(%q) = %s, want %s", args, got, want)
		}
	}
}

func TestAutostartLaunchd(t *testing.T) {
	e := testEnv(t, "darwin")
	daemon := "/Applications/Halyard.app/Contents/MacOS/halyard-daemon"
	a, err := AutostartFor(e, daemon, []string{"--x", "a&b<c>"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Path != filepath.Join(e.Home, "Library", "LaunchAgents", "halyard.daemon.plist") {
		t.Fatal(a.Path)
	}
	if !equalCmds(a.Register, [][]string{{"launchctl", "bootstrap", "gui/501", a.Path}}) ||
		!equalCmds(a.Unregister, [][]string{{"launchctl", "bootout", "gui/501/halyard.daemon"}}) {
		t.Fatalf("commands: %v %v", a.Register, a.Unregister)
	}
	// Walk the plist: a dict of key/value pairs.
	dec := xml.NewDecoder(bytes.NewReader(a.Content))
	dec.Strict = true
	var strs []string
	var keys []string
	var cur string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch v := tok.(type) {
		case xml.StartElement:
			cur = v.Name.Local
		case xml.CharData:
			switch cur {
			case "string":
				strs = append(strs, string(v))
			case "key":
				keys = append(keys, string(v))
			}
			cur = ""
		}
	}
	if !bytes.Contains(a.Content, []byte("<!DOCTYPE plist")) {
		t.Fatal("no plist doctype")
	}
	for _, k := range []string{"Label", "ProgramArguments", "RunAtLoad", "KeepAlive", "WorkingDirectory"} {
		if !containsStr(keys, k) {
			t.Fatalf("missing key %s in %v", k, keys)
		}
	}
	if !containsStr(strs, daemon) || !containsStr(strs, "a&b<c>") || !containsStr(strs, LaunchdLabel) {
		t.Fatalf("strings %v", strs)
	}
}

func TestAutostartSystemd(t *testing.T) {
	e := testEnv(t, "linux")
	a, err := AutostartFor(e, "/home/tester/.local/bin/halyard-daemon", []string{"100%", "$HOME", `a"b\c`})
	if err != nil {
		t.Fatal(err)
	}
	if a.Path != filepath.Join(e.Home, ".config", "systemd", "user", "halyard-daemon.service") {
		t.Fatal(a.Path)
	}
	e.XDGConfigHome = filepath.Join(e.Home, "xdg")
	if b, _ := AutostartFor(e, "/x/halyard-daemon", nil); b.Path != filepath.Join(e.Home, "xdg", "systemd", "user", "halyard-daemon.service") {
		t.Fatal(b.Path)
	}
	unit := string(a.Content)
	if !strings.Contains(unit, "\nExecStart=\"/home/tester/.local/bin/halyard-daemon\" \"100%%\" \"$$HOME\" \"a\\\"b\\\\c\"\n") {
		t.Fatalf("ExecStart quoting:\n%s", unit)
	}
	for _, s := range []string{"[Unit]\n", "[Service]\n", "[Install]\nWantedBy=default.target\n", "Restart=on-failure\n"} {
		if !strings.Contains(unit, s) {
			t.Fatalf("missing %q", s)
		}
	}
	if strings.Contains(unit, "User=") || strings.Contains(unit, "sudo") {
		t.Fatal("a user unit must not switch users")
	}
	if !equalCmds(a.Register, [][]string{{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "--now", SystemdUnit}}) {
		t.Fatalf("register %v", a.Register)
	}
	for _, c := range append(a.Register, a.Unregister...) {
		if c[1] != "--user" {
			t.Fatalf("command without --user: %v", c)
		}
	}
}

func TestAutostartRefusesBadInput(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		e := testEnv(t, goos)
		if _, err := AutostartFor(e, "relative/halyard-daemon", nil); errKey(err) != ErrBadCommand {
			t.Fatalf("%s relative: %v", goos, err)
		}
		if _, err := AutostartFor(e, testServer(goos).Command, []string{"a\nb"}); errKey(err) != ErrBadCommand {
			t.Fatalf("%s newline: %v", goos, err)
		}
	}
	if _, err := AutostartFor(Env{OS: "plan9", Home: "/x"}, "/x/d", nil); errKey(err) != ErrUnsupported {
		t.Fatal(err)
	}
}

func TestAutostartWriteCheckRemove(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			e := testEnv(t, goos)
			a, err := AutostartFor(e, testServer(goos).Command, nil)
			if err != nil {
				t.Fatal(err)
			}
			if st, err := CheckAutostart(a); err != nil || st != AutostartAbsent {
				t.Fatalf("%s %v", st, err)
			}
			if changed, err := WriteAutostart(a); err != nil || !changed {
				t.Fatalf("write: %v %v", changed, err)
			}
			if st, _ := CheckAutostart(a); st != AutostartInstalled {
				t.Fatal(st)
			}
			if changed, err := WriteAutostart(a); err != nil || changed {
				t.Fatalf("second write: %v %v", changed, err)
			}
			b, _ := AutostartFor(e, testServer(goos).Command, []string{"--other"})
			if st, _ := CheckAutostart(b); st != AutostartDiffers {
				t.Fatal(st)
			}
			if changed, err := WriteAutostart(b); err != nil || !changed {
				t.Fatalf("update: %v %v", changed, err)
			}
			if got, _ := os.ReadFile(a.Path); !bytes.Equal(got, b.Content) {
				t.Fatal("update not written")
			}
			if removed, err := RemoveAutostart(b); err != nil || !removed {
				t.Fatalf("remove: %v %v", removed, err)
			}
			if removed, err := RemoveAutostart(b); err != nil || removed {
				t.Fatalf("second remove: %v %v", removed, err)
			}
		})
	}
}

func equalCmds(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strSliceEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func containsStr(list []string, s string) bool { return contains(list, s) }

// The uninstall scripts' fallback names the same task, job and unit.
func TestUninstallScriptsMatchAutostartNames(t *testing.T) {
	sh, err := os.ReadFile(filepath.Join("..", "..", "packaging", "uninstall", "uninstall.sh"))
	if err != nil {
		t.Fatal(err)
	}
	ps, err := os.ReadFile(filepath.Join("..", "..", "packaging", "uninstall", "uninstall.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{LaunchdLabel, LaunchdLabel + ".plist", SystemdUnit, "systemd/user/" + SystemdUnit} {
		if !bytes.Contains(sh, []byte(s)) {
			t.Errorf("uninstall.sh does not name %s", s)
		}
	}
	for _, s := range []string{"'" + TaskName + "'", `Halyard\autostart\halyard-daemon-task.xml`} {
		if !bytes.Contains(ps, []byte(s)) {
			t.Errorf("uninstall.ps1 does not name %s", s)
		}
	}
	for name, b := range map[string][]byte{"uninstall.sh": sh, "uninstall.ps1": ps} {
		low := strings.ToLower(string(b))
		for _, bad := range []string{"store.db", "rm -rf", "-recurse", "removeall"} {
			if strings.Contains(low, bad) {
				t.Errorf("%s mentions %q: the archive must never be removed here", name, bad)
			}
		}
	}
}

// Windows PowerShell 5.1 turns a native program's stderr into a terminating
// error under $ErrorActionPreference = 'Stop', so uninstall.ps1 must call
// schtasks and the app only through Invoke-NativeProgram, which switches to
// 'Continue' and judges the exit code (a missing task must not stop the
// script before the program files are removed).
func TestUninstallPS1NativeCallsAreWrapped(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "packaging", "uninstall", "uninstall.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	// A checkout may give this Windows script CRLF line ends.
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	fn := strings.Index(src, "function Invoke-NativeProgram")
	if fn < 0 || !strings.Contains(src[fn:], "$ErrorActionPreference = 'Continue'") || !strings.Contains(src[fn:], "finally") {
		t.Fatal("Invoke-NativeProgram with a 'Continue' preference and a finally block is missing")
	}
	body := src[strings.Index(src[fn:], "\n}\n")+fn:]
	for i, line := range strings.Split(body, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "#") {
			continue
		}
		low := strings.ToLower(l)
		if (strings.Contains(low, "schtasks") || strings.Contains(low, "& $app")) && !strings.Contains(l, "Invoke-NativeProgram") {
			t.Errorf("line %d calls a native program directly: %s", i+1, l)
		}
		if strings.Contains(l, "2>$null") || strings.Contains(l, "2>&1") {
			t.Errorf("line %d redirects stderr outside Invoke-NativeProgram: %s", i+1, l)
		}
	}
	if !strings.Contains(body, "Invoke-NativeProgram -Exe 'schtasks.exe'") || !strings.Contains(body, "Invoke-NativeProgram -Exe $app") {
		t.Fatal("schtasks or the app is not called through Invoke-NativeProgram")
	}
}

// A relative system folder must not give a relative autostart path.
func TestAutostartRefusesRelativeFolders(t *testing.T) {
	cases := []Env{
		{OS: "windows", LocalAppData: "relative-local", User: `TESTPC\tester`, Home: "relative-home"},
		{OS: "darwin", Home: "relative-home", UID: 501},
		{OS: "linux", Home: "relative-home"},
		{OS: "linux", Home: t.TempDir(), XDGConfigHome: "relative-xdg"},
	}
	for _, e := range cases {
		if a, err := AutostartFor(e, testServer(e.OS).Command, nil); errKey(err) != ErrUnsupported {
			t.Fatalf("%+v: got %q, %v", e, a.Path, err)
		}
	}
}

// An older Halyard's task (priority 7) for the same program is brought up to
// date without a question: the new file is written and registered again.
// No file, the current one, or a file of anything else is left alone.
func TestUpdateAutostartReplacesOnlyAnOlderHalyardTask(t *testing.T) {
	e := testEnv(t, "windows")
	daemon := `C:\Users\tester\AppData\Local\Programs\Halyard\bin\halyard-daemon.exe`
	a, err := AutostartFor(e, daemon, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ran [][]string
	run := func(argv []string) error { ran = append(ran, argv); return nil }
	// off: nothing happens
	if changed, err := UpdateAutostart(a, run); changed || err != nil || ran != nil {
		t.Fatalf("no file: %v %v %v", changed, err, ran)
	}
	old := taskXML(e.User, daemon, nil, 7, "")
	if !strings.Contains(decodeUTF16LE(t, old), "<Priority>7</Priority>") {
		t.Fatal("the older definition is not the priority-7 one")
	}
	if err := os.MkdirAll(filepath.Dir(a.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.Path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if !Outdated(a) {
		t.Fatal("the older task is not seen as older")
	}
	changed, err := UpdateAutostart(a, run)
	if !changed || err != nil || !equalCmds(ran, a.Register) {
		t.Fatalf("older task: %v %v ran %v", changed, err, ran)
	}
	if st, err := CheckAutostart(a); st != AutostartInstalled || err != nil {
		t.Fatalf("after the update: %v %v", st, err)
	}
	// current: nothing to do
	ran = nil
	if changed, err := UpdateAutostart(a, run); changed || err != nil || ran != nil {
		t.Fatalf("current task: %v %v %v", changed, err, ran)
	}
	// an older task for another program, or a changed file, is not ours to replace
	for _, other := range [][]byte{taskXML(e.User, `C:\elsewhere\halyard-daemon.exe`, nil, 7, ""), []byte("made-up other content")} {
		if err := os.WriteFile(a.Path, other, 0o600); err != nil {
			t.Fatal(err)
		}
		if changed, err := UpdateAutostart(a, run); changed || err != nil || ran != nil {
			t.Fatalf("foreign file: %v %v %v", changed, err, ran)
		}
	}
}

// Registering fails (schtasks refused): the older file is put back, so the
// next start tries the update again; a first switch-on leaves no file.
func TestSetAutostartPutsTheOldFileBackOnFailure(t *testing.T) {
	e := testEnv(t, "windows")
	daemon := `C:\Users\tester\AppData\Local\Programs\Halyard\bin\halyard-daemon.exe`
	a, err := AutostartFor(e, daemon, nil)
	if err != nil {
		t.Fatal(err)
	}
	refuse := func([]string) error { return errors.New("access denied") }
	if err := SetAutostart(a, true, refuse); err == nil {
		t.Fatal("a failed register reported no error")
	}
	if _, err := os.Stat(a.Path); !os.IsNotExist(err) {
		t.Fatalf("a first switch-on that failed left a file: %v", err)
	}
	old := taskXML(e.User, daemon, nil, 7, "")
	if err := os.MkdirAll(filepath.Dir(a.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.Path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := UpdateAutostart(a, refuse); !changed || err == nil {
		t.Fatalf("update: %v %v", changed, err)
	}
	if b, _ := os.ReadFile(a.Path); !bytes.Equal(b, old) || !Outdated(a) {
		t.Fatal("the older file was not put back: the next start would not try again")
	}
	var ran [][]string
	if changed, err := UpdateAutostart(a, func(argv []string) error { ran = append(ran, argv); return nil }); !changed || err != nil || !equalCmds(ran, a.Register) {
		t.Fatalf("the next start: %v %v %v", changed, err, ran)
	}
}
