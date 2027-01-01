package approval

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/i18n"
)

// What a read grant would put on the wire (the real client adds "read-self"
// when the account's read receipts are off; see waclient/fake).
type wireMark struct {
	chat, sender string
	ids          string
}

// markSink collects the grants the manager hands out and takes them like
// the client would.
type markSink struct {
	mu     sync.Mutex
	grants []*ReadGrant
	calls  int
}

func (s *markSink) take(gs []*ReadGrant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.grants = append(s.grants, gs...)
}

func (s *markSink) wire(t *testing.T) []wireMark {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []wireMark
	for _, g := range s.grants {
		p, err := g.Take()
		if err != nil {
			t.Fatalf("grant cannot be used: %v", err)
		}
		out = append(out, wireMark{chat: p.Chat, sender: p.Sender, ids: strings.Join(p.IDs, ",")})
	}
	return out
}

func newMarkRig(t *testing.T) (*rig, *markSink) {
	g := newRig(t)
	s := &markSink{}
	g.m.o.Marks = s.take
	return g, s
}

// msg archives one message; fromMe messages are the owner's.
func (g *rig) msg(chat, sender, id string, ts int64, fromMe bool) {
	g.t.Helper()
	tx, err := g.db.Begin()
	if err != nil {
		g.t.Fatal(err)
	}
	if _, _, err := archive.InsertMessage(ctx(), tx, &archive.Message{ChatJID: chat, MsgID: id, SenderJID: sender, FromMe: fromMe,
		TS: time.Unix(ts, 0), Kind: "text", Body: "made-up text " + id, Source: "live"}); err != nil {
		g.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		g.t.Fatal(err)
	}
}

func (g *rig) approveSend(v *View) *Outcome {
	g.t.Helper()
	out, err := g.approve(v.ID)
	if err != nil {
		g.t.Fatal(err)
	}
	return out
}

func (g *rig) switchOff() {
	g.t.Helper()
	res, err := g.m.PrivateOffRequest(ctx())
	if err != nil || res.State != "needs_approval" || res.Pending.Kind != KindReadingVisible {
		g.t.Fatalf("off request: %+v %v", res, err)
	}
	out, err := g.approveView(res.Pending)
	if err != nil || out.State != "done" {
		g.t.Fatalf("off approve: %+v %v", out, err)
	}
}

func ref(chat, sender, id string) archive.ReadRef {
	return archive.ReadRef{Chat: chat, Sender: sender, MsgID: id}
}

// ---------- the setting ----------

func TestPrivateReadingIsOnByDefault(t *testing.T) {
	g := newRig(t)
	g.msg(alice, alice, "A1", 10, false)
	if p := g.m.PrivacyGet(ctx()); !p.Private || p.Damaged {
		t.Fatalf("default: %+v", p)
	}
	if gs := g.m.ReadingGrants(ctx(), []archive.ReadRef{ref(alice, alice, "A1")}); len(gs) != 0 {
		t.Fatalf("grants while private: %d", len(gs))
	}
}

