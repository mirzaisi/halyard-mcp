package daemon

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/waclient"
)

// queueHistory stores the history-sync notification before anything else, so
// a crash cannot lose it. The phone is acknowledged only after processing.
func (r *runner) queueHistory(ctx context.Context, notifMsgID types.MessageID, n *waE2E.HistorySyncNotification) bool {
	b, err := proto.Marshal(n)
	if err != nil {
		r.d.Log.Errorf("marshal history notification: %v", err)
		return false
	}
	_, err = r.d.DB.ExecContext(ctx, `INSERT INTO history_queue (notif_msg_id, notification, received_at) VALUES (?,?,?)`,
		string(notifMsgID), b, time.Now().Unix())
	if err != nil {
		r.d.Log.Errorf("queue history notification: %v", err)
		return false
	}
	select {
	case r.historyKick <- struct{}{}:
	default:
	}
	return true
}

type queued struct {
	qid      int64
	msgID    string
	notif    *waE2E.HistorySyncNotification
	attempts int
}

// historySettle is how long no chunk came before the store is tidied after a
// history load.
const historySettle = 30 * time.Second

func (r *runner) historyWorker(ctx context.Context) {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	// once a load has been quiet for historySettle, the WAL goes back into the
	// store file (archive.DB.Checkpoint)
	var settled <-chan time.Time
	for {
		if r.processHistoryQueue(ctx) > 0 {
			settled = time.After(historySettle)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.historyKick:
		case <-t.C:
		case <-settled:
			settled = nil
			if err := r.d.DB.Checkpoint(ctx); err != nil && ctx.Err() == nil {
				r.d.Log.Errorf("checkpoint after history: %v", err)
			}
		}
	}
}

// transient reports errors that say nothing about the chunk itself (we were
// offline, shutting down, or timed out). They never count as an attempt.
func transient(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, waclient.ErrNotConnected) || errors.Is(err, waclient.ErrNotLoggedIn) || errors.Is(err, waclient.ErrIQTimedOut) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne)
}

// processHistoryQueue stores the waiting chunks and says how many it took up.
func (r *runner) processHistoryQueue(ctx context.Context) (n int) {
	if !r.online() {
		return 0
	}
	bg := context.WithoutCancel(ctx)
	// Chunks stored earlier whose acknowledgement to the phone failed.
	if rows, err := r.d.DB.QueryContext(ctx, `SELECT qid, notif_msg_id FROM history_queue WHERE status = 'stored'`); err == nil {
		type st struct {
			qid int64
			id  string
		}
		var list []st
		for rows.Next() {
			var x st
			if rows.Scan(&x.qid, &x.id) == nil {
				list = append(list, x)
			}
		}
		rows.Close()
		for _, x := range list {
			if err := r.cli.AckHistorySync(ctx, types.MessageID(x.id)); err == nil {
				_, _ = r.d.DB.ExecContext(bg, `UPDATE history_queue SET status = 'done', last_error = NULL WHERE qid = ?`, x.qid)
			}
		}
	}
	rows, err := r.d.DB.QueryContext(ctx, `SELECT qid, notif_msg_id, notification, attempts FROM history_queue
		WHERE status IN ('pending','retry') AND COALESCE(next_try_at, 0) <= ? ORDER BY qid`, time.Now().Unix())
	if err != nil {
		r.d.Log.Errorf("read history queue: %v", err)
		return
	}
	var items []queued
	for rows.Next() {
		var q queued
		var blob []byte
		if rows.Scan(&q.qid, &q.msgID, &blob, &q.attempts) == nil {
			q.notif = &waE2E.HistorySyncNotification{}
			if proto.Unmarshal(blob, q.notif) == nil {
				items = append(items, q)
			}
		}
	}
	rows.Close()
	for _, q := range items {
		if ctx.Err() != nil || !r.online() {
			return
		}
		r.processOne(ctx, q)
		n++
	}
	return n
}

