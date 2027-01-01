package waclient

// WhatsApp's own scheduled messages (internal/approval/native.go).
//
// The wire shape follows WhatsApp Web as read by Baileys (MIT; pull requests
// 3163 and 3165, packages/baileys/src/Utils/scheduled-messages.ts and
// Socket/messages-send.ts, copyright the Baileys contributors) and
// WazzapClients (MPL-2.0; internal/wa/schedule.go, copyright Chomosuke9);
// notices in THIRD_PARTY_NOTICES.md. Written anew for Halyard:
//
//   - the message is a conditionalRevealMessage of type SCHEDULED_MESSAGE:
//     the real message, AES-256-GCM sealed (12-byte IV, no additional data)
//     under a random 32-byte reveal key, with the key's id (a UUID, as WhatsApp
//     Web makes it). Outer and inner message share one messageSecret;
//   - the stanza carries <meta type="scheduled_message" st="<unix seconds>">
//     <key rkid="<id>">32 bytes</key></meta>: the server keeps the key and gives
//     it out at st;
//   - taking it back is a protocolMessage MESSAGE_UNSCHEDULE naming the message,
//     with <meta type="scheduled_message"><key rkid="<id>"/></meta> (no st, no
//     key bytes).
//
// What whatsmeow at the pinned version cannot do (no fork, by the job's rule):
// the stanza's type and the <enc> mediatype come from the message it is
// given, the wrapper, so a sealed photo or video would go as type "text"
// without a mediatype where WhatsApp Web gives "media" and "image"/"video";
// Halyard therefore hands over text only (approval.wayFor). For text, type
// "text" without a mediatype is what WhatsApp Web sends too. whatsmeow also
// gives a MESSAGE_UNSCHEDULE no edit="7" and the sealed message no
// decrypt-fail="hide" (WhatsApp Web and Baileys set both). Unlike Baileys,
// whatsmeow waits for the server's answer to every message stanza, the
// MESSAGE_UNSCHEDULE too, so a taking back is confirmed or refused, never
// assumed.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"halyard/internal/approval"
)

// Sizes of WhatsApp's scheduled messages (WAWebScheduledMsgConstants).
const (
	RevealKeyLen = 32
	RevealIVLen  = 12
	secretLen    = 32
	// ScheduledMetaType is the type of the stanza's <meta>.
	ScheduledMetaType = "scheduled_message"
)

// SealScheduled wraps inner as WhatsApp's scheduled message: a
// conditionalRevealMessage of type SCHEDULED_MESSAGE holding inner sealed
// under key (AES-256-GCM, iv, no additional data), with the key's id rkid.
// Inner and outer get the same messageSecret. inner is not changed.
func SealScheduled(inner *waE2E.Message, key, iv, secret []byte, rkid string) (*waE2E.Message, error) {
	if len(key) != RevealKeyLen || len(iv) != RevealIVLen || len(secret) != secretLen || rkid == "" {
		return nil, errors.New("scheduled message: bad key, IV, secret or key id")
	}
	in := proto.Clone(inner).(*waE2E.Message)
	mci := in.GetMessageContextInfo()
	if mci == nil {
		mci = &waE2E.MessageContextInfo{}
	}
	mci.MessageSecret = secret
	in.MessageContextInfo = mci
	plain, err := proto.Marshal(in)
	if err != nil {
		return nil, err
	}
	g, err := revealGCM(key)
	if err != nil {
		return nil, err
	}
	return &waE2E.Message{
		ConditionalRevealMessage: &waE2E.ConditionalRevealMessage{
			EncPayload:                   g.Seal(nil, iv, plain, nil),
			EncIV:                        append([]byte(nil), iv...),
			ConditionalRevealMessageType: waE2E.ConditionalRevealMessage_SCHEDULED_MESSAGE.Enum(),
			RevealKeyID:                  proto.String(rkid),
		},
		MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: secret},
	}, nil
}

func revealGCM(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// ScheduledMeta is the stanza's <meta> that hands WhatsApp's server the
// reveal key and the moment (Unix seconds) it gives the key out. The node
// holds key itself (no copy), so clearing key after the send clears it too.
func ScheduledMeta(rkid string, key []byte, at int64) waBinary.Node {
	return waBinary.Node{Tag: "meta", Attrs: waBinary.Attrs{"type": ScheduledMetaType, "st": strconv.FormatInt(at, 10)},
		Content: []waBinary.Node{{Tag: "key", Attrs: waBinary.Attrs{"rkid": rkid}, Content: key}}}
}

// UnscheduleMeta is the <meta> of taking a scheduled message back: its key's
// id, no moment and no key bytes.
func UnscheduleMeta(rkid string) waBinary.Node {
	return waBinary.Node{Tag: "meta", Attrs: waBinary.Attrs{"type": ScheduledMetaType},
		Content: []waBinary.Node{{Tag: "key", Attrs: waBinary.Attrs{"rkid": rkid}}}}
}

// UnscheduleMessage is the protocol message that takes the own scheduled
// message waID in chat back.
func UnscheduleMessage(chat, waID string) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Key:  &waCommon.MessageKey{RemoteJID: proto.String(chat), FromMe: proto.Bool(true), ID: proto.String(waID)},
		Type: waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE.Enum(),
	}}
}

// textMessage is a text message as a send builds it: plain, or with its tags.
func textMessage(pl approval.SendPayload) *waE2E.Message {
	if ci := contextInfo(pl); ci != nil {
		return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(pl.Text), ContextInfo: ci}}
	}
	return &waE2E.Message{Conversation: proto.String(pl.Text)}
}

