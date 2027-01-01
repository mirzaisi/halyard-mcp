package reader

// Regression tests for the findings of the independent security review.
// Each test failed before its fix. Made-up data only.

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/test/seed"
)

func secInsert(t *testing.T, g *rig, chat, id, sender, body string) int64 {
	t.Helper()
	return secInsertMsg(t, g, &archive.Message{ChatJID: chat, MsgID: id, SenderJID: sender,
		TS: seed.Base.Add(70 * time.Hour), Kind: "text", Body: body, Source: "live"})
}

func secInsertMsg(t *testing.T, g *rig, m *archive.Message) int64 {
	t.Helper()
	ctx := context.Background()
	tx, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	rid, _, err := archive.InsertMessage(ctx, tx, m)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return rid
}

func secEvent(t *testing.T, g *rig, e *archive.Event) {
	t.Helper()
	ctx := context.Background()
	tx, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := archive.InsertEvent(ctx, tx, e); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func secRID(t *testing.T, g *rig, chat, id string) int64 {
	t.Helper()
	var rid int64
	if err := g.db.Read.QueryRow(`SELECT rid FROM messages WHERE chat_jid = ? AND msg_id = ?`, chat, id).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	return rid
}

// every read tool that can show a readable group's messages
func secGroupOutputs(t *testing.T, g *rig, chat string, rids ...int64) map[string]ipc.Response {
	t.Helper()
	out := map[string]ipc.Response{
		"read":      g.call(t, tools.Read, tools.ReadIn{Chat: chat, Limit: 50}),
		"read full": g.call(t, tools.Read, tools.ReadIn{Chat: chat, FromStart: true, Full: true}),
		"search":    g.call(t, tools.Search, tools.SearchIn{Query: "holiday"}),
		"overview":  g.call(t, tools.Overview, tools.OverviewIn{Since: "30d"}),
	}
	for _, rid := range rids {
		out["get "+itoa(rid)] = g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, rid)})
	}
	return out
}

// pub is the message number the assistant sees for an archive rid.
func (g *rig) pub(t *testing.T, rid int64) int64 {
	t.Helper()
	ids, err := g.r.ids(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ids.Pub(rid)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

// Events (edits, revokes, poll votes, stubs, unknown kinds) by a denied
// person on readable messages show neither their text nor their name.
func TestDeniedActorEventsHidden(t *testing.T) {
	everyLanguage(t, deniedActorEventsHidden)
}

func deniedActorEventsHidden(t *testing.T, lang string) {
	g := newRig(t, inLanguage(allowAliceGroupA, lang))
	ts := func(n int) time.Time { return seed.Base.Add(time.Duration(200+n) * time.Minute) }
	for i, e := range []*archive.Event{
		{EventMsgID: "ZE1", TargetID: "G2", Kind: "edit", Body: "BOBDENIEDTEXT call me"},
		{EventMsgID: "ZE2", TargetID: "G4", Kind: "revoke"},
		{EventMsgID: "ZE3", TargetID: "G2", Kind: "poll_vote", Body: "BOBDENIEDVOTE"},
		{EventMsgID: "ZE4", TargetID: "G2", Kind: "stub:GROUP_PARTICIPANT_ADD", Body: "BOBDENIEDSTUB"},
		{EventMsgID: "ZE5", TargetID: "G2", Kind: "future_kind", Body: "BOBDENIEDFUTURE"},
		{EventMsgID: "ZE6", TargetID: "G2", Kind: "edit", Body: "BOBLIDDENIED edit", ActorJID: seed.BobLID},
	} {
		e.ChatJID, e.TS, e.Source = seed.GroupA, ts(i), "live"
		if e.ActorJID == "" {
			e.ActorJID = seed.Bob
		}
		secEvent(t, g, e)
	}
	g2, g4 := secRID(t, g, seed.GroupA, "G2"), secRID(t, g, seed.GroupA, "G4")
	for name, resp := range secGroupOutputs(t, g, seed.GroupA, g2, g4) {
		for _, bad := range []string{"BOBDENIED", "BOBLIDDENIED", "Bob Example", "removed by"} {
			if strings.Contains(resp.Text, bad) {
				t.Errorf("%s shows %q of a denied person:\n%s", name, bad, resp.Text)
			}
		}
	}
	// the allowed person's own reaction is still shown
	if r := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, g2)}); !strings.Contains(r.Text, "👍") {
		t.Errorf("an allowed person's reaction disappeared:\n%s", r.Text)
	}
}

// A denied person writing from a "hosted" JID in a readable group is
// hidden: messages, reactions and edits, both when stored through the archive
// (which maps the server) and as rows stored before that mapping existed.
func TestHostedSenderDenied(t *testing.T) {
	everyLanguage(t, hostedSenderDenied)
}

