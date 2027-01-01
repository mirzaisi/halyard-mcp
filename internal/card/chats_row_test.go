package card

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"halyard/internal/i18n"
)

// rowCheck runs chats.js's hyChatRow on the rows given and prints each row's
// sub line, one per line.
const rowCheck = `
const fs = require("fs"), vm = require("vm");
const [chatsJS, rowsFile, textsFile] = process.argv.slice(1);
const ctx = {};
vm.runInNewContext(fs.readFileSync(chatsJS, "utf8") + "\nthis.row = hyChatRow;", ctx);
const T = JSON.parse(fs.readFileSync(textsFile, "utf8"));
const fill = (s, v) => String(s).replace(/\{(\w+)\}/g, (m, k) => (k in v ? v[k] : m));
for (const c of JSON.parse(fs.readFileSync(rowsFile, "utf8"))) console.log(ctx.row(c, T, fill, () => "DATE").sub);
`

// A group whose name another chat has too is marked, as a person's twin
// shows the number; no number and no message text is added to a group.
func TestChooserMarksGroupTwins(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	rows := filepath.Join(dir, "rows.json")
	if err := os.WriteFile(rows, []byte(`[
		{"jid":"120363000000000001@g.us","kind":"group","name":"Family","name_source":"group","members":4,"twin":true,"last_at":1},
		{"jid":"120363000000000002@g.us","kind":"group","name":"Family","name_source":"group","twin":true},
		{"jid":"120363000000000003@g.us","kind":"group","name":"Work","name_source":"group","members":3},
		{"jid":"15550101@s.whatsapp.net","kind":"direct","name":"Ada Example","name_source":"contacts","number":"+15550101","twin":true}
	]`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"en", "tr", "ar"} {
		tx := ChatsTexts(i18n.New(lang))
		want := tx["same_name"]
		b, err := json.Marshal(tx)
		if err != nil {
			t.Fatal(err)
		}
		texts := filepath.Join(dir, lang+".json")
		if err := os.WriteFile(texts, b, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(node, "-e", rowCheck, "chats.js", rows, texts).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: node: %v %s", lang, err, out)
		}
		lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")), "\n")
		if len(lines) != 4 {
			t.Fatalf("%s: %q", lang, out)
		}
		for i, l := range lines[:2] {
			if !strings.Contains(l, want) || strings.Contains(l, "+1555") {
				t.Errorf("%s: group twin %d: %q, want %q", lang, i, l, want)
			}
		}
		if strings.Contains(lines[2], want) {
			t.Errorf("%s: a group with its own name is marked: %q", lang, lines[2])
		}
		if !strings.Contains(lines[3], "+15550101") || strings.Contains(lines[3], want) {
			t.Errorf("%s: a person's twin: %q", lang, lines[3])
		}
	}
}
