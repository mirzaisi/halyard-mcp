package waclient

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"

	"halyard/internal/approval"
)

// The wire shape of WhatsApp's own scheduled messages, checked against what
// Baileys (pull requests 3163/3165: scheduled-messages.ts, its test
// "sends the message encrypted with its key in the stanza meta") and
// WazzapClients (internal/wa/schedule.go: schedMeta, revealSeal) send, and
// opened with whatsmeow's own receive-side code (DecryptConditionalRevealMessage,
// pull request 1402), an implementation independent of ours. Made-up data.

func scheduledFixture(t *testing.T, pl approval.SendPayload) (*waE2E.Message, waBinary.Node, []byte, approval.NativeSchedule) {
	t.Helper()
	ns := approval.NativeSchedule{At: 1800003600, WAID: "3EB0AABBCCDDEEFF001122", RKID: "0f8c2b9e-5d41-4a7b-9e3c-2a6b8d7f1c40"}
	msg, meta, key, err := BuildScheduled(pl, ns)
	if err != nil {
		t.Fatal(err)
	}
	return msg, meta, key, ns
}

func TestScheduledWireShape(t *testing.T) {
	pl := approval.SendPayload{Sender: "15550100@s.whatsapp.net", Recipient: "15550101@s.whatsapp.net", Text: "See you at nine"}
	msg, meta, key, ns := scheduledFixture(t, pl)

	// <meta type="scheduled_message" st="<unix s>"><key rkid="<id>">32 bytes</key></meta>
	if meta.Tag != "meta" || meta.Attrs["type"] != "scheduled_message" || meta.Attrs["st"] != strconv.FormatInt(ns.At, 10) || len(meta.Attrs) != 2 {
		t.Fatalf("meta: %+v", meta.Attrs)
	}
	kids, ok := meta.Content.([]waBinary.Node)
	if !ok || len(kids) != 1 || kids[0].Tag != "key" || kids[0].Attrs["rkid"] != ns.RKID || len(kids[0].Attrs) != 1 {
		t.Fatalf("meta content: %+v", meta.Content)
	}
	kb, _ := kids[0].Content.([]byte)
	if len(kb) != 32 || !bytes.Equal(kb, key) {
		t.Fatalf("key in the meta: %d bytes", len(kb))
	}

	// the message is a conditionalRevealMessage of type SCHEDULED_MESSAGE with
	// the key's id, a 12-byte IV and nothing else beside the shared secret
	cr := msg.GetConditionalRevealMessage()
	if cr == nil || cr.GetConditionalRevealMessageType() != waE2E.ConditionalRevealMessage_SCHEDULED_MESSAGE || cr.GetRevealKeyID() != ns.RKID ||
		len(cr.GetEncIV()) != 12 || len(cr.GetEncPayload()) == 0 {
		t.Fatalf("wrapper: %+v", cr)
	}
	if msg.Conversation != nil || msg.ExtendedTextMessage != nil || msg.ImageMessage != nil || msg.VideoMessage != nil {
		t.Fatal("the wrapper carries the message in clear")
	}
	if bytes.Contains(cr.GetEncPayload(), []byte(pl.Text)) {
		t.Fatal("the text is readable in the payload")
	}

	// the payload opens with that key (whatsmeow's receive side), and holds
	// exactly the text, with the same messageSecret as the outer message
	inner, err := whatsmeow.DecryptConditionalRevealMessage(cr, kb)
	if err != nil {
		t.Fatal(err)
	}
	if inner.GetConversation() != pl.Text {
		t.Fatalf("inner: %+v", inner)
	}
	outerSecret, innerSecret := msg.GetMessageContextInfo().GetMessageSecret(), inner.GetMessageContextInfo().GetMessageSecret()
	if len(outerSecret) != 32 || !bytes.Equal(outerSecret, innerSecret) {
		t.Fatalf("secrets: %x %x", outerSecret, innerSecret)
	}
	// a wrong key does not open it
	wrong := bytes.Clone(kb)
	wrong[0] ^= 1
	if _, err := whatsmeow.DecryptConditionalRevealMessage(cr, wrong); err == nil {
		t.Fatal("opened with a wrong key")
	}

	// every hand-over has its own key, IV and secret
	msg2, _, key2, _ := scheduledFixture(t, pl)
	if bytes.Equal(key, key2) || bytes.Equal(cr.GetEncIV(), msg2.GetConditionalRevealMessage().GetEncIV()) ||
		bytes.Equal(outerSecret, msg2.GetMessageContextInfo().GetMessageSecret()) {
		t.Fatal("key, IV or secret repeated")
	}
}

