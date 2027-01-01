// Package wire connects the daemon's parts to the owner-only pipe: read calls
// go to the reader, drafts, approvals and the policy to the approval manager,
// pairing to the daemon. cmd/halyard-daemon, the window's bridge tests, the
// end-to-end test and the owner's trial (cmd/halyard-trial) all use this one
// wiring, so a test exercises what the real daemon runs.
package wire

import (
	"context"
	"encoding/json"
	"time"

	"go.mau.fi/whatsmeow/types"

	"halyard/internal/approval"
	"halyard/internal/config"
	"halyard/internal/daemon"
	"halyard/internal/draft"
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/policy"
	"halyard/internal/reader"
	"halyard/internal/tools"
)

// ErrPipeInUse: another program holds the pipe name.
var ErrPipeInUse = ipc.ErrInUse

// Options are the few things that differ between the real daemon and a test.
type Options struct {
	Version string
	// Extra answers methods before the normal routing (tests only: what the
	// fake client sent). Nil in the real daemon.
	Extra func(ctx context.Context, method string, params json.RawMessage) (ipc.Response, bool)
	// Now is the approval side's wall clock (tests only: the card's browser
	// test moves it past a draft's 24 hours). Nil in the real daemon. It can
	// only make a draft end sooner: the real clock keeps its own limit.
	Now func() time.Time
	// Updates answers the window's update.* methods and UpdateNote gives
	// wa_status a newer version (internal/update, halyard-daemon only).
	// Nil: no update side.
	Updates    func(ctx context.Context, method string, params json.RawMessage) (ipc.Response, bool)
	UpdateNote func() string
	// Front is the pipe the daemon opened before its store (Open). Nil:
	// Serve opens one itself (tests). Serve's stop closes it in both cases.
	Front *Front
}

// Parts are the wired parts, for callers that need them (tests).
type Parts struct {
	Reader    *reader.Reader
	Approvals *approval.Manager
	Marker    *daemon.Marker
}

// NewApprovals wires the approval manager into the daemon.
// now is the approval clock (nil: time.Now; tests only set it).
func NewApprovals(d *daemon.Daemon, r *reader.Reader, ps *approval.PolicyStore, mk *daemon.Marker, now func() time.Time) *approval.Manager {
	// Whether a chat is on the readable list, without the pause: a paused
	// reading does not stop a send, a chat taken off the list does.
	listed := &reader.Reader{DB: d.DB, Cfg: d.Cfg.Get, Rules: func(ctx context.Context) (*policy.Rules, error) {
		rl, err := ps.Rules(ctx)
		if err != nil {
			return nil, err
		}
		c := *rl
		c.Paused = false
		return &c, nil
	}}
	return approval.New(approval.Options{
		DB:          d.DB,
		Now:         now,
		Sender:      d.Sender,
		CaughtUp:    d.CaughtUp,
		Account:     d.Account,
		AccountRead: d.AccountRead,
		// new drafts are refused while logged out, locked, banned or not linked
		Link: func() string { st, _ := d.State(); return st },
		Resolve: func(ctx context.Context, to string) (approval.Recipient, error) {
			rc, err := r.ResolveRecipient(ctx, to)
			return approval.Recipient{JID: rc.JID, Name: rc.Name, NameSource: rc.NameSource, ChatType: rc.ChatType,
				WrittenBefore: rc.WrittenBefore, Number: rc.Number, Twin: rc.Twin}, err
		},
		Members: func(ctx context.Context, group string) ([]approval.Member, error) {
			return members(ctx, d, r, group)
		},
		Readable: r.Readable,
		OnList:   listed.Readable,
		// one chat under its phone number and its LIDs (the limit per chat)
		ChatJIDs: r.ChatJIDs,
		// Send later shows and reads times in the computer's zone, which the
		// daemon follows when it changes (internal/daemon/zone.go)
		Zone:       config.SystemZone,
		Client:     r.ClientOf,
		ClientInfo: r.ClientInfoOf,
		// read_these_whatsapp_chats: every chat, readable or not, strictly
		// (internal/reader/allow.go); a group's size from WhatsApp's list
		AllowLookup: func(ctx context.Context, entry string) (approval.AllowMatch, error) {
			am, err := r.AllowLookup(ctx, entry, func(ctx context.Context, jid string) int {
				ms, err := members(ctx, d, r, jid)
				if err != nil {
					return 0
				}
				return len(ms)
			})
			return approval.AllowMatch{State: am.State, JID: am.JID, Line: am.Line}, err
		},
		// the chooser card's chats: the window's own list (internal/reader/app.go)
		Chats: func(ctx context.Context) ([]approval.CardChat, error) {
			cs, err := r.AppChats(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]approval.CardChat, 0, len(cs))
			for _, c := range cs {
				cc := approval.CardChat{JID: c.JID, Kind: c.Kind, Name: c.Name, NameSource: c.NameSource, Number: c.Number,
					Readable: c.Readable, Window: c.Window, Twin: c.Twin}
				if c.Members != nil {
					cc.Members = *c.Members
				}
				if c.LastAt != nil {
					cc.LastAt = *c.LastAt
				}
				out = append(out, cc)
			}
			return out, nil
		},
		// the folders halyard-mcp takes files from (the same user's)
		Roots:  draft.DefaultRoots,
		Exec:   map[approval.Kind]func(context.Context, *approval.Approved) error{approval.KindDisconnect: d.Disconnect},
		Policy: ps,
		Legacy: approval.LegacyFromConfig(d.Cfg.Get),
		Marks:  mk.Sent,
		Logf:   d.Log.Warnf,
		Lang: func() string {
			if d.Cfg == nil {
				return "en"
			}
			if c, err := d.Cfg.Get(); err == nil && c != nil {
				return c.Language
			}
			return "en"
		},
	})
}

