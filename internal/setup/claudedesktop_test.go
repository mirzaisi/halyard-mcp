package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Claude Desktop's config has moved between versions on Windows. The file in
// use is changed, a file left in an old place is not, and other entries stay.
func TestClaudeDesktopPlacesOnWindows(t *testing.T) {
	c := mustClient(t, "claude-desktop")
	s := testServer("windows")
	const file = "claude_desktop_config.json"
	const other = `{"mcpServers":{"other":{"command":"x"}},"preferences":{"a":1}}`
	e := testEnv(t, "windows")
	old := filepath.Join(e.AppData, "Claude", file)
	store := filepath.Join(e.LocalAppData, "Packages", "Claude_test1", "LocalCache", "Roaming", "Claude", file)
	data := filepath.Join(e.LocalAppData, "Claude-Data", "claude_test1", file)
	if p := c.Path(e); p != old {
		t.Fatalf("nothing installed: %q", p)
	}
	writeFile(t, filepath.Join(e.LocalAppData, "Packages", "ClaudeOther", file), other) // another program
	for _, p := range []string{old, store, data} {
		writeFile(t, p, other)
		if got := c.Path(e); got != p {
			t.Fatalf("got %q, want %q", got, p)
		}
	}
	if _, err := Register(e, c, s, testNow); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{old, store} {
		if b, _ := os.ReadFile(p); string(b) != other {
			t.Fatalf("%s was changed", p)
		}
	}
	b, _ := os.ReadFile(data)
	for _, want := range []string{`"other"`, `"halyard"`, `"preferences"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("no %s in %s", want, b)
		}
	}
	// Two data folders: the one changed last.
	second := filepath.Join(e.LocalAppData, "Claude-Data", "claude_test0", file)
	writeFile(t, second, other)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(second, later, later); err != nil {
		t.Fatal(err)
	}
	if p := c.Path(e); p != second {
		t.Fatalf("two data folders: %q", p)
	}
	// The folder without a config yet: the app is there, the file is not.
	e2 := testEnv(t, "windows")
	want := filepath.Join(e2.LocalAppData, "Claude-Data", "claude_test1", file)
	if err := os.MkdirAll(filepath.Dir(want), 0o700); err != nil {
		t.Fatal(err)
	}
	if p := c.Path(e2); p != want {
		t.Fatalf("folder only: %q", p)
	}
}
