package waclient

// Message building adapted from Gybra/whatsapp-mcp at commit
// 6589b457981f6358adc256332fa877915bd14a23 (whatsapp-bridge/whatsapp.go:
// Send, buildMessage, mediaTypeFor). Copyright (c) 2025 Luke Harries,
// Copyright (c) 2026 Oreste Acacia. MIT License; see THIRD_PARTY_NOTICES.md.
// Changed: the only input is a verifier-made *approval.Approved, the signed
// sender account must be the linked account, and errors are classified as
// "certainly not sent" or "unknown".

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"halyard/internal/approval"
	"halyard/internal/draft"
)

func notSent(f string, a ...any) error {
	return fmt.Errorf("%w: %s", approval.ErrNotSent, fmt.Sprintf(f, a...))
}

// SendApproved sends exactly the message p allows, once. It is the only
// code that reaches the library's SendMessage and Upload (internal/guard
// checks that every such call sits in a function taking *approval.Approved).
func (r *real) SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
	pl, err := p.TakeSend()
	if err != nil {
		return approval.Receipt{}, notSent("%v", err)
	}
	if !r.cli.IsConnected() || !r.cli.IsLoggedIn() {
		return approval.Receipt{}, notSent("not connected")
	}
	if r.cli.Store.ID == nil || r.cli.Store.ID.ToNonAD().String() != pl.Sender {
		return approval.Receipt{}, notSent("the approval was signed for another WhatsApp account")
	}
	to, err := types.ParseJID(pl.Recipient)
	if err != nil || to.Server == types.BroadcastServer || to.Server == types.NewsletterServer {
		return approval.Receipt{}, notSent("invalid recipient")
	}
	// the upload is handed in as a function so the message can be checked
	// field by field without WhatsApp (send_test.go)
	msg, err := buildMessage(ctx, p, pl, r.cli.Upload)
	if err != nil {
		return approval.Receipt{}, notSent("upload failed: %v", err)
	}
	resp, err := r.cli.SendMessage(ctx, to, msg)
	if err != nil {
		return approval.Receipt{}, ClassifySendError(err)
	}
	return approval.Receipt{MsgID: resp.ID, TS: resp.Timestamp}, nil
}

// Errors whatsmeow's SendMessage returns before the message node goes on
// the wire (send.go of the pinned version): nothing left, so the outcome is
// "not sent", with a plain reason.
var preSendErrors = []struct {
	err    error
	reason string
}{
	{whatsmeow.ErrNotConnected, "not connected to WhatsApp"},
	{whatsmeow.ErrNotLoggedIn, "not logged in to WhatsApp"},
	{whatsmeow.ErrRecipientNotOnWhatsApp, "this number is not on WhatsApp"},
	{whatsmeow.ErrRecipientADJID, "the recipient is a device id, not a person"},
	{whatsmeow.ErrUnknownServer, "WhatsApp cannot send to this kind of recipient"},
	{whatsmeow.ErrBroadcastListUnsupported, "WhatsApp cannot send to this kind of recipient"},
	{whatsmeow.ErrNoPermissionInGroup, "only admins may send in this group"},
	{whatsmeow.ErrNotInGroup, "you are not a member of this group"},
	{whatsmeow.ErrGroupNotFound, "this group does not exist"},
}

// The recipient lookups before the send (group members, the number's LID)
// wrap their errors with these texts; they only ask, they send nothing.
var preSendPrefixes = []struct{ prefix, reason string }{
	{"failed to get group members: ", "the group's members could not be fetched (have you left it?)"},
	{"failed to get broadcast list members: ", "the list's members could not be fetched"},
	{"failed to get LID for PN ", "the number could not be looked up"},
	{"failed to get user info for ", "the number could not be looked up"},
	// the retry store write happens before the send (send.go, addRecentMessage)
	{"failed to marshal message for retry store: ", "the message could not be prepared"},
	{"failed to add message to retry store: ", "the message could not be prepared"},
	{"failed to clear old messages from retry store: ", "the message could not be prepared"},
}

// ClassifySendError turns a SendMessage error into "certainly not sent"
// (wrapping approval.ErrNotSent) or "unknown". A timeout waiting for
// WhatsApp's answer (ErrMessageTimedOut), a server error code in the answer
// (ErrServerReturnedError) and anything else stay unknown: the node may
// have left, and nothing is ever resent automatically.
func ClassifySendError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, approval.ErrNotSent) {
		return err
	}
	if errors.Is(err, whatsmeow.ErrMessageTimedOut) || errors.Is(err, whatsmeow.ErrServerReturnedError) {
		return fmt.Errorf("send: %w", err)
	}
	for _, p := range preSendPrefixes {
		if strings.HasPrefix(err.Error(), p.prefix) {
			return notSent("%s (%v)", p.reason, err)
		}
	}
	for _, p := range preSendErrors {
		if errors.Is(err, p.err) {
			return notSent("%s (%v)", p.reason, err)
		}
	}
	// an error after sending started cannot prove that nothing arrived
	return fmt.Errorf("send: %w", err)
}

