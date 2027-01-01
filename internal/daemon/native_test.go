package daemon

import (
	"context"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// WhatsApp's notice about a message scheduled with WhatsApp's own scheduling
// reaches the approval package by its key's id, with whether it went out;
// the sealed copy of a message Halyard handed over is not archived (its
// archive copy comes from the notice), while another sealed message, one
// scheduled on the phone, is kept as before. Made-up data.
func TestScheduledNoticeAndSealedCopy(t *testing.T) {
	e := newEnv(t, "")
	type post struct {
		rkid string
		ok   bool
	}
	var got []post
	e.d.ScheduledPost = func(_ context.Context, rkid string, ok bool) { got = append(got, post{rkid, ok}) }
	e.d.NativeMessage = func(_ context.Context, id string) bool { return id == "3EB0AABBCCDDEEFF001122" }

	if !e.cli.Emit(&events.ScheduledMessagePost{ChatJID: alice, RevealKeyID: "0f8c2b9e-5d41-4a7b-9e3c-2a6b8d7f1c40", Status: "SUCCESS"}) ||
		!e.cli.Emit(&events.ScheduledMessagePost{ChatJID: alice, RevealKeyID: "1a2b", Status: "FAILED"}) {
		t.Fatal("not acknowledged")
	}
	if len(got) != 2 || got[0] != (post{"0f8c2b9e-5d41-4a7b-9e3c-2a6b8d7f1c40", true}) || got[1] != (post{"1a2b", false}) {
		t.Fatalf("notices: %+v", got)
	}

	sealed := func(id string) *events.Message {
		return &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: alice, Sender: ownPN, IsFromMe: true}, ID: types.MessageID(id), Timestamp: t0},
			Message: &waE2E.Message{ConditionalRevealMessage: &waE2E.ConditionalRevealMessage{EncPayload: []byte{1, 2, 3}, EncIV: make([]byte, 12),
				RevealKeyID: proto.String("k"), ConditionalRevealMessageType: waE2E.ConditionalRevealMessage_SCHEDULED_MESSAGE.Enum()}},
		}
	}
	if !e.cli.Emit(sealed("3EB0AABBCCDDEEFF001122")) || !e.cli.Emit(sealed("3EB0PHONE0000000000001")) {
		t.Fatal("not acknowledged")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id = ?`, "3EB0AABBCCDDEEFF001122"); n != 0 {
		t.Fatalf("the sealed copy of Halyard's message was archived (%d)", n)
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id = ?`, "3EB0PHONE0000000000001"); n != 1 {
		t.Fatalf("a sealed message scheduled elsewhere was not kept (%d)", n)
	}
}

// WhatsApp's backlog from while this computer was off or offline: the
// daemon says it has arrived only after the library's OfflineSyncCompleted
// since the last connection, so no message handed to WhatsApp is made "not
// known" before its notice could come (review of job 108, m6).
func TestCaughtUpAfterTheBacklog(t *testing.T) {
	e := newEnv(t, "")
	if !e.cli.Emit(&events.Connected{}) {
		t.Fatal("not acknowledged")
	}
	if e.d.CaughtUp() {
		t.Fatal("caught up before the backlog")
	}
	if !e.cli.Emit(&events.OfflineSyncCompleted{Count: 3}) || !e.d.CaughtUp() {
		t.Fatal("not caught up after the backlog")
	}
	if !e.cli.Emit(&events.Disconnected{}) || e.d.CaughtUp() {
		t.Fatal("still caught up after the connection was lost")
	}
	if !e.cli.Emit(&events.Connected{}) || e.d.CaughtUp() {
		t.Fatal("caught up at a new connection, before its backlog")
	}
	if !e.cli.Emit(&events.OfflineSyncCompleted{}) || !e.d.CaughtUp() {
		t.Fatal("not caught up after the new backlog")
	}
}
