// Package fake is an in-memory waclient.Client for tests. It never touches
// the network. Tests feed events with Emit and inspect what the daemon asked
// for (acks, re-upload requests, downloads).
package fake

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"halyard/internal/approval"
	"halyard/internal/waclient"
)

// Client is a scriptable fake. Zero value: unpaired and offline.
type Client struct {
	mu      sync.Mutex
	handler func(any) bool

	Connected bool
	LoggedIn  bool
	PN, LID   types.JID

	ConnectErr error
	ConnectN   int
	// The context of the last Connect. Like whatsmeow, the fake keeps it for
	// the whole connection (the socket, the handlers and the reconnect after
	// pairing use it) and drops the connection when it ends.
	connCtx context.Context
	connGen int
	// CtxDrops counts connections dropped because their Connect context ended.
	CtxDrops int
	// RedialFailed is set when the reconnect after pairing (whatsmeow's
	// answer to stream error 515) failed because the Connect context had
	// ended: "Failed to reconnect after 515 code".
	RedialFailed bool
	// RedialDelay is how long after Connect the fake reports Connected after
	// a pairing (default 50 ms).
	RedialDelay time.Duration
	// QR is sent on the pairing channel; on "success" the fake becomes paired as PairAs.
	QR     []waclient.QRItem
	QRHold bool // keep the pairing channel open until its context ends
	// QRStep, when set, waits this long before each item after the first,
	// as a phone scanning the code after a while (the owner's trial).
	QRStep time.Duration
	PairAs types.JID

	// History chunks by direct path. HistoryErrs are returned (in order)
	// before the chunk is served.
	History     map[string]*waHistorySync.HistorySync
	HistoryErrs map[string][]error
	Downloads   []string // direct paths asked for, history and media

	// Media bodies by direct path; MediaErr is returned for every media call.
	Media    map[string][]byte
	MediaErr error

	AckErr    error
	Acks      []types.MessageID
	Reuploads []types.MessageID

	// Sending: what SendApproved was given, and how to answer.
	Sent      []approval.SendPayload
	SendErr   error
	SendCalls int
	// WhatsApp's own scheduling: the hand-overs and takings back the fake
	// took, and how to answer them.
	Scheduled       []FakeScheduled
	ScheduleErr     error
	ScheduleCalls   int
	Unscheduled     []approval.NativeUnschedule
	UnscheduleErr   error
	UnscheduleCalls int
	ScheduleHook    func(op string)

	LoggedOut bool

	// Read receipts: what MarkReadGranted sent, as the library would put it
	// on the wire ("read", or "read-self" when ReadReceipts is "none").
	// ReadReceipts is the account's privacy setting; "" or PrivacyErr means
	// it cannot be read. MarkErr is returned after the checks.
	Receipts     []Receipt
	ReadReceipts types.PrivacySetting
	PrivacyErr   error
	MarkErr      error
	MarkCalls    int

	Groups      []waclient.Group
	ContactList map[types.JID]types.ContactInfo
	LIDs        map[types.JID]types.JID // lid -> pn

	// Members are the participants per group JID (GroupMembers); MembersErr
	// fails every lookup.
	Members    map[string][]waclient.Participant
	MembersErr error
}

var _ waclient.Client = (*Client)(nil)

// New returns a paired, connected fake.
func New(pn, lid types.JID) *Client {
	return &Client{Connected: true, LoggedIn: true, PN: pn, LID: lid,
		History: map[string]*waHistorySync.HistorySync{}, HistoryErrs: map[string][]error{},
		Media: map[string][]byte{}, LIDs: map[types.JID]types.JID{}, ReadReceipts: types.PrivacySettingAll}
}

// Receipt is one read receipt the fake sent.
type Receipt struct {
	Type   string // read or read-self
	Chat   string
	Sender string // groups only
	IDs    []string
}

// Emit delivers an event to the daemon's handler and returns whether the
// daemon allowed the acknowledgement.
func (c *Client) Emit(evt any) bool {
	c.mu.Lock()
	h := c.handler
	c.mu.Unlock()
	if h == nil {
		return false
	}
	return h(evt)
}

