package setup

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"halyard/internal/paths"
)

// The doctor runs on fake probes and a test install folder only.

type doctorFixture struct {
	in DoctorInput
	pr Probes
}

func newDoctorFixture(t *testing.T) *doctorFixture {
	t.Helper()
	e := testEnv(t, "windows")
	p := paths.At(filepath.Join(filepath.Dir(e.Home), "install"), `\\.\pipe\halyard-test-doctor`)
	return &doctorFixture{
		in: DoctorInput{
			Env:    e,
			Paths:  p,
			Server: testServer("windows"),
			Daemon: `C:\Program Files\Halyard\bin\halyard-daemon.exe`,
		},
		pr: Probes{
			Keychain:            func() error { return nil },
			Webview:             func() (string, error) { return "130.0.0.0", nil },
			Daemon:              func() (bool, error) { return true, nil },
			AutostartRegistered: func() (bool, error) { return true, nil },
			FreeBytes:           func(string) (uint64, error) { return 50 << 30, nil },
		},
	}
}

func (f *doctorFixture) healthy(t *testing.T) {
	t.Helper()
	a, err := AutostartFor(f.in.Env, f.in.Daemon, f.in.Args)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteAutostart(a); err != nil {
		t.Fatal(err)
	}
	if _, err := Register(f.in.Env, mustClient(t, "cursor"), f.in.Server, testNow); err != nil {
		t.Fatal(err)
	}
}

func checkByID(t *testing.T, r Report, id string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %q", id)
	return Check{}
}

func TestDoctorAllGood(t *testing.T) {
	f := newDoctorFixture(t)
	f.healthy(t)
	r := Doctor(f.in, f.pr)
	for _, c := range r.Checks {
		if c.Level != LevelOK {
			t.Errorf("%s: %s %s", c.ID, c.Level, c.Summary)
		}
	}
	if !r.OK || !strings.HasSuffix(r.Text(), T(DocAllGood)+"\n") {
		t.Fatalf("report:\n%s", r.Text())
	}
	ids := []string{}
	for _, c := range r.Checks {
		ids = append(ids, c.ID)
	}
	want := []string{"keychain", "webview", "daemon", "config", "autostart", "clients", "disk", "plain_archive"}
	if !strSliceEqual(ids, want) {
		t.Fatalf("checks %v", ids)
	}
}

func TestDoctorFindsProblems(t *testing.T) {
	f := newDoctorFixture(t)
	f.pr.Keychain = func() error { return errors.New("no keyring") }
	f.pr.Webview = func() (string, error) { return "", nil }
	f.pr.Daemon = func() (bool, error) { return false, nil }
	f.pr.FreeBytes = func(string) (uint64, error) { return 100 << 20, nil }
	if err := os.MkdirAll(f.in.Paths.Data, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.in.Paths.LegacyArchive, "made-up plain archive")
	writeFile(t, f.in.Paths.Config, "{\n  \"language\": \"en\",\n}\n")
	os.MkdirAll(filepath.Join(f.in.Env.Home, ".cursor"), 0o700)

	r := Doctor(f.in, f.pr)
	if r.OK {
		t.Fatal("report says OK")
	}
	want := map[string]struct {
		level Level
		fix   string
	}{
		"keychain":      {LevelFail, ""},
		"webview":       {LevelFail, "install_webview"},
		"daemon":        {LevelFail, "start_daemon"},
		"config":        {LevelFail, ""},
		"autostart":     {LevelWarn, "install_autostart"},
		"clients":       {LevelWarn, "register_client"},
		"disk":          {LevelFail, ""},
		"plain_archive": {LevelFail, "migrate_archive"},
	}
	for id, w := range want {
		c := checkByID(t, r, id)
		if c.Level != w.level || c.Fix != w.fix {
			t.Errorf("%s: got %s/%q want %s/%q", id, c.Level, c.Fix, w.level, w.fix)
		}
		if c.Level != LevelOK && c.Advice == "" {
			t.Errorf("%s: no advice", id)
		}
	}
	if a := checkByID(t, r, "webview").Advice; !strings.Contains(a, "WebView2") {
		t.Fatalf("windows webview advice: %s", a)
	}
	text := r.Text()
	if !strings.Contains(text, T(DocMarkFail)) || !strings.HasSuffix(text, T(DocSomeFailed)+"\n") {
		t.Fatalf("text:\n%s", text)
	}
}