// BuildScheduled is the sealed message and the stanza's <meta> for one
// hand-over, with a new reveal key, IV and messageSecret; the key is
// returned so a test can open the message, and is never kept.
func BuildScheduled(pl approval.SendPayload, ns approval.NativeSchedule) (msg *waE2E.Message, meta waBinary.Node, key []byte, err error) {
	if pl.File != nil {
		return nil, meta, nil, errors.New("WhatsApp's own scheduling takes text only here")
	}
	key = make([]byte, RevealKeyLen)
	iv := make([]byte, RevealIVLen)
	secret := make([]byte, secretLen)
	for _, b := range [][]byte{key, iv, secret} {
		if _, err := rand.Read(b); err != nil {
			return nil, meta, nil, err
		}
	}
	msg, err = SealScheduled(textMessage(pl), key, iv, secret, ns.RKID)
	if err != nil {
		return nil, meta, nil, err
	}
	return msg, ScheduledMeta(ns.RKID, key, ns.At), key, nil
}

// nativeRecipient is the chat a scheduled message may go to: a person or a
// group (approval.wayFor chose the way by the same rule).
func nativeRecipient(s string) (types.JID, error) {
	to, err := types.ParseJID(s)
	if err != nil || to.Device != 0 {
		return to, errors.New("invalid recipient")
	}
	switch to.Server {
	case types.DefaultUserServer, types.HiddenUserServer, types.GroupServer:
		return to, nil
	}
	return to, errors.New("WhatsApp schedules messages only in chats with a person and in groups")
}

// ScheduleApproved hands the one message p allows to WhatsApp's own
// scheduling: WhatsApp sends it at its moment, also when this computer is off
// then. The reveal key lives only in this call. It is a reviewed call site of
// the library's SendMessage (internal/guard: a function taking
// *approval.Approved).
func (r *real) ScheduleApproved(ctx context.Context, p *approval.Approved) error {
	pl, ns, err := p.TakeSchedule()
	if err != nil {
		return notSent("%v", err)
	}
	if !r.cli.IsConnected() || !r.cli.IsLoggedIn() {
		return fmt.Errorf("%w (not connected)", approval.ErrOffline)
	}
	if r.cli.Store.ID == nil || r.cli.Store.ID.ToNonAD().String() != pl.Sender {
		return notSent("the approval was given for another WhatsApp account")
	}
	to, err := nativeRecipient(pl.Recipient)
	if err != nil {
		return notSent("%v", err)
	}
	msg, meta, key, err := BuildScheduled(pl, ns)
	if err != nil {
		return notSent("%v", err)
	}
	defer clear(key)
	nodes := []waBinary.Node{meta}
	_, err = r.cli.SendMessage(ctx, to, msg, whatsmeow.SendRequestExtra{ID: types.MessageID(ns.WAID), AdditionalNodes: &nodes})
	return ClassifyNativeError(err)
}

// UnscheduleApproved asks WhatsApp to take back the scheduled message p
// names and returns its answer: nil only when WhatsApp's server confirmed.
// It is a reviewed call site of the library's SendMessage.
func (r *real) UnscheduleApproved(ctx context.Context, p *approval.Approved) error {
	u, err := p.TakeUnschedule()
	if err != nil {
		return notSent("%v", err)
	}
	if !r.cli.IsConnected() || !r.cli.IsLoggedIn() {
		return fmt.Errorf("%w (not connected)", approval.ErrOffline)
	}
	if r.cli.Store.ID == nil || r.cli.Store.ID.ToNonAD().String() != u.Sender {
		return notSent("the message was scheduled by another WhatsApp account")
	}
	to, err := nativeRecipient(u.Chat)
	if err != nil {
		return notSent("%v", err)
	}
	nodes := []waBinary.Node{UnscheduleMeta(u.RKID)}
	_, err = r.cli.SendMessage(ctx, to, UnscheduleMessage(to.String(), u.WAID), whatsmeow.SendRequestExtra{AdditionalNodes: &nodes})
	return ClassifyNativeError(err)
}

// ClassifyNativeError sorts the answer to a hand-over or a taking back, from
// a SendMessage made after the connection was checked: nil (WhatsApp's
// server confirmed), ErrOffline (not logged in: nothing left), a
// *approval.WARefused (the server answered with an error code, such as 419:
// too many scheduled messages in this chat), ErrNotSent (refused before
// anything left), or any other error (not known: no answer in time, the
// connection lost meanwhile).
//
// ErrNotConnected is not known too: the library also returns it when the
// connection dropped after the frame left (its retry of a sent frame), so
// the message may be with WhatsApp; offering it again could send it twice
// (review of job 108, m1).
func ClassifyNativeError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, whatsmeow.ErrNotConnected) {
		return fmt.Errorf("scheduled message: the connection dropped, it is not known whether it left: %w", err)
	}
	if errors.Is(err, whatsmeow.ErrNotLoggedIn) {
		return fmt.Errorf("%w (%v)", approval.ErrOffline, err)
	}
	if errors.Is(err, whatsmeow.ErrServerReturnedError) {
		f := strings.Fields(err.Error())
		if n, perr := strconv.Atoi(f[len(f)-1]); perr == nil && n > 0 {
			return &approval.WARefused{Code: n}
		}
		return fmt.Errorf("scheduled message: %w", err)
	}
	return ClassifySendError(err)
}
