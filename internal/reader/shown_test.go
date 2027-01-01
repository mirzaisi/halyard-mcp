package reader

import (
	"fmt"
	"strings"
	"testing"

	"halyard/internal/archive"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/test/seed"
)

func (g *rig) callShown(t *testing.T, method string, in any) (ipc.Response, []archive.ReadRef) {
	t.Helper()
	var got []archive.ReadRef
	g.r.Shown = func(refs []archive.ReadRef) { got = append(got, refs...) }
	resp := g.call(t, method, in)
	if resp.IsError && resp.After != nil {
		t.Fatalf("an error answer carries a hook: %s", resp.Text)
	}
	if len(got) != 0 {
		t.Fatal("reported before the answer went out")
	}
	if resp.After != nil {
		resp.After()
	}
	return resp, got
}

func (g *rig) rid(t *testing.T, chat, id string) int64 {
	t.Helper()
	var rid int64
	if err := g.db.QueryRow(`SELECT rid FROM messages WHERE chat_jid = ? AND msg_id = ?`, chat, id).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	return g.pub(t, rid) // the number the assistant sees
}

// checkShown: every reported message is a received message whose line is in
// the answer, from an allowed chat, and not one of the excluded ids.
func (g *rig) checkShown(t *testing.T, what string, resp ipc.Response, refs []archive.ReadRef, chats []string, never ...string) {
	t.Helper()
	for _, r := range refs {
		var fromMe int
		if err := g.db.QueryRow(`SELECT from_me FROM messages WHERE chat_jid = ? AND msg_id = ?`, r.Chat, r.MsgID).Scan(&fromMe); err != nil {
			t.Fatalf("%s: unknown ref %+v", what, r)
		}
		if fromMe == 1 {
			t.Errorf("%s: own message %s reported", what, r.MsgID)
		}
		if !strings.Contains(resp.Text, fmt.Sprintf("#%d ", g.pub(t, r.RID))) && !strings.Contains(resp.Text, fmt.Sprintf("#%d |", g.pub(t, r.RID))) {
			t.Errorf("%s: %s reported but its line is not in the answer", what, r.MsgID)
		}
		if !contains(chats, r.Chat) {
			t.Errorf("%s: %s from chat %s reported", what, r.MsgID, r.Chat)
		}
		for _, n := range never {
			if r.MsgID == n {
				t.Errorf("%s: %s reported", what, n)
			}
		}
	}
}

func TestReadReportsOnlyWhatWasShownInFull(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	along := g.rid(t, seed.Alice, "ALONG")
	resp, refs := g.callShown(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 40})
	if len(refs) == 0 {
		t.Fatalf("nothing reported:\n%s", resp.Text)
	}
	if !strings.Contains(resp.Text, fmt.Sprintf("#%d ", along)) || !strings.Contains(resp.Text, "wa_get_message") {
		t.Fatalf("test setup: the long message is not shown cut:\n%s", resp.Text)
	}
	g.checkShown(t, "default read", resp, refs, []string{seed.Alice}, "ALONG")
	// the voice message has a transcript: shown in full
	var voice bool
	for _, r := range refs {
		voice = voice || r.MsgID == "V1"
	}
	if !voice {
		t.Error("the transcribed voice message was not reported")
	}
	// full read: the long message is shown whole and reported
	resp, refs = g.callShown(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Full: true, FromStart: true})
	g.checkShown(t, "full read", resp, refs, []string{seed.Alice})
	resp, refs = g.callShown(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Around: along, Full: true})
	found := false
	for _, r := range refs {
		found = found || r.MsgID == "ALONG"
	}
	if !found {
		t.Fatalf("the long message shown in full was not reported:\n%s", resp.Text)
	}
}

