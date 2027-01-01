package setup

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"halyard/internal/paths"
)

// Claude Code's entry is "halyard-code": the Claude app hands its own copy of
// claude_desktop_config.json's "halyard" entry to every Claude Code session
// it opens, and that copy wins over an entry of the same name in
// ~/.claude.json (seen 28 Dec 2026).

func servers(t *testing.T, path string) map[string]struct {
	Command string `json:"command"`
} {
	t.Helper()
	var v struct {
		MCPServers map[string]struct {
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &v); err != nil {
		t.Fatal(err)
	}
	return v.MCPServers
}

func oldClaudeCode(t *testing.T, e Env, s Server, extra string) string {
	t.Helper()
	c := mustClient(t, "claude-code")
	cmd, _ := json.Marshal(s.Command)
	writeFile(t, c.Path(e), `{"numStartups": 3, "mcpServers": {`+extra+`"halyard": {"type": "stdio", "command": `+string(cmd)+`}}}`)
	return c.Path(e)
}

func TestClaudeCodeEntryIsHalyardCode(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	c := mustClient(t, "claude-code")
	if c.EntryName(s) != "halyard-code" || ClaudeCodeServerName != "halyard-code" {
		t.Fatalf("name %q", c.EntryName(s))
	}
	// every other client keeps "halyard", Claude Desktop above all
	for _, o := range Clients() {
		if o.ID != "claude-code" && o.EntryName(s) != DefaultServerName {
			t.Fatalf("%s: %q", o.ID, o.EntryName(s))
		}
	}
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	m := servers(t, c.Path(e))
	if _, ok := m["halyard-code"]; !ok || len(m) != 1 {
		t.Fatalf("servers %v", m)
	}
	if st := stateOf(t, e, s, "claude-code"); st.State != StateRegistered || st.Entry != "halyard-code" {
		t.Fatalf("state %+v", st)
	}
}

func TestRegisterReplacesOldClaudeCodeEntry(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	c := mustClient(t, "claude-code")
	path := oldClaudeCode(t, e, s, `"other": {"command": "/usr/bin/other"}, `)
	orig := readFile(t, path)
	// the doctor and Settings see the old entry as out of date, not as
	// registered and not as missing
	if st := stateOf(t, e, s, "claude-code"); st.State != StateOutdated {
		t.Fatalf("old entry state %s", st.State)
	}
	res, err := Register(e, c, s, testNow)
	if err != nil || !res.Changed || res.Backup == "" || readFile(t, res.Backup) != orig {
		t.Fatalf("register %+v %v", res, err)
	}
	m := servers(t, path)
	if _, old := m["halyard"]; old || m["halyard-code"].Command != s.Command || m["other"].Command != "/usr/bin/other" {
		t.Fatalf("servers %v", m)
	}
	if !strings.Contains(readFile(t, path), `"numStartups": 3`) {
		t.Fatal("lost other keys")
	}
	if st := stateOf(t, e, s, "claude-code"); st.State != StateRegistered {
		t.Fatalf("state %s", st.State)
	}
	// both names at once (an older Halyard's and the current one): the old
	// one goes, the current stays
	cmd, _ := json.Marshal(s.Command)
	writeFile(t, path, `{"mcpServers": {"halyard": {"command": `+string(cmd)+`}, "halyard-code": {"type": "stdio", "command": `+string(cmd)+`}}}`)
	if st := stateOf(t, e, s, "claude-code"); st.State != StateOutdated {
		t.Fatalf("both names state %s", st.State)
	}
	if res, err := Register(e, c, s, testNow.Add(time.Second)); err != nil || !res.Changed {
		t.Fatalf("register both %+v %v", res, err)
	}
	if m := servers(t, path); len(m) != 1 || m["halyard-code"].Command != s.Command {
		t.Fatalf("servers %v", m)
	}
}

func TestSomeoneElsesHalyardEntryStays(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	c := mustClient(t, "claude-code")
	writeFile(t, c.Path(e), `{"mcpServers": {"halyard": {"command": "C:\\tools\\other-halyard.exe"}}}`)
	if st := stateOf(t, e, s, "claude-code"); st.State != StateMissing {
		t.Fatalf("state %s", st.State)
	}
	moved, errs := MoveOldEntries(e, s, testNow)
	if len(moved) != 0 || len(errs) != 0 {
		t.Fatalf("moved %v %v", moved, errs)
	}
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	m := servers(t, c.Path(e))
	if m["halyard"].Command != `C:\tools\other-halyard.exe` || m["halyard-code"].Command != s.Command {
		t.Fatalf("servers %v", m)
	}
	if _, err := Unregister(e, c, s, testNow.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if m := servers(t, c.Path(e)); len(m) != 1 || m["halyard"].Command != `C:\tools\other-halyard.exe` {
		t.Fatalf("after removal %v", m)
	}
}

func TestUnregisterTakesOutBothNames(t *testing.T) {
	for _, both := range []bool{false, true} {
		e := testEnv(t, "windows")
		s := testServer("windows")
		c := mustClient(t, "claude-code")
		extra := ""
		if both {
			cmd, _ := json.Marshal(s.Command)
			extra = `"halyard-code": {"type": "stdio", "command": ` + string(cmd) + `}, `
		}
		path := oldClaudeCode(t, e, s, extra)
		res, err := Unregister(e, c, s, testNow)
		if err != nil || !res.Changed {
			t.Fatalf("both=%v: %+v %v", both, res, err)
		}
		if m := servers(t, path); len(m) != 0 {
			t.Fatalf("both=%v: left %v", both, m)
		}
	}
	// the uninstall too
	e := testEnv(t, "windows")
	s := testServer("windows")
	path := oldClaudeCode(t, e, s, "")
	r := UninstallClients(e, s, paths.At(e.Home, e.Home+"/d.sock"), testNow)
	if len(r.Removed) != 1 || r.Removed[0].Client != "claude-code" {
		t.Fatalf("uninstall %+v", r)
	}
	if m := servers(t, path); len(m) != 0 {
		t.Fatalf("left %v", m)
	}
}

func TestMoveOldEntriesNeverAddsHalyard(t *testing.T) {
	e := testEnv(t, "windows")
	s := testServer("windows")
	c := mustClient(t, "claude-code")
	// no file at all, a file without Halyard, a Claude Desktop "halyard"
	// entry: nothing is written anywhere
	moved, errs := MoveOldEntries(e, s, testNow)
	if len(moved) != 0 || len(errs) != 0 {
		t.Fatalf("moved %v %v", moved, errs)
	}
	if _, err := os.Stat(c.Path(e)); err == nil {
		t.Fatal("created Claude Code's file")
	}
	writeFile(t, c.Path(e), `{"numStartups": 1}`)
	d := mustClient(t, "claude-desktop")
	cmd, _ := json.Marshal(s.Command)
	desk := `{"mcpServers": {"halyard": {"command": ` + string(cmd) + `}}}`
	writeFile(t, d.Path(e), desk)
	if moved, errs := MoveOldEntries(e, s, testNow); len(moved) != 0 || len(errs) != 0 {
		t.Fatalf("moved %v %v", moved, errs)
	}
	if readFile(t, c.Path(e)) != `{"numStartups": 1}` || readFile(t, d.Path(e)) != desk || len(backups(t, c.Path(e))) != 0 {
		t.Fatal("a file was changed")
	}
	// an older Halyard's entry: moved once, with a backup; a second run
	// changes nothing
	path := oldClaudeCode(t, e, s, "")
	moved, errs = MoveOldEntries(e, s, testNow)
	if len(errs) != 0 || len(moved) != 1 || moved[0].Client != "claude-code" || moved[0].Backup == "" {
		t.Fatalf("moved %+v %v", moved, errs)
	}
	if m := servers(t, path); len(m) != 1 || m["halyard-code"].Command != s.Command {
		t.Fatalf("servers %v", m)
	}
	if moved, _ := MoveOldEntries(e, s, testNow.Add(time.Second)); len(moved) != 0 {
		t.Fatalf("second run %v", moved)
	}
	if readFile(t, d.Path(e)) != desk {
		t.Fatal("Claude Desktop's entry changed")
	}
}

// The hint for adding Halyard to Claude Code by hand names the same entry.
func TestClaudeCodeHintNamesHalyardCode(t *testing.T) {
	if s := T(NoteClaudeCode); !strings.Contains(s, "--scope user "+ClaudeCodeServerName+" ") {
		t.Fatalf("hint %q", s)
	}
}

// After Halyard is added to Claude Code, the hint names both ways it is
// loaded: a new session, or a new thread in a Claude project.
func TestClaudeCodeReopenHint(t *testing.T) {
	if s := T(ReopenClaudeCode); !strings.Contains(s, "new Claude Code session") || !strings.Contains(s, "new thread in your Claude project") {
		t.Fatalf("hint %q", s)
	}
}
