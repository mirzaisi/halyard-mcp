package setup

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

// The editors never panic, never return a document that no longer parses,
// and never change the meaning of anything but Halyard's own entry.

var fuzzSeeds = []string{
	"{}", "{\n}\n", `{"a":1}`, `{"mcpServers":{}}`, `{"mcpServers":{"x":{"command":"/bin/x"}}}`,
	"{\r\n  \"mcpServers\": {\r\n    \"x\": {}\r\n  }\r\n}\r\n", `{"a":[1,{"b":"c"}],"mcpServers":{"halyard":{"command":"/old/halyard-mcp"}}}`,
	"// c\n{ /* d */ \"mcpServers\": { \"x\": {}, }, }", `{"mcpServers":{"halyard":{"command":"/opt/halyard/bin/halyard-mcp","x":true}}}`,
	"\xef\xbb\xbf{\"k\": \"v\"}", `{"mcpServers":{}}`, `{"mcpServers":{"halyard":{}}}`, `[]`, `{`, `{"a":1,}`,
}

func withoutEntry(t *testing.T, doc []byte) (map[string]any, bool) {
	var v map[string]any
	if json.Unmarshal(bytes.TrimPrefix(stripJSONC(bytes.TrimPrefix(doc, utf8BOM)), utf8BOM), &v) != nil {
		return nil, false
	}
	if sv, ok := v["mcpServers"].(map[string]any); ok {
		delete(sv, "halyard")
		if len(sv) == 0 {
			delete(v, "mcpServers")
		}
	}
	return v, true
}

func FuzzJSONRegister(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add([]byte(s), false)
		f.Add([]byte(s), true)
	}
	s := testServer("linux")
	f.Fuzz(func(t *testing.T, doc []byte, jsonc bool) {
		c := mustClient(t, "cursor")
		if jsonc {
			c = Client{ID: "jsonc", Format: FormatJSONC, Container: []string{"mcpServers"}, entry: stdioEntry(false), managed: []string{"command", "args", "env"}}
		}
		before, okBefore := withoutEntry(t, doc)
		for _, remove := range []bool{false, true} {
			out, changed, err := c.edit(doc, true, s, remove)
			if err != nil || !changed {
				continue
			}
			if !c.verify(out, s, remove) {
				// apply would refuse to write this; that is safe, but it
				// should not happen for input the editor accepted.
				t.Fatalf("edit result fails verification (remove=%v):\n%q\n%q", remove, doc, out)
			}
			if !jsonc && !json.Valid(bytes.TrimPrefix(out, utf8BOM)) {
				t.Fatalf("strict result not JSON:\n%q\n%q", doc, out)
			}
			after, okAfter := withoutEntry(t, out)
			if okBefore && okAfter && !reflect.DeepEqual(before, after) {
				t.Fatalf("meaning changed (remove=%v):\n%q\n%q", remove, doc, out)
			}
		}
	})
}

func FuzzTOMLRegister(f *testing.F) {
	for _, s := range []string{
		"", "a = 1\n", "[mcp_servers.x]\ncommand = \"x\"\n", "[mcp_servers.halyard]\ncommand = '/old/halyard-mcp'\nargs = [\n 'a',\n]\n",
		"[mcp_servers.halyard.env]\nA = \"1\"\n", "x = \"\"\"\nmulti\n\"\"\"\n[t]\n", "[mcp_servers.halyard]\r\ncommand = \"/opt/halyard/bin/halyard-mcp\"\r\nenv = { A = \"1\" }\r\n",
	} {
		f.Add([]byte(s))
	}
	s := testServer("linux")
	want := tomlServer{command: s.Command, args: []string{"--x"}, env: map[string]string{"K": "v"}}
	f.Fuzz(func(t *testing.T, doc []byte) {
		for _, remove := range []bool{false, true} {
			out, changed, err := tomlServerEdit(doc, "mcp_servers", "halyard", want, remove, s.ownedBy)
			if err != nil || !changed {
				continue
			}
			d, err := parseTOMLDoc(string(out))
			if err != nil {
				t.Fatalf("result does not parse (remove=%v):\n%q\n%q", remove, doc, out)
			}
			if remove && d.hasTable("mcp_servers", "halyard") {
				t.Fatalf("entry still there:\n%q", out)
			}
			if !remove {
				if _, again, err := tomlServerEdit(out, "mcp_servers", "halyard", want, false, s.ownedBy); err != nil || again {
					t.Fatalf("not idempotent (%v):\n%q\n%q", err, doc, out)
				}
			}
		}
	})
}
