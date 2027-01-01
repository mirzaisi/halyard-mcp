package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/waclient/fake"
)

// markEnv is a daemon with a connected fake client, an approval manager and
// a marker, plus archived made-up messages.
type markEnv struct {
	*env
	m  *approval.Manager
	mk *Marker
}

func newMarkEnv(t *testing.T) *markEnv {
	t.Helper()
	e := newEnv(t, "")
	e.d.mu.Lock()
	e.d.run = e.r
	e.d.mu.Unlock()
	m := approval.New(approval.Options{DB: e.d.DB, Account: func() string { return ownPN.String() }})
	mk := NewMarker(e.d)
	mk.Gap = 0
	mk.Grants, mk.Done = m.ReadingGrants, m.MarkDone
	me := &markEnv{env: e, m: m, mk: mk}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go mk.Run(ctx)
	// made-up chats: alice wrote twice, a group has two senders
	for _, ev := range []*events.Message{
		textMsg(alice, alice, "A1", t0, "made-up one"),
		textMsg(alice, alice, "A2", t0.Add(time.Minute), "made-up two"),
		textMsg(groupA, alice, "G1", t0, "made-up group one"),
		textMsg(groupA, bob, "G2", t0.Add(time.Second), "made-up group two"),
		textMsg(groupA, alice, "G3", t0.Add(2*time.Second), "made-up group three"),
	} {
		if !e.cli.Emit(ev) {
			t.Fatal("not stored")
		}
	}
	return me
}

// switchOff writes the signed setting row as executeVisible would. (The
// signature itself is tested in internal/approval.)
func (e *markEnv) switchOff(t *testing.T) {
	t.Helper()
	if _, err := e.d.DB.Exec(`INSERT INTO reading_privacy (at, visible, account, action) VALUES (1, 1, ?, 'made-up-action')`, ownPN.String()); err != nil {
		t.Fatal(err)
	}
}

func (e *markEnv) refs(t *testing.T, ids ...string) []archive.ReadRef {
	t.Helper()
	var out []archive.ReadRef
	for _, id := range ids {
		var r archive.ReadRef
		if err := e.d.DB.QueryRow(`SELECT chat_jid, msg_id, COALESCE(sender_jid,''), rid, ts FROM messages WHERE msg_id = ?`, id).
			Scan(&r.Chat, &r.MsgID, &r.Sender, &r.RID, &r.TS); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		out = append(out, r)
	}
	return out
}

func receiptsText(rs []fake.Receipt) string {
	var b []string
	for _, r := range rs {
		s := r.Type + " " + r.Chat
		if r.Sender != "" {
			s += " from " + r.Sender
		}
		b = append(b, s+" ["+strings.Join(r.IDs, ",")+"]")
	}
	return strings.Join(b, "; ")
}

func (e *markEnv) audit(t *testing.T, kind string) int {
	return count(t, e.d.DB, `SELECT COUNT(*) FROM audit WHERE kind = ?`, kind)
}

