package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// All paths live under t.TempDir(); nothing here reads a real config.

var testNow = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

// fakeToken stands in for a secret another server keeps in the same file.
// No message or status may ever contain it.
const fakeToken = "tok_TEST_0000_not_a_real_secret"

func testEnv(t *testing.T, goos string) Env {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return Env{
		OS:           goos,
		Home:         home,
		AppData:      filepath.Join(home, "AppData", "Roaming"),
		LocalAppData: filepath.Join(home, "AppData", "Local"),
		User:         `TESTPC\tester`,
		UID:          501,
	}
}

func testServer(goos string) Server {
	if goos == "windows" {
		return Server{Name: DefaultServerName, Command: `C:\Program Files\Halyard\bin\halyard-mcp.exe`}
	}
	return Server{Name: DefaultServerName, Command: "/opt/halyard/bin/halyard-mcp"}
}

func mustClient(t *testing.T, id string) Client {
	t.Helper()
	c, ok := ClientByID(id)
	if !ok {
		t.Fatalf("no client %q", id)
	}
	return c
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func stateOf(t *testing.T, e Env, s Server, id string) Status {
	t.Helper()
	for _, st := range Scan(e, s) {
		if st.ID == id {
			return st
		}
	}
	t.Fatalf("scan has no %q", id)
	return Status{}
}

func errKey(err error) Text {
	var e *Error
	if errors.As(err, &e) {
		return e.Key
	}
	return ""
}

func backups(t *testing.T, path string) []string {
	t.Helper()
	m, err := filepath.Glob(path + ".halyard-backup-*")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRegisterCreatesMissingFileEveryClient(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		for _, c := range Clients() {
			t.Run(goos+"/"+c.ID, func(t *testing.T) {
				e := testEnv(t, goos)
				s := testServer(goos)
				path := c.Path(e)
				if path == "" {
					if _, err := Register(e, c, s, testNow); errKey(err) != ErrUnsupported {
						t.Fatalf("unsupported client: got %v", err)
					}
					return
				}
				if !strings.HasPrefix(path, e.Home) {
					t.Fatalf("path %s is outside the test home", path)
				}
				if got := stateOf(t, e, s, c.ID).State; got != StateMissing {
					t.Fatalf("before: %s", got)
				}
				res, err := Register(e, c, s, testNow)
				if err != nil || !res.Changed || res.Backup != "" {
					t.Fatalf("register: %+v %v", res, err)
				}
				// The person is told how the app loads the change.
				if want := c.Name; c.ID == "claude-code" {
					if res.Reopen != T(ReopenClaudeCode) {
						t.Fatalf("reopen %q", res.Reopen)
					}
				} else if !strings.Contains(res.Reopen, want) {
					t.Fatalf("reopen %q does not name %s", res.Reopen, want)
				}
				if got := stateOf(t, e, s, c.ID).State; got != StateRegistered {
					t.Fatalf("after: %s", got)
				}
				first := readFile(t, path)
				res, err = Register(e, c, s, testNow)
				if err != nil || res.Changed || res.Reopen != "" {
					t.Fatalf("second register should change nothing: %+v %v", res, err)
				}
				if readFile(t, path) != first {
					t.Fatal("second register rewrote the file")
				}
				if c.Format != FormatTOML {
					var v map[string]any
					if err := json.Unmarshal([]byte(first), &v); err != nil {
						t.Fatalf("new file is not JSON: %v", err)
					}
				}
				res, err = Unregister(e, c, s, testNow)
				if err != nil || !res.Changed || len(backups(t, path)) != 1 {
					t.Fatalf("unregister: %+v %v", res, err)
				}
				if got := stateOf(t, e, s, c.ID).State; got != StateMissing {
					t.Fatalf("after unregister: %s", got)
				}
			})
		}
	}
}

func TestRegisterKeepsEverythingElse(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	c := mustClient(t, "claude-code")
	path := c.Path(e)
	// Four-space indent, CRLF, unknown keys before and after, another
	// server holding a secret, unicode and escapes.
	orig := "{\r\n" +
		"    \"numStartups\": 42,\r\n" +
		"    \"mcpServers\": {\r\n" +
		"        \"other\": {\r\n" +
		"            \"command\": \"/usr/bin/other\",\r\n" +
		"            \"env\": { \"TOKEN\": \"" + fakeToken + "\" }\r\n" +
		"        }\r\n" +
		"    },\r\n" +
		"    \"projects\": { \"C:\\\\work\\\\demo\": { \"allowedTools\": [] } },\r\n" +
		"    \"tipsHistory\": { \"caf\u00e9\": 1 }\r\n" +
		"}\r\n"
	writeFile(t, path, orig)

	res, err := Register(e, c, s, testNow)
	if err != nil || !res.Changed {
		t.Fatalf("register: %+v %v", res, err)
	}
	got := readFile(t, path)
	if b := backups(t, path); len(b) != 1 || readFile(t, b[0]) != orig || res.Backup != b[0] {
		t.Fatalf("backup: %v %q", b, res.Backup)
	}
	for _, keep := range []string{"\"numStartups\": 42,\r\n", fakeToken, "\"projects\": { \"C:\\\\work\\\\demo\": { \"allowedTools\": [] } },\r\n", "caf\u00e9"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("lost %q:\n%s", keep, got)
		}
	}
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Fatalf("mixed line endings:\n%q", got)
	}
	if !strings.Contains(got, "        \"halyard-code\": {\r\n            \"type\": \"stdio\",") {
		t.Fatalf("entry not indented like its neighbours:\n%s", got)
	}
	var v struct {
		MCPServers map[string]struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(got), &v); err != nil {
		t.Fatal(err)
	}
	if h := v.MCPServers[ClaudeCodeServerName]; h.Command != s.Command || h.Type != "stdio" || len(v.MCPServers) != 2 {
		t.Fatalf("entry: %+v", v.MCPServers)
	}

	// Removing gives back the original bytes.
	if _, err := Unregister(e, c, s, testNow.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if after := readFile(t, path); after != orig {
		t.Fatalf("round trip differs:\n%q\n%q", orig, after)
	}
}