func TestDeniedSenderAndAudioWithoutTextNeverReported(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	resp, refs := g.callShown(t, tools.Read, tools.ReadIn{Chat: seed.GroupA})
	g.checkShown(t, "group", resp, refs, []string{seed.GroupA}, "G1", "G3")
	for _, r := range refs {
		if r.Sender == seed.Bob {
			t.Errorf("denied sender's message %s reported", r.MsgID)
		}
	}
	// a voice message without a transcript is not shown in full
	_, _ = g.db.Exec(`INSERT INTO messages (chat_jid, msg_id, sender_jid, from_me, ts, kind, body, source, inserted_at) VALUES (?, 'V2', ?, 0, ?, 'voice', '', 'seed', 1)`,
		seed.Alice, seed.Alice, seed.Base.Unix()+3_000*60)
	_, _ = g.db.Exec(`INSERT INTO messages (chat_jid, msg_id, sender_jid, from_me, ts, kind, body, source, inserted_at) VALUES (?, 'VO1', ?, 0, ?, 'image_viewonce', '', 'seed', 1)`,
		seed.Alice, seed.Alice, seed.Base.Unix()+3_001*60)
	resp, refs = g.callShown(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 5})
	if !strings.Contains(resp.Text, fmt.Sprintf("#%d ", g.rid(t, seed.Alice, "V2"))) {
		t.Fatalf("test setup: V2 not shown:\n%s", resp.Text)
	}
	g.checkShown(t, "audio", resp, refs, []string{seed.Alice}, "V2", "VO1")
}

func TestCutAnswerReportsOnlySurvivingLines(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101"]}}`)
	g.cfg.Limits.MaxOutputChars = 900 // below the config minimum on purpose: the reader copes
	resp, refs := g.callShown(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 60, Since: "30d"})
	if len(refs) == 0 {
		t.Fatalf("nothing reported:\n%s", resp.Text)
	}
	g.checkShown(t, "cut", resp, refs, []string{seed.Alice})
	var all int
	_ = g.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE chat_jid = ? AND from_me = 0`, seed.Alice).Scan(&all)
	if len(refs) >= all {
		t.Fatalf("test setup: nothing was cut (%d of %d)", len(refs), all)
	}
}

func TestOtherToolsReportNothing(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	for _, c := range []struct {
		method string
		in     any
	}{
		{tools.Search, tools.SearchIn{Query: "alice"}},
		{tools.Overview, tools.OverviewIn{Since: "30d"}},
		{tools.ListChats, tools.ListIn{}},
		{tools.ChatContext, tools.ContextIn{Chat: seed.Alice}},
		{tools.Status, tools.StatusIn{}},
		{tools.Read, tools.ReadIn{Chat: seed.GroupB}},           // denied: an error
		{tools.Read, tools.ReadIn{Chat: seed.Alice, Before: 1}}, // not in this chat: an error
		{tools.GetMessage, tools.GetIn{ID: g.rid(t, seed.GroupB, "S1")}},
	} {
		resp, refs := g.callShown(t, c.method, c.in)
		if len(refs) != 0 || resp.After != nil {
			t.Errorf("%s %+v reported %d messages", c.method, c.in, len(refs))
		}
	}
}

func TestGetMessageReportsOnlyAWholeBody(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	resp, refs := g.callShown(t, tools.GetMessage, tools.GetIn{ID: g.rid(t, seed.Alice, "A001")})
	if len(refs) != 1 || refs[0].MsgID != "A001" || refs[0].Sender != seed.Alice {
		t.Fatalf("refs %+v\n%s", refs, resp.Text)
	}
	// own message: never
	if _, refs := g.callShown(t, tools.GetMessage, tools.GetIn{ID: g.rid(t, seed.Alice, "A000")}); len(refs) != 0 {
		t.Fatal("own message reported")
	}
	// a body cut in the answer: not shown in full
	g.setConfig(t, `{"read_policy":{"allow":["15550101"]}}`)
	g.cfg.Limits.MaxOutputChars, g.cfg.Limits.FullReadMaxChars = 400, 300 // below the config minimum on purpose
	if resp, refs := g.callShown(t, tools.GetMessage, tools.GetIn{ID: g.rid(t, seed.Alice, "ALONG")}); len(refs) != 0 {
		t.Fatalf("cut body reported:\n%s", resp.Text)
	}
}

func TestNoHookNoReport(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	g.r.Shown = nil
	if resp := g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice}); resp.After != nil {
		t.Fatal("hook without a receiver")
	}
}