func (c *Client) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ConnectN++
	if c.ConnectErr != nil {
		return c.ConnectErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.Connected = true
	if !c.PN.IsEmpty() {
		c.LoggedIn = true
	}
	c.connGen++
	gen := c.connGen
	c.connCtx = ctx
	go func() {
		<-ctx.Done()
		c.mu.Lock()
		if c.connGen == gen && c.Connected {
			c.Connected, c.LoggedIn = false, false
			c.CtxDrops++
		}
		c.mu.Unlock()
	}()
	return nil
}

// ConnectCtxDone reports whether the context given to the last Connect has
// ended (false when Connect was never called).
func (c *Client) ConnectCtxDone() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connCtx != nil && c.connCtx.Err() != nil
}

func (c *Client) Disconnect() {
	c.mu.Lock()
	c.Connected = false
	c.connGen++ // the watcher of the old connection does nothing
	c.mu.Unlock()
}

// paired is called when the fake hands out "success". Like whatsmeow after
// a QR scan, the server then ends the stream (515) and the client dials
// again with the context it was connected with; only that new login emits
// events.Connected.
func (c *Client) paired() {
	c.mu.Lock()
	c.PN = c.PairAs
	c.LoggedIn = true
	c.mu.Unlock()
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for {
			c.mu.Lock()
			ctx := c.connCtx
			c.mu.Unlock()
			if ctx != nil || time.Now().After(deadline) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		c.mu.Lock()
		delay := c.RedialDelay
		c.mu.Unlock()
		if delay <= 0 {
			delay = 50 * time.Millisecond // the server's 515 comes a moment later
		}
		time.Sleep(delay)
		c.mu.Lock()
		if c.connCtx == nil || c.connCtx.Err() != nil {
			c.Connected, c.LoggedIn, c.RedialFailed = false, false, true
			c.mu.Unlock()
			return
		}
		c.Connected, c.LoggedIn = true, true
		c.mu.Unlock()
		c.Emit(&events.Connected{})
	}()
}

// RedialFailedNow reads RedialFailed under the lock.
func (c *Client) RedialFailedNow() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.RedialFailed }

// ConnectCount reads ConnectN under the lock.
func (c *Client) ConnectCount() int { c.mu.Lock(); defer c.mu.Unlock(); return c.ConnectN }

func (c *Client) IsConnected() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.Connected }
func (c *Client) IsLoggedIn() bool  { c.mu.Lock(); defer c.mu.Unlock(); return c.LoggedIn }

func (c *Client) SetOnline(on bool) {
	c.mu.Lock()
	c.Connected, c.LoggedIn = on, on
	c.mu.Unlock()
}

func (c *Client) QRChannel(ctx context.Context) (<-chan waclient.QRItem, error) {
	ch := make(chan waclient.QRItem, len(c.QR))
	if c.QRStep > 0 {
		go func() {
			defer close(ch)
			for i, it := range c.QR {
				if i > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(c.QRStep):
					}
				}
				if it.Event == "success" {
					c.paired()
				}
				ch <- it
			}
			if c.QRHold {
				<-ctx.Done()
			}
		}()
		return ch, nil
	}
	for _, it := range c.QR {
		if it.Event == "success" {
			c.paired()
		}
		ch <- it
	}
	if c.QRHold {
		go func() { <-ctx.Done(); close(ch) }()
	} else {
		close(ch)
	}
	return ch, nil
}

func (c *Client) SetEventHandler(h func(any) bool) {
	c.mu.Lock()
	c.handler = h
	c.mu.Unlock()
}

func (c *Client) Download(ctx context.Context, msg waclient.DownloadableMessage, maxBytes int64) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Downloads = append(c.Downloads, msg.GetDirectPath())
	if c.MediaErr != nil {
		return nil, c.MediaErr
	}
	b, ok := c.Media[msg.GetDirectPath()]
	if !ok {
		return nil, errors.New("fake: no media for " + msg.GetDirectPath())
	}
	if int64(len(b)) > maxBytes { // the real transport stops reading here
		return nil, waclient.ErrTooLarge
	}
	return b, nil
}