func TestRoundTripLayouts(t *testing.T) {
	docs := map[string]string{
		"empty object":      "{}",
		"empty object nl":   "{}\n",
		"one line":          `{"theme": "dark"}`,
		"no servers key":    "{\n  \"a\": 1\n}\n",
		"empty servers":     "{\n  \"mcpServers\": {}\n}\n",
		"servers one line":  `{"mcpServers": {"x": {"command": "/bin/x"}}}`,
		"tabs":              "{\n\t\"mcpServers\": {\n\t\t\"x\": {\n\t\t\t\"command\": \"/bin/x\"\n\t\t}\n\t}\n}\n",
		"bom":               "\ufeff{\n  \"mcpServers\": {\n    \"x\": {\"command\": \"/bin/x\"}\n  }\n}\n",
		"no final newline":  "{\n  \"mcpServers\": {\n    \"x\": {\"command\": \"/bin/x\"}\n  }\n}",
		"servers is last":   "{\n  \"a\": [1, 2, {\"b\": null}],\n  \"mcpServers\": {\n    \"x\": {\"command\": \"/bin/x\", \"args\": [\"--y\"]}\n  }\n}\n",
		"escaped key order": "{\n  \"mcp\\u0053ervers\": {\n    \"x\": {\"command\": \"/bin/x\"}\n  }\n}\n",
	}
	c := mustClient(t, "cursor")
	s := testServer("linux")
	for name, orig := range docs {
		t.Run(name, func(t *testing.T) {
			e := testEnv(t, "linux")
			path := c.Path(e)
			writeFile(t, path, orig)
			if _, err := Register(e, c, s, testNow); err != nil {
				t.Fatal(err)
			}
			got := readFile(t, path)
			var v struct {
				MCPServers map[string]map[string]any `json:"mcpServers"`
			}
			if err := json.Unmarshal(bytes.TrimPrefix([]byte(got), utf8BOM), &v); err != nil {
				t.Fatalf("not JSON: %v\n%s", err, got)
			}
			if v.MCPServers["halyard"]["command"] != s.Command {
				t.Fatalf("entry missing:\n%s", got)
			}
			if strings.HasPrefix(orig, "\ufeff") != strings.HasPrefix(got, "\ufeff") {
				t.Fatal("byte order mark changed")
			}
			if st := stateOf(t, e, s, c.ID).State; st != StateRegistered {
				t.Fatalf("state %s", st)
			}
			if _, err := Unregister(e, c, s, testNow); err != nil {
				t.Fatal(err)
			}
			after := readFile(t, path)
			// Removal restores the bytes, except that a servers table this
			// tool created stays behind empty.
			if after != orig {
				var a, b any
				json.Unmarshal(bytes.TrimPrefix([]byte(orig), utf8BOM), &a)
				json.Unmarshal(bytes.TrimPrefix([]byte(after), utf8BOM), &b)
				if m, ok := b.(map[string]any); ok {
					if sv, ok := m["mcpServers"].(map[string]any); ok && len(sv) == 0 {
						if om, ok := a.(map[string]any); ok {
							if _, had := om["mcpServers"]; !had {
								delete(m, "mcpServers")
							}
						}
					}
				}
				aj, _ := json.Marshal(a)
				bj, _ := json.Marshal(b)
				if !bytes.Equal(aj, bj) {
					t.Fatalf("round trip changed meaning:\n%q\n%q", orig, after)
				}
			}
		})
	}
}

