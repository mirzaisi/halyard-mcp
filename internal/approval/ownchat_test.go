package approval

import (
	"context"
	"strings"
	"testing"

	"halyard/internal/archive"
	"halyard/internal/i18n"
)

// ownLID is a made-up private id of the account.
const ownLID = "99000000000001@lid"

// ownRig resolves "me" and the account's own number and private id the way
// internal/reader does: to the own chat, from the account's id.
func ownRig(t *testing.T) *rig {
	t.Helper()
	g := newRig(t)
	next := g.m.o.Resolve
	g.m.o.Resolve = func(ctx context.Context, to string) (Recipient, error) {
		switch strings.TrimSpace(to) {
		case "me", "Me", "+1 555 0100", own:
			return Recipient{JID: own, Name: "Sam", NameSource: "chosen by the contact", ChatType: "person", Number: "+15550100"}, nil
		case ownLID:
			return Recipient{JID: ownLID, ChatType: "person", NameSource: "none", Number: "+1 555 0100"}, nil
		}
		return next(ctx, to)
	}
	return g
}

// A draft to the account's own chat says "your own chat (messages to
// yourself)" to the assistant and carries Own for the window and the card.
// While the own chat is not readable, a draft asked for with "me" names no
// id (the assistant learns no number), in its answer and in wa_draft_status,
// also after the draft ended and the daemon restarted; one to the number
// written out is answered as before, unmarked.
func TestDraftToTheOwnChat(t *testing.T) {
	l := i18n.New("en")
	mark := l.T("draft.own")
	for _, c := range []struct {
		name     string
		to       string
		readable bool
		marked   bool // the assistant's texts say "your own chat"
		id       bool // and name the chat's id
	}{
		{"me, readable", "me", true, true, true},
		{"me, not readable", "Me", false, true, false},
		{"number, readable", "+1 555 0100", true, true, true},
		{"number, not readable", "+1 555 0100", false, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := ownRig(t)
			g.setOnList(own, c.readable)
			v := g.draft(c.to, "note to self")
			if !v.Own || v.Recipient != own {
				t.Fatalf("view: own %v, recipient %s", v.Own, v.Recipient)
			}
			check := func(what, txt string) {
				t.Helper()
				if strings.Contains(txt, mark) != c.marked {
					t.Errorf("%s: marked %v, want %v: %s", what, !c.marked, c.marked, txt)
				}
				if strings.Contains(txt, own) != c.id || strings.Contains(txt, "15550100") != c.id {
					t.Errorf("%s: id shown %v, want %v: %s", what, !c.id, c.id, txt)
				}
			}
			check("draft answer", draftText(l, v, false))
			check("card answer", draftText(l, v, true))
			check("status", statusText(l, g.m.Status(ctx(), []string{v.ID})))
			// the draft ends; its status comes from the audit rows, also
			// after the daemon restarted
			if err := g.m.Decline(ctx(), v.ID); err != nil {
				t.Fatal(err)
			}
			for _, when := range []string{"declined", "after restart"} {
				if when == "after restart" {
					g.restart()
				}
				if st := g.m.Status(ctx(), []string{v.ID}); len(st) != 1 || st[0].State != "declined" || st[0].Recipient != own {
					t.Fatalf("%s: %+v", when, st)
				}
				check("status, "+when, statusText(l, g.m.Status(ctx(), []string{v.ID})))
			}
		})
	}
	// the own chat known by the account's private id: the window and the
	// card mark it too; another chat is never marked
	g := ownRig(t)
	if v := g.draft(ownLID, "hi"); !v.Own {
		t.Fatal("the own chat by its private id is not marked")
	}
	// also after the draft ended (from the audit rows)
	if err := archive.SetMeta(ctx(), g.db, "paired_lid", ownLID); err != nil {
		t.Fatal(err)
	}
	g.setOnList(ownLID, true)
	ended := g.draft(ownLID, "bye")
	if err := g.m.Decline(ctx(), ended.ID); err != nil {
		t.Fatal(err)
	}
	if txt := statusText(l, g.m.Status(ctx(), []string{ended.ID})); !strings.Contains(txt, mark) {
		t.Fatalf("an ended draft to the own chat by its private id is not marked: %s", txt)
	}
	g.setOnList(alice, true)
	if v := g.draft("Alice", "hi"); v.Own || strings.Contains(draftText(l, v, false), mark) {
		t.Fatal("another chat is marked as the own chat")
	}
}
