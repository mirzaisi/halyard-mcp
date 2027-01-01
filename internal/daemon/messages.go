package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/policy"
	"halyard/internal/wamsg"
)

// withTx runs fn in a transaction, retrying a few times on errors such as a
// busy database. Inserts are idempotent, so a retry cannot duplicate rows.
func (d *Daemon) withTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	var err error
	for i, wait := range []time.Duration{0, 200 * time.Millisecond, 1 * time.Second, 3 * time.Second} {
		if i > 0 {
			time.Sleep(wait)
		}
		err = func() error {
			tx, err := d.DB.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			if err := fn(tx); err != nil {
				_ = tx.Rollback()
				return err
			}
			return tx.Commit()
		}()
		if err == nil {
			return nil
		}
	}
	return err
}

// policyChat returns every known JID of a chat (phone and LID forms) and
// whether the chat is fully resolved (a LID chat with a known phone number,
// or any other chat).
func (d *Daemon) policyChat(ctx context.Context, chat types.JID) (policy.Chat, bool) {
	c := policy.Chat{JIDs: []string{chat.String()}, IsGroup: chat.Server == types.GroupServer}
	if chat.Server != types.HiddenUserServer {
		rows, err := d.DB.QueryContext(ctx, `SELECT lid FROM jid_links WHERE pn = ?`, chat.String())
		if err == nil {
			for rows.Next() {
				var l string
				if rows.Scan(&l) == nil {
					c.JIDs = append(c.JIDs, l)
				}
			}
			rows.Close()
		}
		return c, true
	}
	var pn sql.NullString
	_ = d.DB.QueryRowContext(ctx, `SELECT pn FROM jid_links WHERE lid = ?`, chat.String()).Scan(&pn)
	if pn.Valid {
		c.JIDs = append(c.JIDs, pn.String)
	}
	return c, pn.Valid
}

// storeRules returns the list for storing and transcribing: the pause does
// not stop archiving. ok is false when there is no usable list.
func (d *Daemon) storeRules(ctx context.Context) (r *policy.Rules, ok bool) {
	if d.Rules == nil {
		return nil, false
	}
	rl, err := d.Rules(ctx)
	if err != nil || rl == nil {
		return nil, false
	}
	c := *rl
	c.Paused = false
	return &c, true
}

// storeLists returns the lists whose chats store_policy "allowed_only"
// keeps; a message is dropped only when every one of them would drop it.
// ok is false (keep everything) while the list cannot be read or was never
// set in the store, which is the case right after an upgrade from a version
// that kept the list in config.json. An old list still in config.json keeps
// its chats too: it may be adopted later, and a message that is not stored
// may never come again. This affects archiving only, never reading.
func (d *Daemon) storeLists(ctx context.Context, cfg *config.Config) ([]*policy.Rules, bool) {
	if d.ListSet == nil || !d.ListSet(ctx) {
		return nil, false
	}
	rules, ok := d.storeRules(ctx)
	if !ok {
		return nil, false
	}
	out := []*policy.Rules{rules}
	if cfg != nil {
		if lr, err := policy.FromLegacy(cfg.Legacy); err == nil && lr != nil {
			out = append(out, lr)
		}
	}
	return out, true
}

// mayStore applies store_policy "allowed_only" to a chat. Drop only when
// sure: an explicit deny, or a fully known chat that is not readable, under
// every list in storeLists. When in doubt, store: reading is filtered anyway.
func (d *Daemon) mayStore(ctx context.Context, cfg *config.Config, chat types.JID) bool {
	return d.mayStoreFrom(ctx, cfg, chat, nil)
}

