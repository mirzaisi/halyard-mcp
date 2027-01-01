package reader

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"halyard/internal/config"
	"halyard/internal/tools"
)

// A typo in config.json blocks reading. The AI is told the
// file, the line and the column, and the window can read the same through
// owner.config (state broken with the place); a good file answers ok.
func TestBrokenConfigNamesItsPlace(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101"]}}`)
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte("{\n  \"language\": \"en\",\n  \"time_zone\": \"Europe/Istanbul\"\n}"), 0o600); err != nil {
		t.Fatal(err)
	}
	cc := &config.Cached{Path: p}
	g.r.Cfg = cc.Get

	st := g.call(t, tools.Status, struct{}{})
	if !strings.Contains(st.Text, p) || !strings.Contains(st.Text, "line 3, column 3") || !strings.Contains(st.Text, "time_zone") {
		t.Fatalf("wa_status does not name the place:\n%s", st.Text)
	}
	if r := g.call(t, tools.Read, tools.ReadIn{Chat: "15550101"}); !r.IsError || !strings.Contains(r.Text, "line 3") {
		t.Fatalf("wa_read: %s", r.Text)
	}
	var s config.State
	resp := g.call(t, tools.OwnerConfig, struct{}{})
	if err := json.Unmarshal([]byte(resp.Text), &s); err != nil {
		t.Fatalf("owner.config: %v %s", err, resp.Text)
	}
	if s.State != tools.ConfigBroken || s.Path != p || s.Line != 3 || s.Column != 3 || !strings.Contains(s.Error, "time_zone") {
		t.Fatalf("owner.config: %+v", s)
	}

	if err := os.WriteFile(p, []byte(`{"language":"en"}`+" "), 0o600); err != nil { // another size: re-read
		t.Fatal(err)
	}
	resp = g.call(t, tools.OwnerConfig, struct{}{})
	if err := json.Unmarshal([]byte(resp.Text), &s); err != nil || s.State != tools.ConfigOK {
		t.Fatalf("owner.config after the fix: %s", resp.Text)
	}
}
