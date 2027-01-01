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

// insertPlaceholder writes a placeholder row the way the daemon does for an
// events.UndecryptableMessage (internal/daemon/messages.go, placeholder).
func insertPlaceholder(t *testing.T, g *rig, chat, id, sender, kind string, at time.Duration) {
	t.Helper()
	ctx := context.Background()
	tx, _ := g.db.Begin()
	if _, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: chat, MsgID: archive.PlaceholderID(id), SenderJID: sender,
		TS: seed.Base.Add(at), Kind: kind, Source: "live"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// A view-once message (no content reaches a linked device) and
// a message that could not be decrypted each show one line, so the AI can
// say that they exist; a real copy that arrives later replaces the line;
// a denied sender's placeholder shows nothing.
func TestPlaceholderLines(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101","`+seed.GroupA+`"],"deny":["15550102"]}}`)
	insertPlaceholder(t, g, seed.Alice, "VO1", seed.Alice, archive.KindViewOnceUnavailable, 4000*time.Minute)
	insertPlaceholder(t, g, seed.Alice, "UD1", seed.Alice, archive.KindUndecryptable, 4001*time.Minute)
	insertPlaceholder(t, g, seed.GroupA, "VO2", seed.Bob, archive.KindViewOnceUnavailable, 4002*time.Minute) // denied sender

	r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 50})
	if r.IsError {
		t.Fatal(r.Text)
	}
	if strings.Count(r.Text, "view-once message: open it on the phone") != 1 {
		t.Fatalf("no view-once line:\n%s", r.Text)
	}
	if strings.Count(r.Text, "could not be read on this computer") != 1 {
		t.Fatalf("no undecryptable line:\n%s", r.Text)
	}
	goldenCheck(t, r.Text)
	if r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.GroupA, Limit: 50}); strings.Contains(r.Text, "view-once message") {
		t.Fatalf("a denied sender's placeholder is shown:\n%s", r.Text)
	}
	// control: without the deny entry the same line is shown
	g2 := newRig(t, `{"read_policy":{"allow":["`+seed.GroupA+`"]}}`)
	insertPlaceholder(t, g2, seed.GroupA, "VO2", seed.Bob, archive.KindViewOnceUnavailable, 4002*time.Minute)
	if r := g2.call(t, tools.Read, tools.ReadIn{Chat: seed.GroupA, Limit: 50}); !strings.Contains(r.Text, "view-once message") {
		t.Fatalf("control: the group placeholder is not shown:\n%s", r.Text)
	}
	if r := g.call(t, tools.Overview, tools.OverviewIn{}); r.IsError {
		t.Fatal(r.Text)
	}

	// the phone sends the message again: the real copy replaces the line
	ctx := context.Background()
	tx, _ := g.db.Begin()
	if _, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Alice, MsgID: "UD1", SenderJID: seed.Alice,
		TS: seed.Base.Add(4001 * time.Minute), Kind: "text", Body: "the real text arrived", Source: "live"}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	r = g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 50})
	if strings.Contains(r.Text, "could not be read on this computer") || !strings.Contains(r.Text, "the real text arrived") {
		t.Fatalf("the real copy did not replace the placeholder:\n%s", r.Text)
	}
	if !strings.Contains(r.Text, "view-once message") {
		t.Fatalf("the other placeholder went away too:\n%s", r.Text)
	}
}

// A placeholder never counts as an unread message for read marks after a
// send: it has no real id.
func TestPlaceholderNotUnread(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101"]}}`)
	ctx := context.Background()
	if err := archive.SetMeta(ctx, g.db, archive.ReadStateFrom, "0"); err != nil {
		t.Fatal(err)
	}
	insertPlaceholder(t, g, seed.Alice, "VO9", seed.Alice, archive.KindViewOnceUnavailable, 5000*time.Minute)
	tx, _ := g.db.Begin()
	if _, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Alice, MsgID: "RU9", SenderJID: seed.Alice,
		TS: seed.Base.Add(5001 * time.Minute), Kind: "text", Body: "unread one", Source: "live"}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	var n int
	_ = g.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE msg_id = ?`, archive.PlaceholderID("VO9")).Scan(&n)
	if n != 1 {
		t.Fatal("placeholder not stored")
	}
	refs, _, err := archive.Unread(ctx, g.db.Read, []string{seed.Alice}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ref := range refs {
		if strings.HasSuffix(ref.MsgID, archive.PlaceholderSuffix) {
			t.Fatalf("placeholder listed as unread: %+v", refs)
		}
		found = found || ref.MsgID == "RU9"
	}
	if !found {
		t.Fatalf("the real unread message is missing, the check proves nothing: %+v", refs)
	}
}