func hostedSenderDenied(t *testing.T, lang string) {
	g := newRig(t, inLanguage(allowAliceGroupA, lang))
	secInsert(t, g, seed.GroupA, "ZH1", "15550102@hosted", "HOSTEDBOB secret")
	secInsert(t, g, seed.GroupA, "ZH2", "10000000000102@hosted.lid", "HOSTEDLIDBOB secret")
	for i, s := range []string{"15550102@hosted", "10000000000102@hosted.lid"} {
		if _, err := g.db.Exec(`INSERT INTO messages (chat_jid, msg_id, sender_jid, from_me, ts, kind, body, source, inserted_at) VALUES (?, ?, ?, 0, ?, 'text', ?, 'live', 0)`,
			seed.GroupA, "ZHRAW"+itoa(int64(i)), s, seed.Base.Add(71*time.Hour).Unix(), "RAWHOSTED secret "+s); err != nil {
			t.Fatal(err)
		}
	}
	secEvent(t, g, &archive.Event{ChatJID: seed.GroupA, EventMsgID: "ZH3", TargetID: "G2", Kind: "reaction", ActorJID: "15550102@hosted", TS: seed.Base.Add(300 * time.Minute), Body: "🦊", Source: "live"})
	secEvent(t, g, &archive.Event{ChatJID: seed.GroupA, EventMsgID: "ZH4", TargetID: "G2", Kind: "edit", ActorJID: "10000000000102@hosted.lid", TS: seed.Base.Add(301 * time.Minute), Body: "HOSTEDEDIT", Source: "live"})
	g2 := secRID(t, g, seed.GroupA, "G2")
	for name, resp := range secGroupOutputs(t, g, seed.GroupA, g2) {
		for _, bad := range []string{"HOSTED", "🦊", "Bob Example"} {
			if strings.Contains(resp.Text, bad) {
				t.Errorf("%s shows %q from a denied person's hosted JID:\n%s", name, bad, resp.Text)
			}
		}
	}
	if r := g.call(t, tools.Search, tools.SearchIn{Query: "secret"}); strings.Contains(r.Text, "HOSTED") {
		t.Errorf("search shows a hosted denied sender:\n%s", r.Text)
	}
}

// While a phone deny entry exists, a group sender known
// only by a LID with no known phone number is hidden, and the answer says how
// many messages were hidden without naming anyone. A LID that is itself an
// allow entry stays visible.
func TestUnlinkedLIDSenderHiddenWhilePhoneDenyExists(t *testing.T) {
	everyLanguage(t, unlinkedLIDSenderHiddenWhilePhoneDenyExists)
}

func unlinkedLIDSenderHiddenWhilePhoneDenyExists(t *testing.T, lang string) {
	const pol = `{"read_policy":{"mode":"allowlist","allow":["120363000000000001@g.us","10000000000155@lid"],"deny":["+1 555 0177"]}}`
	l := i18n.New(lang)
	g := newRig(t, inLanguage(pol, lang))
	rid := secInsert(t, g, seed.GroupA, "ZL1", "10000000000177@lid", "UNLINKEDDENIED secret")
	secInsert(t, g, seed.GroupA, "ZL2", "10000000000155@lid", "ALLOWEDLID visible")
	secEvent(t, g, &archive.Event{ChatJID: seed.GroupA, EventMsgID: "ZL3", TargetID: "G2", Kind: "edit", ActorJID: "10000000000177@lid", TS: seed.Base.Add(300 * time.Minute), Body: "UNLINKEDEDIT", Source: "live"})
	g2 := secRID(t, g, seed.GroupA, "G2")
	for name, resp := range secGroupOutputs(t, g, seed.GroupA, g2) {
		if strings.Contains(resp.Text, "UNLINKED") {
			t.Errorf("%s shows an unverified sender while a phone deny entry exists:\n%s", name, resp.Text)
		}
	}
	if r := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, rid)}); !r.IsError || !strings.Contains(r.Text, l.T("msg.not_found", g.pub(t, rid))) {
		t.Errorf("get_message shows an unverified sender: %s", r.Text)
	}
	r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.GroupA, Limit: 50})
	if !strings.Contains(r.Text, l.T("read.hidden_no_number", 1)) || strings.Contains(noRandom(r.Text), "0177") {
		t.Errorf("the hidden count is missing or names someone:\n%s", r.Text)
	}
	if !strings.Contains(r.Text, "ALLOWEDLID visible") {
		t.Errorf("a sender allowed by LID is hidden:\n%s", r.Text)
	}
	// once the LID's phone is known and it is not denied, it is shown
	ctx := context.Background()
	if err := archive.LinkJIDs(ctx, g.db, "10000000000177@lid", "15550178@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	if r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.GroupA, Limit: 50}); !strings.Contains(r.Text, "UNLINKEDDENIED") || strings.Contains(r.Text, l.T("read.hidden_no_number", 1)) {
		t.Errorf("a linked, not denied sender is still hidden:\n%s", r.Text)
	}
	// without a phone deny entry the rule is off
	g = newRig(t, inLanguage(`{"read_policy":{"mode":"allowlist","allow":["120363000000000001@g.us"],"deny":["10000000000188@lid"]}}`, lang))
	secInsert(t, g, seed.GroupA, "ZL1", "10000000000177@lid", "UNLINKEDSHOWN")
	if r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.GroupA, Limit: 50}); !strings.Contains(r.Text, "UNLINKEDSHOWN") {
		t.Errorf("an unlinked sender is hidden without any phone deny entry:\n%s", r.Text)
	}
}