func TestUpdateOutdatedEntryKeepsUnknownFields(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	c := mustClient(t, "claude-desktop")
	path := c.Path(e)
	orig := `{
  "mcpServers": {
    "halyard": {
      "command": "D:\\old\\bin\\halyard-mcp.exe",
      "args": ["--old"],
      "disabled": false
    }
  },
  "globalShortcut": "Ctrl+Space"
}
`
	writeFile(t, path, orig)
	if st := stateOf(t, e, s, c.ID).State; st != StateOutdated {
		t.Fatalf("state %s", st)
	}
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	want := `{
  "mcpServers": {
    "halyard": {
      "command": "C:\\Program Files\\Halyard\\bin\\halyard-mcp.exe",
      "disabled": false
    }
  },
  "globalShortcut": "Ctrl+Space"
}
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if st := stateOf(t, e, s, c.ID).State; st != StateRegistered {
		t.Fatalf("state %s", st)
	}
}

func TestForeignEntryIsLeftAlone(t *testing.T) {
	cases := map[string]struct {
		id, doc string
	}{
		"json other program": {"gemini-cli", `{"mcpServers": {"halyard": {"command": "/usr/bin/someone-else"}}}`},
		"json remote url":    {"gemini-cli", `{"mcpServers": {"halyard": {"httpUrl": "https://example.invalid/mcp"}}}`},
		"toml other program": {"codex", "[mcp_servers.halyard]\ncommand = \"/usr/bin/someone-else\"\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := testEnv(t, "linux")
			s := testServer("linux")
			c := mustClient(t, tc.id)
			path := c.Path(e)
			writeFile(t, path, tc.doc)
			st := stateOf(t, e, s, c.ID)
			if st.State != StateForeign || st.Problem == "" {
				t.Fatalf("state %+v", st)
			}
			if _, err := Register(e, c, s, testNow); errKey(err) != ErrNotOurs {
				t.Fatalf("register: %v", err)
			}
			if _, err := Unregister(e, c, s, testNow); errKey(err) != ErrNotOurs {
				t.Fatalf("unregister: %v", err)
			}
			if readFile(t, path) != tc.doc || len(backups(t, path)) != 0 {
				t.Fatal("foreign entry's file was touched")
			}
		})
	}
}

func TestBrokenFilesAreRefused(t *testing.T) {
	cases := map[string]struct {
		id, doc string
		key     Text
	}{
		"comment in strict json": {"claude-desktop", "{\n  // note\n  \"mcpServers\": {\"x\": {\"env\": {\"T\": \"" + fakeToken + "\"}}}\n}\n", ErrBrokenFile},
		"trailing comma strict":  {"cursor", "{\"mcpServers\": {\"x\": {\"command\": \"" + fakeToken + "\"},}}", ErrBrokenFile},
		"cut off":                {"cursor", "{\"mcpServers\": {\"x\": {\"command\": \"" + fakeToken, ErrBrokenFile},
		"top level array":        {"cursor", "[1, 2]", ErrBrokenFile},
		"two documents":          {"cursor", "{} {}", ErrBrokenFile},
		"servers not object":     {"cursor", "{\"mcpServers\": [\"" + fakeToken + "\"]}", ErrNotObject},
		"duplicate servers":      {"cursor", "{\"mcpServers\": {}, \"mcpServers\": {}}", ErrDuplicateKey},
		"duplicate entry":        {"cursor", "{\"mcpServers\": {\"halyard\": {}, \"halyard\": {}}}", ErrDuplicateKey},
		"entry not object":       {"cursor", "{\"mcpServers\": {\"halyard\": \"" + fakeToken + "\"}}", ErrNotObject},
		"jsonc unclosed comment": {"zed", "{ /* " + fakeToken + " }", ErrBrokenFile},
		"toml bad line":          {"codex", "model = \"x\"\nthis is not toml " + fakeToken + "\n", ErrBrokenFile},
		"toml open string":       {"codex", "model = \"" + fakeToken + "\n", ErrBrokenFile},
		"toml open array":        {"codex", "a = [\n\"" + fakeToken + "\",\n", ErrBrokenFile},
		"toml dotted entry":      {"codex", "mcp_servers.halyard.command = \"/opt/halyard/bin/halyard-mcp\"\n", ErrUnsafeForm},
		"toml inline servers":    {"codex", "mcp_servers = { other = { command = \"/bin/x\" } }\n", ErrUnsafeForm},
		"toml array of tables":   {"codex", "[[mcp_servers.halyard]]\ncommand = \"/bin/x\"\n", ErrUnsafeForm},
		"toml inline entry":      {"codex", "[mcp_servers]\nhalyard = { command = \"/opt/halyard/bin/halyard-mcp\" }\n", ErrUnsafeForm},
		"toml dotted managed":    {"codex", "[mcp_servers.halyard]\ncommand = \"/opt/halyard/bin/halyard-mcp\"\nenv.A = \"1\"\n", ErrUnsafeForm},
		"toml twice":             {"codex", "[mcp_servers.halyard]\ncommand = \"/opt/halyard/bin/halyard-mcp\"\n[mcp_servers.halyard]\ncommand = \"/opt/halyard/bin/halyard-mcp\"\n", ErrDuplicateKey},
		"toml only subtable":     {"codex", "[mcp_servers.halyard.env]\nA = \"1\"\n", ErrUnsafeForm},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := testEnv(t, "windows")
			s := testServer("windows")
			c := mustClient(t, tc.id)
			path := c.Path(e)
			writeFile(t, path, tc.doc)
			_, err := Register(e, c, s, testNow)
			if errKey(err) != tc.key {
				t.Fatalf("register: got %v (%s), want %s", err, errKey(err), tc.key)
			}
			msg := err.Error()
			st := stateOf(t, e, s, c.ID)
			if st.State != StateBroken {
				t.Fatalf("scan state %s", st.State)
			}
			for _, out := range []string{msg, st.Problem} {
				if strings.Contains(out, fakeToken) {
					t.Fatalf("message leaks file content: %s", out)
				}
			}
			if tc.key == ErrBrokenFile && !strings.Contains(msg, "line ") {
				t.Fatalf("no position in %q", msg)
			}
			if readFile(t, path) != tc.doc || len(backups(t, path)) != 0 {
				t.Fatal("broken file was touched")
			}
		})
	}
}

func TestJSONCKeepsComments(t *testing.T) {
	e := testEnv(t, "linux")
	s := testServer("linux")
	c := mustClient(t, "zed")
	path := c.Path(e)
	orig := `// Zed settings
{
  "theme": "One Dark", // keep me
  /* block
     comment */
  "context_servers": {
    "other": { "command": "/bin/other", }, // trailing comma stays
  },
}
`
	writeFile(t, path, orig)
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	for _, keep := range []string{"// Zed settings", "// keep me", "/* block\n     comment */", "// trailing comma stays"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("lost %q:\n%s", keep, got)
		}
	}
	if raw, found, err := jsonGet([]byte(got), true, c.Container, s.Name); err != nil || !found || !jsonEqual(raw, c.entry(s)) {
		t.Fatalf("entry: %s %v %v\n%s", raw, found, err, got)
	}
	if _, err := Unregister(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	if after := readFile(t, path); after != orig {
		t.Fatalf("round trip:\n%s", after)
	}
}

func TestCodexTOML(t *testing.T) {
	e := testEnv(t, "linux")
	s := testServer("linux")
	s.Args = []string{"--profile", "work dir"}
	s.Env = map[string]string{"HALYARD_LOG": "info"}
	c := mustClient(t, "codex")
	path := c.Path(e)
	orig := "# Codex config\r\n" +
		"model = \"some-model\"\r\n" +
		"\r\n" +
		"[mcp_servers.other]\r\n" +
		"command = \"npx\"\r\n" +
		"args = [\r\n  \"-y\",\r\n  \"other-server\",\r\n]\r\n" +
		"env = { \"TOKEN\" = \"" + fakeToken + "\" }\r\n" +
		"\r\n" +
		"[profiles.fast]\r\n" +
		"model = \"other\" # comment\r\n"
	writeFile(t, path, orig)
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	want := orig + "\r\n[mcp_servers.halyard]\r\n" +
		"command = \"/opt/halyard/bin/halyard-mcp\"\r\n" +
		"args = [\"--profile\", \"work dir\"]\r\n" +
		"env = { HALYARD_LOG = \"info\" }\r\n"
	if got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
	if st := stateOf(t, e, s, c.ID).State; st != StateRegistered {
		t.Fatalf("state %s", st)
	}

	// Changed by hand: a comment and an extra key inside our table stay,
	// the command is brought back.
	edited := strings.Replace(got, "command = \"/opt/halyard/bin/halyard-mcp\"", "# mine\r\ncommand = '/old/halyard-mcp'\r\nstartup_timeout_sec = 20", 1)
	writeFile(t, path, edited)
	if st := stateOf(t, e, s, c.ID).State; st != StateOutdated {
		t.Fatalf("state %s", st)
	}
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	got = readFile(t, path)
	if !strings.Contains(got, "# mine\r\ncommand = \"/opt/halyard/bin/halyard-mcp\"\r\nstartup_timeout_sec = 20\r\n") {
		t.Fatalf("update lost hand edits:\n%q", got)
	}

	if _, err := Unregister(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	if after := readFile(t, path); after != orig+"\r\n" && after != orig {
		t.Fatalf("round trip:\n%q", after)
	}
}

func TestCodexEnvSubtable(t *testing.T) {
	e := testEnv(t, "linux")
	s := testServer("linux")
	s.Env = map[string]string{"A": "1"}
	c := mustClient(t, "codex")
	path := c.Path(e)
	orig := "[mcp_servers.halyard]\ncommand = \"/opt/halyard/bin/halyard-mcp\"\n\n[mcp_servers.halyard.env]\nA = \"0\"\nB = \"2\"\n\n[other]\nx = 1\n"
	writeFile(t, path, orig)
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	want := "[mcp_servers.halyard]\ncommand = \"/opt/halyard/bin/halyard-mcp\"\n\n[mcp_servers.halyard.env]\nA = \"1\"\n\n[other]\nx = 1\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("got:\n%s", got)
	}
	if _, err := Unregister(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "[other]\nx = 1\n" {
		t.Fatalf("after removal:\n%q", got)
	}
}

// A Codex config whose mcp_servers is an array of tables ([[mcp_servers]])
// is not a form Codex reads; adding [mcp_servers.halyard] after it put our
// entry inside the array's last element and left the file unusable for
// Codex (checked against Python's tomllib). Such a file is refused
// and left as it is.
func TestTOMLArrayOfServerTablesIsRefused(t *testing.T) {
	s := testServer("linux")
	want := tomlServer{command: s.Command}
	for _, doc := range []string{
		"[[mcp_servers]]\nname = \"x\"\n",
		"model = \"m\"\n[[ mcp_servers ]]\ncommand = \"x\"\n[other]\na = 1\n",
		"[[\"mcp_servers\"]]\n",
	} {
		for _, remove := range []bool{false, true} {
			out, changed, err := tomlServerEdit([]byte(doc), "mcp_servers", "halyard", want, remove, s.ownedBy)
			if err == nil && changed {
				t.Errorf("remove=%v: %q edited into %q", remove, doc, out)
			}
		}
	}
}

func TestTOMLQuotedHeaderAndWindowsPath(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	c := mustClient(t, "codex")
	path := c.Path(e)
	orig := "[ \"mcp_servers\" . 'halyard' ] # ours\ncommand = 'D:\\old\\halyard-mcp.exe'\n"
	writeFile(t, path, orig)
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	want := "[ \"mcp_servers\" . 'halyard' ] # ours\ncommand = \"C:\\\\Program Files\\\\Halyard\\\\bin\\\\halyard-mcp.exe\"\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestSnippetsAreValid(t *testing.T) {
	s := testServer("windows")
	s.Args = []string{"--x"}
	s.Env = map[string]string{"K": `va"l\ue`}
	for _, c := range Clients() {
		text, err := Snippet(c, s)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		if c.Format == FormatTOML {
			d, err := parseTOMLDoc(text)
			if err != nil || !d.hasTable("mcp_servers", "halyard") {
				t.Fatalf("%s: %v\n%s", c.ID, err, text)
			}
			out, changed, err := tomlServerEdit([]byte(text), "mcp_servers", "halyard", tomlServer{command: s.Command, args: s.Args, env: s.Env}, false, s.ownedBy)
			if err != nil || changed {
				t.Fatalf("%s: snippet not current: %v\n%s", c.ID, err, out)
			}
			continue
		}
		raw, found, err := jsonGet([]byte(text), false, c.Container, c.EntryName(s))
		if err != nil || !found || !jsonEqual(raw, c.entry(s)) {
			t.Fatalf("%s: %v\n%s", c.ID, err, text)
		}
	}
	g, err := GenericSnippet(s)
	if err != nil || !json.Valid([]byte(g)) || !strings.Contains(g, `"mcpServers"`) {
		t.Fatalf("generic: %v\n%s", err, g)
	}
}

