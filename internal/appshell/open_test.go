package appshell

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// "Get it" opens only the fixed download pages, by id; whatever else the page
// sends opens nothing.
func TestOpenPageOnlyFixedAddresses(t *testing.T) {
	var opened []string
	sh := &Shell{Open: func(u string) error { opened = append(opened, u); return nil }}
	ask := func(raw string) Reply {
		var r Reply
		if err := json.Unmarshal(sh.Handle(context.Background(), []byte(raw)), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	want := map[string]string{
		"claude-desktop": "https://claude.com/download",
		"chatgpt":        "https://chatgpt.com/download/",
		"antigravity":    "https://antigravity.google/download/",
		"release":        "https://github.com/mirzaisi/halyard-mcp/releases/latest",
		"setup":          "https://github.com/mirzaisi/halyard-mcp/releases/latest/download/Halyard-Setup.exe",
	}
	if len(downloadPages) != len(want) {
		t.Fatalf("%d pages, want %d", len(downloadPages), len(want))
	}
	for id, url := range want {
		opened = nil
		if r := ask(`{"id":1,"op":"openPage","params":{"id":"` + id + `"}}`); !r.OK || len(opened) != 1 || opened[0] != url {
			t.Errorf("%s: %+v opened %v", id, r, opened)
		}
	}
	for _, u := range downloadPages {
		if !strings.HasPrefix(u, "https://") || strings.ContainsAny(u, " \"'<>") {
			t.Errorf("not a plain https address: %q", u)
		}
	}
	opened = nil
	for name, raw := range map[string]string{
		"unknown id":     `{"id":1,"op":"openPage","params":{"id":"cursor"}}`,
		"empty id":       `{"id":1,"op":"openPage","params":{}}`,
		"an address":     `{"id":1,"op":"openPage","params":{"id":"https://example.com/"}}`,
		"id and address": `{"id":1,"op":"openPage","params":{"id":"chatgpt","url":"https://example.com/"}}`,
		"other case":     `{"id":1,"op":"openPage","params":{"id":"ChatGPT"}}`,
		"a list":         `{"id":1,"op":"openPage","params":{"id":["chatgpt"]}}`,
		"prototype name": `{"id":1,"op":"openPage","params":{"id":"constructor"}}`,
	} {
		if r := ask(raw); r.OK || r.Error == nil || r.Error.Code != codeInvalid {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if len(opened) != 0 {
		t.Fatalf("opened %v", opened)
	}
	// no browser: not available; a browser that fails: internal, nothing claimed
	none := &Shell{}
	if r := page(t, none, "openPage", map[string]string{"id": "chatgpt"}); r.OK || r.Error.Code != codeNotAvailable {
		t.Errorf("without Open: %+v", r)
	}
	broken := &Shell{Open: func(string) error { return errors.New("no browser") }}
	if r := page(t, broken, "openPage", map[string]string{"id": "chatgpt"}); r.OK || r.Error.Code != codeInternal {
		t.Errorf("failing Open: %+v", r)
	}
}
