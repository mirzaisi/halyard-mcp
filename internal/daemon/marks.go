package daemon

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"halyard/internal/approval"
	"halyard/internal/archive"
)

// MarkGap is the pause before each read receipt, so marks go out calmly
// and never as a burst.
const MarkGap = 3 * time.Second

// markQueueLen caps waiting batches; when full, new marks are dropped and
// the messages simply stay unread.
const markQueueLen = 64

// Marker sends read receipts one at a time, grouped per chat and sender by
// internal/approval, with MarkGap before each. It never decides by itself
// whether a message may be marked: every receipt needs a *approval.ReadGrant.
type Marker struct {
	d *Daemon
	// Grants turns messages shown to the assistant into grants; it returns
	// none while private reading is on (approval.Manager.ReadingGrants).
	Grants func(ctx context.Context, refs []archive.ReadRef) []*approval.ReadGrant
	// Done records each outcome (approval.Manager.MarkDone).
	Done func(ctx context.Context, g *approval.ReadGrant, err error)
	Gap  time.Duration

	q    chan markItem
	once sync.Once
	idle sync.WaitGroup // pending items, for tests
}

type markItem struct {
	shown []archive.ReadRef     // shown to the assistant: grants are made when sent
	sent  []*approval.ReadGrant // from a confirmed send
}

// NewMarker makes the queue of d. Run must be started.
func NewMarker(d *Daemon) *Marker {
	return &Marker{d: d, Gap: MarkGap, q: make(chan markItem, markQueueLen)}
}

func (m *Marker) push(it markItem) {
	m.idle.Add(1)
	select {
	case m.q <- it:
	default:
		m.idle.Done()
		m.d.Log.Warnf("read receipts: queue full, %d messages stay unread", len(it.shown)+len(it.sent))
	}
}

// Shown queues messages the assistant was shown in full. It is called only
// after the answer was written to the pipe.
func (m *Marker) Shown(refs []archive.ReadRef) {
	if len(refs) > 0 {
		m.push(markItem{shown: refs})
	}
}

// Sent queues the receipts a confirmed send allows.
func (m *Marker) Sent(gs []*approval.ReadGrant) {
	if len(gs) > 0 {
		m.push(markItem{sent: gs})
	}
}

// Wait blocks until every queued item was handled (tests).
func (m *Marker) Wait() { m.idle.Wait() }

// client returns the connected client, or nil.
func (m *Marker) client() interface {
	MarkReadGranted(ctx context.Context, g *approval.ReadGrant) error
} {
	m.d.mu.Lock()
	r := m.d.run
	m.d.mu.Unlock()
	if r == nil || !r.cli.IsConnected() || !r.cli.IsLoggedIn() {
		return nil
	}
	return r.cli
}

func (m *Marker) wait(ctx context.Context) bool {
	if m.Gap <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(m.Gap)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Run sends queued receipts until ctx ends.
func (m *Marker) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case it := <-m.q:
			m.handle(ctx, it)
			m.idle.Done()
		}
	}
}

func (m *Marker) handle(ctx context.Context, it markItem) {
	grants := it.sent
	if len(it.shown) > 0 && m.Grants != nil {
		grants = m.Grants(ctx, it.shown)
	}
	for _, g := range grants {
		if !m.wait(ctx) {
			return
		}
		if g.Why() == archive.MarkShown {
			// ask again right before sending: private reading may have been
			// switched on, or the owner read them on the phone, meanwhile
			again := m.Grants(ctx, g.Refs())
			if len(again) == 0 {
				continue
			}
			g = again[0]
		}
		var err error
		if c := m.client(); c == nil {
			err = fmt.Errorf("%w: not connected", approval.ErrMarkNotSent)
		} else {
			err = c.MarkReadGranted(ctx, g)
		}
		if m.Done != nil {
			m.Done(ctx, g, err)
		}
	}
}

// onReceipt records that the owner read messages on another device, so they
// no longer count as unread here. The library reports these as receipts from
// the own account (types/events/events.go:465, message.go:127-140).
func (r *runner) onReceipt(ctx context.Context, v *events.Receipt) {
	if !v.IsFromMe || (v.Type != types.ReceiptTypeRead && v.Type != types.ReceiptTypeReadSelf) || len(v.MessageIDs) == 0 {
		return
	}
	ids := make([]string, 0, len(v.MessageIDs))
	for _, id := range v.MessageIDs {
		ids = append(ids, string(id))
	}
	if err := archive.RecordReadByID(ctx, r.d.DB, r.d.DB, bareJID(v.Chat).String(), ids, r.d.Now().Unix()); err != nil {
		r.d.Log.Warnf("record own read receipt: %v", err)
	}
}

// onMarkChatRead records a whole chat marked read on another device, as a
// watermark: messages up to that time count as read also when they are
// archived only later. The library emits it from app-state patches
// (whatsmeow appstate.go:370, types/events/appstate.go:94).
func (r *runner) onMarkChatRead(ctx context.Context, v *events.MarkChatAsRead) {
	a := v.Action
	if a == nil || !a.GetRead() {
		return
	}
	ts := a.GetMessageRange().GetLastMessageTimestamp()
	if ts <= 0 {
		ts = v.Timestamp.Unix()
	}
	if err := archive.RecordReadUpTo(ctx, r.d.DB, r.d.DB, bareJID(v.JID).String(), ts, archive.MarkPhone, r.d.Now().Unix()); err != nil {
		r.d.Log.Warnf("record chat read on another device: %v", err)
	}
}
