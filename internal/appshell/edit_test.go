package appshell

import (
	"encoding/json"
	"strings"
	"testing"
)

// The person changes a draft's text in the window: the window keeps the
// one-time value, the page gets the new revision, a press on the old one
// sends nothing, a press on the new one sends once, and no outcome is shown
// for the old revision.
func TestEditInTheWindow(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	startDaemon(t, e, sh)
	id := e.draft("Dinner at 8?")
	d := okData(t, page(t, sh, "draft", map[string]string{"id": id}))
	if d["editable"] != true || d["shown_text"] != "Dinner at 8?" || d["edited"] == true {
		t.Fatalf("draft for the page: %v", d)
	}
	hash, _ := d["hash"].(string)
	r := okData(t, page(t, sh, "edit", map[string]any{"id": id, "hash": hash, "text": "Dinner at 9?"}))
	nd, _ := r["draft"].(map[string]any)
	if r["ok"] != true || r["outcome"] != "edited" || nd == nil || nd["id"] == id || nd["text"] != "Dinner at 9?" || nd["edited"] != true ||
		nd["edited_by"] != "window" || nd["replaces"] != id || nd["expires_at"] != d["expires_at"] {
		t.Fatalf("edit: %v", r)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "token") {
		t.Fatalf("the page got a one-time value: %s", raw)
	}
	// a page that still shows the old text cannot send it
	if res := okData(t, page(t, sh, "send", map[string]string{"id": id, "hash": hash})); res["ok"] == true || res["reason"] != "edited" {
		t.Fatalf("send of the old text: %v", res)
	}
	// an old id opens as the newer revision
	if od := okData(t, page(t, sh, "draft", map[string]string{"id": id})); od["id"] != nd["id"] {
		t.Fatalf("old id opened: %v", od)
	}
	// a wrong hash, or text with a refused character, keeps nothing
	if res := okData(t, page(t, sh, "edit", map[string]any{"id": nd["id"], "hash": strings.Repeat("0", 64), "text": "x"})); res["reason"] != "changed" {
		t.Fatalf("wrong hash: %v", res)
	}
	if res := okData(t, page(t, sh, "edit", map[string]any{"id": nd["id"], "hash": nd["hash"], "text": "a\u2028b"})); res["error"] != "edit" || res["reason"] != "refused_char" || res["char"] != "U+2028" {
		t.Fatalf("refused character: %v", res)
	}
	ds := pageList(t, page(t, sh, "drafts", nil))
	if len(ds) != 1 || ds[0]["id"] != nd["id"] || ds[0]["state"] != "pending" {
		t.Fatalf("drafts: %v", ds)
	}
	if res := okData(t, page(t, sh, "send", map[string]string{"id": nd["id"].(string), "hash": nd["hash"].(string)})); res["ok"] != true || res["outcome"] != "sent" {
		t.Fatalf("send: %v", res)
	}
	if n := e.sent(); n != 1 {
		t.Fatalf("sent %d", n)
	}
}

// Undo goes back to the AI's text; a change made on a card first is shown
// to the window, which keeps nothing of its own change.
func TestEditUndoAndCardFirst(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	startDaemon(t, e, sh)
	id := e.draft("AI text")
	d := okData(t, page(t, sh, "draft", map[string]string{"id": id}))
	r := okData(t, page(t, sh, "edit", map[string]any{"id": id, "hash": d["hash"], "text": "my text"}))
	nd := r["draft"].(map[string]any)
	u := okData(t, page(t, sh, "edit", map[string]any{"id": nd["id"], "hash": nd["hash"], "restore": "ai"}))
	ud := u["draft"].(map[string]any)
	if u["ok"] != true || ud["text"] != "AI text" || ud["edited"] == true {
		t.Fatalf("undo: %v", u)
	}
	// a card opens it and changes it first
	if r := e.pipeCall("card.set", map[string]bool{"on": true}); r.IsError {
		t.Fatal(r.Text)
	}
	var cv view
	if err := json.Unmarshal([]byte(e.pipeCall("action.open", map[string]string{"id": ud["id"].(string), "place": "card"}).Text), &cv); err != nil {
		t.Fatal(err)
	}
	cr := e.pipeCall("draft.edit", map[string]any{"id": cv.ID, "hash": cv.Hash, "token": cv.Token, "place": "card", "text": "card text"})
	if cr.IsError || !strings.Contains(cr.Text, `"edited"`) {
		t.Fatalf("card edit: %s", cr.Text)
	}
	w := okData(t, page(t, sh, "edit", map[string]any{"id": ud["id"], "hash": ud["hash"], "text": "window text"}))
	wd, _ := w["draft"].(map[string]any)
	if w["ok"] == true || w["outcome"] != "changed_elsewhere" || wd == nil || wd["text"] != "card text" || wd["edited_by"] != "card" {
		t.Fatalf("second change: %v", w)
	}
	// the window can send what it was shown
	if res := okData(t, page(t, sh, "send", map[string]string{"id": wd["id"].(string), "hash": wd["hash"].(string)})); res["ok"] != true {
		t.Fatalf("send: %v", res)
	}
}
