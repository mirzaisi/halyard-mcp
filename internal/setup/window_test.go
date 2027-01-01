package setup

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

// Start at sign-in is switched from the window too. SetAutostart is
// the one code path for the command line and the window; the runner is a
// stand-in, so no real task is ever registered.
func TestSetAutostartOnOff(t *testing.T) {
	e := testEnv(t, "windows")
	a, err := AutostartFor(e, `C:\Program Files\Halyard\bin\halyard-daemon.exe`, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ran [][]string
	run := func(argv []string) error { ran = append(ran, argv); return nil }
	if err := SetAutostart(a, true, run); err != nil {
		t.Fatal(err)
	}
	if st, _ := CheckAutostart(a); st != AutostartInstalled || !equalCmds(ran, a.Register) {
		t.Fatalf("on: state %s, ran %v", st, ran)
	}
	ran = nil
	if err := SetAutostart(a, false, run); err != nil {
		t.Fatal(err)
	}
	if st, _ := CheckAutostart(a); st != AutostartAbsent || !equalCmds(ran, a.Unregister) {
		t.Fatalf("off: state %s, ran %v", st, ran)
	}
	// a register command that fails is an error (the window then says it is off);
	// an unregister that fails (no task there) is not
	boom := errors.New("refused")
	if err := SetAutostart(a, true, func([]string) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("failed register: %v", err)
	}
	if err := SetAutostart(a, false, func([]string) error { return boom }); err != nil {
		t.Fatalf("failed unregister: %v", err)
	}
	if st, _ := CheckAutostart(a); st != AutostartAbsent {
		t.Fatalf("after off: %s", st)
	}
}

// Antigravity is registered in its own user file (App, IDE and CLI share
// it); Cursor's entry carries type "stdio", which its field table requires.
func TestAntigravityAndCursorEntries(t *testing.T) {
	for _, tc := range []struct {
		id, path string
		typed    bool
	}{
		{"antigravity", filepath.Join(".gemini", "config", "mcp_config.json"), false},
		{"cursor", filepath.Join(".cursor", "mcp.json"), true},
	} {
		e := testEnv(t, "windows")
		c := mustClient(t, tc.id)
		if got, want := c.Path(e), filepath.Join(e.Home, tc.path); got != want {
			t.Fatalf("%s: path %s, want %s", tc.id, got, want)
		}
		if c.detect(e) {
			t.Fatalf("%s: detected without its folder", tc.id)
		}
		writeFile(t, c.Path(e), "{}\n")
		if !c.detect(e) {
			t.Fatalf("%s: not detected with its folder", tc.id)
		}
		s := testServer("windows")
		if _, err := Register(e, c, s, testNow); err != nil {
			t.Fatal(err)
		}
		var v struct {
			MCPServers map[string]struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal([]byte(readFile(t, c.Path(e))), &v); err != nil {
			t.Fatal(err)
		}
		got := v.MCPServers[DefaultServerName]
		if got.Command != s.Command || (got.Type == "stdio") != tc.typed {
			t.Fatalf("%s: entry %+v", tc.id, got)
		}
		if st := statusOf(t, e, c, s); st != StateRegistered {
			t.Fatalf("%s: state after register %s", tc.id, st)
		}
	}
}

func statusOf(t *testing.T, e Env, c Client, s Server) State {
	t.Helper()
	for _, st := range Scan(e, s) {
		if st.ID == c.ID {
			return st.State
		}
	}
	t.Fatalf("%s not scanned", c.ID)
	return ""
}