func TestPrivateOffNeedsItsOwnPress(t *testing.T) {
	g := newRig(t)
	if _, err := g.m.Request(ctx(), KindReadingVisible, "x", own); !errors.Is(err, ErrKindNotAvailable) {
		t.Fatalf("generic request: %v", err)
	}
	res, err := g.m.PrivateOffRequest(ctx())
	if err != nil || res.Pending == nil || res.Pending.Fields["account"] != own {
		t.Fatalf("request: %+v %v", res, err)
	}
	v := res.Pending
	a := g.action(v.ID)
	// a hash of the same id and nonce under another label serves nothing
	for _, k := range []Kind{KindResume, KindDisconnect, KindSend} {
		x := &Action{Kind: k, ID: a.ID, Nonce: a.Nonce, Expires: a.Expires, Fields: make([]string, len(fieldNames[k]))}
		x.Fields[0] = own
		if k == KindResume {
			x.Fields[1] = "1"
		}
		if k == KindSend {
			x.Fields[len(x.Fields)-1] = "0"
		}
		xh, _ := x.HashHex()
		if _, err := g.m.Approve(ctx(), Press{ID: v.ID, Hash: xh, Token: v.Token, Place: PlaceWindow}); err == nil {
			t.Fatalf("a %s hash switched private reading off", k)
		}
	}
	if !g.m.PrivacyGet(ctx()).Private {
		t.Fatal("off before a valid press")
	}
	if _, err := g.approveView(v); err != nil {
		t.Fatal(err)
	}
	if p := g.m.PrivacyGet(ctx()); p.Private || p.Account != own {
		t.Fatalf("after approval: %+v", p)
	}
	if _, err := g.m.PrivateOffRequest(ctx()); !errors.Is(err, ErrAlreadyVisible) {
		t.Fatalf("second request: %v", err)
	}
	if !contains(g.auditKinds(), AuditPrivateOff) {
		t.Fatal("no audit entry")
	}
	// a replayed assertion finds no action
	if _, err := g.m.Approve(ctx(), ownerPress(v)); !errors.Is(err, ErrUsed) {
		t.Fatalf("replay: %v", err)
	}
}

func TestPrivateOnNeedsNoPress(t *testing.T) {
	g := newRig(t)
	g.msg(alice, alice, "A1", 10, false)
	g.switchOff()
	if gs := g.m.ReadingGrants(ctx(), []archive.ReadRef{ref(alice, alice, "A1")}); len(gs) != 1 {
		t.Fatalf("grants while off: %d", len(gs))
	}
	res, err := g.m.PrivateOn(ctx())
	if err != nil || res.State != "applied" {
		t.Fatalf("on: %+v %v", res, err)
	}
	if !g.m.PrivacyGet(ctx()).Private || len(g.m.ReadingGrants(ctx(), []archive.ReadRef{ref(alice, alice, "A1")})) != 0 {
		t.Fatal("still visible after switching on")
	}
	if res, _ := g.m.PrivateOn(ctx()); res.State != "unchanged" {
		t.Fatalf("second on: %+v", res)
	}
}

func TestPrivateOffIsBoundToTheAccount(t *testing.T) {
	g := newRig(t)
	g.msg(alice, alice, "A1", 10, false)
	res, _ := g.m.PrivateOffRequest(ctx())
	g.account = bob // another account linked before the approval
	if out, err := g.approveView(res.Pending); err != nil || out.State != "failed" {
		t.Fatalf("approve after relink: %+v %v", out, err)
	}
	if !g.m.PrivacyGet(ctx()).Private {
		t.Fatal("switched off for another account")
	}
	g.account = ""
	g.switchOff()
	g.account = bob // relinked afterwards: the signed setting does not carry over
	if !g.m.PrivacyGet(ctx()).Private || len(g.m.ReadingGrants(ctx(), []archive.ReadRef{ref(alice, alice, "A1")})) != 0 {
		t.Fatal("setting carried over to another account")
	}
}

func TestDamagedSettingMeansPrivate(t *testing.T) {
	for _, row := range []string{
		`INSERT INTO reading_privacy (at, visible, account, action) VALUES (1, 1, '` + own + `', NULL)`, // no signed action
		`INSERT INTO reading_privacy (at, visible, account, action) VALUES (1, 1, '', 'x')`,             // no account
		`INSERT INTO reading_privacy (at, visible, account, action) VALUES (1, 2, '` + own + `', 'x')`,  // not a known value
	} {
		g := newRig(t)
		if _, err := g.db.Exec(row); err != nil {
			t.Fatal(err)
		}
		if p := g.m.PrivacyGet(ctx()); !p.Private || !p.Damaged {
			t.Fatalf("%s: %+v", row, p)
		}
	}
}

// ---------- marks after a send ----------