func TestDoctorUnknownWithoutProbes(t *testing.T) {
	f := newDoctorFixture(t)
	r := Doctor(f.in, Probes{})
	for _, id := range []string{"keychain", "webview", "daemon", "disk"} {
		if c := checkByID(t, r, id); c.Level != LevelUnknown {
			t.Errorf("%s: %s", id, c.Level)
		}
	}
	if !r.OK {
		t.Fatal("unknown must not count as failed")
	}
	// Probe errors are unknown too, and their text never reaches the report.
	secret := "probe-detail-" + fakeToken
	bad := Probes{
		Webview:   func() (string, error) { return "", errors.New(secret) },
		Daemon:    func() (bool, error) { return false, errors.New(secret) },
		FreeBytes: func(string) (uint64, error) { return 0, errors.New(secret) },
	}
	r = Doctor(f.in, bad)
	js, _ := r.JSON()
	if strings.Contains(string(js), secret) || strings.Contains(r.Text(), secret) {
		t.Fatal("probe error text leaked into the report")
	}
}

// config.json as the daemon reads it (a mistake there blocks
// all reading, and before only the AI was told): the doctor names the file,
// the line, the column and the mistake, and fails; a missing file is fine.
func TestDoctorConfigStates(t *testing.T) {
	f := newDoctorFixture(t)
	cfg := f.in.Paths.Config
	if c := checkByID(t, Doctor(f.in, f.pr), "config"); c.Level != LevelOK || c.Summary != T(DocConfigMissing) {
		t.Fatalf("no config.json: %+v", c)
	}
	writeFile(t, cfg, `{"language": "de"}`)
	if c := checkByID(t, Doctor(f.in, f.pr), "config"); c.Level != LevelOK || c.Summary != T(DocConfigOK) || c.Advice != "" {
		t.Fatalf("good config.json: %+v", c)
	}
	writeFile(t, cfg, "{\n  \"language\": \"de\"\n  \"store_policy\": \"all\"\n}\n")
	r := Doctor(f.in, f.pr)
	c := checkByID(t, r, "config")
	data, _ := c.Data.(map[string]any)
	if r.OK || c.Level != LevelFail || c.Fix != "" || data["path"] != cfg || data["line"] != 3 || data["column"] == 0 || data["error"] == "" {
		t.Fatalf("a missing comma: %+v", c)
	}
	if !strings.Contains(c.Summary, "line 3, column ") || !strings.Contains(c.Advice, cfg) || !strings.Contains(r.Text(), c.Summary) {
		t.Fatalf("a missing comma, the words: %q / %q", c.Summary, c.Advice)
	}
	writeFile(t, cfg, `{"language": "xx"}`)
	c = checkByID(t, Doctor(f.in, f.pr), "config")
	if c.Level != LevelFail || !strings.Contains(c.Summary, `language "xx" is not supported`) || strings.Contains(c.Summary, "line") {
		t.Fatalf("a value that is not allowed: %+v", c)
	}
	f.in.Paths.Config = ""
	if c := checkByID(t, Doctor(f.in, f.pr), "config"); c.Level != LevelUnknown {
		t.Fatalf("no path: %+v", c)
	}
}

func TestDoctorAutostartStates(t *testing.T) {
	f := newDoctorFixture(t)
	f.healthy(t)
	f.pr.AutostartRegistered = func() (bool, error) { return false, nil }
	if c := checkByID(t, Doctor(f.in, f.pr), "autostart"); c.Level != LevelWarn || c.Summary != T(DocAutostartNotActive) {
		t.Fatalf("%+v", c)
	}
	f.pr.AutostartRegistered = nil
	if c := checkByID(t, Doctor(f.in, f.pr), "autostart"); c.Level != LevelUnknown || c.Summary != T(DocAutostartFileOnly) {
		t.Fatalf("%+v", c)
	}
	f.in.Args = []string{"--changed"}
	if c := checkByID(t, Doctor(f.in, f.pr), "autostart"); c.Level != LevelWarn || c.Summary != T(DocAutostartDiffers) {
		t.Fatalf("%+v", c)
	}
}

