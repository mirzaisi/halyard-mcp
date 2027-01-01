package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/waclient"
)

func (d *Daemon) runOnce(ctx context.Context) error {
	cfg, cfgErr := d.Cfg.Get()
	cfgNote := ""
	if cfg == nil {
		// A broken config.json must never stop archiving: fall back to defaults
		// (store everything). Reading stays blocked until it is fixed.
		d.Log.Errorf("config: %v; using defaults", cfgErr)
		cfg = config.Default()
		cfgNote = "config.json has errors; archiving with defaults, reading blocked"
	}
	cli, err := d.NewClient(ctx, cfg)
	if err != nil {
		return err
	}
	r := &runner{d: d, cli: cli, fatal: make(chan error, 4), historyKick: make(chan struct{}, 1), syncNames: make(chan struct{}, 1)}
	cli.SetEventHandler(r.handle)
	d.mu.Lock()
	d.run = r
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.run = nil
		d.mu.Unlock()
	}()

	if pn, _ := cli.OwnID(); pn.IsEmpty() {
		if err := r.pair(ctx); err != nil {
			return err
		}
	} else {
		d.SetState("connecting", cfgNote)
		if err := cli.Connect(ctx); err != nil {
			return fmt.Errorf("connect: %w", err)
		}
	}
	pn, lid := cli.OwnID()
	_ = archive.SetMeta(ctx, d.DB, "paired_as", pn.String())
	_ = archive.SetMeta(ctx, d.DB, "ever_paired", "yes")
	if !lid.IsEmpty() {
		_ = archive.SetMeta(ctx, d.DB, "paired_lid", lid.String())
	}

	rctx, rcancel := context.WithCancel(ctx)
	defer rcancel()
	go r.historyWorker(rctx)
	go r.mediaWorker(rctx)
	go r.namesWorker(rctx)
	go r.transcribeWorker(rctx)

	defer cli.Disconnect() // closes the socket only; never logs out
	// Safety net: if the connection stays down for long and the library has
	// stopped retrying, rebuild the client.
	watch := time.NewTicker(time.Minute)
	defer watch.Stop()
	var downSince time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-r.fatal:
			return err
		case <-watch.C:
			if cli.IsConnected() && cli.IsLoggedIn() {
				downSince = time.Time{}
			} else if downSince.IsZero() {
				downSince = time.Now()
			} else if time.Since(downSince) > 15*time.Minute {
				return fmt.Errorf("disconnected for 15 minutes; rebuilding client")
			}
		}
	}
}

type runner struct {
	d           *Daemon
	cli         waclient.Client
	fatal       chan error
	historyKick chan struct{}
	syncNames   chan struct{}
}

func (r *runner) fail(err error) {
	select {
	case r.fatal <- err:
	default:
	}
}