func (c *Client) DownloadHistorySync(ctx context.Context, n *waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := n.GetDirectPath()
	c.Downloads = append(c.Downloads, p)
	if errs := c.HistoryErrs[p]; len(errs) > 0 {
		c.HistoryErrs[p] = errs[1:]
		return nil, errs[0]
	}
	hs, ok := c.History[p]
	if !ok {
		return nil, errors.New("fake: no history chunk " + p)
	}
	return hs, nil
}

// ParseWebMessage is whatsmeow's own parser (waclient.ParseWebMessageAs).
func (c *Client) ParseWebMessage(chat types.JID, wm *waWeb.WebMessageInfo) (*events.Message, error) {
	c.mu.Lock()
	pn, lid := c.PN, c.LID
	c.mu.Unlock()
	return waclient.ParseWebMessageAs(pn, lid, chat, wm)
}

func (c *Client) AckHistorySync(ctx context.Context, id types.MessageID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.AckErr != nil {
		return c.AckErr
	}
	c.Acks = append(c.Acks, id)
	return nil
}

func (c *Client) RequestHistoryReupload(ctx context.Context, id types.MessageID, mediaKey []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Reuploads = append(c.Reuploads, id)
	return nil
}

func (c *Client) JoinedGroups(ctx context.Context) ([]waclient.Group, error) {
	return c.Groups, nil
}

// GroupMembers returns Members[group], or MembersErr.
func (c *Client) GroupMembers(ctx context.Context, group types.JID) ([]waclient.Participant, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.MembersErr != nil {
		return nil, c.MembersErr
	}
	ps, ok := c.Members[group.String()]
	if !ok {
		return nil, errors.New("fake: not in this group")
	}
	return append([]waclient.Participant(nil), ps...), nil
}

func (c *Client) Contacts(ctx context.Context) (map[types.JID]types.ContactInfo, error) {
	return c.ContactList, nil
}

func (c *Client) PNForLID(ctx context.Context, lid types.JID) (types.JID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.LIDs[lid], nil
}

func (c *Client) OwnID() (types.JID, types.JID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.PN, c.LID
}

// AckCount returns how many history acks were sent.
func (c *Client) AckCount() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.Acks) }

// SentCount is how many messages were sent (under the lock).
func (c *Client) SentCount() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.Sent) }

// SendApproved records the payload of a valid approval, like the real
// client: an invalid or used approval sends nothing.
func (c *Client) SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.SendCalls++
	pl, err := p.TakeSend()
	if err != nil {
		return approval.Receipt{}, fmt.Errorf("%w: %v", approval.ErrNotSent, err)
	}
	if !c.Connected {
		return approval.Receipt{}, fmt.Errorf("%w: not connected", approval.ErrNotSent)
	}
	if pl.Sender != c.PN.ToNonAD().String() {
		return approval.Receipt{}, fmt.Errorf("%w: signed for another account", approval.ErrNotSent)
	}
	if c.SendErr != nil {
		return approval.Receipt{}, c.SendErr
	}
	c.Sent = append(c.Sent, pl)
	return approval.Receipt{MsgID: fmt.Sprintf("3EB0FAKE%04d", len(c.Sent)), TS: time.Now()}, nil
}

