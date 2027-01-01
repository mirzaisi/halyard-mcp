package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The library's warning about a slow node carries the whole node. The log
// keeps the kind and the time, never names, user names, ids or content.
func TestLogKeepsNoRawNodes(t *testing.T) {
	dir := t.TempDir()
	l, err := NewLogger(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := l.Sub("client")
	c.Warnf("Node handling took %s for %s", "1m26s", `<message from="15550101@s.whatsapp.net" notify="Alice Example" username="alice_x" type="text"><enc v="2"><!-- 195 bytes --></enc></message>`)
	c.Warnf("Node handling is taking long for %s", "<receipt from=\"15550102@s.whatsapp.net\"\n participant_username=\"bob_x\"/>")
	l.Warnf("disk: %d < %d GB free", 1, 5)
	l.Close()
	files, _ := filepath.Glob(filepath.Join(dir, "daemon-*.log"))
	if len(files) != 1 {
		t.Fatalf("%d log files", len(files))
	}
	b, _ := os.ReadFile(files[0])
	s := string(b)
	for _, bad := range []string{"Alice", "alice_x", "bob_x", "15550101", "195 bytes"} {
		if strings.Contains(s, bad) {
			t.Errorf("the log holds %q:\n%s", bad, s)
		}
	}
	for _, want := range []string{"took 1m26s for <message …>", "for <receipt …>", "1 < 5 GB free"} {
		if !strings.Contains(s, want) {
			t.Errorf("the log lacks %q:\n%s", want, s)
		}
	}
}