func TestServerValidate(t *testing.T) {
	good := testServer("windows")
	if err := good.Validate("windows"); err != nil {
		t.Fatal(err)
	}
	bad := []Server{
		{Name: "", Command: good.Command},
		{Name: "hal yard", Command: good.Command},
		{Name: strings.Repeat("a", 65), Command: good.Command},
		{Name: "halyard", Command: `halyard-mcp.exe`},
		{Name: "halyard", Command: `C:\x` + "\n" + `y.exe`},
		{Name: "halyard", Command: good.Command, Args: []string{"a\x00"}},
		{Name: "halyard", Command: good.Command, Env: map[string]string{"A=B": "1"}},
	}
	for i, s := range bad {
		if err := s.Validate("windows"); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
	if err := (Server{Name: "halyard", Command: `C:\x.exe`}).Validate("linux"); err == nil {
		t.Fatal("windows path accepted on linux")
	}
	if _, err := Register(testEnv(t, "linux"), mustClient(t, "cursor"), bad[3], testNow); errKey(err) != ErrBadServerName && errKey(err) != ErrBadCommand {
		t.Fatalf("register with bad server: %v", err)
	}
}

func TestSymlinkedConfigIsEditedInPlace(t *testing.T) {
	e := testEnv(t, "linux")
	s := testServer("linux")
	c := mustClient(t, "cursor")
	path := c.Path(e)
	target := filepath.Join(e.Home, "dotfiles", "cursor-mcp.json")
	writeFile(t, target, "{}\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("cannot create links here: %v", err)
	}
	res, err := Register(e, c, s, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("link was replaced by a file")
	}
	if !strings.Contains(readFile(t, target), "halyard-mcp") || res.Path == path {
		t.Fatalf("target not edited: %+v", res)
	}

	// A link to nothing is refused.
	os.Remove(target)
	if _, err := Register(e, c, s, testNow); errKey(err) != ErrDanglingLink {
		t.Fatalf("dangling: %v", err)
	}
}

func TestConfigThatIsAFolderIsRefused(t *testing.T) {
	e := testEnv(t, "linux")
	c := mustClient(t, "cursor")
	if err := os.MkdirAll(c.Path(e), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Register(e, c, testServer("linux"), testNow); errKey(err) != ErrNotRegular {
		t.Fatalf("got %v", err)
	}
}

// A read-only config is refused before anything is written: no backup, no
// temporary file, a plain message (found by packaging/installtest).
func TestReadOnlyFileIsRefused(t *testing.T) {
	e := testEnv(t, "linux")
	s := testServer("linux")
	c := mustClient(t, "cursor")
	p := c.Path(e)
	for _, tc := range []struct {
		start  string
		remove bool
	}{
		{`{"mcpServers": {"other": {"command": "/opt/other", "env": {"T": "` + fakeToken + `"}}}}`, false},
		{`{"mcpServers": {"halyard": {"command": "/opt/halyard/bin/halyard-mcp"}, "other": {"env": {"T": "` + fakeToken + `"}}}}`, true},
	} {
		writeFile(t, p, tc.start)
		if err := os.Chmod(p, 0o444); err != nil {
			t.Fatal(err)
		}
		var err error
		if tc.remove {
			_, err = Unregister(e, c, s, testNow)
		} else {
			_, err = Register(e, c, s, testNow)
		}
		_ = os.Chmod(p, 0o600)
		if errKey(err) != ErrReadOnly || strings.Contains(err.Error(), fakeToken) {
			t.Fatalf("remove=%v: got %v", tc.remove, err)
		}
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".*halyard-tmp-*"))
		if readFile(t, p) != tc.start || len(backups(t, p)) != 0 || len(left) != 0 {
			t.Fatalf("changed, backed up or left a temporary file: %v %v", backups(t, p), left)
		}
	}
}