// failed records a real failure with exponential back-off. A chunk is never
// given up; after many failures it is reported as stuck.
func (r *runner) failed(q queued, stage string, err error) {
	bg := context.Background()
	n := q.attempts + 1
	delay := time.Duration(1<<uint(min(n, 9))) * time.Minute // 2m .. ~8.5h
	if delay > 6*time.Hour {
		delay = 6 * time.Hour
	}
	_, _ = r.d.DB.ExecContext(bg, `UPDATE history_queue SET status = 'retry', attempts = ?, last_error = ?, next_try_at = ? WHERE qid = ?`,
		n, stage+": "+err.Error(), time.Now().Add(delay).Unix(), q.qid)
	if n >= 6 {
		r.d.Log.Errorf("history #%d still failing after %d attempts (%s): %v", q.qid, n, stage, err)
		_ = archive.SetMeta(bg, r.d.DB, "history_stuck", fmt.Sprintf("#%d: %s", q.qid, err))
	}
}

func (r *runner) processOne(ctx context.Context, q queued) {
	bg := context.WithoutCancel(ctx)
	_ = archive.SetMeta(bg, r.d.DB, "history_activity", fmt.Sprintf("#%d %s", q.qid, time.Now().UTC().Format(time.RFC3339)))

	hs, err := r.cli.DownloadHistorySync(ctx, q.notif)
	if err != nil {
		if transient(ctx, err) || !r.online() {
			r.d.Log.Warnf("history #%d download postponed (offline/transient): %v", q.qid, err)
			return
		}
		r.d.Log.Warnf("history #%d download failed: %v", q.qid, err)
		r.failed(q, "download", err)
		if q.attempts+1 >= 3 {
			// ask the phone to upload this chunk again
			if e := r.cli.RequestHistoryReupload(ctx, types.MessageID(q.msgID), q.notif.GetMediaKey()); e != nil {
				r.d.Log.Warnf("history #%d re-upload request failed: %v", q.qid, e)
			}
		}
		return
	}

	cfg, _ := r.d.Cfg.Get()
	if cfg != nil && cfg.StorePolicy == "allowed_only" {
		// the kept chunk must not hold chats we may not store
		hs = r.filterHistory(ctx, cfg, hs)
	}

	// 1) Save the (encrypted) chunk to disk first (kept forever).
	file, err := r.saveBlob(q.qid, hs)
	if err != nil {
		r.d.Log.Errorf("history #%d save blob: %v", q.qid, err)
		r.failed(q, "save", err)
		return
	}

	// 2) Store names, LID links and messages.
	added, err := r.storeHistory(bg, hs)
	if err != nil {
		r.d.Log.Errorf("history #%d store: %v", q.qid, err)
		_, _ = r.d.DB.ExecContext(bg, `UPDATE history_queue SET blob_file = ? WHERE qid = ?`, file, q.qid)
		r.failed(q, "store", err)
		return
	}

	// 3) Only now tell the phone we have it.
	status := "done"
	var lastErr any
	if err := r.cli.AckHistorySync(ctx, types.MessageID(q.msgID)); err != nil {
		r.d.Log.Warnf("history #%d receipt (will retry): %v", q.qid, err)
		status, lastErr = "stored", "receipt: "+err.Error()
	}
	_, _ = r.d.DB.ExecContext(bg, `UPDATE history_queue SET status = ?, blob_file = ?, messages_added = ?, done_at = ?, last_error = ? WHERE qid = ?`,
		status, file, added, time.Now().Unix(), lastErr, q.qid)
	r.d.Log.Infof("history #%d (%s) stored: %d new messages", q.qid, hs.GetSyncType(), added)
	r.kickNames()
}

// filterHistory drops conversations that store_policy "allowed_only" would
// not store. Links and push names are kept: they are needed to apply rules.
func (r *runner) filterHistory(ctx context.Context, cfg *config.Config, hs *waHistorySync.HistorySync) *waHistorySync.HistorySync {
	r.storeLinks(ctx, hs)
	out := proto.Clone(hs).(*waHistorySync.HistorySync)
	var keep []*waHistorySync.Conversation
	for _, conv := range out.GetConversations() {
		j, err := types.ParseJID(conv.GetID())
		if err != nil {
			continue
		}
		if r.d.mayStore(ctx, cfg, bareJID(j)) {
			keep = append(keep, conv)
		}
	}
	out.Conversations = keep
	return out
}

func (r *runner) saveBlob(qid int64, hs *waHistorySync.HistorySync) (string, error) {
	b, err := proto.Marshal(hs)
	if err != nil {
		return "", err
	}
	name := filepath.Join(r.d.P.History, fmt.Sprintf("%s-%06d-%s.pb.sealed", time.Now().Format("20060102-150405"), qid, hs.GetSyncType()))
	return name, r.d.Files.WriteNew(name, b)
}

