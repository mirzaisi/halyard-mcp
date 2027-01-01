package appshell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"halyard/internal/setup"
)

// An older Halyard's "halyard" entry in Claude Code shows in Settings as not
// added, and "Add Halyard" replaces it with "halyard-code" (the Claude app's
// own copy of its "halyard" entry hides one of that name in Claude Code).
func TestAddHalyardReplacesOldClaudeCodeEntry(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	sh.Setup = testSetup(t, e)
	cc, _ := setup.ClientByID("claude-code")
	path := cc.Path(sh.Setup.Env)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd, _ := json.Marshal(sh.Setup.Server.Command)
	if err := os.WriteFile(path, []byte(`{"mcpServers": {"halyard": {"type": "stdio", "command": `+string(cmd)+`}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	state := func() map[string]any {
		for _, c := range pageList(t, page(t, sh, "clients", nil)) {
			if c["id"] == "claude-code" {
				return c
			}
		}
		t.Fatal("no claude-code")
		return nil
	}
	if c := state(); c["registered"] != false || c["state"] != string(setup.StateOutdated) {
		t.Fatalf("old entry: %v", c)
	}
	if r := okData(t, page(t, sh, "register", map[string]string{"id": "claude-code"})); r["ok"] != true || r["backup"] == "" {
		t.Fatalf("register %v", r)
	}
	if c := state(); c["registered"] != true {
		t.Fatalf("after Add: %v", c)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"halyard-code"`) || strings.Contains(string(b), `"halyard":`) {
		t.Fatalf("config %s", b)
	}
	if r := okData(t, page(t, sh, "unregister", map[string]string{"id": "claude-code"})); r["ok"] != true {
		t.Fatalf("unregister %v", r)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "halyard") {
		t.Fatalf("left %s", b)
	}
}