func TestSendMarksUnreadUpToTheDraft(t *testing.T) {
	g, sink := newMarkRig(t)
	g.msg(alice, alice, "A0", 5, false) // answered below: read
	g.msg(alice, own, "O1", 6, true)
	g.msg(alice, alice, "A1", 10, false)
	g.msg(alice, alice, "A2", 20, false)
	v := g.draft(alice, "On my way")
	if v.MarkReadCount != 2 {
		t.Fatalf("count %d, want 2", v.MarkReadCount)
	}
	a := g.action(v.ID)
	if a.Field("mark_read_upto") != "A2" || a.Field("mark_read_count") != "2" {
		t.Fatalf("signed fields: %q %q", a.Field("mark_read_upto"), a.Field("mark_read_count"))
	}
	// the assistant never sees the count
	if txt := strings.ToLower(draftText(i18n.New("en"), v, false) + draftText(i18n.New("en"), v, true) + statusText(i18n.New("en"), g.m.Status(ctx(), []string{v.ID}))); strings.Contains(txt, "read") {
		t.Fatalf("draft text tells the count: %s", txt)
	}
	// a message arriving while the window is open changes nothing
	g.msg(alice, alice, "A3", 30, false)
	for _, lv := range g.m.List(ctx()) {
		if lv.ID == v.ID && lv.MarkReadCount != 2 {
			t.Fatalf("count changed while open: %d", lv.MarkReadCount)
		}
	}
	if out := g.approveSend(v); out.State != "sent" {
		t.Fatalf("outcome %+v", out)
	}
	got := sink.wire(t)
	want := []wireMark{{chat: alice, ids: "A1,A2"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("receipts %v, want %v (A3 arrived later and stays unread)", got, want)
	}
}

func TestSendMarksNothingWhenNothingIsUnread(t *testing.T) {
	g, sink := newMarkRig(t)
	g.msg(alice, alice, "A1", 10, false)
	g.msg(alice, own, "O1", 11, true) // answered on the phone
	v := g.draft(alice, "x")
	if v.MarkReadCount != 0 || g.action(v.ID).Field("mark_read_upto") != "" {
		t.Fatalf("view %+v", v)
	}
	g.approveSend(v)
	if sink.calls != 0 {
		t.Fatal("marks handed out with nothing unread")
	}
}

func TestNoMarksUnlessWhatsAppConfirmed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		state string
	}{
		{"not sent", fmt.Errorf("%w: upload failed", ErrNotSent), "not_sent"},
		{"unknown", errors.New("socket closed after sending started"), "unknown"},
	} {
		g, sink := newMarkRig(t)
		g.msg(alice, alice, "A1", 10, false)
		v := g.draft(alice, "x")
		g.send.err = tc.err
		if out := g.approveSend(v); out.State != tc.state {
			t.Fatalf("%s: %+v", tc.name, out)
		}
		if sink.calls != 0 {
			t.Fatalf("%s: marks handed out", tc.name)
		}
	}
	// not connected at all
	g, sink := newMarkRig(t)
	g.msg(alice, alice, "A1", 10, false)
	v := g.draft(alice, "x")
	g.conn = false
	if out := g.approveSend(v); out.State != "not_sent" || sink.calls != 0 {
		t.Fatalf("offline: %+v, %d", out, sink.calls)
	}
}

func TestSendMarksSkipWhatWasReadMeanwhile(t *testing.T) {
	g, sink := newMarkRig(t)
	g.msg(alice, alice, "A1", 10, false)
	g.msg(alice, alice, "A2", 20, false)
	v := g.draft(alice, "x")
	// the owner reads A1 on the phone while the window is open
	if err := archive.RecordReadByID(ctx(), g.db, g.db, alice, []string{"A1"}, 1); err != nil {
		t.Fatal(err)
	}
	g.approveSend(v)
	if got := sink.wire(t); fmt.Sprint(got) != fmt.Sprint([]wireMark{{chat: alice, ids: "A2"}}) {
		t.Fatalf("receipts %v", got)
	}
}