// mayStoreFrom is mayStore for one message: a list keeps it only if it keeps
// the chat and does not deny the sender. sender is nil for the
// owner's own messages and for whole chats.
func (d *Daemon) mayStoreFrom(ctx context.Context, cfg *config.Config, chat types.JID, sender []string) bool {
	if cfg == nil || cfg.StorePolicy != "allowed_only" {
		return true
	}
	lists, ok := d.storeLists(ctx, cfg)
	if !ok {
		return true
	}
	pc, resolved := d.policyChat(ctx, chat)
	for _, rules := range lists {
		if policy.Denied(rules, pc) || (resolved && !policy.CanRead(rules, pc)) {
			continue
		}
		if len(sender) > 0 && policy.DeniedSender(rules, sender) {
			continue
		}
		return true
	}
	return false
}

// bareJID drops the device and maps a hosted server to the ordinary one,
// which whatsmeow does only for direct chats.
func bareJID(j types.JID) types.JID {
	j = j.ToNonAD()
	switch j.Server {
	case types.HostedServer:
		j.Server = types.DefaultUserServer
	case types.HostedLIDServer:
		j.Server = types.HiddenUserServer
	}
	return j
}

func (d *Daemon) senderJIDs(ctx context.Context, sender types.JID) []string {
	s := bareJID(sender)
	pc, _ := d.policyChat(ctx, s)
	return pc.JIDs
}

// onMessage archives one message (live or from history) in its own
// transaction. It returns false on any storage error so that a live message
// is not acknowledged.
func (r *runner) onMessage(ctx context.Context, v *events.Message, source string) bool {
	write, what, res, done := r.prepareMessage(ctx, v, source)
	if done {
		return res
	}
	err := r.d.withTx(ctx, write)
	if err == nil && source == "live" && what == "message" {
		_ = archive.SetMeta(ctx, r.d.DB, "last_message_at", time.Now().UTC().Format(time.RFC3339))
	}
	return r.storeResult(err, what)
}