var dataID = regexp.MustCompile(`wa-data id="[0-9a-f]{12}"`)

// messageNo is a message number as the answers print it.
var messageNo = regexp.MustCompile(`(#|\bid=)[0-9]+`)

// noRandom takes the random parts (message numbers, data ids) out of an
// answer: a check for a few digits of a phone number would otherwise hit one
// of them by chance now and then.
func noRandom(answer string) string {
	return messageNo.ReplaceAllString(dataID.ReplaceAllString(answer, `wa-data id="ID"`), "${1}N")
}

// Messages that arrive in denied chats only change no answer the
// assistant gets: overview (also its mark), status, chat list, chat context
// and reads of readable chats are byte-identical apart from the fresh data
// block id, so the assistant learns neither when nor how many arrived.
func TestDeniedTrafficChangesNoAnswer(t *testing.T) {
	everyLanguage(t, deniedTrafficChangesNoAnswer)
}

func deniedTrafficChangesNoAnswer(t *testing.T, lang string) {
	g := newRig(t, inLanguage(allowAliceGroupA, lang))
	// a cursor for the overview first, so the mark hint is a real number
	g.call(t, tools.Overview, tools.OverviewIn{})
	g.call(t, tools.MarkChecked, tools.MarkIn{})
	g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true})
	snap := func() map[string]string {
		out := map[string]string{}
		for name, c := range map[string]struct {
			m  string
			in any
		}{
			"overview": {tools.Overview, tools.OverviewIn{}}, "overview 30d": {tools.Overview, tools.OverviewIn{Since: "30d"}},
			"status": {tools.Status, tools.StatusIn{}}, "list": {tools.ListChats, tools.ListIn{}},
			"context": {tools.ChatContext, tools.ContextIn{Chat: seed.Alice}}, "read": {tools.Read, tools.ReadIn{Chat: seed.Alice}},
			"read group": {tools.Read, tools.ReadIn{Chat: seed.GroupA}}, "search": {tools.Search, tools.SearchIn{Query: "message"}},
		} {
			out[name] = dataID.ReplaceAllString(g.call(t, c.m, c.in).Text, "")
		}
		return out
	}
	before := snap()
	if !strings.Contains(before["overview"], "upto=") {
		t.Fatalf("no mark hint:\n%s", before["overview"])
	}
	for i := 0; i < 5; i++ {
		secInsert(t, g, seed.GroupB, "ZS"+itoa(int64(i)), seed.Alice, "secret group message")
		secInsert(t, g, seed.GroupA, "ZB"+itoa(int64(i)), seed.Bob, "denied sender in a readable group")
	}
	// what the daemon records for any live message, and history waiting
	if err := archive.SetMeta(context.Background(), g.db, "last_message_at", seed.Base.Add(71*time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := g.db.Exec(`INSERT INTO history_queue (notification, received_at) VALUES (x'00', 0)`); err != nil {
			t.Fatal(err)
		}
	}
	after := snap()
	for name, b := range before {
		if strings.Contains(name, "status") {
			// the history line may appear (no count, any chat); nothing else changes
			a := strings.Replace(after[name], i18n.New(lang).T("status.history_busy")+"\n", "", 1)
			if a != b {
				t.Errorf("%s changed after messages in denied chats only:\n--- before\n%s\n--- after\n%s", name, b, after[name])
			}
			continue
		}
		if after[name] != b {
			t.Errorf("%s changed after messages in denied chats only:\n--- before\n%s\n--- after\n%s", name, b, after[name])
		}
	}
}

// The numbers of two readable messages say nothing about the messages
// that arrived in between elsewhere, and the numbers work as inputs.
func TestMessageNumbersCarryNoOrder(t *testing.T) {
	everyLanguage(t, messageNumbersCarryNoOrder)
}