func TestPrivateReadingSendsNoReceipt(t *testing.T) {
	e := newMarkEnv(t)
	e.mk.Shown(e.refs(t, "A1", "A2", "G1", "G2"))
	e.mk.Wait()
	if rs := e.cli.SentReceipts(); len(rs) != 0 || e.cli.MarkCalls != 0 {
		t.Fatalf("receipts while private: %s", receiptsText(rs))
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM read_marks`); n != 0 {
		t.Fatalf("%d read marks", n)
	}
}

func TestReadingOffMarksWhatWasShownPerSender(t *testing.T) {
	e := newMarkEnv(t)
	e.switchOff(t)
	e.mk.Shown(e.refs(t, "A1", "A2", "G1", "G2", "G3"))
	e.mk.Wait()
	want := "read 15550101@s.whatsapp.net [A1,A2]; " +
		"read 120363000000000001@g.us from 15550101@s.whatsapp.net [G1,G3]; " +
		"read 120363000000000001@g.us from 15550102@s.whatsapp.net [G2]"
	if got := receiptsText(e.cli.SentReceipts()); got != want {
		t.Fatalf("receipts:\n got %s\nwant %s", got, want)
	}
	if e.audit(t, approval.AuditMarked) != 3 {
		t.Fatal("marks not recorded")
	}
	// shown again: already read, nothing more goes out
	e.mk.Shown(e.refs(t, "A1", "A2"))
	e.mk.Wait()
	if n := len(e.cli.SentReceipts()); n != 3 {
		t.Fatalf("%d receipts after reading again", n)
	}
}

func TestAccountReadReceiptsOffSendsReadSelf(t *testing.T) {
	e := newMarkEnv(t)
	e.switchOff(t)
	e.cli.ReadReceipts = types.PrivacySettingNone
	e.mk.Shown(e.refs(t, "A1", "G2"))
	e.mk.Wait()
	want := "read-self 15550101@s.whatsapp.net [A1]; read-self 120363000000000001@g.us from 15550102@s.whatsapp.net [G2]"
	if got := receiptsText(e.cli.SentReceipts()); got != want {
		t.Fatalf("receipts:\n got %s\nwant %s", got, want)
	}
}

func TestUnknownPrivacySettingMarksNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(c *fake.Client)
	}{
		{"fetch failed", func(c *fake.Client) { c.PrivacyErr = errors.New("iq timed out") }},
		{"no value", func(c *fake.Client) { c.ReadReceipts = "" }},
		{"offline", func(c *fake.Client) { c.SetOnline(false) }},
	} {
		e := newMarkEnv(t)
		e.switchOff(t)
		tc.set(e.cli)
		e.mk.Shown(e.refs(t, "A1"))
		e.mk.Wait()
		if rs := e.cli.SentReceipts(); len(rs) != 0 {
			t.Fatalf("%s: %s", tc.name, receiptsText(rs))
		}
		if e.audit(t, approval.AuditMarkNotSent) != 1 || count(t, e.d.DB, `SELECT COUNT(*) FROM read_marks`) != 0 {
			t.Fatalf("%s: not recorded as skipped, or counted as read", tc.name)
		}
	}
}

func TestFailedMarkIsRecorded(t *testing.T) {
	e := newMarkEnv(t)
	e.switchOff(t)
	e.cli.MarkErr = errors.New("websocket closed")
	e.mk.Shown(e.refs(t, "A1"))
	e.mk.Wait()
	if e.audit(t, approval.AuditMarkFailed) != 1 || count(t, e.d.DB, `SELECT COUNT(*) FROM read_marks`) != 0 {
		t.Fatal("failure not recorded")
	}
}

func TestSwitchingPrivateOnStopsQueuedMarks(t *testing.T) {
	e := newMarkEnv(t)
	e.switchOff(t)
	calls := 0
	e.mk.Grants = func(ctx context.Context, refs []archive.ReadRef) []*approval.ReadGrant {
		gs := e.m.ReadingGrants(ctx, refs)
		calls++
		if calls == 1 { // the person switches private reading on right after
			if _, err := e.m.PrivateOn(ctx); err != nil {
				t.Error(err)
			}
		}
		return gs
	}
	e.mk.Shown(e.refs(t, "A1", "G1"))
	e.mk.Wait()
	if rs := e.cli.SentReceipts(); len(rs) != 0 {
		t.Fatalf("receipts after switching on: %s", receiptsText(rs))
	}
}

func TestOwnReadsOnThePhoneAreRecorded(t *testing.T) {
	e := newMarkEnv(t)
	e.switchOff(t)
	// the owner reads A1 on the phone; another device reads G1..G3 as a whole chat
	e.cli.Emit(&events.Receipt{MessageSource: types.MessageSource{Chat: alice, Sender: ownPN, IsFromMe: true},
		MessageIDs: []types.MessageID{"A1"}, Type: types.ReceiptTypeReadSelf, Timestamp: t0})
	e.cli.Emit(&events.MarkChatAsRead{JID: groupA, Timestamp: t0.Add(time.Hour),
		Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true), MessageRange: &waSyncAction.SyncActionMessageRange{LastMessageTimestamp: proto.Int64(t0.Add(time.Second).Unix())}}})
	// a delivery receipt from someone else changes nothing
	e.cli.Emit(&events.Receipt{MessageSource: types.MessageSource{Chat: alice, Sender: alice}, MessageIDs: []types.MessageID{"A2"}, Type: types.ReceiptTypeRead})
	e.mk.Shown(e.refs(t, "A1", "A2", "G1", "G2", "G3"))
	e.mk.Wait()
	want := "read 15550101@s.whatsapp.net [A2]; read 120363000000000001@g.us from 15550101@s.whatsapp.net [G3]"
	if got := receiptsText(e.cli.SentReceipts()); got != want {
		t.Fatalf("receipts:\n got %s\nwant %s", got, want)
	}
}

func TestMarksGoOutCalmly(t *testing.T) {
	e := newMarkEnv(t)
	e.switchOff(t)
	e.mk.Gap = 40 * time.Millisecond
	start := time.Now()
	e.mk.Shown(e.refs(t, "A1", "G1", "G2"))
	e.mk.Wait()
	if n := len(e.cli.SentReceipts()); n != 3 {
		t.Fatalf("%d receipts", n)
	}
	if el := time.Since(start); el < 3*e.mk.Gap {
		t.Fatalf("3 receipts in %s: not paced", el)
	}
}

func TestSendGrantsGoThroughTheQueue(t *testing.T) {
	e := newMarkEnv(t)
	e.switchOff(t)
	gs := e.m.ReadingGrants(context.Background(), e.refs(t, "A2"))
	e.mk.Sent(gs)
	e.mk.Wait()
	if got := receiptsText(e.cli.SentReceipts()); got != "read 15550101@s.whatsapp.net [A2]" {
		t.Fatalf("receipts %s", got)
	}
	// a used grant cannot be sent again
	e.mk.Sent(gs)
	e.mk.Wait()
	if n := len(e.cli.SentReceipts()); n != 1 {
		t.Fatalf("%d receipts", n)
	}
}

func TestStatusAndChannelsNeverGetReceipts(t *testing.T) {
	e := newMarkEnv(t)
	e.switchOff(t)
	status := types.NewJID("status", types.BroadcastServer)
	e.cli.Emit(textMsg(status, alice, "S1", t0, "made-up status"))
	e.mk.Shown(e.refs(t, "S1"))
	e.mk.Wait()
	if rs := e.cli.SentReceipts(); len(rs) != 0 {
		t.Fatalf("status got a receipt: %s", receiptsText(rs))
	}
}

func groupWebMsg(id string, sender types.JID, fromMe bool, ts time.Time) *waHistorySync.HistorySyncMsg {
	m := webMsg(groupA, id, fromMe, ts, "made-up group text "+id)
	if !fromMe {
		m.Message.Key.Participant = proto.String(sender.String())
	}
	return m
}

func unreadOf(t *testing.T, e *env, chat types.JID) ([]string, int) {
	t.Helper()
	refs, total, err := archive.Unread(context.Background(), e.d.DB, archive.ChatForms(context.Background(), e.d.DB, chat.String()), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range refs {
		ids = append(ids, r.MsgID)
	}
	return ids, total
}

// A group the owner reads on the phone but rarely writes in: only what the
// history sync says is unread counts, not everything since the owner's last
// message.
func TestGroupReadOnThePhoneButRarelyWrittenIn(t *testing.T) {
	e := newEnv(t, "")
	var msgs []*waHistorySync.HistorySyncMsg
	for i := range 40 {
		sender := alice
		if i%2 == 1 {
			sender = bob
		}
		msgs = append(msgs, groupWebMsg(fmt.Sprintf("GH%02d", i), sender, i == 3, t0.Add(time.Duration(i)*time.Minute)))
	}
	conv := &waHistorySync.Conversation{ID: proto.String(groupA.String()), Messages: msgs,
		UnreadCount: proto.Uint32(2), LastMsgTimestamp: proto.Uint64(uint64(t0.Add(39 * time.Minute).Unix()))}
	if _, err := e.r.storeHistory(context.Background(), &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_RECENT.Enum(),
		Conversations: []*waHistorySync.Conversation{conv}}); err != nil {
		t.Fatal(err)
	}
	if ids, total := unreadOf(t, e, groupA); total != 2 || strings.Join(ids, ",") != "GH38,GH39" {
		t.Fatalf("unread %v (%d), want the newest 2 as WhatsApp said", ids, total)
	}
	// a new message arrives live, then the owner opens the group on the phone
	e.cli.Emit(textMsg(groupA, bob, "GL1", t0.Add(50*time.Minute), "made-up live text"))
	if _, total := unreadOf(t, e, groupA); total != 3 {
		t.Fatalf("after a live message: %d", total)
	}
	e.cli.Emit(&events.MarkChatAsRead{JID: groupA, Timestamp: t0.Add(51 * time.Minute),
		Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true), MessageRange: &waSyncAction.SyncActionMessageRange{LastMessageTimestamp: proto.Int64(t0.Add(50 * time.Minute).Unix())}}})
	if ids, total := unreadOf(t, e, groupA); total != 0 {
		t.Fatalf("after reading on the phone: %v", ids)
	}
}

// A chat marked read on the phone before its messages reach Halyard.
func TestMarkChatReadBeforeMessagesArrive(t *testing.T) {
	e := newEnv(t, "")
	e.cli.Emit(&events.MarkChatAsRead{JID: alice, Timestamp: t0.Add(11 * time.Minute),
		Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true), MessageRange: &waSyncAction.SyncActionMessageRange{LastMessageTimestamp: proto.Int64(t0.Add(10 * time.Minute).Unix())}}})
	e.cli.Emit(textMsg(alice, alice, "R1", t0.Add(5*time.Minute), "made-up older"))
	e.cli.Emit(textMsg(alice, alice, "R2", t0.Add(20*time.Minute), "made-up newer"))
	if ids, _ := unreadOf(t, e, alice); strings.Join(ids, ",") != "R2" {
		t.Fatalf("unread %v", ids)
	}
}
