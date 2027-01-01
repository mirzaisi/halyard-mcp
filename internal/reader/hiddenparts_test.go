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

// A code hidden in one part of a message is hidden in its other
// parts and versions too, and search does not find it there:
//   - the caption "Your verification code is 482193" with the file
//     482193.pdf: the file name alone has no code word;
//   - a message whose edit repeats only the number;
//   - a reply that repeats the number of the message it quotes.
//
// Before, each part was judged on its own, so the file name, the edit and
// the reply showed the code, and a search for it found the messages.
func TestCodeHiddenInEveryPartOfAMessage(t *testing.T) {
	everyLanguage(t, func(t *testing.T, lang string) {
		g := newRig(t, inLanguage(`{"read_policy":{"allow":["15550101"]}}`, lang))
		at := seed.Base.Add(70 * time.Hour)
		add := func(m *archive.Message) int64 {
			m.TS, m.Source, m.ChatJID, m.SenderJID = at, "live", seed.Alice, seed.Alice
			at = at.Add(time.Minute)
			return secInsertMsg(t, g, m)
		}
		ids := map[string]int64{
			"file": add(&archive.Message{MsgID: "P1", Kind: "document", Body: "Your verification code is " + secretCode,
				MediaName: secretCode + ".pdf", MediaMime: "application/pdf"}),
			"edit":  add(&archive.Message{MsgID: "P2", Kind: "text", Body: "Your verification code is " + secretCode}),
			"reply": add(&archive.Message{MsgID: "P3", Kind: "text", Body: "did you mean " + secretCode + "?", QuotedID: "P2"}),
			"plain": add(&archive.Message{MsgID: "P4", Kind: "text", Body: "the meeting is in room 4012 at 14:30"}),
		}
		secEvent(t, g, &archive.Event{ChatJID: seed.Alice, EventMsgID: "PE2", TargetID: "P2", Kind: "edit", ActorJID: seed.Alice,
			Body: "sorry, it is " + secretCode + " not the other one", TS: at})

		for _, c := range []struct {
			what string
			m    string
			in   any
		}{
			{"read", tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 20}},
			{"overview", tools.Overview, tools.OverviewIn{}},
			{"get file", tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["file"])}},
			{"get edit", tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["edit"])}},
			{"get reply", tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["reply"])}},
			{"search", tools.Search, tools.SearchIn{Query: secretCode}},
			{"search pdf", tools.Search, tools.SearchIn{Query: "pdf"}},
		} {
			resp := g.call(t, c.m, c.in)
			if resp.IsError {
				t.Fatalf("%s: %s", c.what, resp.Text)
			}
			noSecret(t, g, c.what, resp)
		}
		none := i18n.New(lang).T("search.none")
		if resp := g.call(t, tools.Search, tools.SearchIn{Query: secretCode}); !strings.Contains(resp.Text, none) {
			t.Errorf("search found the code through another part:\n%s", resp.Text)
		}
		// the rest of the parts stays readable, and an ordinary number too
		if resp := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["plain"])}); !strings.Contains(resp.Text, "4012") {
			t.Errorf("an ordinary number was hidden:\n%s", resp.Text)
		}
		if resp := g.call(t, tools.Search, tools.SearchIn{Query: "pdf"}); strings.Contains(resp.Text, none) {
			t.Errorf("the file's visible part is not found:\n%s", resp.Text)
		}
		// with hiding off every part shows the code again
		g.r.Hiding = func(context.Context) bool { return false }
		if resp := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["file"])}); !strings.Contains(resp.Text, secretCode+".pdf") {
			t.Errorf("hiding off: the file name is still changed:\n%s", resp.Text)
		}
	})
}