// members is a group's member list for tags: the ids from WhatsApp, the
// names and numbers from the archive.
func members(ctx context.Context, d *daemon.Daemon, r *reader.Reader, group string) ([]approval.Member, error) {
	ps, err := d.GroupMembers(ctx, group)
	if err != nil {
		return nil, err
	}
	str := func(j types.JID) string {
		if j.IsEmpty() {
			return ""
		}
		return j.String()
	}
	ids := make([][2]string, len(ps))
	for i, p := range ps {
		ids[i] = [2]string{str(p.PN), str(p.LID)}
		if ids[i] == [2]string{} { // only the address is known
			if p.JID.Server == types.HiddenUserServer {
				ids[i][1] = str(p.JID)
			} else {
				ids[i][0] = str(p.JID)
			}
		}
	}
	people, err := r.People(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]approval.Member, len(ps))
	for i, p := range ps {
		out[i] = approval.Member{JID: str(p.JID), PN: ids[i][0], LID: ids[i][1], Name: people[i].Name, Number: people[i].Number}
	}
	return out, nil
}

// Serve starts the owner-only pipe and the periodic tasks. stop ends them.
func Serve(ctx context.Context, d *daemon.Daemon, ps *approval.PolicyStore, p paths.Paths, o Options) (stop func(), parts Parts, err error) {
	front := o.Front
	if front == nil {
		if front, err = Open(p.Pipe, FrontOptions{Version: o.Version, Logf: d.Log.Warnf}); err != nil {
			return nil, Parts{}, err
		}
	}
	// read receipts: only through grants made by the approval manager, sent
	// calmly by the marker after the answer went out
	mk := daemon.NewMarker(d)
	r := &reader.Reader{DB: d.DB, Cfg: d.Cfg.Get, Rules: ps.Rules, Files: d.Files, OpenDir: p.Open, State: d.State, Version: o.Version,
		Shown: mk.Shown, Account: d.Account, Store: p.Store, Update: o.UpdateNote}
	m := NewApprovals(d, r, ps, mk, o.Now)
	mk.Grants, mk.Done = m.ReadingGrants, m.MarkDone
	r.Private = func(ctx context.Context) bool { return m.PrivacyGet(ctx).Private }
	// codes and card numbers are hidden from the assistant unless the person
	// switched hiding off with a press in the window (internal/approval/hiding.go)
	r.Hiding = func(ctx context.Context) bool { return m.HidingGet(ctx).Hidden }
	if err := m.Recover(ctx); err != nil {
		d.Log.Errorf("approval audit recovery: %v", err)
	}
	// a scheduled message whose send was under way when the daemon stopped
	// is closed as unknown, never sent again (internal/approval/schedule.go)
	if err := m.RecoverSchedules(ctx); err != nil {
		d.Log.Errorf("scheduled messages recovery: %v", err)
	}
	r.Sending = m.SendingText
	// wa_status names them only to a client that is offered them (the
	// calling connection's), never to Claude Desktop or an older Claude Code
	r.InChat = func(ctx context.Context) bool { return m.InChatGet(ctx).Offered }
	r.NoAsk = func(ctx context.Context) bool { return m.NoAskGet(ctx).Offered }
	// an unlink, a logout or a new link switches sending without asking off
	// at once, also when no window or Claude Code session asks meanwhile
	d.Unlinked = m.NoAskUnlinked
	// WhatsApp's own scheduling: its notice at the moment, and the sealed
	// copies the archive leaves out (internal/approval/native.go)
	d.ScheduledPost, d.NativeMessage = m.NativePosted, m.IsNativeMessage
	sctx, cancel := context.WithCancel(ctx)
	context.AfterFunc(sctx, front.Close) // the pipe ends with ctx, as before
	go mk.Run(sctx)
	go m.RunClock(sctx) // Send later: sends a scheduled message at its moment
	front.Ready(func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
		if o.Extra != nil {
			if resp, ok := o.Extra(ctx, method, params); ok {
				return resp
			}
		}
		if o.Updates != nil {
			if resp, ok := o.Updates(ctx, method, params); ok {
				return resp
			}
		}
		if approval.Handles(method) {
			return m.Call(ctx, method, params)
		}
		if method == tools.PairBegin || method == tools.PairStatus {
			return d.PairCall(ctx, method)
		}
		return r.Call(ctx, method, params)
	})
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		s := time.NewTicker(15 * time.Second)
		defer s.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-s.C:
				m.Sweep(sctx)
			case <-t.C:
				r.CleanOpen()
			}
		}
	}()
	return func() { cancel(); front.Close() }, Parts{Reader: r, Approvals: m, Marker: mk}, nil
}
