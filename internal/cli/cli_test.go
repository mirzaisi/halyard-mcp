package cli

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"halyard/internal/i18n"
	"halyard/internal/paths"
	"halyard/internal/setup"
)

func testEnv(t *testing.T) (Env, *bytes.Buffer, *[][]string) {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "person")
	se := setup.Env{OS: runtime.GOOS, Home: home, AppData: filepath.Join(home, "AppData", "Roaming"),
		LocalAppData: filepath.Join(home, "AppData", "Local"), XDGConfigHome: filepath.Join(home, ".config"), UID: os.Getuid(), User: "tester"}
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	var ran [][]string
	out := &bytes.Buffer{}
	e := Env{Setup: se, Paths: paths.At(filepath.Join(dir, "install"), filepath.Join(dir, "d.sock")),
		Probes: setup.Probes{Keychain: func() error { return nil }, Daemon: func() (bool, error) { return false, nil }},
		Now:    func() time.Time { return time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC) },
		Run:    func(argv []string) error { ran = append(ran, argv); return nil },
		Out:    out, Err: &bytes.Buffer{}}
	return e, out, &ran
}

func TestDoctorJSON(t *testing.T) {
	e, out, _ := testEnv(t)
	code := Main([]string{"doctor", "--json"}, e)
	var r setup.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("not JSON (%v): %s", err, out)
	}
	if len(r.Checks) < 5 || r.Schema != 1 {
		t.Fatalf("report %+v", r)
	}
	if code != 0 && r.OK || code == 0 && !r.OK {
		t.Fatalf("exit %d with ok %v", code, r.OK)
	}
	out.Reset()
	Main([]string{"doctor"}, e)
	if !strings.Contains(out.String(), "[") {
		t.Fatalf("plain doctor: %s", out)
	}
}