// prepareMessage decides what one message needs, doing the lookups and the
// small side records (LID links, phone activity, the history queue) itself,
// and returns the archive write for a transaction the caller runs: alone
// for a live message, or with others in a history batch (storeHistory).
// done means nothing is left to write, and res is then the outcome. write
// touches only its transaction, so many can share one.
func (r *runner) prepareMessage(ctx context.Context, v *events.Message, source string) (write func(tx *sql.Tx) error, what string, res, done bool) {
	info := v.Info
	if v.Message == nil {
		return nil, "", true, true
	}
	chat := bareJID(info.Chat)
	r.linkLID(ctx, chat)
	r.linkLID(ctx, info.Sender)
	if info.IsFromMe && info.Sender.Device == 0 && source == "live" {
		r.phoneActive(info.Timestamp)
	}

	sp := wamsg.Classify(v.Message)
	// History-sync notifications come from our own phone. Queue them durably
	// and process them in the history worker.
	if sp != nil && sp.Kind == "history_sync" {
		if !info.IsFromMe {
			return nil, "", true, true
		}
		r.phoneActive(info.Timestamp)
		return nil, "", r.queueHistory(ctx, info.ID, v.Message.GetProtocolMessage().GetHistorySyncNotification()), true
	}
	if sp != nil && sp.Kind == "skip" {
		return nil, "", true, true
	}
	// the sealed copy of a message Halyard handed to WhatsApp's own
	// scheduling: the archive keeps the message itself, once, from WhatsApp's
	// notice at its moment (internal/approval/native.go)
	if info.IsFromMe && v.Message.GetConditionalRevealMessage() != nil && r.d.NativeMessage != nil && r.d.NativeMessage(ctx, info.ID) {
		return nil, "", true, true
	}

	cfg, _ := r.d.Cfg.Get()
	if cfg != nil && cfg.StorePolicy == "allowed_only" {
		var sender []string
		if !info.IsFromMe {
			sender = r.d.senderJIDs(ctx, info.Sender)
		}
		if !r.d.mayStoreFrom(ctx, cfg, chat, sender) {
			return nil, "", true, true // not kept, or a denied person inside an allowed group
		}
	}

	raw, _ := proto.Marshal(v.RawMessage)
	if raw == nil {
		raw, _ = proto.Marshal(v.Message)
	}
	isGroup := chat.Server == types.GroupServer

	// History parsing rewrites an edit so that Info.ID is the ORIGINAL message
	// id and Message is the new content. Detect that case.
	if v.SourceWebMsg != nil { // history or phone re-send
		if origKey := v.SourceWebMsg.GetKey().GetID(); origKey != "" && origKey != info.ID {
			c := wamsg.Extract(v.Message)
			ev := &archive.Event{
				ChatJID: chat.String(), EventMsgID: origKey, TargetID: info.ID, Kind: "edit",
				ActorJID: bareJID(info.Sender).String(), TS: info.Timestamp, Body: c.Body, Raw: raw, Source: source,
			}
			return func(tx *sql.Tx) error {
				if err := archive.UpsertChat(ctx, tx, chat.String(), "", isGroup, ""); err != nil {
					return err
				}
				return archive.InsertEvent(ctx, tx, ev)
			}, "history edit", false, false
		}
	}

	if sp != nil {
		ev := &archive.Event{
			ChatJID: chat.String(), EventMsgID: info.ID, TargetID: sp.TargetID, Kind: sp.Kind,
			ActorJID: bareJID(info.Sender).String(), TS: info.Timestamp, Body: sp.Body, Raw: raw, Source: source,
		}
		return func(tx *sql.Tx) error {
			if err := archive.UpsertChat(ctx, tx, chat.String(), "", isGroup, ""); err != nil {
				return err
			}
			return archive.InsertEvent(ctx, tx, ev)
		}, sp.Kind, false, false
	}

	c := wamsg.Extract(v.Message)
	m := &archive.Message{
		ChatJID:    chat.String(),
		MsgID:      info.ID,
		SenderJID:  bareJID(info.Sender).String(),
		SenderName: info.PushName,
		FromMe:     info.IsFromMe,
		TS:         info.Timestamp,
		Kind:       c.Kind,
		Body:       c.Body,
		MediaMime:  c.MediaMime,
		MediaName:  c.MediaName,
		MediaSize:  c.MediaSize,
		QuotedID:   c.QuotedID,
		Source:     source,
		Raw:        raw,
	}
	if v.IsViewOnce {
		m.Kind += "_viewonce"
	}
	if m.TS.IsZero() || m.TS.Unix() == 0 { // whatsmeow's parser gives exactly 1970-01-01 for a missing time
		m.TS = time.Now()
	}
	disappear := disappearingEvent(v, m)
	return func(tx *sql.Tx) error {
		if err := archive.UpsertChat(ctx, tx, chat.String(), "", isGroup, ""); err != nil {
			return err
		}
		if info.PushName != "" && !info.IsFromMe {
			if err := archive.UpsertName(ctx, tx, bareJID(info.Sender).String(), "", "", info.PushName, ""); err != nil {
				return err
			}
		}
		if _, _, err := archive.InsertMessage(ctx, tx, m); err != nil {
			return err
		}
		if disappear != nil {
			return archive.InsertEvent(ctx, tx, disappear)
		}
		return nil
	}, "message", false, false
}

// disappearingEvent returns the event that marks m as a disappearing
// message with its timer, or nil. A message is disappearing
// when it came wrapped as one, or when its context info carries a timer;
// history entries also carry the chat's timer.
func disappearingEvent(v *events.Message, m *archive.Message) *archive.Event {
	exp := wamsg.Expiration(wamsg.Unwrap(v.Message))
	if exp == 0 && v.SourceWebMsg != nil {
		exp = v.SourceWebMsg.GetEphemeralDuration()
	}
	if exp == 0 && !v.IsEphemeral {
		return nil
	}
	secs := int64(exp)
	if secs == 0 {
		secs = archive.DefaultDisappearingSeconds
	}
	return &archive.Event{ChatJID: m.ChatJID, EventMsgID: m.MsgID, TargetID: m.MsgID, Kind: archive.EventDisappearing,
		ActorJID: m.SenderJID, TS: m.TS, Body: strconv.FormatInt(secs, 10), Source: m.Source}
}

