package appshell

import (
	"encoding/json"
	"testing"
)

// The AI's suggested moment (approval.View later, suggest) reaches the page
// with the draft, in milliseconds as every time the page reads, so Send
// later's picker starts at it; a draft without one carries none.
func TestDraftCarriesTheSuggestedTime(t *testing.T) {
	var v view
	if err := json.Unmarshal([]byte(`{"id":"d1","kind":"send","recipient":"15550101@s.whatsapp.net","chat_type":"person","later":true,
		"suggest":{"at":1800032400,"local":{"weekday":5,"date":"2027-01-15","time":"18:00","offset":"+01:00","zone":"CET"}}}`), &v); err != nil {
		t.Fatal(err)
	}
	d := toDraft(v)
	if !d.Later || d.Suggest == nil || d.Suggest.At != 1800032400*1000 || d.Suggest.Local.Time != "18:00" || d.Suggest.Local.Offset != "+01:00" {
		t.Fatalf("draft: %+v %+v", d.Later, d.Suggest)
	}
	b, _ := json.Marshal(d)
	var page map[string]any
	_ = json.Unmarshal(b, &page)
	if s, ok := page["suggest"].(map[string]any); !ok || s["at"] != float64(1800032400*1000) {
		t.Fatalf("page: %s", b)
	}
	plain := toDraft(view{ID: "d2", Kind: "send", Recipient: "15550101@s.whatsapp.net", ChatType: "person"})
	if plain.Later || plain.Suggest != nil {
		t.Fatalf("no wish: %+v", plain)
	}
	b, _ = json.Marshal(plain)
	var plainPage map[string]any
	_ = json.Unmarshal(b, &plainPage)
	if _, ok := plainPage["suggest"]; ok {
		t.Fatalf("a suggestion on a draft without one: %s", b)
	}
}

// A message scheduled after Claude's question reads into the record with its
// moment, as the daemon lists it (approval.InChatRecord).
func TestInChatRecordReadsAScheduledMessage(t *testing.T) {
	var r inChatRecord
	if err := json.Unmarshal([]byte(`{"at":1800000000,"kind":"scheduled","action":"a1","to":"Alice Example, +15550101","state":"scheduled",
		"send_at":1800032400,"local":{"weekday":5,"date":"2027-01-15","time":"18:00","offset":"+01:00"}}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Kind != "scheduled" || r.SendAt != 1800032400 || r.Local == nil || r.Local.Date != "2027-01-15" || r.State != "scheduled" {
		t.Fatalf("record: %+v", r)
	}
}
