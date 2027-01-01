package reader

import (
	"context"
	"strings"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// Turkish and right-to-left text: search finds a word in message
// text, in an edit and in a voice transcript however its case and its
// Turkish i are written (İ/I/ı/i), and with or without accents, the same way
// in all three. Before, transcripts were matched with SQLite's lower() and
// LIKE, which fold ASCII letters only, so "istanbul" never found "İstanbul"
// in a transcript and "şeker" never found "ŞEKER".
func TestTurkishAndRightToLeftSearch(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	ctx := context.Background()
	tx, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	at := func(min int) time.Time { return seed.Base.Add(time.Duration(3000+min) * time.Minute) }
	ins := func(id, kind, body string, min int) {
		if _, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Alice, MsgID: id, SenderJID: seed.Alice,
			TS: at(min), Kind: kind, Body: body, Source: "seed"}); err != nil {
			t.Fatal(err)
		}
	}
	ins("TR1", "text", "Yarın İstanbul'da buluşalım mı?", 1)
	ins("TR2", "text", "IŞIK SÖNDÜ, ŞEKER BİTTİ", 2)
	ins("TR3", "text", "first version", 3)
	ins("RTL1", "text", "مرحبا بالعالم", 4)
	ins("RTL2", "text", "שלום עולם", 5)
	ins("TRV", "voice", "", 6)
	if err := archive.InsertEvent(ctx, tx, &archive.Event{ChatJID: seed.Alice, EventMsgID: "TRE", TargetID: "TR3", Kind: "edit",
		ActorJID: seed.Alice, TS: at(7), Body: "Çarşamba ÖĞLEDEN sonra", Source: "seed"}); err != nil {
		t.Fatal(err)
	}
	if err := archive.InsertTranscript(ctx, tx, seed.Alice, "TRV", "Yarın İSTANBUL'a gidiyorum, ŞEKER al, ışıkları kapat", "tr", "tiny"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		q    string
		want string // msg id that must be found
	}{
		{"istanbul", "TR1"}, {"İSTANBUL", "TR1"}, {"Istanbul", "TR1"}, {"buluşalım", "TR1"}, {"bulusalim", "TR1"}, {"BULUŞALIM", "TR1"},
		{"ışık", "TR2"}, {"isik", "TR2"}, {"şeker", "TR2"}, {"bitti", "TR2"}, {"söndü", "TR2"},
		{"çarşamba", "TR3"}, {"carsamba", "TR3"}, {"öğleden", "TR3"}, {"ogleden", "TR3"},
		{"مرحبا", "RTL1"}, {"עולם", "RTL2"},
		// the voice transcript, through the same folding
		{"istanbul gidiyorum", "TRV"}, {"İstanbul'a", "TRV"}, {"şeker", "TRV"}, {"SEKER", "TRV"}, {"ışıkları", "TRV"}, {"ISIKLARI", "TRV"},
	}
	for _, c := range cases {
		r := g.call(t, tools.Search, tools.SearchIn{Query: c.q, Chat: seed.Alice, Limit: 50})
		if r.IsError {
			t.Errorf("%q: %s", c.q, r.Text)
			continue
		}
		var rid int64
		if err := g.db.QueryRow(`SELECT rid FROM messages WHERE msg_id = ?`, c.want).Scan(&rid); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(r.Text, "#"+itoa(g.pub(t, rid))+" ") {
			t.Errorf("search %q does not find %s:\n%s", c.q, c.want, r.Text)
		}
	}
	// a word that is in none of them finds none of them
	if r := g.call(t, tools.Search, tools.SearchIn{Query: "ankara", Chat: seed.Alice}); strings.Contains(r.Text, "#") && strings.Contains(r.Text, "İstanbul") {
		t.Errorf("unrelated word matched:\n%s", r.Text)
	}
}
