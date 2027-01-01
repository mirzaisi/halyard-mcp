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

// insertDisappearing writes a disappearing message the way the daemon does
// (internal/daemon/messages.go, disappearingEvent): the message row and,
// in the same transaction, its timer event. The rig's clock is Base+72h.
func insertDisappearing(t *testing.T, g *rig, id, body string, at time.Duration, timer string) int64 {
	t.Helper()
	ctx := context.Background()
	tx, _ := g.db.Begin()
	ts := seed.Base.Add(at)
	rid, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Alice, MsgID: id, SenderJID: seed.Alice,
		TS: ts, Kind: "text", Body: body, Source: "live"})
	if err != nil {
		t.Fatal(err)
	}
	if timer != "" {
		if err := archive.InsertEvent(ctx, tx, &archive.Event{ChatJID: seed.Alice, EventMsgID: id, TargetID: id,
			Kind: archive.EventDisappearing, ActorJID: seed.Alice, TS: ts, Body: timer, Source: "live"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return rid
}

// A disappearing message stays in the archive. By default
// (keep_with_note, decided 25 Dec 2026) it stays readable and,
// once its timer has ended, carries a note; with hide_after_timer it is
// no longer shown to the AI after its timer: not in wa_read, wa_search or
// wa_get_message. A message whose timer has not ended, and an ordinary
// message, look the same in both modes.
func TestDisappearingMessages(t *testing.T) {
	const allow = `"read_policy":{"allow":["15550101"]}`
	const note = "disappearing message (gone from the phone)"
	for _, mode := range []string{"", `,"disappearing_messages":"keep_with_note"`, `,"disappearing_messages":"hide_after_timer"`} {
		hide := strings.Contains(mode, "hide")
		g := newRig(t, `{`+allow+mode+`}`)
		gone := insertDisappearing(t, g, "DM1", "vanishing zebra words", 60*time.Hour, "3600")    // ended at 61h
		live := insertDisappearing(t, g, "DM2", "vanishing giraffe words", 71*time.Hour, "86400") // ends at 95h
		plain := insertDisappearing(t, g, "DM3", "ordinary okapi words", 60*time.Hour, "")

		r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 50})
		if r.IsError {
			t.Fatal(r.Text)
		}
		var goneLine, liveLine, plainLine string
		for _, l := range strings.Split(r.Text, "\n") {
			switch {
			case strings.Contains(l, "zebra"):
				goneLine = l
			case strings.Contains(l, "giraffe"):
				liveLine = l
			case strings.Contains(l, "okapi"):
				plainLine = l
			}
		}
		if liveLine == "" || plainLine == "" || strings.Contains(liveLine, note) || strings.Contains(plainLine, note) {
			t.Fatalf("mode %q: a running timer or an ordinary message changed:\n%s", mode, r.Text)
		}
		search := g.call(t, tools.Search, tools.SearchIn{Query: "vanishing"})
		get := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, gone)})
		if hide {
			if goneLine != "" || strings.Contains(search.Text, "zebra") || !get.IsError {
				t.Fatalf("hide_after_timer: an ended message is still shown:\nread:\n%s\nsearch:\n%s\nget:\n%s", r.Text, search.Text, get.Text)
			}
			if !strings.Contains(search.Text, "giraffe") {
				t.Fatalf("hide_after_timer: a running one is hidden from search:\n%s", search.Text)
			}
		} else {
			if !strings.Contains(goneLine, note) {
				t.Fatalf("mode %q: no note on an ended disappearing message:\n%s", mode, r.Text)
			}
			if !strings.Contains(search.Text, "zebra") || get.IsError || !strings.Contains(get.Text, note) {
				t.Fatalf("mode %q: an ended message must stay readable with its note:\nsearch:\n%s\nget:\n%s", mode, search.Text, get.Text)
			}
		}
		if g := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, live)}); g.IsError {
			t.Fatalf("mode %q: running timer not readable: %s", mode, g.Text)
		}
		if g := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, plain)}); g.IsError {
			t.Fatalf("mode %q: ordinary message not readable: %s", mode, g.Text)
		}
	}
}