// Tags travel inside the sealed message, as in a send.
func TestScheduledWithTags(t *testing.T) {
	pl := approval.SendPayload{Sender: "15550100@s.whatsapp.net", Recipient: "120363000000000001@g.us", Text: "@15550102 lunch?",
		Mentions: []string{"15550102@s.whatsapp.net"}}
	msg, _, key, _ := scheduledFixture(t, pl)
	inner, err := whatsmeow.DecryptConditionalRevealMessage(msg.GetConditionalRevealMessage(), key)
	if err != nil {
		t.Fatal(err)
	}
	et := inner.GetExtendedTextMessage()
	if et.GetText() != pl.Text || len(et.GetContextInfo().GetMentionedJID()) != 1 || et.GetContextInfo().GetMentionedJID()[0] != pl.Mentions[0] {
		t.Fatalf("inner: %+v", inner)
	}
}

// WhatsApp's way carries text only here (the stanza type whatsmeow gives a
// sealed photo would be wrong): a file is refused before anything is built.
func TestScheduledRefusesAFile(t *testing.T) {
	pl := approval.SendPayload{Sender: "15550100@s.whatsapp.net", Recipient: "15550101@s.whatsapp.net", File: []byte{1}, FileMIME: "image/jpeg"}
	if _, _, _, err := BuildScheduled(pl, approval.NativeSchedule{At: 1, WAID: "x", RKID: "y"}); err == nil {
		t.Fatal("a file was sealed")
	}
	if _, err := SealScheduled(&waE2E.Message{}, make([]byte, 31), make([]byte, 12), make([]byte, 32), "r"); err == nil {
		t.Fatal("a short key was taken")
	}
}

// Taking back: a protocolMessage MESSAGE_UNSCHEDULE naming the own message,
// with <meta type="scheduled_message"><key rkid/></meta>: no st, no key bytes
// (Baileys' unscheduleMessage, buildScheduledMessageMetaNode without a schedule).
func TestUnscheduleWireShape(t *testing.T) {
	m := UnscheduleMessage("120363000000000001@g.us", "3EB0AABBCCDDEEFF001122")
	pm := m.GetProtocolMessage()
	if pm.GetType() != waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE || pm.GetKey().GetID() != "3EB0AABBCCDDEEFF001122" || !pm.GetKey().GetFromMe() ||
		pm.GetKey().GetRemoteJID() != "120363000000000001@g.us" || pm.GetKey().Participant != nil {
		t.Fatalf("protocol message: %+v", pm)
	}
	meta := UnscheduleMeta("0f8c2b9e-5d41-4a7b-9e3c-2a6b8d7f1c40")
	if meta.Tag != "meta" || meta.Attrs["type"] != "scheduled_message" || len(meta.Attrs) != 1 {
		t.Fatalf("meta: %+v", meta.Attrs)
	}
	kids, _ := meta.Content.([]waBinary.Node)
	if len(kids) != 1 || kids[0].Tag != "key" || kids[0].Attrs["rkid"] != "0f8c2b9e-5d41-4a7b-9e3c-2a6b8d7f1c40" || kids[0].Content != nil {
		t.Fatalf("meta content: %+v", meta.Content)
	}
}

// The answer to a hand-over or a taking back: confirmed, offline (nothing
// left), refused by the server (419: too many in this chat), refused before
// anything left, or not known (no answer in time).
func TestClassifyNativeError(t *testing.T) {
	if ClassifyNativeError(nil) != nil {
		t.Fatal("nil")
	}
	if err := ClassifyNativeError(whatsmeow.ErrNotLoggedIn); !errors.Is(err, approval.ErrOffline) || !errors.Is(err, approval.ErrNotSent) {
		t.Fatalf("not logged in: %v", err)
	}
	var r *approval.WARefused
	if err := ClassifyNativeError(fmt.Errorf("%w %d", whatsmeow.ErrServerReturnedError, 419)); !errors.As(err, &r) || r.Code != 419 {
		t.Fatalf("419: %v", err)
	}
	if err := ClassifyNativeError(whatsmeow.ErrRecipientNotOnWhatsApp); !errors.Is(err, approval.ErrNotSent) || errors.Is(err, approval.ErrOffline) {
		t.Fatalf("not on WhatsApp: %v", err)
	}
	// not connected after the call site's check: the frame may have left
	// before the connection dropped (the library's retry of a sent frame),
	// so it is not known and never offered again (review of job 108, m1)
	for _, e := range []error{whatsmeow.ErrMessageTimedOut, errors.New("websocket closed"), whatsmeow.ErrNotConnected,
		fmt.Errorf("failed to send: %w", whatsmeow.ErrNotConnected)} {
		if err := ClassifyNativeError(e); err == nil || errors.Is(err, approval.ErrNotSent) || errors.As(err, &r) {
			t.Fatalf("%v: %v must be not known", e, err)
		}
	}
}

func TestNativeRecipient(t *testing.T) {
	for jid, ok := range map[string]bool{"15550101@s.whatsapp.net": true, "10000000000101@lid": true, "120363000000000001@g.us": true,
		"status@broadcast": false, "120363000000000002@newsletter": false, "15550101:3@s.whatsapp.net": false, "x": false} {
		if _, err := nativeRecipient(jid); (err == nil) != ok {
			t.Errorf("%s: %v", jid, err)
		}
	}
}