// The commands speak the language set in config.json, even when another
// setting there is broken; only the wording changes: the checks, levels,
// fixes and exit codes are the same in every language.
func TestCommandsSpeakTheConfigLanguage(t *testing.T) {
	run := func(lang string, args ...string) (int, string) {
		e, out, _ := testEnv(t)
		if lang != "" {
			_ = os.MkdirAll(filepath.Dir(e.Paths.Config), 0o700)
			if err := os.WriteFile(e.Paths.Config, []byte(`{"language":"`+lang+`","limits":"not an object"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		code := Main(args, e)
		return code, out.String()
	}
	type check struct{ ID, Level, Summary, Advice, Fix string }
	doctor := func(lang string) (int, []check) {
		code, out := run(lang, "doctor", "--json")
		var r struct{ Checks []check }
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%s: not JSON: %s", lang, out)
		}
		return code, r.Checks
	}
	// English with the same config.json (language and the broken setting), so
	// the config.json check fails in every language alike
	enCode, en := doctor("en")
	for _, lang := range i18n.Languages() {
		l := i18n.New(lang)
		code, got := doctor(lang)
		if code != enCode || len(got) != len(en) {
			t.Fatalf("%s: exit %d with %d checks, English %d with %d", lang, code, len(got), enCode, len(en))
		}
		for i, c := range got {
			if c.ID != en[i].ID || c.Level != en[i].Level || c.Fix != en[i].Fix || (c.Advice == "") != (en[i].Advice == "") {
				t.Errorf("%s: check %+v differs from English %+v beyond the wording", lang, c, en[i])
			}
			if strings.TrimSpace(c.Summary) == "" || strings.HasPrefix(c.Summary, "doctor.") || strings.Contains(c.Summary, l.T(i18n.FallbackKey)) {
				t.Errorf("%s: summary %q", lang, c.Summary)
			}
		}
		if got[0].ID == "keychain" && got[0].Summary != l.T("setup.doctor.keychain.ok") {
			t.Errorf("%s: keychain summary %q", lang, got[0].Summary)
		}
		_, out := run(lang, "setup", "--json")
		var rep SetupReport
		if err := json.Unmarshal([]byte(out), &rep); err != nil || rep.Next != l.T("cli.next") {
			t.Errorf("%s: setup next %q (%v)", lang, rep.Next, err)
		}
	}
	// English stays the text it was
	if _, out := run("", "setup", "--json"); !strings.Contains(out, "Open the Halyard window to link your phone") {
		t.Fatalf("english setup: %s", out)
	}
	if code, _ := run("xx", "doctor"); code != enCode {
		t.Fatal("unknown language")
	}
}

func TestSetupRegistersAndReports(t *testing.T) {
	e, out, ran := testEnv(t)
	cursor, _ := setup.ClientByID("cursor")
	path := cursor.Path(e.Setup)
	if err := os.WriteFile(path, []byte(`{"mcpServers": {"other": {"command": "/usr/bin/other"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := Main([]string{"setup", "--json", "--register", "cursor", "--autostart", "on"}, e); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var r SetupReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("not JSON: %s", out)
	}
	if len(r.Changes) != 1 || r.Changes[0].Client != "cursor" || r.Changes[0].Backup == "" || !strings.Contains(r.Snippet, "halyard-mcp") {
		t.Fatalf("report %+v", r)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "halyard-mcp") || !strings.Contains(string(b), "/usr/bin/other") {
		t.Fatalf("config %s", b)
	}
	if r.Autostart != string(setup.AutostartInstalled) || len(*ran) == 0 {
		t.Fatalf("autostart %q, commands %v", r.Autostart, *ran)
	}
	// running it again changes nothing
	out.Reset()
	if code := Main([]string{"setup", "--json", "--register", "cursor"}, e); code != 0 {
		t.Fatal(code)
	}
	_ = json.Unmarshal(out.Bytes(), &r)
	if len(r.Changes) != 0 {
		t.Fatalf("second run changed %+v", r.Changes)
	}
	// unknown client or flag: usage
	if code := Main([]string{"setup", "--register", "no-such"}, e); code != 2 {
		t.Fatalf("unknown client exit %d", code)
	}
	if code := Main([]string{"setup", "--widen", "15550101"}, e); code != 2 {
		t.Fatalf("unknown flag exit %d", code)
	}

	// uninstall: entry removed, backups listed, then removed on request
	out.Reset()
	if code := Main([]string{"uninstall", "--json"}, e); code != 0 {
		t.Fatal(code)
	}
	var u struct {
		Removed []setup.Result `json:"removed"`
		Backups []string       `json:"backups"`
	}
	if err := json.Unmarshal(out.Bytes(), &u); err != nil || len(u.Removed) != 1 || len(u.Backups) == 0 {
		t.Fatalf("uninstall %s", out)
	}
	if code := Main([]string{"uninstall", "--remove-backups"}, e); code != 0 || len(setup.AllBackups(e.Setup)) != 0 {
		t.Fatalf("backups left: %v", setup.AllBackups(e.Setup))
	}
	if a, _ := setup.AutostartFor(e.Setup, e.exe("halyard-daemon"), nil); true {
		if st, _ := setup.CheckAutostart(a); st != setup.AutostartAbsent {
			t.Fatalf("autostart after uninstall: %s", st)
		}
	}
}

// The setup program's hidden `halyard setup --json` moves an older Halyard's
// "halyard" entry in Claude Code to "halyard-code" once, and never adds
// Halyard to a Claude Code that had none.
func TestSetupMovesOldClaudeCodeEntry(t *testing.T) {
	e, out, _ := testEnv(t)
	cc, _ := setup.ClientByID("claude-code")
	path := cc.Path(e.Setup)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := Main([]string{"setup", "--json"}, e); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("Halyard added to a Claude Code that had none")
	}
	cmd, _ := json.Marshal(e.exe(setup.MCPBinary))
	if err := os.WriteFile(path, []byte(`{"mcpServers": {"halyard": {"type": "stdio", "command": `+string(cmd)+`}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := Main([]string{"setup", "--json"}, e); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var r SetupReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || len(r.Changes) != 1 || r.Changes[0].Client != "claude-code" || r.Changes[0].Backup == "" || len(r.Problems) != 0 {
		t.Fatalf("report %s", out)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"halyard-code"`) || strings.Contains(string(b), `"halyard":`) {
		t.Fatalf("config %s", b)
	}
	out.Reset()
	if code := Main([]string{"setup", "--json"}, e); code != 0 {
		t.Fatal(code)
	}
	_ = json.Unmarshal(out.Bytes(), &r)
	if len(r.Changes) != 0 {
		t.Fatalf("second run changed %+v", r.Changes)
	}
}

// The MSI and both uninstall scripts run `halyard uninstall
// --quiet`. It must remove the AI-client entries and start at login, print
// nothing and exit 0 (before, it printed the usage and changed nothing).
func TestUninstallQuietRemovesEverything(t *testing.T) {
	e, out, ran := testEnv(t)
	errOut := e.Err.(*bytes.Buffer)
	if code := Main([]string{"setup", "--register", "cursor", "--autostart", "on"}, e); code != 0 {
		t.Fatalf("setup exit %d: %s", code, out)
	}
	cursor, _ := setup.ClientByID("cursor")
	if b, _ := os.ReadFile(cursor.Path(e.Setup)); !strings.Contains(string(b), "halyard") {
		t.Fatalf("not registered: %s", b)
	}
	out.Reset()
	errOut.Reset()
	before := len(*ran)
	if code := Main([]string{"uninstall", "--quiet"}, e); code != 0 {
		t.Fatalf("uninstall --quiet exit %d: %s", code, errOut)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("uninstall --quiet printed %q %q", out, errOut)
	}
	if b, _ := os.ReadFile(cursor.Path(e.Setup)); strings.Contains(string(b), "halyard") {
		t.Fatalf("entry still in the client config: %s", b)
	}
	if a, _ := setup.AutostartFor(e.Setup, e.exe("halyard-daemon"), nil); true {
		if st, _ := setup.CheckAutostart(a); st != setup.AutostartAbsent {
			t.Fatalf("autostart after uninstall --quiet: %s", st)
		}
	}
	if len(*ran) == before {
		t.Fatal("no autostart command ran")
	}
	if code := Main([]string{"uninstall", "--quiet", "--loud"}, e); code != 2 {
		t.Fatalf("unknown flag with --quiet: exit %d", code)
	}
}

// The command line cannot widen, resume, approve, pair or send: it names no
// such pipe method and imports neither the pipe nor the approval package.
func TestCommandLineCannotWidenOrApprove(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "cli.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		for _, bad := range []string{"halyard/internal/ipc", "halyard/internal/approval", "halyard/internal/appshell", "halyard/internal/credential", "halyard/internal/policy"} {
			if p == bad {
				t.Errorf("cli imports %s", p)
			}
		}
	}
	src, _ := os.ReadFile("cli.go")
	for _, m := range []string{"policy.", "reading.", "action.", "credential.", "pair.", "draft.", "device."} {
		if strings.Contains(string(src), `"`+m) {
			t.Errorf("cli names a %s method", m)
		}
	}
}