// storeLinks records LID-phone links and push names from a chunk.
// A first link brings thousands of them, so they are written in batches: one
// transaction each took over a minute before the first chat appeared.
func (r *runner) storeLinks(ctx context.Context, hs *waHistorySync.HistorySync) {
	type write func(tx *sql.Tx)
	var batch []write
	flush := func() {
		if ws := batch; len(ws) > 0 {
			batch = nil
			if err := r.d.withTx(ctx, func(tx *sql.Tx) error {
				for _, w := range ws {
					w(tx)
				}
				return nil
			}); err != nil {
				r.d.Log.Warnf("history: links and names not stored: %v", err)
			}
		}
	}
	defer flush()
	add := func(w write) {
		if batch = append(batch, w); len(batch) >= historyBatch {
			flush()
		}
	}
	link := func(lid, pn types.JID) {
		add(func(tx *sql.Tx) { _ = archive.LinkJIDs(ctx, tx, bareJID(lid).String(), bareJID(pn).String()) })
	}
	for _, m := range hs.GetPhoneNumberToLidMappings() {
		lid, e1 := types.ParseJID(m.GetLidJID())
		pn, e2 := types.ParseJID(m.GetPnJID())
		if e1 == nil && e2 == nil {
			link(lid, pn)
		}
	}
	for _, conv := range hs.GetConversations() {
		chatJID, err := types.ParseJID(conv.GetID())
		if err != nil {
			continue
		}
		if lidStr := conv.GetLidJID(); lidStr != "" && chatJID.Server == types.DefaultUserServer {
			if lid, err := types.ParseJID(lidStr); err == nil {
				link(lid, chatJID)
			}
		}
		if pnStr := conv.GetPnJID(); pnStr != "" && chatJID.Server == types.HiddenUserServer {
			if pn, err := types.ParseJID(pnStr); err == nil {
				link(chatJID, pn)
			}
		}
	}
	for _, p := range hs.GetPushnames() {
		if j, err := types.ParseJID(p.GetID()); err == nil && p.GetPushname() != "" {
			add(func(tx *sql.Tx) { _ = archive.UpsertName(ctx, tx, bareJID(j).String(), "", "", p.GetPushname(), "") })
		}
	}
}

// historyBatch is how many history records are written in one transaction.
// Each batch is all or nothing (inserts are idempotent, so a retried chunk
// writes what is missing); the chunk is acknowledged only after every batch
// is stored. One transaction per message took 16 ms each (BUGS_FOUND, weak
// points); a batch holds the writer for well under a second, so live
// messages wait little.
const historyBatch = 500

func (r *runner) storeHistory(ctx context.Context, hs *waHistorySync.HistorySync) (int, error) {
	r.storeLinks(ctx, hs)
	start := r.seq(ctx)
	var batch []func(tx *sql.Tx) error
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		ws := batch
		batch = nil
		return r.d.withTx(ctx, func(tx *sql.Tx) error {
			for _, w := range ws {
				if err := w(tx); err != nil {
					return err
				}
			}
			return nil
		})
	}
	add := func(w func(tx *sql.Tx) error) error {
		batch = append(batch, w)
		if len(batch) >= historyBatch {
			return flush()
		}
		return nil
	}
	for _, conv := range hs.GetConversations() {
		chatJID, err := types.ParseJID(conv.GetID())
		if err != nil {
			r.d.Log.Warnf("history: bad chat id")
			continue
		}
		name := conv.GetName()
		if name == "" {
			name = conv.GetDisplayName()
		}
		if err := archive.UpsertChat(ctx, r.d.DB, bareJID(chatJID).String(), name, chatJID.Server == types.GroupServer, "history"); err != nil {
			return 0, err
		}
		for _, hm := range conv.GetMessages() {
			wm := hm.GetMessage()
			if wm == nil {
				continue
			}
			evt, err := r.cli.ParseWebMessage(chatJID, wm)
			if err != nil {
				// keep it anyway as an opaque record
				raw, _ := proto.Marshal(wm)
				ev := &archive.Event{
					ChatJID: chatJID.String(), EventMsgID: wm.GetKey().GetID(), Kind: "unparsed_history",
					TS: time.Unix(int64(wm.GetMessageTimestamp()), 0), Body: err.Error(), Raw: raw, Source: "history",
				}
				ph := r.historyPlaceholder(ctx, chatJID, wm)
				if err := add(func(tx *sql.Tx) error {
					if err := archive.InsertEvent(ctx, tx, ev); err != nil || ph == nil {
						return err
					}
					_, _, err := archive.InsertMessage(ctx, tx, ph)
					return err
				}); err != nil {
					return 0, err
				}
				continue
			}
			if w := r.historyExtras(ctx, chatJID, wm, evt); w != nil {
				if err := add(w); err != nil {
					return 0, err
				}
			}
			if evt.Message == nil {
				continue // stub / system entry, stored as an event above
			}
			w, _, res, done := r.prepareMessage(ctx, evt, "history")
			if done {
				if !res {
					return 0, fmt.Errorf("could not store history message %s", evt.Info.ID)
				}
				continue
			}
			if err := add(w); err != nil {
				return 0, err
			}
		}
		// the conversation's messages are stored before its read state
		if err := flush(); err != nil {
			return 0, err
		}
		// WhatsApp's own read state: only the newest unreadCount received
		// messages of the conversation are unread (WAWebProtobufsHistorySync
		// Conversation fields 5 and 6)
		if err := archive.ApplyHistoryUnread(ctx, r.d.DB, r.d.DB, bareJID(chatJID).String(), conv.GetUnreadCount(), int64(conv.GetLastMsgTimestamp()), r.d.Now().Unix()); err != nil {
			r.d.Log.Warnf("history: read state not taken: %v", err)
		}
	}
	return int(r.seq(ctx) - start), nil
}

