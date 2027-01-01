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

// The daemon fetches only media of recent messages by itself
// (media.auto_download_days). An older photo without a stored file says
// that it was not fetched, in wa_search and wa_get_message (the line is the one wa_read shows); a recent one
// waiting for its download, and a kind that is not fetched at all, do not.
// The rig's clock is Base+72h; the setting here is 2 days.
func TestOldMediaSaysNotFetched(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101"]},"media":{"auto_download":["image"],"auto_download_days":2}}`)
	ctx := context.Background()
	add := func(id, kind, caption string, at time.Duration) int64 {
		tx, _ := g.db.Begin()
		rid, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Alice, MsgID: id, SenderJID: seed.Alice,
			TS: seed.Base.Add(at), Kind: kind, Body: caption, MediaMime: "image/jpeg", Source: "history"})
		if err != nil {
			t.Fatal(err)
		}
		_ = tx.Commit()
		return rid
	}
	old := add("NF1", "image", "old harbour photo", 10*time.Hour) // 62h old
	add("NF2", "image", "recent harbour photo", 70*time.Hour)     // 2h old
	add("NF3", "video", "old harbour video", 10*time.Hour)        // video is not fetched at all
	const note = "not fetched: older than 2 days, open it on the phone"

	r := g.call(t, tools.Search, tools.SearchIn{Query: "harbour"})
	if r.IsError {
		t.Fatal(r.Text)
	}
	for _, l := range strings.Split(r.Text, "\n") {
		has := strings.Contains(l, note)
		switch {
		case strings.Contains(l, "old harbour photo") && !has:
			t.Fatalf("an old photo does not say it was not fetched:\n%s", r.Text)
		case (strings.Contains(l, "recent harbour photo") || strings.Contains(l, "old harbour video")) && has:
			t.Fatalf("a wrong line says not fetched:\n%s", r.Text)
		}
	}
	if !strings.Contains(r.Text, "recent harbour photo") || !strings.Contains(r.Text, "old harbour video") {
		t.Fatalf("lines missing, the check proves nothing:\n%s", r.Text)
	}
	if got := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, old)}); !strings.Contains(got.Text, note) {
		t.Fatalf("wa_get_message does not say it:\n%s", got.Text)
	}
}
