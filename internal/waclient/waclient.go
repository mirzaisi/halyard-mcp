// Package waclient is the only door between our code and the WhatsApp
// client library.
//
// Client lists everything the daemon may ask of WhatsApp. It has no method
// that reacts, edits, revokes or shows presence. It sends a chat message and
// logs out only through SendApproved and LogoutApproved, which take a
// *approval.Approved that only internal/approval can make valid after
// verifying the person's signature over that exact action. It marks messages
// read only through MarkReadGranted, which takes a *approval.ReadGrant that
// only internal/approval makes: from a confirmed approved send, or while the
// signed "private reading off" setting is in force. The type-aware
// guard (internal/guard) fails the build if any package other than this one
// calls a whatsmeow client method, limits this package to an allowlist, and
// requires every send, upload or logout call to sit in a function that takes
// *approval.Approved.
package waclient

import (
	"context"
	"errors"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"halyard/internal/approval"
)

// DownloadableMessage is a message whose media can be downloaded.
type DownloadableMessage = whatsmeow.DownloadableMessage

// Client is the receive-only view of one WhatsApp linked device.
type Client interface {
	// Connect opens the connection (for an unpaired device, after QRChannel).
	Connect(ctx context.Context) error
	// Disconnect closes the socket. It never logs out.
	Disconnect()
	IsConnected() bool
	IsLoggedIn() bool
	// QRChannel must be called before Connect on an unpaired device.
	QRChannel(ctx context.Context) (<-chan QRItem, error)
	// SetEventHandler installs the single event handler. Returning false
	// tells the library not to acknowledge the message.
	SetEventHandler(h func(evt any) bool)
	// Download fetches and decrypts media. It never holds more than maxBytes
	// of the body in memory, whatever size the sender declared.
	Download(ctx context.Context, msg DownloadableMessage, maxBytes int64) ([]byte, error)
	DownloadHistorySync(ctx context.Context, n *waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error)
	ParseWebMessage(chat types.JID, wm *waWeb.WebMessageInfo) (*events.Message, error)
	// AckHistorySync tells the own phone a history chunk is stored.
	AckHistorySync(ctx context.Context, id types.MessageID) error
	// RequestHistoryReupload asks the own phone to upload a chunk again.
	RequestHistoryReupload(ctx context.Context, id types.MessageID, mediaKey []byte) error
	JoinedGroups(ctx context.Context) ([]Group, error)
	// GroupMembers asks WhatsApp for one group's current members (for tags
	// in a draft and the check at the press). It sends nothing to the group.
	GroupMembers(ctx context.Context, group types.JID) ([]Participant, error)
	Contacts(ctx context.Context) (map[types.JID]types.ContactInfo, error)
	PNForLID(ctx context.Context, lid types.JID) (types.JID, error)
	// OwnID returns the paired phone-number and LID JIDs (empty when not paired).
	OwnID() (pn, lid types.JID)
	// SendApproved sends the one message p allows. Errors that prove nothing
	// left wrap approval.ErrNotSent; any other error means "unknown".
	SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error)
	// ScheduleApproved hands the one message p allows to WhatsApp's own
	// scheduling (schedule.go); UnscheduleApproved takes it back and waits
	// for WhatsApp's answer. The errors follow approval.NativeSender.
	ScheduleApproved(ctx context.Context, p *approval.Approved) error
	UnscheduleApproved(ctx context.Context, p *approval.Approved) error
	// LogoutApproved unlinks this device; only with a disconnect approval.
	LogoutApproved(ctx context.Context, p *approval.Approved) error
	// MarkReadGranted sends the one read receipt g allows (never "played").
	// It sends nothing when the account's privacy setting cannot be read.
	// Errors that prove nothing left wrap approval.ErrMarkNotSent.
	MarkReadGranted(ctx context.Context, g *approval.ReadGrant) error
}

// QRItem is one pairing event.
type QRItem struct {
	Event   string // code, success, timeout, error, err-...
	Code    string
	Timeout time.Duration
	Err     error
}

// Group is a joined group and its subject.
type Group struct {
	JID  types.JID
	Name string
}

// Participant is one member of a group. JID is the address WhatsApp uses
// for the member in that group (the LID in groups that use LIDs, the phone
// number otherwise); PN and LID are each empty when not known.
type Participant struct {
	JID, PN, LID types.JID
}

// ErrTooLarge means a media body was bigger than the configured limit.
var ErrTooLarge = errors.New("media body larger than the configured limit")

// Errors the daemon treats as "offline or transient" (they never count as a
// failed attempt).
var (
	ErrNotConnected = whatsmeow.ErrNotConnected
	ErrNotLoggedIn  = whatsmeow.ErrNotLoggedIn
	ErrIQTimedOut   = whatsmeow.ErrIQTimedOut
)

// DefinitiveMediaError reports media errors that will not go away by retrying.
func DefinitiveMediaError(err error) bool {
	for _, e := range []error{whatsmeow.ErrInvalidMediaHMAC, whatsmeow.ErrInvalidMediaSHA256, whatsmeow.ErrInvalidMediaEncSHA256,
		whatsmeow.ErrMediaDownloadFailedWith403, whatsmeow.ErrMediaDownloadFailedWith404, whatsmeow.ErrMediaDownloadFailedWith410,
		whatsmeow.ErrNoURLPresent, whatsmeow.ErrUnknownMediaType, ErrTooLarge} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