func TestChangedWhileEditingIsRetried(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.json")
	writeFile(t, path, "{}")
	if err := writeAtomic(path, []byte("{\"a\":1}"), 0o600, []byte("{ }"), false); !errors.Is(err, errChanged) {
		t.Fatalf("stale content accepted: %v", err)
	}
	if err := writeAtomic(path, []byte("{\"a\":1}"), 0o600, nil, true); !errors.Is(err, errChanged) {
		t.Fatalf("file appeared but write went on: %v", err)
	}
	if readFile(t, path) != "{}" {
		t.Fatal("file replaced")
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".*halyard-tmp-*"))
	if len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestDetect(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	for _, st := range Scan(e, s) {
		if st.Detected {
			t.Fatalf("%s detected in an empty home", st.ID)
		}
	}
	os.MkdirAll(filepath.Join(e.Home, ".cursor"), 0o700)
	os.MkdirAll(filepath.Join(e.Home, ".claude"), 0o700)
	os.MkdirAll(filepath.Join(e.AppData, "Code", "User"), 0o700)
	want := map[string]bool{"cursor": true, "claude-code": true, "copilot": true}
	for _, st := range Scan(e, s) {
		if st.Detected != want[st.ID] {
			t.Fatalf("%s detected=%v", st.ID, st.Detected)
		}
	}
	// CODEX_HOME and COPILOT_HOME move the files.
	e.CodexHome = filepath.Join(e.Home, "elsewhere", "codex")
	if p := mustClient(t, "codex").Path(e); p != filepath.Join(e.CodexHome, "config.toml") {
		t.Fatal(p)
	}
	e.CopilotHome = filepath.Join(e.Home, "elsewhere", "copilot")
	if p := mustClient(t, "copilot").Path(e); p != filepath.Join(e.CopilotHome, "mcp-config.json") {
		t.Fatal(p)
	}
	if p := mustClient(t, "claude-desktop").Path(Env{OS: "linux", Home: e.Home}); p != "" {
		t.Fatalf("claude desktop on linux: %s", p)
	}
}

