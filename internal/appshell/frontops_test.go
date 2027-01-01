package appshell

import (
	"testing"

	"halyard/internal/appshell/front"
)

// The window's switch for opening at a draft: on by default, stored in the
// data folder where halyard-mcp reads it, and read back after a change.
func TestFrontSetting(t *testing.T) {
	dir := t.TempDir()
	sh := &Shell{DataDir: dir}
	if r := okData(t, page(t, sh, "front", nil)); r["available"] != true || r["on"] != true {
		t.Fatalf("default: %v", r)
	}
	if r := okData(t, page(t, sh, "setFront", map[string]bool{"on": false})); r["ok"] != true || r["on"] != false {
		t.Fatalf("off: %v", r)
	}
	if front.On(dir) {
		t.Fatal("halyard-mcp would still open the window")
	}
	if r := okData(t, page(t, sh, "front", nil)); r["on"] != false {
		t.Fatalf("read back: %v", r)
	}
	if r := okData(t, page(t, sh, "setFront", map[string]bool{"on": true})); r["ok"] != true || r["on"] != true || !front.On(dir) {
		t.Fatalf("on again: %v", r)
	}
	if r := page(t, sh, "setFront", map[string]any{}); r.OK || r.Error.Code != codeInvalid {
		t.Fatalf("no value: %+v", r)
	}
	if r := page(t, sh, "setFront", map[string]any{"on": true, "path": "x"}); r.OK {
		t.Fatalf("unknown field accepted: %+v", r)
	}
	none := &Shell{}
	if r := okData(t, page(t, none, "front", nil)); r["available"] != false {
		t.Fatalf("no data folder: %v", r)
	}
	if r := okData(t, page(t, none, "setFront", map[string]bool{"on": false})); r["ok"] != false || r["error"] != codeNotAvailable {
		t.Fatalf("no data folder, set: %v", r)
	}
}