func (r *runner) storeResult(err error, what string) bool {
	if err != nil {
		r.d.Log.Errorf("store %s failed (will not ack; reconnecting so the server redelivers): %v", what, err)
		r.d.SetState("store_error", err.Error())
		r.fail(fmt.Errorf("archive write failed: %w", err))
		return false
	}
	return true
}

// placeholder returns the placeholder line for a message the library could
// not give us: a view-once message, whose content never
// reaches a linked device, or one that could not be decrypted. nil when the
// sender asked to hide it if it cannot be decrypted (reactions, edits),
// when store_policy drops it, or for status posts.
func (r *runner) placeholder(ctx context.Context, v *events.UndecryptableMessage) *archive.Message {
	info := v.Info
	if v.DecryptFailMode == events.DecryptFailHide || info.ID == "" {
		return nil
	}
	chat := bareJID(info.Chat)
	if chat.Server == types.BroadcastServer || chat.Server == types.NewsletterServer {
		return nil
	}
	cfg, _ := r.d.Cfg.Get()
	if cfg != nil && cfg.StorePolicy == "allowed_only" {
		var sender []string
		if !info.IsFromMe {
			sender = r.d.senderJIDs(ctx, info.Sender)
		}
		if !r.d.mayStoreFrom(ctx, cfg, chat, sender) {
			return nil
		}
	}
	r.linkLID(ctx, chat)
	r.linkLID(ctx, info.Sender)
	kind := archive.KindUndecryptable
	if v.IsUnavailable && v.UnavailableType == events.UnavailableTypeViewOnce {
		kind = archive.KindViewOnceUnavailable
	}
	ts := info.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	return &archive.Message{
		ChatJID: chat.String(), MsgID: archive.PlaceholderID(info.ID), SenderJID: bareJID(info.Sender).String(),
		SenderName: info.PushName, FromMe: info.IsFromMe, TS: ts, Kind: kind, Source: "live",
	}
}

// historyPlaceholder is the placeholder line for a history entry the
// library could not parse, so the chat does not silently miss
// a message. Only where the sender is certain: the owner's own message or a
// direct chat. A group entry without a known sender gets none, because a
// line without a sender could belong to a denied person.
func (r *runner) historyPlaceholder(ctx context.Context, chat types.JID, wm *waWeb.WebMessageInfo) *archive.Message {
	k := wm.GetKey()
	if k.GetID() == "" {
		return nil
	}
	chat = bareJID(chat)
	var sender types.JID
	switch {
	case k.GetFromMe():
		sender, _ = r.cli.OwnID()
	case chat.Server == types.DefaultUserServer || chat.Server == types.HiddenUserServer:
		sender = chat
	default:
		return nil
	}
	if sender.IsEmpty() {
		return nil
	}
	cfg, _ := r.d.Cfg.Get()
	if cfg != nil && cfg.StorePolicy == "allowed_only" {
		var sj []string
		if !k.GetFromMe() {
			sj = r.d.senderJIDs(ctx, sender)
		}
		if !r.d.mayStoreFrom(ctx, cfg, chat, sj) {
			return nil
		}
	}
	ts := time.Unix(int64(wm.GetMessageTimestamp()), 0)
	if wm.GetMessageTimestamp() == 0 {
		ts = time.Now()
	}
	return &archive.Message{
		ChatJID: chat.String(), MsgID: archive.PlaceholderID(k.GetID()), SenderJID: bareJID(sender).String(),
		SenderName: wm.GetPushName(), FromMe: k.GetFromMe(), TS: ts, Kind: archive.KindUndecryptable, Source: "history",
	}
}
