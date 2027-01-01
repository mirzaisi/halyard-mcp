// Package wamsg turns a decrypted WhatsApp message into what the archive
// stores. It never sends anything.
package wamsg

import (
	"fmt"
	"math"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// Content is the archived form of one message.
type Content struct {
	Kind      string // text, image, video, audio, voice, document, sticker, location, contact, poll, other
	Body      string
	MediaMime string
	MediaName string
	MediaSize int64
	QuotedID  string
	// Download is set for messages whose media can be downloaded.
	Download whatsmeow.DownloadableMessage
}

// declaredSize is the file length the sender declares, which is only a
// claim. A value above the int64 range is kept as the largest int64, never
// as a negative number (BUGS_FOUND 13), so it still reads as huge.
func declaredSize(n uint64) int64 {
	if n > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(n)
}

// Special classifies messages that are recorded as events instead of messages.
type Special struct {
	Kind     string // edit, revoke, reaction, poll_vote, ephemeral_setting, history_sync, protocol
	TargetID string
	Body     string
	Edited   *waE2E.Message
}

// Classify returns a non-nil Special for protocol-type messages.
func Classify(m *waE2E.Message) *Special {
	if m == nil {
		return nil
	}
	if pm := m.GetProtocolMessage(); pm != nil {
		switch pm.GetType() {
		case waE2E.ProtocolMessage_REVOKE:
			return &Special{Kind: "revoke", TargetID: pm.GetKey().GetID()}
		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			ed := pm.GetEditedMessage()
			c := Extract(ed)
			return &Special{Kind: "edit", TargetID: pm.GetKey().GetID(), Body: c.Body, Edited: ed}
		case waE2E.ProtocolMessage_EPHEMERAL_SETTING:
			return &Special{Kind: "ephemeral_setting", Body: fmt.Sprintf("duration=%ds", pm.GetEphemeralExpiration())}
		}
		if pm.GetHistorySyncNotification() != nil {
			return &Special{Kind: "history_sync"}
		}
		return &Special{Kind: "protocol", Body: pm.GetType().String()}
	}
	if r := m.GetReactionMessage(); r != nil {
		return &Special{Kind: "reaction", TargetID: r.GetKey().GetID(), Body: r.GetText()}
	}
	if pu := m.GetPollUpdateMessage(); pu != nil {
		return &Special{Kind: "poll_vote", TargetID: pu.GetPollCreationMessageKey().GetID()}
	}
	if m.GetSenderKeyDistributionMessage() != nil && isOnlySKDM(m) {
		return &Special{Kind: "skip"}
	}
	return nil
}

// isOnlySKDM is true only when the message carries nothing but key material.
func isOnlySKDM(m *waE2E.Message) bool {
	c := proto.Clone(m).(*waE2E.Message)
	c.SenderKeyDistributionMessage = nil
	c.FastRatchetKeySenderKeyDistributionMessage = nil
	c.MessageContextInfo = nil
	return proto.Size(c) == 0
}

func quoted(ci *waE2E.ContextInfo) string {
	if ci == nil {
		return ""
	}
	return ci.GetStanzaID()
}

// Extract reads the user-visible content.
func Extract(m *waE2E.Message) Content {
	if m == nil {
		return Content{Kind: "other"}
	}
	switch {
	case m.GetConversation() != "":
		return Content{Kind: "text", Body: m.GetConversation()}
	case m.GetExtendedTextMessage() != nil:
		e := m.GetExtendedTextMessage()
		return Content{Kind: "text", Body: e.GetText(), QuotedID: quoted(e.GetContextInfo())}
	case m.GetImageMessage() != nil:
		x := m.GetImageMessage()
		return Content{Kind: "image", Body: x.GetCaption(), MediaMime: x.GetMimetype(), MediaSize: declaredSize(x.GetFileLength()), QuotedID: quoted(x.GetContextInfo()), Download: x}
	case m.GetVideoMessage() != nil:
		x := m.GetVideoMessage()
		return Content{Kind: "video", Body: x.GetCaption(), MediaMime: x.GetMimetype(), MediaSize: declaredSize(x.GetFileLength()), QuotedID: quoted(x.GetContextInfo()), Download: x}
	case m.GetPtvMessage() != nil:
		x := m.GetPtvMessage()
		return Content{Kind: "video", Body: x.GetCaption(), MediaMime: x.GetMimetype(), MediaSize: declaredSize(x.GetFileLength()), QuotedID: quoted(x.GetContextInfo()), Download: x}
	case m.GetAudioMessage() != nil:
		x := m.GetAudioMessage()
		k := "audio"
		if x.GetPTT() {
			k = "voice"
		}
		return Content{Kind: k, Body: fmt.Sprintf("%ds", x.GetSeconds()), MediaMime: x.GetMimetype(), MediaSize: declaredSize(x.GetFileLength()), QuotedID: quoted(x.GetContextInfo()), Download: x}
	case m.GetDocumentMessage() != nil:
		x := m.GetDocumentMessage()
		name := x.GetFileName()
		if name == "" {
			name = x.GetTitle()
		}
		return Content{Kind: "document", Body: x.GetCaption(), MediaMime: x.GetMimetype(), MediaName: name, MediaSize: declaredSize(x.GetFileLength()), QuotedID: quoted(x.GetContextInfo()), Download: x}
	case m.GetStickerMessage() != nil:
		x := m.GetStickerMessage()
		return Content{Kind: "sticker", MediaMime: x.GetMimetype(), MediaSize: declaredSize(x.GetFileLength()), QuotedID: quoted(x.GetContextInfo()), Download: x}
	case m.GetLocationMessage() != nil:
		x := m.GetLocationMessage()
		b := fmt.Sprintf("%.6f,%.6f", x.GetDegreesLatitude(), x.GetDegreesLongitude())
		if s := strings.TrimSpace(x.GetName() + " " + x.GetAddress()); s != "" {
			b += " " + s
		}
		return Content{Kind: "location", Body: b, QuotedID: quoted(x.GetContextInfo())}
	case m.GetLiveLocationMessage() != nil:
		x := m.GetLiveLocationMessage()
		return Content{Kind: "location", Body: fmt.Sprintf("live location %.6f,%.6f %s", x.GetDegreesLatitude(), x.GetDegreesLongitude(), x.GetCaption())}
	case m.GetContactMessage() != nil:
		x := m.GetContactMessage()
		return Content{Kind: "contact", Body: x.GetDisplayName() + "\n" + x.GetVcard()}
	case m.GetContactsArrayMessage() != nil:
		x := m.GetContactsArrayMessage()
		var names []string
		for _, c := range x.GetContacts() {
			names = append(names, c.GetDisplayName())
		}
		return Content{Kind: "contact", Body: strings.Join(names, ", ")}
	case m.GetPollCreationMessage() != nil || m.GetPollCreationMessageV2() != nil || m.GetPollCreationMessageV3() != nil:
		p := m.GetPollCreationMessage()
		if p == nil {
			p = m.GetPollCreationMessageV2()
		}
		if p == nil {
			p = m.GetPollCreationMessageV3()
		}
		var opts []string
		for _, o := range p.GetOptions() {
			opts = append(opts, o.GetOptionName())
		}
		return Content{Kind: "poll", Body: p.GetName() + " [" + strings.Join(opts, " | ") + "]"}
	case m.GetEventMessage() != nil:
		x := m.GetEventMessage()
		return Content{Kind: "other", Body: "event: " + x.GetName() + " " + x.GetDescription()}
	}
	return Content{Kind: "other"}
}

// Unwrap removes the wrappers the library strips from live messages, for raw
// messages read back from the archive.
func Unwrap(m *waE2E.Message) *waE2E.Message {
	for i := 0; i < 5 && m != nil; i++ {
		switch {
		case m.GetDeviceSentMessage().GetMessage() != nil:
			m = m.GetDeviceSentMessage().GetMessage()
		case m.GetEphemeralMessage().GetMessage() != nil:
			m = m.GetEphemeralMessage().GetMessage()
		case m.GetViewOnceMessage().GetMessage() != nil:
			m = m.GetViewOnceMessage().GetMessage()
		case m.GetViewOnceMessageV2().GetMessage() != nil:
			m = m.GetViewOnceMessageV2().GetMessage()
		case m.GetViewOnceMessageV2Extension().GetMessage() != nil:
			m = m.GetViewOnceMessageV2Extension().GetMessage()
		case m.GetDocumentWithCaptionMessage().GetMessage() != nil:
			m = m.GetDocumentWithCaptionMessage().GetMessage()
		default:
			return m
		}
	}
	return m
}