// handle is the single event handler. Returning false tells the library NOT
// to acknowledge the message, so the server delivers it again later.
func (r *runner) handle(evt any) (ok bool) {
	defer func() {
		if p := recover(); p != nil {
			r.d.Log.Errorf("handler panic on %T: %v", evt, p)
			ok = false
		}
	}()
	ctx := context.Background()
	switch v := evt.(type) {
	case *events.Message:
		return r.onMessage(ctx, v, "live")
	case *events.UndecryptableMessage:
		ph := r.placeholder(ctx, v)
		err := r.d.withTx(ctx, func(tx *sql.Tx) error {
			if err := archive.InsertEvent(ctx, tx, &archive.Event{
				ChatJID: v.Info.Chat.String(), EventMsgID: v.Info.ID, Kind: "undecryptable",
				ActorJID: v.Info.Sender.String(), TS: v.Info.Timestamp, Source: "live",
				Body: fmt.Sprintf("unavailable=%v type=%s", v.IsUnavailable, v.UnavailableType),
			}); err != nil || ph == nil {
				return err
			}
			if err := archive.UpsertChat(ctx, tx, ph.ChatJID, "", strings.HasSuffix(ph.ChatJID, "@g.us"), ""); err != nil {
				return err
			}
			_, _, err := archive.InsertMessage(ctx, tx, ph)
			return err
		})
		return r.storeResult(err, "undecryptable")
	case *events.Connected:
		// the backlog of the time offline follows the connection
		r.d.setCaught(false)
		r.d.connectedOK(ctx)
		r.d.SetState("connected", "")
		r.kickNames()
		select {
		case r.historyKick <- struct{}{}:
		default:
		}
	case *events.Disconnected:
		r.d.setCaught(false)
		r.d.SetState("reconnecting", "connection lost, reconnecting automatically")
	case *events.KeepAliveTimeout:
		r.d.SetState("reconnecting", fmt.Sprintf("keepalive timeout (%d)", v.ErrorCount))
	case *events.KeepAliveRestored:
		r.d.SetState("connected", "")
	case *events.AppStateSyncComplete:
		// The first full app-state sync writes the contacts into the
		// library's store without any events.Contact: copy the
		// names now instead of up to 6 hours later.
		r.kickNames()
	case *events.ScheduledMessagePost:
		// WhatsApp's own scheduling: one of Halyard's went out at its moment,
		// or not (a notice for one scheduled on the phone is ignored there)
		if r.d.ScheduledPost != nil {
			r.d.ScheduledPost(ctx, v.RevealKeyID, v.Status == "SUCCESS")
		}
	case *events.OfflineSyncCompleted:
		r.d.Log.Infof("offline backlog done: %d", v.Count)
		// WhatsApp's notices of scheduled messages from that time are in
		r.d.setCaught(true)
	case *events.LoggedOut:
		// The library has already removed the session keys (not the archive).
		// The reason decides what the person is told: only a
		// device removed on the phone (401) may simply be linked again. A
		// locked (403) or banned (406) account must not be told to scan
		// again: another login attempt can only make it worse.
		r.loggedOut(ctx, v.Reason)
	case *events.StreamReplaced:
		r.d.SetState("stream_replaced", "Another program connected with the same session. If it is not yours, check Linked devices on the phone.")
		r.fail(&fatalWait{reason: "stream replaced", wait: 30 * time.Minute})
	case *events.TemporaryBan:
		wait := v.Expire
		if wait < time.Hour {
			wait = time.Hour
		}
		r.d.SetState("temp_banned", fmt.Sprintf("WhatsApp temporary restriction: %s, for %s", v.Code, v.Expire))
		r.fail(&fatalWait{reason: "temporary ban", wait: wait})
	case *events.ClientOutdated:
		r.d.SetState("outdated", "WhatsApp version is outdated; retrying with the current version in 15 minutes")
		r.fail(&fatalWait{reason: "client outdated", wait: 15 * time.Minute})
	case *events.ConnectFailure:
		// The library stops auto-reconnecting after unknown failures: let the
		// supervisor rebuild the client with its normal back-off, but only a
		// few times for the same refusal (no endless retries).
		r.fail(r.d.connectFailure(int(v.Reason), v.Message))
	case *events.PushName:
		_ = archive.UpsertName(ctx, r.d.DB, bareJID(v.JID).String(), "", "", v.NewPushName, "")
	case *events.GroupInfo:
		if v.Name != nil {
			_ = archive.UpsertChat(ctx, r.d.DB, v.JID.String(), v.Name.Name, true, "group_info")
		}
	case *events.JoinedGroup:
		_ = archive.UpsertChat(ctx, r.d.DB, v.JID.String(), v.GroupInfo.GroupName.Name, true, "joined")
	case *events.Contact:
		if a := v.Action; a != nil {
			_ = archive.UpsertName(ctx, r.d.DB, bareJID(v.JID).String(), a.GetFullName(), a.GetFirstName(), "", "")
		}
		r.phoneActive(v.Timestamp)
	// Phone-side destructive actions: RECORD ONLY, never apply.
	case *events.DeleteForMe:
		return r.recordAppState(ctx, v.ChatJID.String(), v.MessageID, "delete_for_me", v.Timestamp)
	case *events.ClearChat:
		return r.recordAppState(ctx, v.JID.String(), "", "clear_chat", v.Timestamp)
	case *events.DeleteChat:
		return r.recordAppState(ctx, v.JID.String(), "", "delete_chat", v.Timestamp)
	case *events.Receipt:
		r.onReceipt(ctx, v)
	case *events.MarkChatAsRead:
		r.onMarkChatRead(ctx, v)
		r.phoneActive(v.Timestamp)
	case *events.Archive:
		r.phoneActive(v.Timestamp)
	case *events.Star:
		r.phoneActive(v.Timestamp)
	}
	return true
}

func (r *runner) recordAppState(ctx context.Context, chat, target, kind string, ts time.Time) bool {
	r.phoneActive(ts)
	err := r.d.withTx(ctx, func(tx *sql.Tx) error {
		return archive.InsertEvent(ctx, tx, &archive.Event{
			ChatJID: chat, TargetID: target, Kind: kind, TS: ts, Source: "app_state",
		})
	})
	return r.storeResult(err, kind)
}

// phoneActive notes when we last saw the primary phone do something. WhatsApp
// logs linked devices out if the phone is not opened for 14 days.
func (r *runner) phoneActive(ts time.Time) {
	if ts.IsZero() || ts.After(time.Now().Add(time.Hour)) {
		return
	}
	ctx := context.Background()
	prev := archive.GetMeta(ctx, r.d.DB, "last_phone_activity")
	if pt, err := time.Parse(time.RFC3339, prev); err == nil && !ts.After(pt) {
		return
	}
	_ = archive.SetMeta(ctx, r.d.DB, "last_phone_activity", ts.UTC().Format(time.RFC3339))
}

func (r *runner) kickNames() {
	select {
	case r.syncNames <- struct{}{}:
	default:
	}
}

// linkLID records the phone-number form of a LID JID so rules can be written
// with phone numbers.
func (r *runner) linkLID(ctx context.Context, j types.JID) {
	j = bareJID(j)
	if j.Server != types.HiddenUserServer {
		return
	}
	pn, err := r.cli.PNForLID(ctx, j.ToNonAD())
	if err == nil && !pn.IsEmpty() {
		_ = archive.LinkJIDs(ctx, r.d.DB, bareJID(j).String(), bareJID(pn).String())
	}
}

func (r *runner) online() bool { return r.cli.IsConnected() && r.cli.IsLoggedIn() }