// The ChatGPT desktop app shares Codex's file: it is one entry under its own
// name, found by the app's package folder on Windows or by the Codex folder,
// and Add writes ~/.codex/config.toml either way.
func TestChatGPTDesktopAppIsTheCodexEntry(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	c := mustClient(t, "codex")
	if c.Name != "ChatGPT desktop app and Codex" {
		t.Fatalf("name %q", c.Name)
	}
	detected := func() bool { return stateOf(t, e, s, "codex").Detected }
	pk := filepath.Join(e.LocalAppData, "Packages")
	// a helper package with a similar name and a file are not the app
	os.MkdirAll(filepath.Join(pk, "OpenAI.CodexPrimaryRuntime.v26-1210-742-0_3k8sg7r9htsxt"), 0o700)
	writeFile(t, filepath.Join(pk, "OpenAI.Codex_file"), "x")
	if detected() {
		t.Fatal("found without the app")
	}
	os.MkdirAll(filepath.Join(pk, "OpenAI.Codex_2p2nqsd0c76g0"), 0o700)
	if !detected() {
		t.Fatal("the ChatGPT desktop app's package folder is not found")
	}
	if _, err := os.Stat(filepath.Join(e.Home, ".codex")); err == nil {
		t.Fatal("finding it made a folder")
	}
	res, err := Register(e, c, s, testNow)
	if err != nil || res.Path != filepath.Join(e.Home, ".codex", "config.toml") {
		t.Fatalf("register: %v %q", err, res.Path)
	}
	if !strings.Contains(readFile(t, res.Path), "[mcp_servers.halyard]") || !strings.Contains(res.Reopen, "ChatGPT desktop app and Codex") {
		t.Fatalf("file or reopen text: %q", res.Reopen)
	}
	// the package folder is a Windows sign only; elsewhere the Codex folder is
	m := testEnv(t, "darwin")
	os.MkdirAll(filepath.Join(m.LocalAppData, "Packages", "OpenAI.Codex_2p2nqsd0c76g0"), 0o700)
	if stateOf(t, m, testServer("darwin"), "codex").Detected {
		t.Fatal("found on macOS by a Windows folder")
	}
	os.MkdirAll(filepath.Join(m.Home, ".codex"), 0o700)
	if !stateOf(t, m, testServer("darwin"), "codex").Detected {
		t.Fatal("the Codex folder is not found on macOS")
	}
}