func TestGroupSendMarksPerSender(t *testing.T) {
	g, sink := newMarkRig(t)
	g.msg(groupA, alice, "G1", 10, false)
	g.msg(groupA, bob, "G2", 11, false)
	g.msg(groupA, alice, "G3", 12, false)
	v := g.draft(groupA, "x")
	if v.MarkReadCount != 3 {
		t.Fatalf("count %d", v.MarkReadCount)
	}
	g.approveSend(v)
	want := []wireMark{{chat: groupA, sender: alice, ids: "G1,G3"}, {chat: groupA, sender: bob, ids: "G2"}}
	if got := sink.wire(t); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("receipts %v, want %v", got, want)
	}
}

func TestSendMarksCoverBothFormsOfAPerson(t *testing.T) {
	g, sink := newMarkRig(t)
	const aliceLID = "10000000000101@lid"
	if err := archive.LinkJIDs(ctx(), g.db, aliceLID, alice); err != nil {
		t.Fatal(err)
	}
	g.msg(aliceLID, aliceLID, "L1", 10, false)
	g.msg(alice, alice, "A1", 11, false)
	v := g.draft(alice, "x")
	if v.MarkReadCount != 2 {
		t.Fatalf("count %d", v.MarkReadCount)
	}
	g.approveSend(v)
	want := []wireMark{{chat: aliceLID, ids: "L1"}, {chat: alice, ids: "A1"}}
	if got := sink.wire(t); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("receipts %v, want %v", got, want)
	}
}

func TestMarkOutcomeNeverChangesTheSend(t *testing.T) {
	g, sink := newMarkRig(t)
	g.msg(alice, alice, "A1", 10, false)
	v := g.draft(alice, "x")
	g.approveSend(v)
	gs := sink.grants
	if len(gs) != 1 {
		t.Fatalf("%d grants", len(gs))
	}
	g.m.MarkDone(ctx(), gs[0], fmt.Errorf("%w: the account's read receipts setting could not be read", ErrMarkNotSent))
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != "sent" {
		t.Fatalf("status %+v", st)
	}
	if g.sentCount() != 1 {
		t.Fatal("resent")
	}
	kinds := g.auditKinds()
	if !contains(kinds, AuditMarkNotSent) || contains(kinds, AuditMarked) {
		t.Fatalf("audit %v", kinds)
	}
	// still unread: a later draft counts it again
	if v2 := g.draft(alice, "y"); v2.MarkReadCount != 1 {
		t.Fatalf("count after a skipped mark: %d", v2.MarkReadCount)
	}
	g.m.MarkDone(ctx(), gs[0], nil)
	if !contains(g.auditKinds(), AuditMarked) {
		t.Fatal("no read.marked entry")
	}
	if v3 := g.draft(alice, "z"); v3.MarkReadCount != 0 {
		t.Fatalf("count after the mark: %d", v3.MarkReadCount)
	}
}

func TestSignedCountIsPartOfTheHash(t *testing.T) {
	now := time.Now()
	x := &Action{Kind: KindSend, ID: "id", Expires: now, Fields: []string{own, alice, "t", "", "", "", "", "A2", "2"}}
	y := &Action{Kind: KindSend, ID: "id", Expires: now, Fields: []string{own, alice, "t", "", "", "", "", "A2", "3"}}
	z := &Action{Kind: KindSend, ID: "id", Expires: now, Fields: []string{own, alice, "t", "", "", "", "", "A3", "2"}}
	hx, _ := x.Hash()
	hy, _ := y.Hash()
	hz, _ := z.Hash()
	if hx == hy || hx == hz {
		t.Fatal("count or newest id not covered by the hash")
	}
}

// ---------- marks while private reading is off ----------

