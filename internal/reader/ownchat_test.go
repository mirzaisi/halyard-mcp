package reader

import (
	"context"
	"strings"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/i18n"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// meContact is a made-up contact that is really called "me".
const meContact = "15550111@s.whatsapp.net"

// ownChatRig is the seed archive plus the account's own chat (a note to
// self) and a readable contact called "Me".
func ownChatRig(t *testing.T, cfg string) *rig {
	t.Helper()
	g := newRig(t, cfg)
	ctx := context.Background()
	for _, err := range []error{
		archive.UpsertChat(ctx, g.db, seed.Own, "", false, "seed"),
		archive.UpsertName(ctx, g.db, seed.Own, "", "", "Sam", ""), // the account's own push name
		archive.UpsertChat(ctx, g.db, meContact, "", false, "seed"),
		archive.UpsertName(ctx, g.db, meContact, "Me", "Me", "", ""),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	tx, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Own, MsgID: "SELF1", SenderJID: seed.Own, FromMe: true,
		TS: seed.Base.Add(70 * time.Hour), Kind: "text", Body: "note to self: buy bread", Source: "seed"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return g
}

const allowOwnAndMe = `{"read_policy":{"mode":"allowlist","allow":["+1 555 0101","+1 555 0100","+1 555 0111"]}}`

// The account's own chat is marked "your own chat (messages to yourself)" in
// wa_list_chats, wa_overview, wa_read and wa_chat_context, from the
// account's id: not the contact called "Me", not another chat.
func TestOwnChatIsMarked(t *testing.T) {
	for _, lang := range i18n.Languages() {
		t.Run(lang, func(t *testing.T) {
			g := ownChatRig(t, inLanguage(allowOwnAndMe, lang))
			l := i18n.New(lang)
			own := l.T("draft.own")
			marked := func(what, out, name string) {
				t.Helper()
				if !strings.Contains(out, l.T("chats.own", name)) {
					t.Errorf("%s does not mark the own chat:\n%s", what, out)
				}
				if strings.Count(out, own) != 1 {
					t.Errorf("%s marks %d chats:\n%s", what, strings.Count(out, own), out)
				}
			}
			list := g.call(t, tools.ListChats, tools.ListIn{})
			marked("wa_list_chats", list.Text, "~Sam")
			for _, line := range strings.Split(list.Text, "\n") {
				if strings.Contains(line, own) && !strings.Contains(line, seed.Own) {
					t.Errorf("the mark is on another chat: %s", line)
				}
			}
			marked("wa_overview", g.call(t, tools.Overview, tools.OverviewIn{Since: "2000-01-01"}).Text, "~Sam")
			marked("wa_read", g.call(t, tools.Read, tools.ReadIn{Chat: seed.Own}).Text, "~Sam")
			marked("wa_chat_context", g.call(t, tools.ChatContext, tools.ContextIn{Chat: seed.Own}).Text, "~Sam")
			for _, c := range []string{seed.Alice, meContact} {
				if out := g.call(t, tools.Read, tools.ReadIn{Chat: c}).Text; strings.Contains(out, own) {
					t.Errorf("%s is marked as the own chat:\n%s", c, out)
				}
			}
		})
	}
}

// to "me" is the account's own chat, from its id: also when a readable
// contact is called "Me", and also when the own chat is not readable. Any
// other spelling of a name is resolved as before.
func TestDraftToMe(t *testing.T) {
	ctx := context.Background()
	for _, cfg := range []string{allowOwnAndMe, allowAliceGroupA} {
		g := ownChatRig(t, cfg)
		for _, to := range []string{"me", "Me", " ME "} {
			rc, err := g.r.ResolveRecipient(ctx, to)
			if err != nil || rc.JID != seed.Own || rc.ChatType != "person" || rc.Number != "+15550100" {
				t.Errorf("%s: %q: %+v %v", cfg, to, rc, err)
			}
		}
		if rc, err := g.r.ResolveRecipient(ctx, meContact); err != nil || rc.JID != meContact {
			t.Errorf("the contact called Me by its id: %+v %v", rc, err)
		}
	}
	// a contact called "Me" is still found by a name that is not exactly "me"
	g := ownChatRig(t, allowOwnAndMe)
	if err := archive.UpsertName(ctx, g.db, meContact, "Me Too", "Me", "", ""); err != nil {
		t.Fatal(err)
	}
	if rc, err := g.r.ResolveRecipient(ctx, "Me Too"); err != nil || rc.JID != meContact {
		t.Errorf("Me Too: %+v %v", rc, err)
	}
	// never linked: "me" names no chat, and says why
	g = ownChatRig(t, allowOwnAndMe)
	if _, err := g.db.ExecContext(ctx, `DELETE FROM meta WHERE key IN ('paired_as', 'paired_lid')`); err != nil {
		t.Fatal(err)
	}
	if _, err := g.r.ResolveRecipient(ctx, "me"); err == nil || err.Error() != i18n.New("en").T("draft.no_own") {
		t.Errorf("not linked: %v", err)
	}
}