func TestEveryClientHasASource(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Clients() {
		if seen[c.ID] || !strings.HasPrefix(c.Source, "https://") || c.Name == "" || len(c.Container) == 0 {
			t.Fatalf("client %+v", c.ID)
		}
		seen[c.ID] = true
		if c.NoteKey != "" {
			if _, ok := Texts()[c.NoteKey]; !ok {
				t.Fatalf("%s note key missing", c.ID)
			}
		}
	}
}

// An empty APPDATA (or XDG folder) must not turn into a path relative to
// the current directory.
func TestMissingSystemFolderGivesNoPath(t *testing.T) {
	e := testEnv(t, "windows")
	e.AppData = ""
	s := testServer("windows")
	for _, id := range []string{"claude-desktop", "zed"} {
		c := mustClient(t, id)
		if p := c.Path(e); p != "" {
			t.Fatalf("%s: got path %q without APPDATA", id, p)
		}
		if _, err := Register(e, c, s, testNow); errKey(err) != ErrUnsupported {
			t.Fatalf("%s: register without APPDATA: %v", id, err)
		}
	}
	if p := mustClient(t, "cursor").Path(Env{OS: "linux", Home: "relative-home"}); p != "" {
		t.Fatalf("relative home gave %q", p)
	}
	for _, st := range Scan(e, s) {
		if (st.ID == "claude-desktop" || st.ID == "zed") && st.State != StateUnsupported {
			t.Fatalf("%s: %s", st.ID, st.State)
		}
	}
}