func TestReadingGrantsWhenOff(t *testing.T) {
	g := newRig(t)
	g.msg(alice, alice, "A1", 10, false)
	g.msg(alice, own, "O1", 11, true)
	g.msg(alice, alice, "A2", 12, false)
	g.msg(groupA, alice, "G1", 10, false)
	g.msg(groupA, bob, "G2", 11, false)
	g.msg("status@broadcast", alice, "S1", 10, false)
	g.switchOff()
	refs := []archive.ReadRef{ref(alice, alice, "A1"), ref(alice, alice, "A2"), ref(groupA, alice, "G1"), ref(groupA, bob, "G2"),
		ref("status@broadcast", alice, "S1"), ref(alice, alice, "NOPE")}
	s := &markSink{}
	s.take(g.m.ReadingGrants(ctx(), refs))
	// A1 was answered (read), status never, unknown ids never
	want := []wireMark{{chat: alice, ids: "A2"}, {chat: groupA, sender: alice, ids: "G1"}, {chat: groupA, sender: bob, ids: "G2"}}
	if got := s.wire(t); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("receipts %v, want %v", got, want)
	}
}

func TestGrantsAreSingleUseAndCapped(t *testing.T) {
	var refs []archive.ReadRef
	for i := range MaxMarkIDs + 5 {
		refs = append(refs, ref(alice, alice, fmt.Sprintf("M%d", i)))
	}
	gs := makeGrants(own, archive.MarkShown, refs)
	if len(gs) != 2 || len(gs[0].refs) != MaxMarkIDs || len(gs[1].refs) != 5 {
		t.Fatalf("chunks: %d", len(gs))
	}
	if _, err := gs[0].Take(); err != nil {
		t.Fatal(err)
	}
	if _, err := gs[0].Take(); !errors.Is(err, ErrNotApproved) {
		t.Fatal("a grant was used twice")
	}
	var zero ReadGrant
	if _, err := zero.Take(); !errors.Is(err, ErrNotApproved) {
		t.Fatal("a hand-made grant works")
	}
	for _, chat := range []string{"status@broadcast", "123@broadcast", "123@newsletter", "x"} {
		if n := len(makeGrants(own, archive.MarkShown, []archive.ReadRef{ref(chat, alice, "Z")})); n != 0 {
			t.Fatalf("%s got a grant", chat)
		}
	}
	if n := len(makeGrants(own, archive.MarkShown, []archive.ReadRef{ref(groupA, "", "Z")})); n != 0 {
		t.Fatal("a group receipt without sender")
	}
}

// A chat with 1500 unread: the newest 1000 are marked, and the window says so.
func TestSendMarksTheNewestThousand(t *testing.T) {
	g, sink := newMarkRig(t)
	tx, err := g.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 1500 {
		if _, _, err := archive.InsertMessage(ctx(), tx, &archive.Message{ChatJID: alice, MsgID: fmt.Sprintf("M%04d", i), SenderJID: alice,
			TS: time.Unix(int64(1000+i), 0), Kind: "text", Body: "made-up", Source: "live"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	v := g.draft(alice, "x")
	if v.MarkReadCount != MaxUnreadForMarker || v.MarkReadTotal != 1500 {
		t.Fatalf("count %d of %d, want %d of 1500", v.MarkReadCount, v.MarkReadTotal, MaxUnreadForMarker)
	}
	if a := g.action(v.ID); a.Field("mark_read_upto") != "M1499" || a.Field("mark_read_count") != "1000" {
		t.Fatalf("signed %q %q", a.Field("mark_read_upto"), a.Field("mark_read_count"))
	}
	g.approveSend(v)
	got := sink.wire(t)
	if len(got) != MaxUnreadForMarker/MaxMarkIDs {
		t.Fatalf("%d receipts", len(got))
	}
	first, last := strings.Split(got[0].ids, ","), strings.Split(got[len(got)-1].ids, ",")
	if first[0] != "M0500" || last[len(last)-1] != "M1499" {
		t.Fatalf("marked %s..%s, want M0500..M1499", first[0], last[len(last)-1])
	}
	if strings.Contains(fmt.Sprint(got), "M0499") {
		t.Fatal("an older message beyond the newest 1000 was marked")
	}
}
