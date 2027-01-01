package appshell

import (
	"encoding/json"
	"strings"
	"testing"
)

// A draft to the account's own chat reaches the page with to.own, so the
// window says "You (your own chat)" beside the number; other drafts carry
// own false. The daemon decides it from the account's id (approval.View).
func TestDraftToOwnChatIsMarked(t *testing.T) {
	d := toDraft(view{ID: "d1", Kind: "send", Recipient: "15550100@s.whatsapp.net", ChatType: "person", Own: true, Name: "Sam", NameSource: "chosen by the contact"})
	if !d.To.Own || d.To.Number != "+15550100" {
		t.Fatalf("own chat: %+v", d.To)
	}
	b, _ := json.Marshal(d)
	if !strings.Contains(string(b), `"own":true`) {
		t.Fatalf("the page does not get own: %s", b)
	}
	if d := toDraft(view{ID: "d2", Kind: "send", Recipient: "15550101@s.whatsapp.net", ChatType: "person"}); d.To.Own {
		t.Fatal("another chat is marked as the own chat")
	}
}