func (r *runner) seq(ctx context.Context) int64 {
	var n sql.NullInt64
	_ = r.d.DB.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = 'messages'`).Scan(&n)
	return n.Int64
}

// historyExtras returns the write (for a history batch) of what a history
// entry carries besides the message itself: system/stub entries, reactions
// and poll votes. nil: nothing.
func (r *runner) historyExtras(ctx context.Context, chatJID types.JID, wm *waWeb.WebMessageInfo, evt *events.Message) func(tx *sql.Tx) error {
	raw, _ := proto.Marshal(wm)
	var evs []*archive.Event
	if evt.Message == nil {
		evs = append(evs, &archive.Event{
			ChatJID: bareJID(chatJID).String(), EventMsgID: wm.GetKey().GetID(), TargetID: wm.GetKey().GetID(),
			Kind: "stub:" + wm.GetMessageStubType().String(), ActorJID: bareJID(evt.Info.Sender).String(),
			TS: evt.Info.Timestamp, Body: strings.Join(wm.GetMessageStubParameters(), " | "), Raw: raw, Source: "history",
		})
	}
	own, _ := r.cli.OwnID()
	for _, re := range wm.GetReactions() {
		actor := re.GetKey().GetParticipant()
		if actor == "" && re.GetKey().GetFromMe() && !own.IsEmpty() {
			actor = own.String()
		} else if actor == "" {
			actor = re.GetKey().GetRemoteJID()
		}
		evs = append(evs, &archive.Event{
			ChatJID: bareJID(chatJID).String(), EventMsgID: re.GetKey().GetID(), TargetID: wm.GetKey().GetID(), Kind: "reaction",
			ActorJID: actor, TS: time.UnixMilli(re.GetSenderTimestampMS()), Body: re.GetText(), Source: "history",
		})
	}
	for _, pu := range wm.GetPollUpdates() {
		b, _ := proto.Marshal(pu)
		evs = append(evs, &archive.Event{
			ChatJID: bareJID(chatJID).String(), EventMsgID: pu.GetPollUpdateMessageKey().GetID(), TargetID: wm.GetKey().GetID(), Kind: "poll_vote",
			ActorJID: pu.GetPollUpdateMessageKey().GetParticipant(), TS: time.UnixMilli(pu.GetSenderTimestampMS()), Raw: b, Source: "history",
		})
	}
	if len(evs) == 0 {
		return nil
	}
	return func(tx *sql.Tx) error {
		if err := archive.UpsertChat(ctx, tx, bareJID(chatJID).String(), "", chatJID.Server == types.GroupServer, ""); err != nil {
			return err
		}
		for _, e := range evs {
			if err := archive.InsertEvent(ctx, tx, e); err != nil {
				return err
			}
		}
		return nil
	}
}