// uploadFunc uploads one file's bytes (whatsmeow's Client.Upload).
type uploadFunc func(ctx context.Context, data []byte, mt whatsmeow.MediaType) (whatsmeow.UploadResponse, error)

// contextInfo carries the tags of a message: the tagged ids, and "everyone"
// as the one non-id mention WhatsApp counts (the text holds "@all"). nil
// without tags.
func contextInfo(pl approval.SendPayload) *waE2E.ContextInfo {
	if len(pl.Mentions) == 0 && !pl.MentionAll {
		return nil
	}
	ci := &waE2E.ContextInfo{}
	if len(pl.Mentions) > 0 {
		ci.MentionedJID = append([]string(nil), pl.Mentions...)
	}
	if pl.MentionAll {
		ci.NonJIDMentions = proto.Uint32(1)
	}
	return ci
}

// mediaTypeFor is the upload kind of a frozen file's MIME type.
func mediaTypeFor(mime string) whatsmeow.MediaType {
	switch {
	case strings.HasPrefix(mime, "image/"):
		return whatsmeow.MediaImage
	case strings.HasPrefix(mime, "video/"):
		return whatsmeow.MediaVideo
	case draft.IsAudio(mime):
		return whatsmeow.MediaAudio
	}
	return whatsmeow.MediaDocument
}

// buildMessage uploads the frozen file (if any) and builds the message. p is
// the approval the payload was taken from. The bytes uploaded are exactly the
// approved ones; a photo's size and preview and an audio file's length are
// read from them.
func buildMessage(ctx context.Context, p *approval.Approved, pl approval.SendPayload, upload uploadFunc) (*waE2E.Message, error) {
	if p.Kind() != approval.KindSend {
		return nil, approval.ErrNotApproved
	}
	ci := contextInfo(pl)
	if pl.File == nil {
		return textMessage(pl), nil
	}
	mt := mediaTypeFor(pl.FileMIME)
	var audio draft.AudioInfo
	if mt == whatsmeow.MediaAudio {
		a, err := draft.Audio(pl.FileMIME, pl.File)
		if err != nil {
			return nil, err
		}
		if pl.Text != "" || ci != nil {
			return nil, errors.New("a voice message or audio file carries no text")
		}
		audio = a
	}
	up, err := upload(ctx, pl.File, mt)
	if err != nil {
		return nil, err
	}
	var caption *string
	if pl.Text != "" {
		caption = proto.String(pl.Text)
	}
	n := uint64(len(pl.File))
	switch mt {
	case whatsmeow.MediaImage:
		im := &waE2E.ImageMessage{Caption: caption, Mimetype: proto.String(pl.FileMIME), URL: &up.URL, DirectPath: &up.DirectPath,
			MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &n, ContextInfo: ci}
		if meta, ok := draft.Image(pl.File); ok {
			im.Width, im.Height = proto.Uint32(uint32(meta.Width)), proto.Uint32(uint32(meta.Height))
			im.JPEGThumbnail = meta.Thumbnail
		}
		return &waE2E.Message{ImageMessage: im}, nil
	case whatsmeow.MediaVideo:
		return &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: caption, Mimetype: proto.String(pl.FileMIME), URL: &up.URL, DirectPath: &up.DirectPath,
			MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &n, ContextInfo: ci}}, nil
	case whatsmeow.MediaAudio:
		am := &waE2E.AudioMessage{Mimetype: proto.String(pl.FileMIME), URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &n, Seconds: proto.Uint32(uint32(audio.Seconds)),
			PTT: proto.Bool(audio.Voice)}
		if audio.Voice {
			am.Waveform = audio.Waveform
		}
		return &waE2E.Message{AudioMessage: am}, nil
	default:
		return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{Caption: caption, Mimetype: proto.String(pl.FileMIME), FileName: proto.String(pl.FileName),
			Title: proto.String(pl.FileName), URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
			FileSHA256: up.FileSHA256, FileLength: &n, ContextInfo: ci}}, nil
	}
}

// LogoutApproved unlinks this device from the account a disconnect approval
// names. It is the one reviewed call site of the library's Logout. The
// archive is not touched.
func (r *real) LogoutApproved(ctx context.Context, p *approval.Approved) error {
	account, err := p.TakeDisconnect()
	if err != nil {
		return err
	}
	if r.cli.Store.ID == nil || r.cli.Store.ID.ToNonAD().String() != account {
		return errors.New("the approval names another WhatsApp account")
	}
	return r.cli.Logout(ctx)
}