func messageNumbersCarryNoOrder(t *testing.T, lang string) {
	g := newRig(t, inLanguage(allowAliceGroupA, lang))
	r1 := secInsert(t, g, seed.Alice, "ZG1", seed.Alice, "gap one")
	for i := 0; i < 3; i++ {
		secInsert(t, g, seed.GroupB, "ZGB"+itoa(int64(i)), seed.Alice, "hidden")
	}
	r2 := secInsert(t, g, seed.Alice, "ZG2", seed.Alice, "gap two")
	read := g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 5}).Text
	if strings.Contains(read, "#"+itoa(r1)+" ") || strings.Contains(read, "#"+itoa(r2)+" ") {
		t.Fatalf("archive row ids are shown:\n%s", read)
	}
	p1, p2 := g.pub(t, r1), g.pub(t, r2)
	if !strings.Contains(read, "#"+itoa(p1)+" ") || !strings.Contains(read, "#"+itoa(p2)+" ") {
		t.Fatalf("the assistant's numbers are not shown:\n%s", read)
	}
	if p2-p1 == r2-r1 {
		t.Errorf("numbers keep the archive's distance: %d %d", p1, p2)
	}
	// round trip over a range, no number is 0, no two collide
	ids, _ := g.r.ids(context.Background())
	seen := map[int64]bool{}
	for rid := int64(1); rid < 20000; rid++ {
		p := ids.Pub(rid)
		if p <= 0 || seen[p] || ids.RID(p) != rid {
			t.Fatalf("rid %d -> %d -> %d", rid, p, ids.RID(p))
		}
		seen[p] = true
	}
	// the number works for get_message, around, before and open_media
	if r := g.call(t, tools.GetMessage, tools.GetIn{ID: p2}); r.IsError || !strings.Contains(r.Text, "gap two") {
		t.Errorf("get_message by number: %s", r.Text)
	}
	if r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Before: p2, Limit: 1}); r.IsError || !strings.Contains(r.Text, "gap one") {
		t.Errorf("before by number: %s", r.Text)
	}
	if r := g.call(t, tools.GetMessage, tools.GetIn{ID: r2}); !r.IsError {
		t.Errorf("a raw archive row id answered: %s", r.Text)
	}
}

// namesNumber reports whether text shows #n as a whole number. The numbers the
// assistant sees are random, so "#84" may well be the start of another one.
func namesNumber(text string, n int64) bool {
	return regexp.MustCompile(`#` + itoa(n) + `(\D|$)`).MatchString(text)
}

// A reply to a hidden person's message does not name that message's
// number; a reply to a shown message still does.
func TestQuotedHiddenMessageNotNamed(t *testing.T) {
	everyLanguage(t, quotedHiddenMessageNotNamed)
}

func quotedHiddenMessageNotNamed(t *testing.T, lang string) {
	g := newRig(t, inLanguage(allowAliceGroupA, lang))
	reply := secInsertMsg(t, g, &archive.Message{ChatJID: seed.GroupA, MsgID: "ZQ1", SenderJID: seed.Alice,
		TS: seed.Base.Add(70 * time.Hour), Kind: "text", Body: "reply", QuotedID: "G3", Source: "live"})
	okReply := secInsertMsg(t, g, &archive.Message{ChatJID: seed.GroupA, MsgID: "ZQ2", SenderJID: seed.Alice,
		TS: seed.Base.Add(71 * time.Hour), Kind: "text", Body: "reply to alice", QuotedID: "G2", Source: "live"})
	g3, g2 := secRID(t, g, seed.GroupA, "G3"), secRID(t, g, seed.GroupA, "G2")
	r := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, reply)})
	if namesNumber(r.Text, g.pub(t, g3)) || namesNumber(r.Text, g3) {
		t.Errorf("get_message names the number of a denied sender's message:\n%s", r.Text)
	}
	if !strings.Contains(r.Text, i18n.New(lang).T("msg.reply_hidden")) {
		t.Errorf("the reply line is missing:\n%s", r.Text)
	}
	if r := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, okReply)}); !strings.Contains(r.Text, i18n.New(lang).T("msg.replies_to", g.pub(t, g2))) {
		t.Errorf("a reply to a shown message lost its number:\n%s", r.Text)
	}
}

// Only the random parts are taken out: a phone number's digits elsewhere,
// also right beside them, are still found.
func TestNoRandomKeepsEverythingElse(t *testing.T) {
	if s := noRandom("<wa-data id=\"4f0177b98c7a\">\n#50017793786 10:00 ?: hi (wa_open_media id=20177)"); strings.Contains(s, "0177") {
		t.Errorf("a random part is still there: %s", s)
	}
	for _, s := range []string{"#5 10:00 +1 555 0177: hi", "10000000000177@lid", "deny 15550177"} {
		if !strings.Contains(noRandom(s), "0177") {
			t.Errorf("hidden from the check: %s", s)
		}
	}
}