// ScheduleApproved records a hand-over to WhatsApp's own scheduling for a
// valid approval, with the checks of the real client; ScheduleErr answers
// instead (a *approval.WARefused, an error wrapping approval.ErrNotSent, or
// any other error for "not known"). ScheduleHook, when set, runs first
// without the lock (a test can stop the daemon there).
func (c *Client) ScheduleApproved(ctx context.Context, p *approval.Approved) error {
	if h := c.hook(); h != nil {
		h("schedule")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ScheduleCalls++
	pl, ns, err := p.TakeSchedule()
	if err != nil {
		return fmt.Errorf("%w: %v", approval.ErrNotSent, err)
	}
	if !c.Connected {
		return fmt.Errorf("%w (not connected)", approval.ErrOffline)
	}
	if pl.Sender != c.PN.ToNonAD().String() {
		return fmt.Errorf("%w: signed for another account", approval.ErrNotSent)
	}
	if c.ScheduleErr != nil {
		return c.ScheduleErr
	}
	c.Scheduled = append(c.Scheduled, FakeScheduled{Payload: pl, Native: ns})
	return nil
}

// UnscheduleApproved records a taking back for a valid approval;
// UnscheduleErr answers instead.
func (c *Client) UnscheduleApproved(ctx context.Context, p *approval.Approved) error {
	if h := c.hook(); h != nil {
		h("unschedule")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.UnscheduleCalls++
	u, err := p.TakeUnschedule()
	if err != nil {
		return fmt.Errorf("%w: %v", approval.ErrNotSent, err)
	}
	if !c.Connected {
		return fmt.Errorf("%w (not connected)", approval.ErrOffline)
	}
	if u.Sender != c.PN.ToNonAD().String() {
		return fmt.Errorf("%w: another account", approval.ErrNotSent)
	}
	if c.UnscheduleErr != nil {
		return c.UnscheduleErr
	}
	c.Unscheduled = append(c.Unscheduled, u)
	return nil
}

func (c *Client) hook() func(string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ScheduleHook
}

// FakeScheduled is one hand-over the fake took.
type FakeScheduled struct {
	Payload approval.SendPayload
	Native  approval.NativeSchedule
}

// LogoutApproved marks the fake logged out for a valid disconnect approval.
func (c *Client) LogoutApproved(ctx context.Context, p *approval.Approved) error {
	if _, err := p.TakeDisconnect(); err != nil {
		return err
	}
	c.mu.Lock()
	c.LoggedOut, c.LoggedIn, c.Connected = true, false, false
	c.PN, c.LID = types.EmptyJID, types.EmptyJID // the library drops the session
	c.mu.Unlock()
	return nil
}

// MarkReadGranted records the receipt a valid grant allows, with the same
// checks as the real client: nothing without a valid grant, a connection,
// the right account, a markable chat and a readable privacy setting.
func (c *Client) MarkReadGranted(ctx context.Context, g *approval.ReadGrant) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.MarkCalls++
	p, err := g.Take()
	if err != nil {
		return fmt.Errorf("%w: %v", approval.ErrMarkNotSent, err)
	}
	if !c.Connected || !c.LoggedIn {
		return fmt.Errorf("%w: not connected", approval.ErrMarkNotSent)
	}
	if p.Account != c.PN.ToNonAD().String() {
		return fmt.Errorf("%w: another account", approval.ErrMarkNotSent)
	}
	chat, err := types.ParseJID(p.Chat)
	if err != nil {
		return fmt.Errorf("%w: invalid chat", approval.ErrMarkNotSent)
	}
	switch chat.Server {
	case types.DefaultUserServer, types.HiddenUserServer:
		p.Sender = ""
	case types.GroupServer:
		if p.Sender == "" {
			return fmt.Errorf("%w: no sender", approval.ErrMarkNotSent)
		}
	default:
		return fmt.Errorf("%w: not markable", approval.ErrMarkNotSent)
	}
	if c.PrivacyErr != nil || (c.ReadReceipts != types.PrivacySettingAll && c.ReadReceipts != types.PrivacySettingNone) {
		return fmt.Errorf("%w: privacy setting unknown", approval.ErrMarkNotSent)
	}
	if c.MarkErr != nil {
		return c.MarkErr
	}
	typ := string(types.ReceiptTypeRead)
	if c.ReadReceipts == types.PrivacySettingNone {
		typ = string(types.ReceiptTypeReadSelf)
	}
	c.Receipts = append(c.Receipts, Receipt{Type: typ, Chat: p.Chat, Sender: p.Sender, IDs: p.IDs})
	return nil
}

// SentReceipts returns a copy of the receipts sent so far.
func (c *Client) SentReceipts() []Receipt {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Receipt(nil), c.Receipts...)
}