func TestDoctorClientStates(t *testing.T) {
	f := newDoctorFixture(t)
	if c := checkByID(t, Doctor(f.in, f.pr), "clients"); c.Summary != T(DocClientsNoneFound) {
		t.Fatalf("%+v", c)
	}
	cursor := mustClient(t, "cursor").Path(f.in.Env)
	writeFile(t, cursor, "{ broken")
	if c := checkByID(t, Doctor(f.in, f.pr), "clients"); c.Advice != T(DocClientsBrokenAdvice) {
		t.Fatalf("broken: %+v", c)
	}
	writeFile(t, cursor, `{"mcpServers": {"halyard": {"command": "/usr/bin/someone-else"}}}`)
	if c := checkByID(t, Doctor(f.in, f.pr), "clients"); c.Summary != T(DocClientsForeign, 1) {
		t.Fatalf("foreign: %+v", c)
	}
	writeFile(t, cursor, `{"mcpServers": {"halyard": {"command": "D:\\old\\halyard-mcp.exe"}}}`)
	if c := checkByID(t, Doctor(f.in, f.pr), "clients"); c.Summary != T(DocClientsOutdated, 1) || c.Fix != "register_client" {
		t.Fatalf("outdated: %+v", c)
	}
}

func TestDoctorDiskThresholds(t *testing.T) {
	f := newDoctorFixture(t)
	var asked string
	for free, want := range map[uint64]Level{DiskFailBelow - 1: LevelFail, DiskWarnBelow - 1: LevelWarn, DiskWarnBelow: LevelOK} {
		free := free
		f.pr.FreeBytes = func(p string) (uint64, error) { asked = p; return free, nil }
		if c := checkByID(t, Doctor(f.in, f.pr), "disk"); c.Level != want {
			t.Errorf("%d bytes: %s", free, c.Level)
		}
	}
	// The data folder does not exist yet: the nearest existing parent is
	// measured instead.
	if st, err := os.Stat(asked); err != nil || !st.IsDir() {
		t.Fatalf("measured %q", asked)
	}
}

func TestDoctorJSON(t *testing.T) {
	f := newDoctorFixture(t)
	f.healthy(t)
	js, err := Doctor(f.in, f.pr).JSON()
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Schema int    `json:"schema"`
		OS     string `json:"os"`
		OK     bool   `json:"ok"`
		Checks []struct {
			ID, Level, Summary string
			Data               json.RawMessage
		} `json:"checks"`
	}
	if err := json.Unmarshal(js, &back); err != nil {
		t.Fatal(err)
	}
	if back.Schema != 1 || back.OS != "windows" || !back.OK || len(back.Checks) != 8 {
		t.Fatalf("%s", js)
	}
	for _, c := range back.Checks {
		if c.ID == "" || c.Summary == "" || c.Level == "" {
			t.Fatalf("incomplete check %+v", c)
		}
	}
	var clients []Status
	for _, c := range back.Checks {
		if c.ID == "clients" {
			json.Unmarshal(c.Data, &clients)
		}
	}
	if len(clients) != len(Clients()) {
		t.Fatalf("clients data: %d", len(clients))
	}
}

// Every Text constant has an entry, every entry has a constant (or is a
// check title), every check has a title, and placeholders are plain verbs.
func TestTextTable(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	consts := map[Text]bool{}
	for _, f := range pkgs["setup"].Files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, sp := range g.Specs {
				vs := sp.(*ast.ValueSpec)
				if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "Text" {
					continue
				}
				for _, v := range vs.Values {
					lit := v.(*ast.BasicLit)
					consts[Text(strings.Trim(lit.Value, `"`))] = true
				}
			}
		}
	}
	tbl := Texts()
	for k := range consts {
		if _, ok := tbl[k]; !ok {
			t.Errorf("key %s has no text", k)
		}
	}
	for k, v := range tbl {
		if !consts[k] && !strings.HasPrefix(string(k), "check.") {
			t.Errorf("text %s has no key constant", k)
		}
		if strings.TrimSpace(v) == "" {
			t.Errorf("text %s is empty", k)
		}
	}
	for _, c := range Doctor(newDoctorFixture(t).in, Probes{}).Checks {
		if _, ok := tbl[Text("check."+c.ID)]; !ok {
			t.Errorf("check %s has no title", c.ID)
		}
	}
	verbs := regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z%]`)
	for k, v := range tbl {
		for _, m := range verbs.FindAllString(v, -1) {
			if !strings.ContainsAny(m[len(m)-1:], "sdqf%") {
				t.Errorf("text %s uses an unexpected verb %s", k, m)
			}
		}
	}
	if T("no.such.key") != "no.such.key" {
		t.Fatal("unknown key")
	}
}
